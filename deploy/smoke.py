#!/usr/bin/env python3
"""Opt-in local and HTTPS deployment checks. Requires Python 3.10+ and Docker on Linux."""

import argparse
import hashlib
import hmac
import http.client
import io
import json
import os
import re
import secrets
import socket
import ssl
import struct
import subprocess
import tarfile
import tempfile
import time
from pathlib import Path

HOST = "chat.example.invalid"
PUBLIC = "192.0.2.123"
LOOP = "127.0.0.1"
COOKIE = 0x2112A442
DOCKER = ["docker", "compose"]


def info(msg):
    print(msg, flush=True)


def attr(kind, data):
    return struct.pack("!HH", kind, len(data)) + data + bytes(-len(data) % 4)


def exact(sock, size):
    out = b""
    while len(out) < size:
        block = sock.recv(size - len(out))
        if not block:
            raise RuntimeError("TURN TCP stream closed")
        out += block
    return out


def xor_addr(ip, port):
    (ip_num,) = struct.unpack("!I", socket.inet_aton(ip))
    return struct.pack("!HHI", 1, port ^ (COOKIE >> 16), ip_num ^ COOKIE)


def peer(data):
    family, port, ipv4 = struct.unpack("!HHI", data)
    assert family == 1
    return socket.inet_ntoa(struct.pack("!I", ipv4 ^ COOKIE)), port ^ (COOKIE >> 16)


class Client:
    """Exercise TURN allocation, permission and data indications on loopback (RFC 8489/8656)."""

    def __init__(self, tcp, port):
        self.tcp = tcp
        self.sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM if tcp else socket.SOCK_DGRAM)
        self.sock.settimeout(8)
        self.sock.connect((LOOP, port))

    def receive(self):
        if self.tcp:
            head = exact(self.sock, 20)
            data = head + exact(self.sock, struct.unpack("!H", head[2:4])[0])
        else:
            data = self.sock.recv(4096)
        method, size, magic, tx = struct.unpack("!HHI12s", data[:20])
        assert magic == COOKIE and size == len(data) - 20
        attrs = {}
        i = 20
        while i < len(data):
            kind, length = struct.unpack("!HH", data[i : i + 4])
            attrs[kind] = data[i + 4 : i + 4 + length]
            i += 4 + length + (-length % 4)
        return method, attrs, tx

    def send(self, method, attrs, signed=False):
        tx = os.urandom(12)
        if signed:
            attrs += self.auth
        msg = struct.pack("!HHI12s", method, len(attrs) + (24 if signed else 0), COOKIE, tx) + attrs
        if signed:
            msg += attr(8, hmac.digest(self.key, msg, "sha1"))
        self.sock.sendall(msg)
        return tx

    def request(self, method, attrs, expected=0, signed=False):
        tx = self.send(method, attrs, signed)
        typ, result, reply_tx = self.receive()
        assert reply_tx == tx
        err = result.get(9, bytes(4))
        code = (err[2] & 7) * 100 + err[3]
        assert code == expected and typ == (method | (0x110 if expected else 0x100)), (
            method,
            typ,
            code,
            expected,
        )
        return result

    def allocate(self, ice, reject=False):
        # Ask for UDP relay endpoints even when our connection to TURN is TCP.
        args = attr(0x19, bytes([17, 0, 0, 0]))
        challenge = self.request(3, args, expected=401)
        username = ice["username"].encode()
        realm = challenge[0x14]
        assert realm == HOST.encode(), realm
        self.auth = attr(6, username) + attr(0x14, realm) + attr(0x15, challenge[0x15])
        password = b"deliberately-wrong" if reject else ice["credential"].encode()
        # The long-term credential mechanism uses the key specified in RFC 8489 section 9.2.
        self.key = hashlib.md5(b":".join([username, realm, password])).digest()
        allocation = self.request(3, args, expected=401 if reject else 0, signed=True)
        if not reject:
            self.address = peer(allocation[0x16])
            assert self.address[0] == PUBLIC and 32200 <= self.address[1] <= 32327, self.address

    def permission(self, address, expected=0):
        self.request(8, attr(0x12, xor_addr(*address)), expected, True)

    def transmit(self, other):
        payload = os.urandom(180)
        self.send(0x16, attr(0x12, xor_addr(*other.address)) + attr(0x13, payload))
        typ, data, _ = other.receive()
        assert typ == 0x17 and data[0x13] == payload and peer(data[0x12]) == self.address


