#requires -Version 5.1
[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)]
    [string]$ServerUrl,
    [string]$OutputPath = 'Harmony-unsigned.exe',
    [string]$WebView2Sdk = (Join-Path $env:USERPROFILE '.nuget\packages\microsoft.web.webview2\1.0.4314.35'),
    [string]$VisualStudio,
    [switch]$RestoreSdk
)
$ErrorActionPreference = 'Stop'

function ConvertTo-HarmonyOrigin([string]$Address) {
    # Only a bare, ASCII origin can be embedded in both C++ and JavaScript.
    # Reject paths and credentials before System.Uri can normalize the input.
    if ($Address -cmatch '\Ahttp://127\.0\.0\.1:9394/?\z') { return 'http://127.0.0.1:9394' }
    $invalid = 'Use a bare HTTPS server URL (for example https://chat.example.org) or http://127.0.0.1:9394 for local testing.'
    if ($Address -cnotmatch '\A(?i:https)://(?<server>[a-zA-Z0-9.-]+|\[[0-9a-fA-F:.]+\])(?::[0-9]{1,5})?/?\z') {
        throw $invalid
    }
    $name = $Matches.server
    $url = $null
    if (-not [Uri]::TryCreate($Address, [UriKind]::Absolute, [ref]$url) -or $url.Port -lt 1) { throw $invalid }
    switch ($url.HostNameType) {
        'Dns' {
            if ($name.Length -gt 253 -or $name -match '(^|\.)([0-9]+|0x[0-9a-f]*)$') { throw $invalid }
            foreach ($label in $name.Split('.')) {
                if ($label -notmatch '^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$') { throw $invalid }
            }
        }
        'IPv4' {
            # No shorthand, octal, hexadecimal or single-number addresses.
            if ($name -ne $url.Host) { throw $invalid }
        }
        'IPv6' {
            # Windows PowerShell's Uri expands IPv6. Match the compressed,
            # lowercase host used by WebView2. Exclude mixed IPv4 notation.
            $address6 = [Net.IPAddress]::Parse($url.DnsSafeHost).ToString().ToLowerInvariant()
            if ($address6.Contains('.')) { throw $invalid }
            $port = if ($url.IsDefaultPort) { '' } else { ':' + $url.Port }
            return 'https://[' + $address6 + ']' + $port
        }
        default { throw $invalid }
    }
    return 'https://' + $url.Authority
}

$origin = ConvertTo-HarmonyOrigin $ServerUrl
# Keep profiles, taskbar grouping and the single-instance lock separate by origin.
$sha = [Security.Cryptography.SHA256]::Create()
try {
    $digest = $sha.ComputeHash([Text.Encoding]::ASCII.GetBytes($origin))
    $serverId = [BitConverter]::ToString($digest,0,16).Replace('-','').ToLowerInvariant()
} finally { $sha.Dispose() }

$target = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($OutputPath)
if ([IO.Path]::GetExtension($target) -ne '.exe' -or (Test-Path -LiteralPath $target)) {
    throw 'Choose a new .exe filename for the unsigned desktop app.'
}
if (-not (Test-Path -LiteralPath ([IO.Path]::GetDirectoryName($target)) -PathType Container)) {
    throw 'Choose an output directory that already exists.'
}
if (-not $VisualStudio) {
    $finder = Join-Path ([Environment]::GetFolderPath('ProgramFilesX86')) 'Microsoft Visual Studio\Installer\vswhere.exe'
    $VisualStudio = & $finder -latest -products '*' -requires Microsoft.VisualStudio.Component.VC.Tools.x86.x64 -property installationPath
}
if (-not $VisualStudio) {throw 'Install the x64 MSVC build tools with the Windows SDK.'}
$tools = Join-Path $VisualStudio 'VC\Auxiliary\Build\vcvars64.bat'
if (-not (Test-Path -LiteralPath $tools -PathType Leaf)) {throw "Missing build tools at $tools"}

