#!/usr/bin/env python3
"""Set up a fresh Ubuntu or Debian VPS from the Harmony release, or privately retrieve its owner link."""

import argparse
import hashlib
import http.client
import io
import ipaddress
import json
import os
import platform
import re
import shutil
import socket
import ssl
import stat
import subprocess
import sys
import tempfile
import time
import urllib.request
import zipfile
from pathlib import Path

TAG = "v1.1.0"
ARCHIVE = f"https://codeload.github.com/yandleyick/harmony/zip/refs/tags/{TAG}"
TARGET = Path("/opt/harmony")
APT = Path("/etc/apt")
DOCKER_STATE = Path("/var/lib/docker")
PROJECT = "harmony-public"
DOCKER = ["docker", "--host", "unix:///var/run/docker.sock"]
ENV = {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "HOME": "/root", "LANG": "C.UTF-8"}
# SHA-256 of Docker's published Ubuntu and Debian apt signing key files.
DOCKER_KEY_SHA256 = "1500c1f56fa9e26b9b8f42452a553675796ade0807cdce11975eb98170b3a570"
DNS = r"(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}"
PORTS = [(80, "tcp"), (443, "tcp"), (3478, "udp"), (3478, "tcp")]


class SetupError(Exception):
    pass


def run(*command, show=False):
    # Never inherit a remote Docker context, Compose overrides or public signup settings.
    result = subprocess.run(
        command,
        env=ENV,
        check=False,
        text=True,
        stdin=subprocess.DEVNULL,
        stdout=None if show else subprocess.PIPE,
        stderr=None if show else subprocess.PIPE,
    )
    if result.returncode:
        raise SetupError(f"{command[0]} exited with status {result.returncode}.")
    return (result.stdout or "").strip()


def approve(question):
    if input(question + " [y/N] ").strip().lower() not in ("y", "yes"):
        raise SetupError("Cancelled.")


def download(url, maximum):
    request = urllib.request.Request(url, headers={"User-Agent": "Harmony/" + TAG})
    with urllib.request.urlopen(request, timeout=45) as response:
        if response.geturl() != url:
            raise SetupError("The download was redirected. Verify the release source.")
        data = response.read(maximum + 1)
    if len(data) > maximum:
        raise SetupError("Unexpected download size.")
    return data


def create_file(path, data, mode):
    # Exclusive creation also rejects existing symlinks.
    fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, mode)
    with os.fdopen(fd, "wb") as file:
        file.write(data)


def validate_source(root):
    required = (
        "Dockerfile",
        "main.go",
        "deploy/vps.py",
        "deploy/compose.yaml",
        "deploy/Caddyfile",
        "deploy/turn.sh",
    )
    if (root / "deploy").is_symlink() or any(
        (root / name).is_symlink() or not (root / name).is_file() for name in required
    ):
        raise SetupError("Expected a complete, trusted Harmony release directory.")
    if f'const version = "{TAG[1:]}"' not in (root / "main.go").read_text():
        raise SetupError(f"This installer expects Harmony {TAG}.")
    if os.path.lexists(root / "deploy/.env"):
        raise SetupError(
            "An existing deploy/.env was found. Leave it in place. Use --owner for a pending owner link."
        )


def extract_release(data, root):
    # Only ordinary files beneath the tagged directory. Never unpack links or special files.
    prefix = "harmony-" + TAG[1:] + "/"
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        if sum(item.file_size for item in archive.infolist()) > 128 * 1024 * 1024:
            raise SetupError("Release archive is unexpectedly large.")
        for item in archive.infolist():
            name = item.filename.removeprefix(prefix)
            if name == "" and item.is_dir():
                continue
            parts = name.rstrip("/").split("/")
            kind = stat.S_IFMT(item.external_attr >> 16)
            if (
                not item.filename.startswith(prefix)
                or any(part in ("", ".", "..") for part in parts)
                or "\\" in name
                or ":" in name
                or kind not in (0, stat.S_IFDIR, stat.S_IFREG)
            ):
                raise SetupError("Unexpected path or link in the release archive.")
            if not item.is_dir():
                dest = root.joinpath(*parts)
                dest.parent.mkdir(parents=True, exist_ok=True)
                create_file(dest, archive.read(item), 0o644)
    validate_source(root)


