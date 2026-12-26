"""Create the public Windows x64 ZIP from a standard desktop build."""
import argparse
import hashlib
from pathlib import Path
import re
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

HERE = Path(__file__).resolve().parent
MAIN = "https://harmony.yandleyick.com"


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def checked_build(path):
    version = re.search(r'^#define HARMONY_RELEASE "(\d+\.\d+\.\d+)"$',
                        (HERE / "Version.h").read_text("utf-8"), re.M)
    if not version:
        raise ValueError("Missing desktop version")
    version = version[1]
    exe = path.read_bytes()
    pe = int.from_bytes(exe[60:64], "little")
    if exe[:2] != b"MZ" or exe[pe:pe + 6] != b"PE\0\0\x64\x86":
        raise ValueError("Expected a Windows x64 application")
    # Catch a wrong server, old build or mismatched resources before packaging.
    required = [MAIN, "Harmony.SelfHosted." + sha256(MAIN.encode())[:32],
                "Harmony.Desktop.Release." + version]
    if (any(s.encode("utf-16-le") not in exe for s in required) or
            any((HERE / f).read_bytes() not in exe for f in ["updates.js", "THIRD-PARTY.txt"]) or
            b"__HARMONY_PUBLIC_KEY__" in exe):
        raise ValueError("Build the standard app from this checkout first")
    return version, exe


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("executable", type=Path)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    version, exe = checked_build(args.executable)
    guide = f"""Harmony Desktop {version} for Windows x64
^jUjU software

Extract the ZIP and open Harmony.exe. Microsoft Edge WebView2 is required.
This app is unsigned. If Windows warns you, keep protections on. You can
also open Harmony Main in your browser at {MAIN}/.

Harmony Main is pinned in the top bar. Choose Add server to paste another
Harmony address or invite. Check the address, then choose Save & open.
Only use servers you trust. Choose a unique password for each one.

Ctrl+Shift+S opens the server list. Ctrl+Shift+A adds a server.
Ctrl+1 through Ctrl+9 open servers by their position in the list.
The app remembers your last server on this PC. Only one is open at a time.
Send drafts and finish calls and transfers before you switch. You may need
your password again to unlock a server. Removing a shortcut keeps your
account and local profile.

Check for updates checks the current server's web interface. For Windows
app updates use Servers > Desktop releases on GitHub. Close the app before
replacing Harmony.exe. Keep the license and third-party notices with it.

https://github.com/yandleyick/harmony/releases/tag/desktop-v{version}
Harmony.exe SHA-256
{sha256(exe)}
"""
    files = {
        "Harmony.exe": exe,
        "START HERE.txt": guide.replace("\n", "\r\n").encode("utf-8"),
        "THIRD-PARTY.txt": (HERE / "THIRD-PARTY.txt").read_bytes(),
        "LICENSE": (HERE.parent / "LICENSE").read_bytes(),
    }
    args.out.mkdir(parents=True, exist_ok=False)
    path = args.out / f"Harmony-Desktop-{version}-Windows-x64.zip"
    with ZipFile(path, "x") as archive:
        for name, payload in files.items():
            entry = ZipInfo(name)
            entry.create_system = 3
            entry.external_attr = (0o100755 if name == "Harmony.exe" else 0o100644) << 16
            archive.writestr(entry, payload, compress_type=ZIP_DEFLATED, compresslevel=9)
    with ZipFile(path) as check:
        if check.namelist() != list(files) or any(check.read(n) != b for n, b in files.items()):
            raise ValueError("ZIP verification failed")
    line = f"{sha256(path.read_bytes())}  {path.name}\n"
    (args.out / "SHA256SUMS.txt").write_bytes(line.encode("ascii"))
    print(line, end="")


if __name__ == "__main__":
    main()
