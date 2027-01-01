# Harmony 0.4 Beta

**Lightweight chat, calls and screen sharing for small groups.** Join a community from your browser or run your own server. One executable includes the web app. Each host controls its own accounts, keys, invitations and storage.

**[Join Harmony Main](https://harmony.yandleyick.com/#join)** · [Windows app](windows/README.md) · [Host a server](#run-harmony-on-a-cloud-server) · [Earlier Windows tests](https://yandleyick.com/harmony/#benchmarks) · [Privacy](SECURITY.md) · [MIT license](LICENSE)

*Inspired by ChrisTitus and Alec Fitzpatrick.*

**New in 0.4 Beta.** Admins can mute, deafen and ban members. Everyone can block a contact. Share only the sound from a tab or supported app window, adjust microphone suppression and use higher Opus bitrate limits. [How these controls work](docs/0.4.md).

## Choose a download

| I want to… | What to open |
| --- | --- |
| Join an existing community | Open the community link in a browser, or [join Harmony Main](https://harmony.yandleyick.com/#join) while registration is open. |
| Switch between communities on Windows | [Harmony Desktop 1.7.1 for Windows x64](https://yandleyick.com/harmony-releases/signed-2026-12-27/Harmony-Desktop-1.7.1-Windows-x64-Signed.zip) · [Check the download](windows/README.md#check-your-download) |
| Run a community | [Harmony Server 1.3.0 for Linux, Windows or macOS](https://yandleyick.com/harmony/#server-downloads) · [Verify an archive](verification/v1.3.0/README.md) |

**Harmony 0.4 Beta** is the version members see. Server 1.3.0 supplies the interface and call code. If you already use Desktop 1.7.1, keep the launcher. After your host updates the server, finish transfers and calls, save drafts and reopen the community to load 0.4. [Server release notes](https://github.com/yandleyick/harmony/releases/tag/v1.3.0)

## Earlier Windows measurements for 0.2 and 0.3

| What the presenter did | 0.2 CPU | 0.3 CPU | 0.2 private RAM | 0.3 private RAM |
| --- | ---: | ---: | ---: | ---: |
| Shared 1080p video with sound and one viewer | 3.517% | **1.203%** | 282.7 MiB | 236.9 MiB |
| Sent and received voice only | 0.226% | 0.243% | 137.6 MiB | 137.2 MiB |

**Screen sharing used 65.8% less CPU on this PC.** The viewer decoded 1920 × 1080 at 30.00 fps on 0.2 and 30.00 fps on 0.3. Voice-only CPU rose by 0.017 percentage points on average. It was higher in three of four pairs.

Four pairs of calls ran on one Windows 11 PC with a Ryzen 7 9800X3D and RTX 5070 Ti. The same offscreen test launcher loaded each build. Generated audio and a moving clip replaced device capture. CPU is the sender’s average share of the whole PC. RAM is its median private working set. The local viewer and relay ran separately. Hardware encoding shifts work to the GPU and depends on both devices.

[Results and setup](https://yandleyick.com/harmony/#benchmarks) · [Test report (PDF)](https://yandleyick.com/harmony/active-windows.pdf) · [Measurements and offline checker (ZIP)](https://yandleyick.com/harmony/active-windows.zip)

The [separate comparison with Discord](https://yandleyick.com/harmony/desktop-comparison.pdf) used Harmony 0.3 with a local viewer and Discord with a remote viewer. The [854 readings](https://yandleyick.com/harmony/desktop-comparison.csv) cover voice calls and screen sharing. Both reports predate 0.4.

## Join the community

**Harmony Main has room for the first 40 member accounts.** The [signup page](https://harmony.yandleyick.com/#join) shows availability. Pick a display name and a unique password to enter the lobby. Existing members can sign in when registration is full or paused. No download or personal invitation is needed.

Everyone on Main can see your name and profile. The encrypted lobby includes everyone who is a member when a post is sent. Use a DM for a private conversation. Main has 5 GiB of shared upload space. Independent hosts set their own storage limits.

## Switch servers on Windows

[Harmony Desktop 1.7.1](windows/README.md) opens on **Harmony Main** and uses Microsoft Edge WebView2. The [Windows x64 ZIP](https://yandleyick.com/harmony/#signature) on the project site contains the desktop app signed by **Julian McLendon** through Microsoft Artifact Signing. Check the signature after extracting. If Windows warns you, keep protections on and [use the browser](https://harmony.yandleyick.com/).

Check the ZIP against the [published SHA-256 checksum](https://yandleyick.com/harmony-releases/signed-2026-12-27/SHA256SUMS.txt) before extracting it. Open `Harmony.exe`, choose **+ Add server**, paste a trusted Harmony address or invite, check the address, then choose **Save & open**. The bar at the top lets you switch servers. **Servers** shows the full list.

Your list stays on this PC. Each server has its own account, sign-in and local data. Only one server is open at a time. Finish calls and transfers and send any drafts before switching. You may need your password to unlock a server when you return.

[Verify the signature, see keyboard shortcuts or build your own copy](windows/README.md).

## Features

| What you can do | How it works |
| --- | --- |
| Chat privately | End-to-end encrypted DMs, groups of up to four and a shared text lobby. Search messages and filenames on your device. |
| Talk together | Five voice channels with four seats each. A purple outline shows who’s speaking. Choose Standard, Strong or Maximum RNNoise filtering on your device. |
| Share a screen | Up to 1080p with separate stereo sound where supported. One presenter across the five channels. Only people in the presenter’s channel can watch. |
| Share audio only | Send stereo sound from a tab or supported app window without sending a picture. |
| Manage access | Mute or deafen in server voice channels, ban accounts or block a contact. |
| Send files | Up to 16 GiB per file when storage permits. Encrypted uploads, inline media and pause/resume in the open tab. One active upload per group DM. |
| Make a profile | Pictures and animated banners up to 4,096 pixels per side, with small still previews in the member list. |

![Harmony’s encrypted lobby with three people in Voice 1 and four members online](docs/preview.png)

*The screenshot uses test accounts on one computer. Its call timings are local.*

## Run Harmony on a cloud server

Choose a fresh **Ubuntu 24.04 LTS or Debian 13** server with a public IPv4 address. Point a hostname you control at it. Allow incoming TCP ports 80, 443 and 3478 and UDP port 3478. Hosting, domain and network costs depend on your provider.

Open a private SSH terminal on your server. The [guided installer](https://github.com/yandleyick/harmony/blob/v1.3.0/deploy/vps.py) needs Python 3.10+, curl and administrator access. Review the [quick start and prerequisites](https://github.com/yandleyick/harmony/blob/v1.3.0/deploy/README.md#quick-start-on-a-cloud-server), then paste this command.

```sh
setup=$(mktemp) && curl -fsSL https://raw.githubusercontent.com/yandleyick/harmony/v1.3.0/deploy/vps.py -o "$setup" && sudo python3 -I "$setup"
```

Enter your hostname and confirm the detected address. The installer checks the machine, asks before installing Docker, and sets up HTTPS, persistent storage and an authenticated call relay. Type `SHOW` privately when prompted. Open the one-time link to claim your owner account. **Never share the owner link.**

### Choose who can join

| Mode | How the owner adds people |
| --- | --- |
| **Invite-only** · default | Choose **Invite a friend → Create & copy one link**. For a group, pick a batch size and use **Copy next link** once per person. Copy all is also available. Each link works once. |
| **Open signup** · optional | Choose 1–40 member spots at first launch. In **Manage signups**, copy one link for everyone, check remaining spots or pause and resume registration. The owner has a separate spot. |

On a private server, an owner can invite 20 people. Each direct member can invite one more. Those guests cannot invite anyone. Unused links expire after 24 hours and release their slots. Both modes count accepted accounts permanently, including removed members.

Open signup starts immediately and disables personal invitations. It requires a fresh data directory. An existing private community cannot be switched to open signup by changing a setting. [Read about server administration](docs/server.md).

## Try it on this computer

1. Download the [server archive for your system](https://yandleyick.com/harmony/#server-downloads). Choose `amd64` for most Intel and AMD computers or `arm64` for Apple silicon and other 64-bit ARM machines. [Verify the archive](verification/v1.3.0/README.md) before extracting it to a permanent, private folder.
2. Open a terminal in the extracted folder. On Windows PowerShell run `.\harmony-server.exe`. On Linux or macOS run `./harmony`. Leave it running.
3. Open [127.0.0.1:9394](http://127.0.0.1:9394). Copy the entire link from `data/owner-link.txt` into the setup screen. **Whoever uses it first owns this server.** Harmony removes the file after setup.
4. Create your account with a unique password of at least 12 characters. Save it securely. There is no password reset that recovers encrypted history.

Choose **Invite a friend** to try a second account in a different browser profile on this computer. Press **Ctrl+C** in the terminal to stop. Start from the same folder next time to keep using the same `data` directory.

**Verify your server download.** All six [server packages](https://yandleyick.com/harmony/#server-downloads) have Harmony signatures and timestamps. Both Windows ZIPs contain a server executable signed by **Julian McLendon** through Microsoft Artifact Signing. Apple Developer ID signing and notarization are pending for macOS. Keep system protections enabled. [Check one download](verification/v1.3.0/README.md) or [build from source](#build-from-source).

The local setup works on one computer. To connect people over the internet, start a separate [cloud installation](#run-harmony-on-a-cloud-server) or follow the [manual Docker instructions](https://github.com/yandleyick/harmony/blob/v1.3.0/deploy/README.md#invite-people-over-the-internet). There is no central account across Harmony servers.

## Try Docker locally

With Docker Engine 28+ and Compose 2.24+ installed, run these commands in a private terminal.

```sh
git clone --branch v1.3.0 --depth 1 https://github.com/yandleyick/harmony.git
cd harmony
docker compose up -d --build --wait
docker compose exec harmony cat /data/owner-link.txt
```

Open the private link on this computer. Stop with `docker compose down`. The local named volume keeps your data. [Deployment and recovery](deploy/README.md) covers storage, backups and troubleshooting.

## Build from source

With Go 1.26 or newer, open the source directory and run the following. Windows users can change the output name to `harmony-server.exe` and run `.\harmony-server.exe`.

```sh
go mod verify
go build -mod=readonly -trimpath -o harmony .
./harmony
```

The browser client, fonts and noise filter are bundled into the server. Running it requires no separate database, JavaScript build step or cloud account. The [Windows app](windows/README.md) can save up to 64 servers, including your starting server. You can also install the web app from your browser.

## Before sharing sensitive information

Verify contact safety numbers over a second trusted channel. The server sees membership, timing, sizes and connection details. It also supplies the web app, so you need to trust whoever operates it. Direct calls may expose IP addresses to other participants. The internet deployment uses relay-only calls. Stored conversations have no forward secrecy. Harmony has not had an independent security audit. [Read the security model](SECURITY.md).

[Member guide](docs/guide.md) · [Server settings and maintenance](docs/server.md) · [Backup and restore](drive_backup.md) · [Build and test](CONTRIBUTING.md) · [Third-party notices](THIRD_PARTY.md)

Harmony’s original code is available under the [MIT license](LICENSE). Bundled dependencies and media retain their [respective terms](THIRD_PARTY.md).
