# Harmony 0.4 Beta for Windows

**Desktop build 1.7.1**

[Download the x64 ZIP](https://yandleyick.com/harmony-releases/signed-2026-12-27/Harmony-Desktop-1.7.1-Windows-x64-Signed.zip) · [SHA-256 checksum](https://yandleyick.com/harmony-releases/signed-2026-12-27/SHA256SUMS.txt) · [0.4 release notes](../docs/0.4.md) · [Add a server](#add-your-first-server) · [Host your own server](../README.md#run-harmony-on-a-cloud-server)

The current ZIP on the project site contains the launcher signed by **Julian McLendon** through Microsoft Artifact Signing. The earlier GitHub package has a different signature and checksum. Keep Windows protections on. If you see a warning, [open Harmony Main in your browser](https://harmony.yandleyick.com/).

**Already using Desktop 1.7.1?** Keep your launcher. WebView2 loads the interface and call code from the community you open. Once the host upgrades to Server 1.3.0, finish any call or transfer, save drafts and choose **Reconnect**. In a call, look for [Share audio only](../docs/0.4.md#audio).

## Check your download

In PowerShell, run this command in the folder containing the ZIP. Compare the hash with the [published SHA-256 checksum](https://yandleyick.com/harmony-releases/signed-2026-12-27/SHA256SUMS.txt). If it differs, stop and discard the download.

```powershell
(Get-FileHash .\Harmony-Desktop-1.7.1-Windows-x64-Signed.zip -Algorithm SHA256).Hash
```

Use the row for `Harmony-Desktop-1.7.1-Windows-x64-Signed.zip` in the checksum list. Extract the matching ZIP. Right-click `Harmony.exe` and choose **Properties → Digital Signatures**. Check for a valid signature from **Julian McLendon**. [View the signed desktop download details](https://yandleyick.com/harmony/#signature).

Open `Harmony.exe` as your regular Windows user. The app uses the [WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/).

### Earlier GitHub ZIP only

The offline verifier below checks the original self-signed **^jUjU software** build from [the original GitHub release](https://github.com/yandleyick/harmony/releases/tag/desktop-v1.7.1). It pins the original certificate and will reject the newer Artifact Signing certificate.

To verify the executable before opening it, use PowerShell 7.4 or newer. Run this command in the [Windows folder of the 1.7.1 source code](https://github.com/yandleyick/harmony/tree/desktop-v1.7.1/windows). Replace `.\Harmony.exe` with the path to the extracted executable on a local fixed drive.

```powershell
pwsh -NoProfile -File .\Verify-Harmony.ps1 -Signed .\Harmony.exe
```

A `PASS` means the embedded signature matches the executable and the expected developer certificate, and the RFC 3161 timestamp matches the signature. The certificate’s SHA-256 fingerprint is `e1b2310b78ba69f1d557e58c57caab9a545f71e361c504e9f332a69bf8a2945c`. The [verifier](https://github.com/yandleyick/harmony/blob/desktop-v1.7.1/windows/ReleaseCheck.cs) works offline. It does not check certificate chain trust, revocation or Windows reputation. It makes no changes to your trust settings.

## Add your first server

1. **Harmony Main** is ready in the top bar. Choose a sign-in or registration option there, or choose **+ Add server** to go straight to a different community.
2. Paste its hostname, HTTPS address or full Harmony invitation. A custom port is fine. For example, enter `chat.example.org:8443`. The display name is optional.
3. Check the address in the preview. Select **Save & open**, then sign in with an account on that server. A new host can use the one-time link from `owner-link.txt` at **Start your server**.

The bar shows shortcuts to your servers. **Servers** lists every entry, including the address. The last server you used opens next time. **Show full address** lets you check the current site. **Reconnect** reloads it. Choose a custom server to **Rename this server** or **Remove from list**. The starting server stays pinned. You can save up to 64 servers, including the starting one.

| Shortcut | Action |
| --- | --- |
| **Ctrl+Shift+S** | Open the server menu |
| **Ctrl+Shift+A** | Add a server |
| **Ctrl+1** through **Ctrl+9** | Open a server by its position in the list |
| **Ctrl+Shift+N** | Toggle RNNoise in Settings or during a call |

Switching closes the current page and opens the next one. Finish transfers and calls, and send any drafts first. Harmony asks for confirmation if it detects unfinished work. Unlocking a server again can require your password. Voice and motion controls are in **Settings**.

## Privacy and updates

- Each server supplies the code for its own web app. Verify its address with the operator and use a unique password. See [privacy and security](../SECURITY.md).
- Each installation with the same starting address uses the same folder under `%LOCALAPPDATA%\HarmonySelfHosted\<server-id>`. Its `servers.v1` stores names, addresses and the current selection. It leaves out invite codes. Keep the folder private.
- The starting server keeps its existing `WebView2` folder. Additional servers use separate `Servers\<server-id>\WebView2` folders, including separate cookies and permissions. Removing an entry keeps its account and local data. To end a session, sign out first.
- **Check for updates** checks the selected server’s web interface. Finish any work before choosing **Refresh Harmony**. For Windows app updates, use **Servers → Desktop releases on GitHub**, close the old app and replace the executable. Keep the local profile folder.

## Build

Install Visual Studio Build Tools with MSVC x64 C++ tools and the Windows SDK. From the `windows` folder in PowerShell 5.1 or later, build the standard app with Main as the starting server.

```powershell
.\build.ps1 -RestoreSdk -OutputPath .\Harmony.exe
```

To pin your own server instead, supply `-ServerUrl`. In this build you can still add Main manually. Use the same origin as `HARMONY_ORIGIN`. Leave out paths, credentials, queries and invite codes. Use an ASCII DNS name (Punycode for international domains), a full IPv4 address or a bracketed IPv6 address without embedded IPv4. For a local server on this PC, only `http://127.0.0.1:9394` allows HTTP.

```powershell
.\build.ps1 -ServerUrl https://chat.example.org -RestoreSdk -OutputPath .\Harmony-community.exe
```

`-RestoreSdk` downloads Microsoft.Web.WebView2 1.0.4314.35 from NuGet into a temporary directory and checks its pinned SHA-256 before extraction. For an offline build, omit that flag to use your NuGet cache or supply `-WebView2Sdk` with the unpacked package root. The script prints the unsigned executable’s SHA-256 and refuses to overwrite a file. If you redistribute the executable, include [THIRD-PARTY.txt](THIRD-PARTY.txt) for the statically linked WebView2 loader and the [project license](../LICENSE). See [third-party notices](../THIRD_PARTY.md).

For a connection check without opening a window, run the following against your local build.

```powershell
(Start-Process .\Harmony.exe -ArgumentList '--check' -WindowStyle Hidden -Wait -PassThru).ExitCode
```

The probe requests `/api/setup` without following redirects. Exit code `0` means owner setup is complete, `2` means the response did not confirm completion, and `1` indicates a network or HTTP error.

An open server can accept members before its owner claims the reserved account. A `2` result alone does not tell you whether public enrollment is open.

## Earlier Windows benchmarks

The launcher can load different versions of Harmony, so check the server version for each measurement. These reports predate 0.4.

| Sessions | What was measured |
| --- | --- |
| [Harmony 0.3 and Discord](https://yandleyick.com/harmony/#benchmarks) | Voice and 1080p screen sharing on one PC. Harmony used a local viewer and Discord used a remote viewer. [854 readings](https://yandleyick.com/harmony/desktop-comparison.csv) · [Method](https://yandleyick.com/harmony/desktop-comparison.json) |
| [Harmony 0.2 and 0.3](https://yandleyick.com/harmony/active-windows.pdf) | Four paired trials per activity with generated audio and the same local test setup. [Data and offline verifier](https://yandleyick.com/harmony/active-windows.zip) |
| [Harmony 0.2 and Discord](https://yandleyick.com/harmony/windows-benchmarks.pdf?v=beta-02-live) | Earlier three-minute sessions. [Call and screen sharing data](https://yandleyick.com/harmony/in-call.csv) · [Process counter source and guide](benchmarks/README.md) |

## Tests and packaging

From the repository root, run `node --test windows/tests/drafts.mjs` with Node 22 or newer. To check the list, names, URLs, invites and profile identifiers, open an x64 Native Tools prompt in `windows\tests`, run the `cl` command in [ServerStoreTests.cpp](https://github.com/yandleyick/harmony/blob/desktop-v1.7.1/windows/tests/ServerStoreTests.cpp), then run `ServerStoreTests.exe`. These tests use synthetic data.

To package the default unsigned build, run this from the `windows` directory. Use Python 3.10 or newer and a new output directory.

```powershell
py -3 package.py .\Harmony.exe --out ..\dist-desktop
```

For an official release, the maintainer runs this command on the already signed and timestamped executable. PowerShell 7.4 or newer must be available as `pwsh`.

```powershell
py -3 package.py .\Harmony.exe --developer-signed --out ..\dist-desktop-signed
```

The flag runs the offline verifier and requires the expected developer certificate, valid signature, timestamp and an exact match between the verified file and the packaged bytes. It does not sign anything. Both modes include only the executable, quick start, MIT license and WebView2 notices in the ZIP. The packager writes `SHA256SUMS.txt` alongside it.
