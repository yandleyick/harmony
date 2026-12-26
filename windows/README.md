# Harmony for Windows 1.1.0

This optional x64 client opens one self-hosted Harmony server in Microsoft Edge WebView2. The [Harmony server](../README.md) runs separately. You can also use a browser without building the client.

## Build

Install Visual Studio Build Tools with MSVC x64 C++ tools and the Windows SDK. In PowerShell 5.1 or later, open the `windows` folder. Replace the example URL with your server’s HTTPS origin, including its port if needed.

```powershell
.\build.ps1 -ServerUrl https://chat.example.org -RestoreSdk -OutputPath .\Harmony.exe
```

Use the same origin as `HARMONY_ORIGIN`. Leave out paths, credentials, queries and invite codes. Use an ASCII DNS name (Punycode for international domains), a full IPv4 address or a bracketed IPv6 address without embedded IPv4.

For local testing, run the default server on this PC and build a second copy. Only `http://127.0.0.1:9394` allows HTTP.

```powershell
.\build.ps1 -ServerUrl http://127.0.0.1:9394 -RestoreSdk -OutputPath .\Harmony-local.exe
```

`-RestoreSdk` downloads Microsoft.Web.WebView2 1.0.4314.35 from NuGet into a temporary directory and checks its pinned SHA-256 before extraction. For an offline build, omit that flag to use your NuGet cache or supply `-WebView2Sdk` with the unpacked package root. The script prints the unsigned executable’s SHA-256 and refuses to overwrite a file. If you redistribute the executable, include [THIRD-PARTY.txt](THIRD-PARTY.txt) for the statically linked WebView2 loader and the [project license](../LICENSE). See [third-party notices](../THIRD_PARTY.md).

## Connect

Run the executable on Windows with the [WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/) installed. Check the server address in the title bar before signing in. On a fresh server, the owner pastes the private link from `owner-link.txt` at **Start your server**. Once setup is complete, new members choose **Use an invite** and paste the link they received.

Build a separate executable for each server. Each origin has a separate window and profile under `%LOCALAPPDATA%\HarmonySelfHosted\<server-id>\WebView2`. Keep this folder private. Opening another copy for the same origin brings the existing window forward.

- **Ctrl+Shift+N** toggles RNNoise while the window has focus and its switch is visible in Settings or a call.
- **Settings → Call animations** lets you follow Windows, turn motion on, use subtle fades or turn motion off.
- **Check for updates** compares the loaded web app with the selected server. If it changed, save drafts and finish calls and transfers before choosing **Refresh Harmony**. To update the Windows client itself, rebuild from trusted source and close the old window before replacing the executable.

For a connection check without opening a window, run the following against your local build.

```powershell
(Start-Process .\Harmony-local.exe -ArgumentList '--check' -WindowStyle Hidden -Wait -PassThru).ExitCode
```

The probe requests `/api/setup` without following redirects. Exit code `0` means owner setup is complete, `2` means the response did not confirm completion, and `1` indicates a network or HTTP error.
