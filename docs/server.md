# Running a Harmony server

[Quick start](../README.md) · [Docker and HTTPS](../deploy/README.md) · [Member guide](guide.md) · [Privacy](../SECURITY.md)

## Choose where to run it

| Goal | Starting point |
| --- | --- |
| Try chat on one computer | Run the downloaded server in a private folder, then open [127.0.0.1:9394](http://127.0.0.1:9394). |
| Try it in a local container | Run `docker compose up -d --build --wait` from the source root. |
| Set up a fresh cloud server | Run the [guided installer](../deploy/README.md#quick-start-on-a-cloud-server) on Ubuntu or Debian. |
| Invite friends on different networks | Follow [the Linux deployment guide](../deploy/README.md#invite-people-over-the-internet) from a source checkout. It includes HTTPS and an authenticated call relay. |

These are separate installations unless you deliberately migrate the data. Use **one process per data directory**. Keep the database and files on a local filesystem with working file locks. A fresh folder means a fresh community.

The server runs in the foreground and serves the browser code itself. `--version` prints the release number. `--help` lists offline tools. The terminal shows the public address and the path of the setup file. It never needs to display the private link.

## First owner

Open the full link in `owner-link.txt`. On an invite-only installation you can also paste it into **Start your server** at the configured address. The file lives in the data folder. With Docker, retrieve it in a private terminal using `docker compose exec harmony cat /data/owner-link.txt` from the correct Compose directory. Anyone who gets the link first can claim ownership. Keep it out of logs and screen shares.

Create the owner account, save the password and confirm that you can sign in again. Harmony removes the setup file after registration. If the server restarted before registration, the unspent link is kept for that origin. Changing the origin before registration generates a new link. On private servers, use **Invite a friend** for everyone else.

## Open signup on a new server

Set `HARMONY_PUBLIC_LIMIT` to a number from 1 through 40 **before creating the database**. Open the entire private owner URL to claim the reserved owner account, including when all the member places have been used. A public homepage opens signup immediately. Anyone reaching the site can join without a personal invitation or identity verification. The cap counts accounts, including removed accounts. It cannot enforce one account per human.

Open **Manage signups** to copy the public `/#join` link or pause and resume signups. The pause survives a restart. All personal invitations are disabled on this type of server. If you restart with the limit unset or zero, the installation remains public in type but closes new registrations. Restart with a positive limit to enable the controls again. Reducing the limit retains existing accounts. An existing private database rejects any positive public limit.

Claim the owner account before running logical backup or migration checks. For a new server, keep the one-time owner link private and use a separate browser profile if you also test as a member.

## Settings for the native server

Set environment variables **before** starting the executable. It does not read a `.env` file itself. For example, in a Linux or macOS terminal, create a private directory outside your source checkout and set a 50 GiB attachment limit.

```sh
umask 077
mkdir -p "$HOME/harmony-data"
export HARMONY_DATA="$HOME/harmony-data"
export HARMONY_STORAGE_GIB=50
./harmony
```

For Windows PowerShell, use a private folder in your local user profile.

```powershell
$env:HARMONY_DATA = Join-Path $env:LOCALAPPDATA 'HarmonyServer\data'
$env:HARMONY_STORAGE_GIB = '50'
.\harmony-server.exe
```

These settings apply to the current shell. Use the same settings for later starts. A managed service should run under its own unprivileged identity with a fixed absolute data path.

| Variable | Default | Meaning |
| --- | --- | --- |
| `HARMONY_DATA` | `data` | Directory containing `harmony.db`, encrypted files and the initial setup link. A relative path starts at the process working directory. |
| `HARMONY_ADDR` | `127.0.0.1:9394` | HTTP listener. Keep it on loopback with a reverse proxy on the same host. |
| `HARMONY_ORIGIN` | Local HTTP listener | Exact browser origin. Use a dedicated HTTPS hostname, with a port only if needed. Paths, usernames and queries are invalid. |
| `HARMONY_REGION` | `Local` | Display label in Settings. This does not change routing. |
| `HARMONY_PUBLIC_LIMIT` | `0` | Private by default. A new public installation admits the first 1–40 member accounts, plus a separate owner. |
| `HARMONY_STORAGE_GIB` | `0` | Limit for local encrypted attachment and profile storage. Zero disables the configured cap. |
| `HARMONY_MIN_FREE_GIB` | `2` | Free disk space reserved when accepting uploads. Allow extra space for the database, logs and backups. |
| `HARMONY_TURN_URLS` | Empty | Comma-separated ICE endpoints. For example, `turn:chat.example.org:3478?transport=udp,turn:chat.example.org:3478?transport=tcp`. |
| `HARMONY_TURN_SECRET_FILE` | Empty | Private path to the same shared secret as your own TURN service. Takes precedence over `HARMONY_TURN_SECRET`. |
| `HARMONY_PRIMARY_RELAY_NAME` | `Primary` | Display name of the configured TURN service. |
| `HARMONY_RELAY_ONLY` | `0` | Set to `1` to require a configured TURN relay and prevent direct media fallback. |

`HARMONY_ALLOW_LOOPBACK_ORIGIN=1` exists only for the local container mapping in the root Compose file. It requires an explicit HTTP loopback origin. Never use this switch for internet access. Host checks alone cannot isolate a port. Do not expose a container bridge or publish port 9394 to other devices.

## Calls and internet access

The native listener speaks HTTP. For HTTPS, put a trusted reverse proxy in front of it. Preserve the request host and WebSocket upgrade, supply the client IP from a trusted proxy and use the exact browser origin. Serve the app at the root of a dedicated host. Allow uploads in chunks of 4 MiB plus an authentication tag. Keep the backend inaccessible from outside the proxy.

The local default uses direct calls. Participants can learn each other’s IP addresses, and calls across different routers may fail. For an internet server, use the [configuration and verification steps](../deploy/README.md). Both peers use the same relay. This is a peer-to-peer mesh, so a presenter with three viewers sends three copies. Monitor outbound traffic and your hosting plan.

Advanced operators can set `HARMONY_SECONDARY_TURN_URLS` and `HARMONY_SECONDARY_TURN_SECRET_FILE` for a second relay. `HARMONY_RELAYS_FILE` accepts a private JSON array with up to ten additional entries, each with `name`, `urls` and `secret`. Use separate credentials, unique names and secure file permissions. The bundled single-relay network rules are specific to that deployment. Recheck connectivity and destination restrictions when changing the topology.

## Storage and backups

One 16 GiB file occupies 17,179,934,720 bytes after encryption. Reserve at least 17 GiB of attachment capacity and keep space for the free-space guard, database, other uploads and backups. The server stores one encrypted copy per group upload. Local files stay local unless you configure external storage.

- **Simple backup.** Stop the server cleanly and copy the entire data folder to protected, independent storage. This physical copy may include sessions and pending invites. Restore into an isolated, empty location first. For Docker volumes, use [the volume backup and recovery procedure](../deploy/README.md#back-up).
- **Encrypted snapshots.** Follow [Backup and restore](../drive_backup.md) for optional daily database archives with `age`. Protect the private identity separately. The snapshot excludes media originals. Keep matching encrypted files as well.
- **Optional Google Drive.** This needs your own OAuth setup and the narrow `drive.file` scope. Read [Drive client requirements](../driveapi/README.md) before starting. Media transfer to Drive can release the local staged copy after verification. This creates a dependency on that account. Back up the original local data before enabling it and test recovery before relying on it.

Set `HARMONY_DRIVE_CREDENTIALS` to an absolute path outside the source and data folders. Use a dedicated protected file. The optional folder label is `HARMONY_DRIVE_FOLDER`. The defaults for `HARMONY_DRIVE_CHAT_GIB`, `HARMONY_DRIVE_PROFILES_GIB` and `HARMONY_DRIVE_RESERVE_GIB` are 64, 2 and 2 GiB. Chat and profile limits must be positive. The reserve may be zero. The provider’s available space and quota still apply. No cloud capacity is included.

With credentials configured, the explicit `drive-test` command creates storage folders if needed, uploads a small synthetic object, verifies it and attempts to remove that object. Only run this against your own configured storage.

## Offline checks and upgrades

Stop the server first and point the commands at the **absolute** folder containing `harmony.db`. Substitute `.\harmony-server.exe` on Windows.

```sh
./harmony invite-status -data /absolute/path/to/data
./harmony migration-check -data /absolute/path/to/data
```

`invite-status` prints aggregate counts. `migration-check` checks the database, relationships and local file lengths. A successful result does not decrypt history or prove that remote files remain available. If `requiresDrive` is true, verify your Drive connection and originals separately.

To upgrade, keep the old executable and a verified backup. Stop the old server during a maintenance window, replace the executable and start with the original settings. Check `/healthz`, login, a known file and a call. Preserve the previous backup until all checks pass. A new server process interrupts active calls.

## Owner-only contacts

A server administrator can limit an existing member to private contact with the owner. This is an offline change to account visibility. The member and owner keep their DMs and calls. Other members lose access to that account and conversations involving it. The restricted member cannot use the lobby, join groups or invite people.

Stop Harmony, back up the data directory, then supply one display name on standard input. For example, on Linux or macOS, replace `ExampleMember` and the absolute path.

```sh
printf '%s\n' 'ExampleMember' | ./harmony member-visibility -data /absolute/path/to/data -mode status
```

Change `status` to `owner-only` to restrict access or `shared` to restore it. Check status again before restarting. This does not erase history, remove copies already saved, or conceal membership from the operator. Check the rules again after restoring an older backup.

## If something goes wrong

| Symptom | First check |
| --- | --- |
| A new owner prompt appears after restart | Stop and check `HARMONY_DATA`, working directory and Docker project. A different directory creates an empty server. |
| A friend cannot use an invitation | Local links work only on the server computer. Check the origin, expiry and whether the link was already used. |
| The sign-in page works but calls fail | Check microphone permissions and clock sync. Then check TURN credentials and TCP/UDP 3478 from another network. |
| Uploads stop or show little space | Check **Settings → Attachment storage**, unfinished uploads, disk space, the configured reserve and any Drive quota. |
| A password is lost | Preserve any still-accessible material. The owner cannot restore someone else’s private key. |