$work = [IO.Directory]::CreateDirectory((Join-Path ([IO.Path]::GetTempPath()) ('HarmonyBuild-' + [Guid]::NewGuid().ToString('N')))).FullName
$oldEnvironment = @{}
try {
    if ($RestoreSdk) {
        $package = Join-Path $work 'WebView2.zip'
        $WebView2Sdk = Join-Path $work 'WebView2'
        Invoke-WebRequest -UseBasicParsing -Uri 'https://api.nuget.org/v3-flatcontainer/microsoft.web.webview2/1.0.4314.35/microsoft.web.webview2.1.0.4314.35.nupkg' -OutFile $package
        if ((Get-FileHash -LiteralPath $package).Hash -ne '90778DEB1B77E36292828B4B5833C9255C27533F40E0DDD55891AE718944EDC4') {
            throw 'WebView2 SDK download does not match the pinned NuGet package.'
        }
        Expand-Archive -LiteralPath $package -DestinationPath $WebView2Sdk
    }
    $native = Join-Path (Resolve-Path -LiteralPath $WebView2Sdk).Path 'build\native'
    $loader = Join-Path $native 'x64\WebView2LoaderStatic.lib'
    if (-not (Test-Path -LiteralPath $loader)) {throw 'Supply the unpacked WebView2 SDK directory or use -RestoreSdk.'}
    $settings = & $env:ComSpec /d /c ('call "' + $tools + '" >nul && set')
    if ($LASTEXITCODE) {throw 'Failed to load the x64 compiler environment.'}
    foreach ($line in $settings) {
        if ($line -match '^([^=]+)=(.*)$') {
            $name = $Matches[1]
            $oldEnvironment[$name] = [Environment]::GetEnvironmentVariable($name,'Process')
            [Environment]::SetEnvironmentVariable($name,$Matches[2],'Process')
        }
    }
    Push-Location -LiteralPath $work
    try {
        $config = @"
#define HARMONY_SERVER L"$origin"
#define HARMONY_SERVER_ID L"$serverId"
"@
        [IO.File]::WriteAllText((Join-Path $work 'HarmonyServer.h'), $config, [Text.Encoding]::ASCII)
        & rc.exe /nologo /I $PSScriptRoot /fo Harmony.res "$PSScriptRoot\Harmony.rc"
        if ($LASTEXITCODE) {throw 'Resource compilation failed.'}
        $arguments = @('/nologo','/std:c++17','/O1','/Os','/GL','/W4','/EHsc','/MT','/utf-8','/GS','/guard:cf',
            '/DUNICODE','/D_UNICODE','/DWIN32_LEAN_AND_MEAN','/DNOMINMAX','/D_WIN32_WINNT=0x0A00',
            "/I$work","/I$native\include","$PSScriptRoot\Harmony.cpp",'Harmony.res',$loader,
            'user32.lib','gdi32.lib','dwmapi.lib','ole32.lib','oleaut32.lib','shell32.lib','shlwapi.lib',
            'version.lib','advapi32.lib','winhttp.lib','uuid.lib','urlmon.lib',
            '/link','/SUBSYSTEM:WINDOWS','/LTCG','/OPT:REF','/OPT:ICF','/DYNAMICBASE','/NXCOMPAT',
            '/HIGHENTROPYVA','/CETCOMPAT','/guard:cf','/Brepro','/MANIFEST:EMBED','/MANIFESTUAC:NO',
            "/MANIFESTINPUT:$PSScriptRoot\Harmony.manifest",'/OUT:Harmony.exe')
        & cl.exe @arguments
        if ($LASTEXITCODE) {throw 'Harmony desktop compilation failed.'}
        [IO.File]::Copy((Join-Path $work 'Harmony.exe'),$target,$false)
    } finally {
        Pop-Location
    }
} finally {
    foreach ($name in $oldEnvironment.Keys) {
        [Environment]::SetEnvironmentVariable($name,$oldEnvironment[$name],'Process')
    }
    $resolved = (Resolve-Path -LiteralPath $work).Path
    if ([IO.Path]::GetDirectoryName($resolved) -eq [IO.Path]::GetTempPath().TrimEnd('\') -and
        [IO.Path]::GetFileName($resolved) -match '^HarmonyBuild-[0-9a-f]{32}$') {
        Remove-Item -LiteralPath $resolved -Recurse -Force
    }
}
Get-FileHash -LiteralPath $target -Algorithm SHA256