def relay_test(ice, ports):
    assert ice["urls"] == ["turn:" + HOST + ":3478?transport=" + proto for proto in ("udp", "tcp")]
    assert int(ice["username"].split(":")[0]) > time.time()
    for tcp in [False, True]:
        proto = "tcp" if tcp else "udp"
        c = Client(tcp, ports[3478, proto])
        c.allocate(ice, reject=True)
        c.sock.close()
        a = Client(tcp, ports[3478, proto])
        b = Client(tcp, ports[3478, proto])
        a.allocate(ice)
        b.allocate(ice)
        assert a.address != b.address
        for ip in ("10.0.0.1", "203.0.113.45", LOOP):
            a.permission((ip, 32200), expected=403)
        a.permission(b.address)
        b.permission(a.address)
        a.transmit(b)
        b.transmit(a)
        a.sock.close()
        b.sock.close()
        info(
            proto.upper()
            + ": rejected missing and incorrect credentials, rejected foreign peers, delivered both directions through two mapped allocations"
        )


def check_engine():
    host = (
        os.environ.get("DOCKER_HOST")
        or subprocess.check_output(
            ["docker", "context", "inspect", "--format", "{{.Endpoints.docker.Host}}"], text=True
        ).strip()
    )
    if not host.startswith("unix://"):
        raise SystemExit("Use a local Linux Docker engine on a Unix socket.")
    version = subprocess.check_output(
        ["docker", "version", "--format", "{{.Server.Version}}"], text=True
    )
    if int(version.split(".")[0]) < 28:
        raise SystemExit("Use Docker Engine 28 or newer for loopback port isolation.")


def check_isolation(model, project):
    # A test must never adopt or remove a pre-existing project, volume or network.
    assert model["name"] == project
    for kind in ("volume", "network"):
        existing = subprocess.check_output(
            ["docker", kind, "ls", "--format", "{{.Name}}"], text=True
        ).splitlines()
        for v in model[kind + "s"].values():
            assert not v.get("external") and v["name"].startswith(project + "_")
            assert v["name"] not in existing
    label = "label=com.docker.compose.project=" + project
    assert not subprocess.check_output(["docker", "ps", "-aq", "--filter", label]).strip()
    for service in model["services"].values():
        assert "container_name" not in service
        assert service.get("network_mode") in (None, "service:caddy")
        assert all(p["host_ip"] == LOOP for p in service.get("ports", []))
        assert all(v["type"] == "volume" or v.get("read_only") for v in service.get("volumes", []))