def fetch_release():
    print(f"Downloading the Harmony {TAG} source from GitHub…")
    data = download(ARCHIVE, 32 * 1024 * 1024)
    TARGET.parent.mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(dir=TARGET.parent) as folder:
        root = Path(folder) / "source"
        extract_release(data, root)
        if (root / "deploy/vps.py").read_bytes() != Path(__file__).read_bytes():
            raise SetupError("The downloaded installer does not match the tagged source.")
        if os.path.lexists(TARGET):
            raise SetupError(f"Refusing to overwrite {TARGET}.")
        root.rename(TARGET)


def machine():
    system = platform.freedesktop_os_release()
    distro = system.get("ID")
    suite = system.get("VERSION_CODENAME", "")
    arch = run("dpkg", "--print-architecture")
    if (
        distro not in ("debian", "ubuntu")
        or arch not in ("amd64", "arm64")
        or not re.fullmatch("[a-z]+", suite)
    ):
        raise SetupError("Use an Ubuntu or Debian x64 or ARM64 server.")
    print(f"Detected {distro} {suite} on {arch}.")
    return distro, suite, arch


def apt_docker(distro, suite, arch):
    origin = f"https://download.docker.com/linux/{distro}"
    packages = run("dpkg-query", "-W", "-f=${Package} ${db:Status-Status}\\n")
    occupied = {line.split()[0] for line in packages.splitlines() if line.endswith(" installed")}
    conflicts = occupied.intersection(
        {
            "docker.io",
            "docker-compose",
            "docker-compose-v2",
            "docker-doc",
            "docker-buildx",
            "podman-docker",
            "containerd",
            "runc",
            "containerd.io",
            "docker-ce",
            "docker-ce-cli",
        }
    )
    if conflicts or DOCKER_STATE.exists():
        raise SetupError(
            "Existing container packages or data detected. Install Docker manually without losing existing state."
        )
    approve(
        "Docker is missing. Add Docker's official apt repository, install Engine, Buildx and Compose, and enable the Docker service?"
    )
    key = download(origin + "/gpg", 64 * 1024)
    if hashlib.sha256(key).hexdigest() != DOCKER_KEY_SHA256:
        raise SetupError(
            "Docker's signing key changed. Verify it using Docker's installation instructions."
        )
    keyfile = APT / "keyrings/docker.asc"
    repo = APT / "sources.list.d/docker.sources"
    source = (
        f"Types: deb\nURIs: {origin}\nSuites: {suite}\nComponents: stable\n"
        f"Architectures: {arch}\nSigned-By: {keyfile}\n"
    ).encode()
    if (repo.parent / "docker.list").exists():
        raise SetupError(
            "An existing Docker apt repository was found. Finish the Docker installation manually."
        )
    keyfile.parent.mkdir(exist_ok=True)
    for path, data in [(keyfile, key), (repo, source)]:
        if os.path.lexists(path):
            if path.is_symlink() or not path.is_file() or path.read_bytes() != data:
                raise SetupError(f"Refusing to replace {path}.")
        else:
            create_file(path, data, 0o644)
    run("apt-get", "update", show=True)
    run(
        "apt-get",
        "install",
        "--yes",
        "--no-remove",
        "ca-certificates",
        "docker-ce",
        "docker-ce-cli",
        "containerd.io",
        "docker-buildx-plugin",
        "docker-compose-plugin",
        show=True,
    )
    run("systemctl", "enable", "--now", "docker", show=True)


