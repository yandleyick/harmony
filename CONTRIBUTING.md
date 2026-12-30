# Contributing to Harmony

Start with a clean checkout and disposable accounts. Use an empty data directory outside the repository. Never run development tests against a community server or include invitations, real conversations, logs, local settings or account databases in a contribution.

## Project layout

| Path | Responsibility |
| --- | --- |
| `main.go`, `store.go` and root Go files | HTTP and WebSocket server, embedded web client, bbolt database, account permissions, file storage and maintenance |
| `web/` | Browser UI, encryption, media processing, WebRTC and the service worker |
| `driveapi/` | Optional Drive file storage |
| `windows/` | Windows x64 WebView2 client with a local server switcher |
| `deploy/` | HTTPS and authenticated calls for a single public host |
| `tests/` | JavaScript unit tests and local browser integration tests |
| `scripts/release.py` | Offline server packaging after Go dependencies are available |

## Build and test

Use Go 1.26+ and Node.js 22.7+ for these commands. Run them from the repository root. The server uses an embedded client and needs no npm build.

```sh
go mod download
go mod verify
go test -count=1 ./...
go vet ./...
node --test tests/rnnoise.mjs tests/call-visibility.mjs tests/relay-routes.mjs tests/share-audio.mjs
```

Run the cloud installer checks with `python3 -B deploy/test_vps.py` and Python 3.10 or newer. They use disposable directories and simulated package, network and Docker operations. No server or administrator access is needed.

Build the executable for the optional [browser tests](tests/browser/README.md). On Linux or macOS use `go build -trimpath -o bin/harmony .`. On Windows use `go build -trimpath -o bin/harmony-server.exe .`. The browser fixture starts its own instance. You do not need to launch a live server first.

When changing account access, cover the directory, history, invitations, files, profiles, live events and call setup. For media changes, check direct calls, group calls and voice channels. Verify behavior both with and without microphone filtering. Use simulated inputs.

For an encrypted backup round trip, point `HARMONY_TEST_AGE` and `HARMONY_TEST_KEYGEN` at absolute paths to trusted age tools. Test keys and snapshots are generated in temporary storage.

### Optional large transfers

Run one at a time with at least 22 GiB free on the test volume. Each creates a full encrypted copy and verifies the recovered bytes. These are local API tests.

```sh
HARMONY_TEST_16G=1 go test -count=1 -timeout 30m -v -run '^TestEncryptedFileRoundTrip$' .
HARMONY_TEST_GROUP_16G=1 go test -count=1 -timeout 30m -v -run '^TestEncryptedGroupFileRoundTrip$' .
```

## Package a release

Use Python 3.10+ and a clean checkout. The script reads the version from `main.go`. It accepts an empty output directory and writes six self-contained archives and `SHA256SUMS.txt`. Use the Go version recorded in the release notes to compare binaries. Archive compression may vary across Python and zlib versions.

```sh
python3 scripts/release.py --out dist
```

For one build, use `python3 scripts/release.py --target linux-amd64 --out dist-linux`. On Windows, use `py -3` in place of `python3`. Keep all files under `web/` public because they are embedded in the server. Review the archive contents and notices before publishing. The [Windows desktop client](windows/README.md) has its own version and build. See [desktop checks and packaging](windows/README.md#tests-and-packaging) for the server list, draft protection and Windows ZIP.

For the published downloads, follow the [release verification guide](verification/v1.3.0/README.md). Local builds produce unsigned executables. Compare local builds against the original source release, since publisher signing changes the Windows ZIP files.

To check downloaded archives on Linux, put the checksum file and all six archives together and run `sha256sum -c SHA256SUMS.txt`. To check just one download on Windows, run `Get-FileHash .\harmony-1.3.0-windows-amd64-signed.zip -Algorithm SHA256` and compare the hex digest with the matching line. A matching checksum checks the download against that manifest. It does not establish publisher identity.

## Pull requests

Keep changes focused. Describe the visible behavior, how you tested it and any migration steps. Update the [third-party notices](THIRD_PARTY.md) if you change bundled dependencies. For sensitive concerns, follow [the private reporting steps](SECURITY.md#reporting-a-concern).