def run(public, temp, image):
    project = "harmonytest" + secrets.token_hex(10)
    prefix = DOCKER + ["-p", project, "-f"]
    original = Path("deploy/compose.yaml" if public else "compose.yaml")
    env = dict(os.environ, HARMONY_HOST=HOST, HARMONY_IPV4=PUBLIC, COMPOSE_DISABLE_ENV_FILE="1")
    model = json.loads(
        subprocess.check_output(prefix + [str(original), "config", "--format", "json"], env=env)
    )
    app = model["services"]["harmony"]
    if image:
        app.pop("build")
        app["image"] = image
        app["pull_policy"] = "never"
    if public:
        assert not app.get("ports") and app["environment"]["HARMONY_RELAY_ONLY"] == "1"
        assert app["network_mode"] == "service:caddy"
        web = model["services"]["caddy"]
        caddy = Path("deploy/Caddyfile").read_text()
        # Only this local issuer may issue a certificate. Never contact a public CA.
        caddy = caddy.replace("admin off", "admin off\n\tskip_install_trust")
        caddy = caddy.replace("header -Server", "tls internal\n\theader -Server")
        assert "tls internal" in caddy
        path = temp / "Caddyfile"
        path.write_text(caddy)
        path.chmod(0o644)
        for v in web["volumes"]:
            if v["target"] == "/etc/caddy/Caddyfile":
                v["source"] = str(path)
                break
        else:
            raise RuntimeError("Caddyfile mount missing")
        # Publish ephemeral loopback ports only, even in the public recipe.
        for svc in (web, model["services"]["turn"]):
            for p in svc["ports"]:
                p.update(host_ip=LOOP, published="0")
        assert {(p["target"], p["protocol"]) for p in model["services"]["turn"]["ports"]} == {
            (3478, "udp"),
            (3478, "tcp"),
        }
    else:
        (p,) = app["ports"]
        assert p["host_ip"] == LOOP and str(p["published"]) == "9394"
        p["published"] = "0"
    check_isolation(model, project)
    # Give the smoke test fast feedback on short-lived containers.
    for svc in model["services"].values():
        svc["restart"] = "no"
    cfg = temp / (project + ".json")
    cfg.write_text(json.dumps(model))

    def compose(*args, capture=False, check=True):
        return subprocess.run(
            prefix + [str(cfg)] + list(args),
            env=env,
            check=check,
            stdout=subprocess.PIPE if capture else None,
            text=True,
        ).stdout

    def execute(service, *args):
        return compose("exec", "-T", service, *args, capture=True).strip()

    def port(service, target, proto="tcp"):
        addr = compose("port", "--protocol", proto, service, str(target), capture=True).strip()
        assert addr.startswith(LOOP + ":"), addr
        return int(addr.rsplit(":", 1)[1])

    info(("Production" if public else "Local") + " isolated project " + project)
    try:
        compose("up", "--build", "--wait", "--wait-timeout", "240", "-d")
        assert execute("harmony", "id", "-u") == "10001"
        assert execute("harmony", "stat", "-c", "%u:%g:%a", "/data") == "10001:10001:700"
        assert execute("harmony", "stat", "-c", "%a", "/data/owner-link.txt") == "600"
        owner = execute("harmony", "cat", "/data/owner-link.txt")
        origin = "https://" + HOST if public else "http://127.0.0.1:9394"
        assert owner.startswith(origin + "/#invite=")
        token = owner.split("#invite=")[1]
        assert re.fullmatch("[0-9a-f]{64}", token)
        tls = None
        if public:
            assert execute("caddy", "id", "-u") == "10002"
            assert execute("turn", "id", "-u") == "65534"
            assert (
                execute("harmony", "stat", "-c", "%u:%g:%a", "/relay/secret") == "65534:65534:440"
            )
            root = execute("caddy", "cat", "/data/caddy/pki/authorities/local/root.crt")
            tls = ssl.create_default_context(cadata=root)
            web_port = port("caddy", 443)
            redirect_conn = http.client.HTTPConnection(LOOP, port("caddy", 80), timeout=10)
            redirect_conn.request("GET", "/", headers={"Host": HOST})
            res = redirect_conn.getresponse()
            assert res.status == 308 and res.getheader("Location") == origin + "/"
            redirect_conn.close()
        else:
            web_port = port("harmony", 9394)

        session = {}

        def request(path, form=None, status=200):
            if public:
                conn = http.client.HTTPSConnection(HOST, 443, context=tls, timeout=12)
                conn._create_connection = lambda *a, **kw: socket.create_connection(
                    (LOOP, web_port), timeout=12
                )
            else:
                conn = http.client.HTTPConnection(LOOP, web_port, timeout=12)
            data = json.dumps(form).encode() if form is not None else None
            headers = dict(
                session,
                Origin=origin,
                Host=origin.split("://", 1)[1],
                **{"Content-Type": "application/json", "X-Harmony-Directory": "2"},
            )
            conn.request("POST" if form is not None else "GET", path, body=data, headers=headers)
            res = conn.getresponse()
            assert res.status == status, (path, res.status, status)
            if res.getheader("Set-Cookie"):
                cookie = res.getheader("Set-Cookie")
                assert ("; Secure" in cookie) == public
                session["Cookie"] = cookie.split(";")[0]
            out = json.loads(res.read())
            conn.close()
            return out

        assert request("/healthz")["ok"] and request("/api/setup")["needed"]
        request("/api/me", status=401)
        p = secrets.token_urlsafe(32)
        form = {
            "name": "QA owner",
            "password": p,
            "invite": token,
            "publicKey": secrets.token_urlsafe(32),
            "backup": secrets.token_urlsafe(64),
        }
        request("/api/register", form)
        execute("harmony", "sh", "-ec", "test ! -e /data/owner-link.txt")
        assert not request("/api/setup")["needed"]
        current = request("/api/me")
        assert current["me"]["owner"] and current["relayOnly"] == public
        info("Owner setup, account, cookie and relay policy verified")
        if public:
            (servers,) = current["relays"]
            (ice,) = servers["iceServers"]
            assert current["iceServers"] == [ice]
            relay_test(ice, {(3478, proto): port("turn", 3478, proto) for proto in ("udp", "tcp")})
        else:
            assert current["iceServers"] == [] and not current["relays"]
            compose("down")
            compose("up", "--wait", "--wait-timeout", "120", "-d")
            web_port = port("harmony", 9394)
            assert not request("/api/setup")["needed"] and request("/api/me")["me"]["owner"]
            info("Local session and owner persisted across down/up")
            # Exercise the documented Linux backup / restore against only our disposable state.
            compose("stop", "harmony")
            container = compose("ps", "-aq", "harmony", capture=True).strip()
            helper = ["docker", "run", "--rm", "--network", "none", "--user", "10001:10001"]
            blob = subprocess.check_output(
                helper
                + [
                    "--volumes-from",
                    container + ":ro",
                    "alpine:3.25.1",
                    "sh",
                    "-ec",
                    "test -s /data/harmony.db && tar -C /data -czf - .",
                ]
            )
            with tarfile.open(fileobj=io.BytesIO(blob), mode="r:gz") as t:
                assert "./harmony.db" in t.getnames(), t.getnames()
            compose("start", "harmony")
            compose("down", "--volumes")
            compose("create", "--build")
            container = compose("ps", "-aq", "harmony", capture=True).strip()
            restore = helper + [
                "-i",
                "--volumes-from",
                container,
                "alpine:3.25.1",
                "sh",
                "-ec",
                "test ! -e /data/harmony.db && tar -C /data -xzf - && test -s /data/harmony.db",
            ]
            subprocess.run(restore, input=blob, check=True)
            assert subprocess.run(restore, input=blob, check=False).returncode != 0
            compose("up", "--wait", "--wait-timeout", "120", "-d")
            web_port = port("harmony", 9394)
            assert not request("/api/setup")["needed"] and request("/api/me")["me"]["owner"]
            info(
                "Archive restored into a fresh volume with original owner and session, second restore refused"
            )
    except Exception:
        compose("ps", "-a", check=False)
        compose("logs", "--tail", "50", check=False)
        raise
    finally:
        compose("down", "--volumes", *([] if image else ["--rmi", "local"]))


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--image", help="Use a prebuilt local Harmony image instead of building source"
    )
    options = parser.parse_args()
    if not __debug__:
        raise SystemExit("Run with assertions enabled.")
    os.chdir(Path(__file__).resolve().parent.parent)
    check_engine()
    with tempfile.TemporaryDirectory() as folder:
        for public in [False, True]:
            run(public, Path(folder), options.image)
    info("Hosting smoke passed")