def docker_preflight():
    try:
        engine = run(*DOCKER, "version", "--format", "{{.Server.Version}}")
        compose = run(*DOCKER, "compose", "version", "--short")
        run(*DOCKER, "buildx", "version")
    except SetupError as exc:
        raise SetupError(
            "Check the local Docker service, Buildx and Compose plugin. Existing packages were left in place."
        ) from exc
    for value, minimum in [(engine, (28, 0)), (compose, (2, 24))]:
        match = re.match(r"^v?(\d+)\.(\d+)", value)
        if not match or tuple(map(int, match.groups())) < minimum:
            raise SetupError("Use Docker Engine 28+ and Docker Compose 2.24+.")
    print(f"Docker Engine {engine} and Compose {compose} are ready.")
    label = "label=com.docker.compose.project=" + PROJECT
    existing = run(*DOCKER, "ps", "-aq", "--filter", label)
    for kind in ("volume", "network"):
        names = run(*DOCKER, kind, "ls", "--format", "{{.Name}}").splitlines()
        if any(name.startswith(PROJECT + "_") for name in names):
            existing = True
    if existing:
        raise SetupError(
            "An existing harmony-public project or volume was found. Use that deployment or --owner. Nothing was replaced."
        )


def domain(name=None):
    host = (
        (name if name is not None else input("Hostname, for example chat.example.org: "))
        .strip()
        .lower()
        .rstrip(".")
    )
    if len(host) > 253 or not re.fullmatch(DNS, host):
        raise SetupError("Enter the DNS name only, without https://, a port or a path.")
    try:
        answers = socket.getaddrinfo(host + ".", 443, type=socket.SOCK_STREAM)
    except socket.gaierror as exc:
        raise SetupError("DNS lookup failed. Set the A record and wait for DNS to update.") from exc
    addresses = {ipaddress.ip_address(answer[4][0]) for answer in answers}
    if len(addresses) != 1 or not all(
        ip.version == 4 and ip.is_global and not ip.is_multicast for ip in addresses
    ):
        raise SetupError(
            "Set one public IPv4 A record in DNS-only mode. Remove extra A or AAAA records for this hostname."
        )
    address = str(addresses.pop())
    if name is None:
        approve(f"{host} resolves to {address}. Does that match the public IPv4 in your VPS dashboard?")
    else:
        print(f"{host} resolves to {address}. Compare this with the public IPv4 in your VPS dashboard.")
    return host, address


def check_ports():
    busy = []
    for port, protocol in PORTS:
        kind = socket.SOCK_STREAM if protocol == "tcp" else socket.SOCK_DGRAM
        with socket.socket(socket.AF_INET, kind) as sock:
            try:
                sock.bind(("0.0.0.0", port))
            except OSError:
                busy.append(f"{port}/{protocol}")
    if busy:
        raise SetupError("Local ports unavailable: " + ", ".join(busy) + ". No services were stopped.")
    print("Local ports are free. Allow TCP 80, 443 and 3478 plus UDP 3478 at the network edge.")
    print(
        "Only an outside connection can confirm reachability. Docker-published ports can bypass host firewall rules."
    )


def registration():
    print("Choose once for this database. Press Enter to keep membership invitation-only.")
    print("Public signup opens immediately, even before you claim the separate owner account.")
    print("Anyone with the address can join. Removing a member does not free a slot.")
    print("Public servers disable invitations for everyone. Only the private link grants ownership.")
    raw = input("Number of public signups (0–40) [0]: ").strip() or "0"
    if not re.fullmatch(r"[0-9]{1,2}", raw) or int(raw) > 40:
        raise SetupError("Choose a whole number between 0 and 40.")
    return int(raw)


def ready(host):
    # Verify the public certificate and hostname via the local proxy, even behind NAT.
    conn = http.client.HTTPSConnection(host, timeout=4, context=ssl.create_default_context())
    conn._create_connection = lambda *args, **kwargs: socket.create_connection(
        ("127.0.0.1", 443), timeout=4
    )
    try:
        conn.request("GET", "/healthz")
        response = conn.getresponse()
        return response.status == 200 and json.loads(response.read(1024)) == {"ok": True}
    except (OSError, ValueError, http.client.HTTPException):
        return False
    finally:
        conn.close()


