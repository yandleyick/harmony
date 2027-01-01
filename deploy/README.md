# Hosting Harmony

Run the [cloud installer](#quick-start-on-a-cloud-server) to invite friends over the internet, [try Harmony on one computer](#try-it-on-one-computer), or [configure the internet deployment manually](#invite-people-over-the-internet). Each installation has its own database, uploads and first owner.

The [guided installer](vps.py) builds **Server 1.3.0** for [Harmony 0.4 Beta](../docs/0.4.md). If your community is already running, start with [backup](#back-up) and [update](#update). For a local test without Docker, use a [standalone server archive](https://yandleyick.com/harmony/#server-downloads) and follow the [local setup](../README.md#try-it-on-this-computer).

## Quick start on a cloud server

1. **Rent a small Linux virtual server (VPS).** Choose a fresh 64-bit Ubuntu 24.04 LTS or Debian 13 image, x64 or ARM64, with a dedicated, stable public IPv4 address. Pick enough disk for the files your group will share. Check traffic allowances and any extra charges for IPv4, storage and bandwidth. Calls run through this server.
2. **Point a name at it.** In your domain's DNS settings, add one A record such as `chat` pointing to the server's public IPv4. Use DNS-only mode and remove any AAAA record for that name. Allow inbound **TCP 80, 443 and 3478** and **UDP 3478** in the provider's firewall. Keep your SSH access. Never publish 9394 or 32200–32327.
3. **Connect by SSH.** In a private terminal on the VPS, paste this command. You need Python 3.10+, curl, CA certificates and administrator access. If already logged in as root, omit `sudo`.

```sh
setup=$(mktemp) && curl -fsSL https://raw.githubusercontent.com/yandleyick/harmony/v1.3.0/deploy/vps.py -o "$setup" && sudo python3 -I "$setup"
```

If your base image lacks the prerequisites, run `sudo apt-get update && sudo apt-get install python3 curl ca-certificates` first. To check your server without installing anything, append `--check chat.example.org` to the setup command, replacing the example with your hostname. Then run `sudo python3 -I "$setup"` to start setup in the same session.

The [installer](https://github.com/yandleyick/harmony/blob/v1.3.0/deploy/vps.py) runs with administrator privileges. Review it before running if you prefer. Enter your hostname and compare the detected IPv4 with the address shown by your provider. Press **Enter** at the signup prompt for invitation-only access. Confirm the installation. If Docker is missing, the installer asks separately before adding [Docker's official Ubuntu](https://docs.docker.com/engine/install/ubuntu/) or [Debian](https://docs.docker.com/engine/install/debian/) apt repository and enabling the service. It never removes conflicting packages or edits firewall rules. [Docker's published ports can bypass local firewall rules](https://docs.docker.com/engine/network/packet-filtering-firewalls/).

The installer downloads the tagged source to `/opt/harmony`, builds Harmony and starts HTTPS and authenticated calls. It checks the server's DNS lookup, local ports and TLS certificate. When prompted, type **SHOW** privately to get the one-time owner link. Open the entire link and create your owner account before sharing the homepage or sending invitations. Anyone with that unused link can claim the server.

If you leave the link hidden, retrieve it later in a private SSH terminal.

```sh
sudo python3 -I /opt/harmony/deploy/vps.py --owner
```

Finally, open the site from another network and [test a call](#4-check-calls-from-two-networks). The installer cannot verify your provider's inbound rules. Don't share terminal recordings or the owner URL.

**Already have the v1.3.0 source?** From the trusted extracted directory, run `sudo python3 -I deploy/vps.py` to install there instead. Use that path for `--owner` too. The installer leaves existing configurations and Docker projects alone. For an interrupted installation, go to the existing `deploy/` directory. Inspect `sudo docker compose ps -a` and `sudo docker compose logs --tail 50`. After fixing the cause, resume with `sudo docker compose up -d --build --wait`. Use [the update steps](#update) for an existing installation.

### Optional public registration

**Choose the membership mode before the first start.** Leave `HARMONY_PUBLIC_LIMIT=0` for an invitation-only database. To create a public server, enter a number from **1 to 40** during setup. An existing private database refuses this change. Use a fresh installation if you need a separate public community.

Public signup opens immediately, even before the owner registers. With a limit of 40, the first 40 people who sign up get member accounts. Each account uses its slot permanently, even if removed. The owner has a separate reserved account, claimed only with the private link. Public servers disable invitation links for everyone.

The owner can pause and resume public registration in Harmony. To change the lifetime cap on a public server, edit `deploy/.env` and run `sudo docker compose up -d --wait` inside `deploy/`. Setting the value to 0 closes public registration and leaves existing accounts intact. The database retains its public membership mode.

## Manual Docker setup

The local and internet recipes build Harmony from source. If you downloaded only the server binary, [download and unpack the v1.3.0 source](https://github.com/yandleyick/harmony/archive/refs/tags/v1.3.0.zip) first. The repository root is the folder containing `Dockerfile` and `compose.yaml`.

Use a current Docker installation with Engine 28 or newer and the Compose plugin (v2.24 or newer). Check with `docker version` and `docker compose version`. Earlier engines have a [known limitation with localhost port publishing](https://docs.docker.com/engine/network/port-publishing/).

## Try it on one computer

Run these commands **from the repository root** in a private terminal.

```sh
docker compose up -d --build --wait
docker compose exec harmony cat /data/owner-link.txt
```

Open the **whole link**, including the part after `#`, or paste it into the masked owner-link field at [http://127.0.0.1:9394](http://127.0.0.1:9394). Register the owner account. Anyone who uses that link first can claim the installation. Keep it off screen shares and out of logs. Harmony removes the file after registration. Return to the same local address to sign in later.

Only host address `127.0.0.1:9394` is published. The container listens on its bridge and explicitly allows a loopback HTTP origin. Keep that bridge private. Don't change the port binding to all interfaces, forward the port through a router or use this HTTP setup for remote access. Local calls are direct and may expose a participant's IP address to the other participant.

To stop, run `docker compose down`. Run the first command again to restart. The `harmony-local_data` volume persists. **Adding `-v` to `down` deletes the volumes and their contents.**

## Invite people over the internet

The [public Compose file](https://github.com/yandleyick/harmony/blob/v1.3.0/deploy/compose.yaml) runs one Harmony server, [Caddy](https://caddyserver.com/docs/automatic-https) for HTTPS and WebSockets, and [coturn](https://github.com/coturn/coturn/blob/master/docker/coturn/README.md) for calls. Use a Linux host you control with a stable public IPv4 address. The host may sit behind a router or a provider's one-to-one address translation.

### 1. Set up DNS and connectivity

Point a DNS **A** record for a hostname you control at the public IPv4 address. Use DNS-only mode. Remove conflicting records for that hostname, including AAAA records for this IPv4-only example. If the host only has a private interface, forward the ports below to that interface using the same port numbers. Configure any firewall at the network edge and check the host's [Docker firewall rules](https://docs.docker.com/engine/network/packet-filtering-firewalls/).

| Incoming port | Purpose |
| --- | --- |
| TCP 80 | Certificate validation and redirect to HTTPS |
| TCP 443 | Web app, uploads and WebSockets |
| UDP 3478 | Preferred call transport |
| TCP 3478 | Call fallback when UDP is blocked |

Leave port 9394 and the TURN allocation range 32200–32327 **unpublished**. Only those four public bindings are needed for this setup. If you cannot forward inbound traffic, for example behind carrier-grade NAT, use a host with reachable inbound ports. An HTTP tunnel alone cannot carry this TURN configuration.

### 2. Enter two settings

From the repository root, start a new installation with the following commands. Run the rest of the public setup **inside `deploy/`**.

```sh
cd deploy
cp .env.example .env
```

Edit `.env` and replace the reserved hostname and IP below with your own. Keep the optional limit at 0 unless you want [public registration](#optional-public-registration).

```dotenv
HARMONY_HOST=chat.example.org
HARMONY_IPV4=192.0.2.25
HARMONY_PUBLIC_LIMIT=0
```

Use a lowercase hostname without `https://`, a port or a path. Use the **public** IPv4 address in DNS even if the host has only a private interface. Keep the system clock synchronized for certificates and expiring call credentials. No account keys or passwords go in this file.

### 3. Start and claim the server

```sh
docker compose config --quiet
docker compose up -d --build --wait
docker compose ps
```

Check `https://YOUR-HOST/healthz` in a browser outside the server's network. Wait for a valid certificate and `{"ok":true}`. A healthy container alone doesn't confirm public DNS or certificate issuance. In a private terminal, retrieve the one-time owner link.

```sh
docker compose exec harmony cat /data/owner-link.txt
```

Open that full HTTPS link or paste it into the masked owner-link field on your homepage. Register, then sign in again to check the account. On an invitation-only server, give friends individual invitations. On a public server, share the homepage. Never send the owner link. If the file is missing after you registered, that is expected.

### 4. Check calls from two networks

Use two accounts, connect one device over Wi-Fi and the other over mobile data, then try a voice call and screen sharing. Check that audio travels both ways. For a transport check, open the browser's WebRTC diagnostics before the call and inspect the selected candidate pair. Both sides should show `relay`.

| If you see… | Check… |
| --- | --- |
| A certificate error or no page | DNS, TCP 80 and 443, and `docker compose logs --tail 50 caddy`. Use the exact hostname. |
| A 502 or a failed startup | `docker compose ps -a` and `docker compose logs --tail 50 harmony turn`. Verify that the two settings match DNS. |
| Chat works but calls fail | Verify both 3478 transports, clock sync and the public IPv4 address. Test another network. Some networks block both transports. |
| A new owner prompt after moving the checkout | Stop and verify the project, Docker context and data volume before registering anyone. |

## How the public setup protects calls

Harmony listens on Caddy's container loopback. [Caddy handles WebSockets and sets forwarded client addresses](https://caddyserver.com/docs/caddyfile/directives/reverse_proxy) so login throttling can distinguish clients. Keep other software out of that network namespace.

The [relay startup script](https://github.com/yandleyick/harmony/blob/v1.3.0/deploy/turn.sh) generates a random key in the `harmony-public_relay` volume. Harmony reads it through a read-only mount and issues signed credentials valid for 12 hours to signed-in users. Both one-to-one and group calls use relay-only WebRTC. If the relay fails, calls fail without switching to a direct connection.

Both clients use **the same coturn instance**. Its [public/private address mapping and peer permissions](https://github.com/coturn/coturn/blob/master/examples/etc/turnserver.conf) let two allocations exchange traffic on the relay's own bridge address. Other peer destinations are denied. This is why the allocation ports stay private. Keep the separate IPv4 bridge, single relay and relay-only setting together. A multi-relay installation or a general-purpose TURN service needs a different network design.

HTTPS ends at Caddy. The TURN listener uses `turn:` over UDP or TCP, with WebRTC encryption for media. It does not provide `turns:` over TLS. The operator can see connection addresses, identifiers, timing and traffic sizes. You trust the host to serve the client code and handle signaling. Protect host and Docker administrator access, including access to logs, backups and certificates.

## Storage, backup and updates

Harmony runs as UID/GID 10001 and stores its database and attachments in `/data`. Keep one server per volume. Use the named volume on local disk with working file locks. By default Harmony has no configured storage cap and reserves 2 GiB of free space for upload checks. Monitor disk use. To set a cap, add a positive integer such as `HARMONY_STORAGE_GIB: "50"` under the Harmony service's `environment`, then recreate the service.

### Back up

The following commands use a Linux shell in the active Compose directory. Stop writes while you copy the whole data directory. Use a private destination outside the checkout.

```sh
archive="$HOME/harmony-$(date -u +%Y%m%dT%H%M%SZ).tgz"
(
  set -eu
  umask 077
  docker compose stop harmony
  trap 'docker compose start harmony' EXIT
  server=$(docker compose ps -aq harmony)
  docker run --rm --network none --user 10001:10001 --volumes-from "$server:ro" \
    alpine:3.25.1 sh -ec 'test -s /data/harmony.db && tar -C /data -czf - .' > "$archive"
  tar -tzf "$archive" | grep -Fx './harmony.db'
)
```

Verify the archive by restoring it separately. Encrypt backups and keep an off-host copy. Save the deployment settings separately. This archive contains Harmony's local state. A new host can generate a fresh relay key and obtain fresh certificates. Existing call credentials will stop working if the key changes. For external file storage, also follow the [storage backup instructions](https://github.com/yandleyick/harmony/blob/v1.3.0/drive_backup.md).

### Restore onto a fresh installation

Use the same release and a new Docker host or empty Compose project. Configure the public settings first if applicable. Set `archive` to the absolute path of your trusted backup. **Run these commands before the first startup.** They check for an existing database and refuse to overwrite it.

```sh
(
  set -eu
  test -s "$archive"
  docker compose create --build
  server=$(docker compose ps -aq harmony)
  docker run --rm -i --network none --user 10001:10001 --volumes-from "$server" \
    alpine:3.25.1 sh -ec 'test ! -e /data/harmony.db && tar -C /data -xzf - && test -s /data/harmony.db' < "$archive"
  docker compose up -d --wait
)
```

Sign in with an existing account and check a known conversation and attachment. Keep the original data and archive until this succeeds.

### Update

Back up first. Switch the source checkout to the release you want, keeping your `.env` private. In the same Compose directory run the following during a maintenance window. Recreating containers interrupts active calls.

```sh
docker compose build --pull harmony
docker compose up -d --force-recreate --wait
docker compose ps
```

For the public setup, also run `docker compose pull caddy turn` before recreating the services. Check the health page, sign in and repeat the two-network call test.

## Optional check for contributors

Run `python3 -B deploy/test_vps.py` from the repository root to check the guided installer with [11 offline tests](test_vps.py). The fixtures simulate Linux packages, DNS, Docker, ports and TLS. They check both signup modes, preservation of existing installations and whether the installer withholds the owner link when HTTPS checks fail.

Run the [deployment test](https://github.com/yandleyick/harmony/blob/v1.3.0/deploy/smoke.py) from the repository root on Linux with Python 3.10 or newer and a local Docker engine. No DNS record, `.env` or Python packages are needed. Building images and pulling dependencies require network access on a fresh machine.

```sh
python3 deploy/smoke.py
```

The test uses randomly named projects, fresh volumes, temporary loopback ports and a test certificate authority. It checks owner registration, HTTPS, session persistence, backup and restore, and two-way TURN traffic over UDP and TCP. It also checks that coturn rejects unauthenticated allocations, bad credentials and unrelated peer addresses. It removes the test projects and their volumes on exit. To test an existing locally built Harmony image, append `--image IMAGE_NAME`.

Run the two-network check separately to verify public DNS, certificate issuance, firewalls and browser media.
