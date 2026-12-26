# Harmony

**Invite-only chat, calls and screen sharing for a small group.** One Go executable serves the app and stores your community’s data. Everyone joins from a browser. You choose the computer, the storage and the people.

[Download Harmony 1.0.0](https://github.com/yandleyick/harmony/releases/tag/v1.0.0) · [Host a server for friends](https://github.com/yandleyick/harmony/blob/v1.0.0/deploy/README.md#invite-people-over-the-internet) · [Privacy and limits](SECURITY.md) · [MIT license](LICENSE)

*Inspired by ChrisTitus and Alec Fitzpatrick.*

| What you can do | How it works |
| --- | --- |
| Chat privately | End-to-end encrypted DMs, groups of up to four and a shared text lobby. Search messages and filenames on your device. |
| Talk together | Five voice channels with four seats each. A purple outline shows who’s speaking. Optional RNNoise filters the microphone locally. |
| Share a screen | Up to 1080p with separate stereo sound where supported. One presenter across the five channels. Only people in the presenter’s channel can watch. |
| Send files | Up to 16 GiB per file when storage permits. Encrypted uploads, inline media and pause/resume in the open tab. One active upload per group DM. |
| Make a profile | Pictures and animated banners up to 4,096 pixels per side, with small still previews in the member list. |

![Harmony’s encrypted lobby with three people in Voice 1 and four members online](docs/preview.png)

*The screenshot uses test accounts on one computer. Its call timings are local.*

## Try it on this computer

1. Download the [server archive for your system](https://github.com/yandleyick/harmony/releases/tag/v1.0.0) and extract it to a permanent, private folder. Choose `amd64` for most Intel and AMD computers or `arm64` for Apple silicon and other 64-bit ARM machines.
2. Open a terminal in the extracted folder. On Windows PowerShell run `.\harmony-server.exe`. On Linux or macOS run `./harmony`. Leave it running.
3. Open [127.0.0.1:9394](http://127.0.0.1:9394). Copy the entire link from `data/owner-link.txt` into the setup screen. **Whoever uses it first owns this server.** Harmony removes the file after setup.
4. Create your account with a unique password of at least 12 characters. Save it securely. There is no password reset that recovers encrypted history.

Choose **Invite a friend** to try a second account in a different browser profile on this computer. Press **Ctrl+C** in the terminal to stop. Start from the same folder next time to keep using the same `data` directory.

**These downloads are unsigned.** Check your archive against `SHA256SUMS.txt` on the release page. If your operating system blocks an unsigned executable, you can [build it from source](#build-from-source).

## Host a server for friends

The local setup only works on your computer. For friends on other networks, use a Linux host, a domain name and the [internet hosting guide](https://github.com/yandleyick/harmony/blob/v1.0.0/deploy/README.md#invite-people-over-the-internet). The included Docker Compose setup runs Harmony, Caddy for HTTPS, and an authenticated coturn relay for calls. Fill in your hostname and public IPv4 address. The relay generates its own secret.

Each server has its own owner, accounts, encryption keys, files and invitation links. A fresh Docker deployment starts with empty storage. There is no central Harmony account. Hosting, storage, domain and network charges depend on your provider.

**Invitations.** The owner can invite 20 people. Each of those members can invite one more. Their guests cannot invite anyone. That makes 41 accounts including the owner. Each unused link expires in 24 hours and returns its slot. Accepted invitations stay used.

## Try Docker locally

With Docker Engine 28+ and Compose 2.24+ installed, run these commands in a private terminal.

```sh
git clone --branch v1.0.0 --depth 1 https://github.com/yandleyick/harmony.git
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

The browser client, fonts and noise filter are bundled into the server. Running it requires no separate database, JavaScript build step or cloud account. The [optional Windows app](windows/README.md) builds against the server address you choose. You can also install the web app from your browser.

## Before sharing sensitive information

Verify contact safety numbers over a second trusted channel. The server sees membership, timing, sizes and connection details. It also supplies the web app, so you need to trust whoever operates it. Direct calls may expose IP addresses to other participants. The internet deployment uses relay-only calls. Stored conversations have no forward secrecy. Harmony has not had an independent security audit. [Read the security model](SECURITY.md).

[Member guide](docs/guide.md) · [Server settings and maintenance](docs/server.md) · [Backup and restore](drive_backup.md) · [Build and test](CONTRIBUTING.md) · [Third-party notices](THIRD_PARTY.md)

Harmony’s original code is available under the [MIT license](LICENSE). Bundled dependencies and media retain their [respective terms](THIRD_PARTY.md).
