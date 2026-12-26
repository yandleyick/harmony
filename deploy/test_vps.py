"""Offline tests for the VPS wizard. Run with python3 -B deploy/test_vps.py."""

import hashlib
import io
import os
import stat
import subprocess
import tempfile
import unittest
import zipfile
from contextlib import ExitStack
from pathlib import Path
from unittest.mock import Mock, patch

import vps

ROOT = Path(__file__).resolve().parent.parent
HOST = "chat.example.invalid"
IP = "93.184.216.34"  # Mock DNS answer only. No external requests are made.
OWNER = "https://" + HOST + "/#invite=" + "f" * 64


def archive(extra=None):
    buffer = io.BytesIO()
    prefix = "harmony-" + vps.TAG[1:] + "/"
    with zipfile.ZipFile(buffer, "w") as data:
        for name in (
            "Dockerfile",
            "main.go",
            "deploy/vps.py",
            "deploy/compose.yaml",
            "deploy/Caddyfile",
            "deploy/turn.sh",
        ):
            data.writestr(prefix + name, (ROOT / name).read_bytes())
        if extra:
            data.writestr(extra, "untrusted")
    return buffer.getvalue()


class Wizard(unittest.TestCase):
    def setUp(self):
        stack = ExitStack()
        self.addCleanup(stack.close)
        self.use = stack.enter_context
        self.base = Path(self.use(tempfile.TemporaryDirectory()))
        self.root = self.base / "opt/harmony"
        self.settings = self.root / "deploy/.env"
        self.apt = self.base / "apt"
        (self.apt / "sources.list.d").mkdir(parents=True)
        launcher = self.base / "launcher.py"
        launcher.write_bytes((ROOT / "deploy/vps.py").read_bytes())
        self.use(
            patch.multiple(
                vps,
                __file__=str(launcher),
                TARGET=self.root,
                APT=self.apt,
                DOCKER_STATE=self.base / "docker-state",
            )
        )
        self.use(patch.object(vps.os, "geteuid", return_value=0, create=True))
        self.use(patch.object(vps.os, "umask"))
        self.use(patch.object(vps.time, "sleep"))
        self.use(
            patch.object(
                vps.platform,
                "freedesktop_os_release",
                return_value={"ID": "ubuntu", "VERSION_CODENAME": "noble"},
            )
        )
        self.use(patch.object(vps.shutil, "which", return_value="/usr/bin/docker"))
        self.use(patch.object(vps.sys, "platform", "linux"))
        self.output = io.StringIO()
        self.output.isatty = lambda: True
        self.use(patch.multiple(vps.sys, stdin=Mock(), stdout=self.output, stderr=Mock()))
        self.answers = self.use(patch("builtins.input"))
        self.sock = self.use(patch.object(vps.socket, "socket"))
        self.dns = self.use(
            patch.object(vps.socket, "getaddrinfo", return_value=[(0, 0, 0, "", (IP, 443))])
        )
        self.use(patch.object(vps.socket, "create_connection", side_effect=AssertionError("network")))
        self.use(patch.object(vps.urllib.request, "urlopen", side_effect=AssertionError("network")))
        self.get = self.use(patch.object(vps, "download", return_value=archive()))
        self.tls = self.use(patch.object(vps, "ready", return_value=True))
        self.calls = []
        self.responses = {
            ("dpkg", "--print-architecture"): "amd64",
            ("version", "--format"): "28.0.0",
            ("compose", "version"): "v2.24.0",
            ("ps", "-q"): "a" * 12,
            ("exec", "a" * 12): OWNER,
        }
        self.use(patch.object(vps.subprocess, "run", side_effect=self.command))

    def command(self, args, **kwargs):
        self.assertNotIn("HARMONY_PUBLIC_LIMIT", kwargs["env"])
        self.assertNotIn("DOCKER_HOST", kwargs["env"])
        if args[0] == "docker":
            self.assertEqual(list(args[:3]), vps.DOCKER)
            args = args[3:]
        self.calls.append(args)
        if args[0] == "exec":
            self.assertEqual(kwargs["stdout"], subprocess.PIPE)
            self.assertEqual(kwargs["stderr"], subprocess.PIPE)
        return subprocess.CompletedProcess(args, 0, self.responses.get(args[:2], ""))

    def invoke(self, *answers, args=()):
        self.answers.side_effect = list(answers)
        with patch.object(vps.sys, "argv", ["vps.py", *args]):
            vps.main()

    def test_tagged_install_private(self):
        self.invoke(HOST, "yes", "", "y", "")
        self.get.assert_called_once_with(vps.ARCHIVE, 32 * 1024 * 1024)
        self.assertEqual(
            self.settings.read_text(),
            f"HARMONY_HOST={HOST}\nHARMONY_IPV4={IP}\nHARMONY_PUBLIC_LIMIT=0\n",
        )
        if os.name == "posix":
            self.assertEqual(stat.S_IMODE(self.settings.stat().st_mode), 0o600)
        self.assertEqual(self.sock.return_value.__enter__.return_value.bind.call_count, 4)
        self.assertTrue(any("up" in cmd and "--wait" in cmd for cmd in self.calls))
        self.assertFalse(any(cmd[0] in ("exec", "apt-get") for cmd in self.calls))
        self.assertNotIn(OWNER, self.output.getvalue())

    def test_in_place_public_requires_opt_in_and_confirmation(self):
        vps.extract_release(archive(), self.root)
        with patch.object(vps, "__file__", str(self.root / "deploy/vps.py")):
            self.invoke(HOST, "y", "40", "yes", "SHOW")
            self.assertIn("HARMONY_PUBLIC_LIMIT=40", self.settings.read_text())
            self.assertIn(OWNER, self.output.getvalue())
            self.get.assert_not_called()
            with self.assertRaisesRegex(vps.SetupError, "existing deploy"):
                self.invoke()

    def test_existing_directory_and_old_docker_state_are_preserved(self):
        self.root.mkdir(parents=True)
        with self.assertRaisesRegex(vps.SetupError, "already exists"):
            self.invoke()
        self.assertEqual(self.calls, [])
        self.responses[("volume", "ls")] = "harmony-public_data"
        with self.assertRaisesRegex(vps.SetupError, "existing harmony-public"):
            vps.docker_preflight()
        self.assertFalse(any("down" in cmd or "up" in cmd for cmd in self.calls))

    def test_noninteractive_owner_output_is_forbidden(self):
        self.output.isatty = lambda: False
        with self.assertRaisesRegex(vps.SetupError, "Redirected"):
            self.invoke("SHOW", args=("--owner",))
        self.assertEqual(self.calls, [])

    def test_no_owner_disclosure_on_tls_failure_or_unexpected_file(self):
        self.tls.return_value = False
        with self.assertRaises(vps.SetupError):
            self.invoke("SHOW", args=("--owner",))
        self.tls.return_value = True
        self.responses[("exec", "a" * 12)] = OWNER + "\nUnexpected extra line"
        with self.assertRaises(vps.SetupError):
            self.invoke("SHOW", args=("--owner",))
        self.assertNotIn(OWNER, self.output.getvalue())

    def test_unsafe_archive_is_rejected(self):
        link = zipfile.ZipInfo("harmony-" + vps.TAG[1:] + "/link")
        link.external_attr = stat.S_IFLNK << 16
        for bad in [link, "harmony-" + vps.TAG[1:] + "/../outside"]:
            with self.subTest(bad=bad), self.assertRaisesRegex(vps.SetupError, "Unexpected path"):
                vps.extract_release(archive(bad), self.base / ("one" if bad is link else "two"))
        self.assertFalse((self.base / "outside").exists())

    def test_preflight_has_no_writes(self):
        self.invoke(args=("--check", HOST))
        self.get.assert_not_called()
        self.assertFalse(self.settings.exists())
        self.assertFalse(any("up" in cmd or cmd[0] == "apt-get" for cmd in self.calls))
        self.responses[("compose", "version")] = "2.23.0"
        with self.assertRaisesRegex(vps.SetupError, "2.24"):
            self.invoke(args=("--check", HOST))
        self.responses[("version", "--format")] = "27.4.0"
        with self.assertRaisesRegex(vps.SetupError, "28"):
            self.invoke(args=("--check", HOST))

    def test_busy_ports_and_dns_mismatches_stop_before_writes(self):
        with self.assertRaises(vps.SetupError):
            self.invoke("https://" + HOST)
        with self.assertRaises(vps.SetupError):
            self.invoke(HOST, "n")
        self.sock.return_value.__enter__.return_value.bind.side_effect = OSError()
        with self.assertRaisesRegex(vps.SetupError, "3478/udp"):
            self.invoke(HOST, "y")
        for addresses in [("127.0.0.1",), ("10.0.0.1",), (IP, "::1"), (IP, "8.8.8.8")]:
            self.dns.return_value = [(0, 0, 0, "", (ip, 443)) for ip in addresses]
            with self.assertRaisesRegex(vps.SetupError, "one public IPv4"):
                self.invoke(HOST)
        self.get.assert_not_called()

    def test_bad_limits_and_cancellation(self):
        for value in ("-1", "41", "1.5", "open"):
            with self.assertRaises(vps.SetupError):
                self.invoke(HOST, "yes", value)
        with self.assertRaisesRegex(vps.SetupError, "Cancelled"):
            self.invoke(HOST, "yes", "40", "")
        self.assertFalse(self.settings.exists())

    def test_apt_requires_approval_and_rejects_changed_key(self):
        with patch.object(vps.shutil, "which", return_value=None):
            with self.assertRaisesRegex(vps.SetupError, "Cancelled"):
                self.invoke(HOST, "y", "", "y", "")
            self.get.assert_not_called()
            with self.assertRaisesRegex(vps.SetupError, "key changed"):
                self.invoke(HOST, "y", "", "y", "yes")
        self.assertFalse(any(cmd[0] == "apt-get" for cmd in self.calls))
        self.assertFalse(self.settings.exists())

    def test_debian_arm64_apt_uses_scoped_key_and_no_removals(self):
        self.answers.return_value = "yes"
        self.get.return_value = b"test-key"
        with patch.object(vps, "DOCKER_KEY_SHA256", hashlib.sha256(b"test-key").hexdigest()):
            vps.apt_docker("debian", "trixie", "arm64")
        source = (self.apt / "sources.list.d/docker.sources").read_text()
        self.assertIn("Architectures: arm64", source)
        self.assertIn("Signed-By: ", source)
        self.assertIn("https://download.docker.com/linux/debian", source)
        self.assertTrue(
            any("--no-remove" in cmd and "docker-compose-plugin" in cmd for cmd in self.calls)
        )
        self.responses[("dpkg-query", "-W")] = "runc installed"
        with self.assertRaisesRegex(vps.SetupError, "Existing container"):
            vps.apt_docker("debian", "trixie", "arm64")


if __name__ == "__main__":
    unittest.main()
