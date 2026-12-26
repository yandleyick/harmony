# Harmony Desktop 1.7.0 for Windows

[Download the x64 ZIP](https://github.com/yandleyick/harmony/releases/download/desktop-v1.7.0/Harmony-Desktop-1.7.0-Windows-x64.zip) · [Checksums](https://github.com/yandleyick/harmony/releases/download/desktop-v1.7.0/SHA256SUMS.txt) · [Release notes](https://github.com/yandleyick/harmony/releases/tag/desktop-v1.7.0) · [Host your own server](../README.md#run-harmony-on-a-cloud-server)

Extract the ZIP and open `Harmony.exe` on a Windows x64 PC with the [WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/). Harmony runs as your Windows user. It opens one server at a time and loads that server’s chat and call interface.

The executable is unsigned. To check the download, compare the output of `Get-FileHash .\Harmony-Desktop-1.7.0-Windows-x64.zip` with the published SHA-256. This checks the file against the release. Windows publisher verification is separate. If Windows warns you, keep its protections on. You can also [open Harmony Main in a browser](https://harmony.yandleyick.com/).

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

## Tests and packaging

From the repository root, run `node --test windows/tests/drafts.mjs` with Node 22 or newer. To check the list, names, URLs, invites and profile identifiers, open an x64 Native Tools prompt in `windows\tests`, run the `cl` command in [ServerStoreTests.cpp](https://github.com/yandleyick/harmony/blob/desktop-v1.7.0/windows/tests/ServerStoreTests.cpp), then run `ServerStoreTests.exe`. These tests use synthetic data.

For a standard release, run this from the `windows` directory after building the default executable. Use Python 3.10 or newer and a new output directory.

```powershell
py -3 package.py .\Harmony.exe --out ..\dist-desktop
```

The package includes only the executable, quick start, MIT license and WebView2 notices. Check the release ZIP and its SHA-256 before publication.