def owner(expected=None):
    print(
        "Anyone with the unused owner link can claim the server. Stop sharing or recording your terminal."
    )
    if input("Type SHOW to display it here, or press Enter to keep it hidden: ").strip() != "SHOW":
        print("The link is still hidden. Run this installer with --owner when ready.")
        return
    ids = run(
        *DOCKER,
        "ps",
        "-q",
        "--filter",
        "label=com.docker.compose.project=" + PROJECT,
        "--filter",
        "label=com.docker.compose.service=harmony",
    ).splitlines()
    if len(ids) != 1 or not re.fullmatch("[a-f0-9]{12,64}", ids[0]):
        raise SetupError("Expected one running harmony-public server. Check docker compose ps.")
    try:
        link = run(*DOCKER, "exec", ids[0], "cat", "/data/owner-link.txt")
    except SetupError as exc:
        raise SetupError(
            "No pending owner file was readable. It disappears when the owner registers."
        ) from exc
    match = re.fullmatch(rf"https://({DNS})/#invite=[a-f0-9]{{64}}", link)
    if not match or (expected and match[1] != expected) or not ready(match[1]):
        raise SetupError(
            "The owner link or HTTPS certificate could not be verified. Check Caddy and retry --owner."
        )
    print(link)
    print("Open the whole link privately and register. The owner file disappears after registration.")


def install():
    script = Path(__file__).resolve()
    local = script.parent.name == "deploy"
    root = script.parent.parent if local else TARGET
    if local:
        validate_source(root)
    elif os.path.lexists(root):
        raise SetupError(
            f"{root} already exists. It was left alone. Use --owner for a pending owner link."
        )
    system = machine()
    host, address = domain()
    check_ports()
    limit = registration()
    install_docker = not shutil.which("docker", path=ENV["PATH"])
    if not install_docker:
        docker_preflight()
    access = f"up to {limit} public signups" if limit else "invitations only"
    approve(f"Start Harmony {TAG} in {root} at https://{host} with {access}?")
    if install_docker:
        apt_docker(*system)
        docker_preflight()
    if not local:
        fetch_release()
    deploy = root / "deploy"
    settings = f"HARMONY_HOST={host}\nHARMONY_IPV4={address}\nHARMONY_PUBLIC_LIMIT={limit}\n"
    create_file(deploy / ".env", settings.encode(), 0o600)
    compose = [
        *DOCKER,
        "compose",
        "-p",
        PROJECT,
        "--env-file",
        str(deploy / ".env"),
        "-f",
        str(deploy / "compose.yaml"),
    ]
    print(
        f"Settings saved in {deploy}. For a pending owner link, use sudo python3 -I {deploy}/vps.py --owner"
    )
    print("Building and starting Harmony, Caddy and coturn. The first build can take several minutes.")
    run(*compose, "config", "--quiet", show=True)
    run(*compose, "up", "-d", "--build", "--wait", "--wait-timeout", "240", show=True)
    print("Waiting for Caddy to obtain the HTTPS certificate…")
    for _ in range(30):
        if ready(host):
            print(f"Harmony is ready at https://{host}. Test it from another network.")
            owner(host)
            return
        time.sleep(3)
    raise SetupError(
        "HTTPS is still pending. Check DNS and TCP ports 80 and 443, then retry --owner. Your installation is intact."
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument(
        "--owner", action="store_true", help="Only retrieve a pending owner link after confirmation"
    )
    mode.add_argument(
        "--check", metavar="HOST", help="Check a fresh VPS and its DNS without making changes"
    )
    args = parser.parse_args()
    if sys.platform != "linux" or os.geteuid() != 0:
        raise SetupError("Run on the target Linux server with sudo python3 -I.")
    if sys.version_info < (3, 10):  # noqa: UP036 - standalone installer also runs outside the source tree
        raise SetupError("Use Python 3.10 or newer.")
    if args.check is not None:
        machine()
        domain(args.check)
        check_ports()
        if shutil.which("docker", path=ENV["PATH"]):
            docker_preflight()
        else:
            print("Docker is missing. The installer can install it with your approval.")
        print("Preflight finished. No changes made.")
        return
    if not all(stream.isatty() for stream in (sys.stdin, sys.stdout, sys.stderr)):
        raise SetupError("Use a private interactive terminal. Redirected input and output are disabled.")
    os.umask(0o022)
    if args.owner:
        owner()
    else:
        install()


if __name__ == "__main__":
    try:
        main()
    except (SetupError, OSError, zipfile.BadZipFile, EOFError, KeyboardInterrupt) as error:
        sys.exit(f"Setup stopped. {error or 'Check the preceding step.'}")
