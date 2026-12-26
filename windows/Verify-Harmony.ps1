#requires -Version 7.4
<#
.SYNOPSIS
    Offline release check for a singly signed Harmony executable.
.DESCRIPTION
    Use a local signed EXE and, if available, its matching unsigned build.
    Checks the embedded signature, expected developer certificate, image
    digest, and RFC 3161 timestamp. No chain, revocation, or reputation
    checks. Exit 0 prints a JSON report. A failed check returns exit 1.
.EXAMPLE
    pwsh -NoProfile -File ./Verify-Harmony.ps1 -Signed ./Harmony.exe -Unsigned ./Harmony-unsigned.exe
#>
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateNotNullOrEmpty()][string]$Signed,
    [ValidateNotNullOrEmpty()][string]$Unsigned
)
$ErrorActionPreference = 'Stop'
try {
    function Get-HarmonyLocalFile([string]$Name) {
        $path = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($Name)
        if ($path -notmatch '^[a-zA-Z]:\\' -or $path.Substring(2).Contains(':') -or
            [System.IO.DriveInfo]::new([System.IO.Path]::GetPathRoot($path)).DriveType -ne [System.IO.DriveType]::Fixed) {
            throw 'Provide a local file on a fixed drive.'
        }
        return $path
    }
    $file = Get-HarmonyLocalFile $Signed
    $baseline = if ($PSBoundParameters.ContainsKey('Unsigned')) { Get-HarmonyLocalFile $Unsigned } else { '' }
    $refs = @('System.Runtime', 'System.Memory', 'System.Collections', 'System.Collections.Immutable',
              'System.Reflection.Metadata', 'System.Formats.Asn1', 'System.Security.Cryptography',
              [System.Security.Cryptography.Pkcs.SignedCms].Assembly.Location)
    if (-not ('HarmonyOffline.ReleaseCheck' -as [type])) {
        Add-Type -Path (Join-Path $PSScriptRoot 'ReleaseCheck.cs') -ReferencedAssemblies $refs
    }
    [HarmonyOffline.ReleaseCheck]::Verify($file, $baseline) | ConvertTo-Json -Depth 4
} catch {
    [Console]::Error.WriteLine($_.Exception.GetBaseException().Message)
    exit 1
}
