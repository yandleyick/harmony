"""Build self-contained server archives from a clean checkout using Go and Python 3.10+."""

from __future__ import annotations

import argparse
import gzip
import hashlib
import io
import os
from pathlib import Path
import re
import subprocess
import tarfile
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
VERSION = re.search(r'^const version = "(\d+\.\d+\.\d+)"$', (ROOT / 'main.go').read_text(), re.M)[1]
TARGETS = ('windows-amd64', 'windows-arm64', 'linux-amd64', 'linux-arm64', 'macos-arm64', 'macos-amd64')
DOCS = (
    'LICENSE', 'THIRD_PARTY.md', 'README.md', 'SECURITY.md', 'drive_backup.md',
    'docs/server.md', 'docs/guide.md', 'docs/0.3.md', 'docs/0.4.md', 'tests/screen-codec.md', 'docs/preview.png', 'deploy/README.md',
    'driveapi/README.md', 'windows/README.md', 'windows/THIRD-PARTY.txt',
    'CONTRIBUTING.md', 'tests/browser/README.md',
    'notices/bbolt.txt', 'notices/dm-license.txt', 'notices/go-additional.txt',
    'notices/go-patents.txt', 'notices/go.txt', 'notices/lucide-license.txt',
    'notices/nacl-license.txt', 'notices/rnnoise-bsd.txt', 'notices/rnnoise-license.txt',
    'notices/rnnoise-wasm-apache.txt', 'notices/rnnoise.md', 'notices/WebSocket.txt',
    'notices/x-crypto.txt', 'notices/x-sys.txt',
)


def payload(name: str, exe: Path):
    """No directory walks. Ship only the executable, documentation and licenses."""
    command = '.\\harmony-server.exe' if name == 'harmony-server.exe' else './harmony'
    yield name, exe.read_bytes(), 0o755
    yield 'START HERE.txt', f"""Harmony {VERSION}  |  Self-hosted chat server

1. Extract this entire archive to a permanent private folder.
2. Open a terminal in that folder. Start the server and keep it running.

   {command}

3. Visit http://127.0.0.1:9394 on the same computer.
4. Paste the complete link from data/owner-link.txt into the setup screen.
   Keep that link secret. Whoever uses it first becomes the owner.
5. Choose a unique password of at least 12 characters. Save it securely.
   There is no password reset that recovers encrypted history.

Return to the same address to sign in. Press Ctrl+C in the terminal to stop.
Keep the data folder when upgrading. Back up the whole folder while stopped.

Only this computer can connect by default. To host friends on a fresh Linux
cloud server, see deploy/README.md for the guided installer, HTTPS and a
call relay. Choose invitation-only or 1-40 public places at initial setup.
Never expose the local HTTP port. A new deployment has a separate owner.

These builds are unsigned. Compare the archive's SHA-256 with SHA256SUMS.txt
on the GitHub release. Read SECURITY.md before using sensitive information.
""".encode('utf-8'), 0o644
    for path in DOCS:
        file = ROOT / path
        if not file.is_file() or file.is_symlink() or not file.resolve().is_relative_to(ROOT):
            raise ValueError(f'Unexpected distribution file: {path}')
        data = file.read_bytes()
        if file.suffix in {'.md', '.txt'}:
            data = data.replace(b'\r\n', b'\n')
        yield path, data, 0o644


def build(target: str, out: Path, work: Path) -> Path:
    platform, arch = target.split('-')
    system = 'darwin' if platform == 'macos' else platform
    windows = system == 'windows'
    name = 'harmony-server.exe' if windows else 'harmony'
    exe = work / (target + '-' + name)
    env = dict(os.environ, GOOS=system, GOARCH=arch, CGO_ENABLED='0', GOWORK='off', GOFLAGS='')
    subprocess.run(['go', 'build', '-trimpath', '-buildvcs=false', '-mod=readonly',
                    '-ldflags=-s -w -buildid=', '-o', str(exe), '.'], env=env, cwd=ROOT, check=True)
    stem = f'harmony-{VERSION}-{target}'
    path = out / (stem + ('.zip' if windows else '.tar.gz'))
    if windows:
        with zipfile.ZipFile(path, 'x') as z:
            for rel, data, mode in payload(name, exe):
                entry = zipfile.ZipInfo(stem + '/' + rel)
                entry.create_system = 3
                entry.external_attr = (0o100000 | mode) << 16
                z.writestr(entry, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=9)
    else:
        with path.open('xb') as stream, gzip.GzipFile(filename='', fileobj=stream, mode='wb', mtime=0) as gz:
            with tarfile.open(fileobj=gz, mode='w', format=tarfile.USTAR_FORMAT) as tar:
                for rel, data, mode in payload(name, exe):
                    entry = tarfile.TarInfo(stem + '/' + rel)
                    entry.size, entry.mode = len(data), mode
                    tar.addfile(entry, io.BytesIO(data))
    return path


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument('--out', type=Path, default=ROOT / 'dist')
    p.add_argument('--target', choices=TARGETS, action='append', help='Repeat to select multiple targets')
    args = p.parse_args()
    out = args.out.resolve()
    if out.exists() and any(out.iterdir()):
        p.error('Choose an empty output directory.')
    out.mkdir(parents=True, exist_ok=True)
    sums = []
    with tempfile.TemporaryDirectory(prefix='harmony-build-') as temp:
        for target in dict.fromkeys(args.target or TARGETS):
            archive = build(target, out, Path(temp))
            digest = hashlib.sha256(archive.read_bytes()).hexdigest()
            sums.append(f'{digest}  {archive.name}\n')
            print(f'{archive.name}  {archive.stat().st_size:,} bytes', flush=True)
    with (out / 'SHA256SUMS.txt').open('x', encoding='ascii', newline='\n') as manifest:
        manifest.writelines(sorted(sums, key=lambda s: s.split()[1]))


if __name__ == '__main__':
    main()
