# Third-party notices

Harmony's own code is distributed under the [MIT license](LICENSE). The components below retain their respective licenses. For a server release, include `LICENSE`, this file and the complete `notices/` directory alongside the executable. These files include offline copies of the notices for the web client embedded in the server.

## Server

| Component | Use | License and notices |
| --- | --- | --- |
| [Go](https://go.dev/) | Runtime and standard library, including bundled packages from `golang.org/x/crypto`, `x/net`, `x/sys` and `x/text` | [BSD 3-Clause](notices/go.txt), [additional component notices](notices/go-additional.txt), [patent grant](notices/go-patents.txt) |
| [coder/websocket](https://github.com/coder/websocket) v1.8.17 | WebSocket connections | [ISC](notices/WebSocket.txt) |
| [bbolt](https://github.com/etcd-io/bbolt) v1.5.1 | Embedded database | [MIT](notices/bbolt.txt) |
| [golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto) v0.62.0 | bcrypt and Blowfish | [BSD 3-Clause](notices/x-crypto.txt) |
| [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys) v0.51.0 | Platform support for bbolt | [BSD 3-Clause](notices/x-sys.txt) |

The Go module versions come from `go.mod`. To check the toolchain and modules used in a particular release, run `go version -m` with the path to the server executable.

The Dockerfile builds on a Go image and runs the server on [Alpine Linux](https://alpinelinux.org/). The container keeps this file and the server notices in `/usr/share/doc/harmony/`. Alpine packages retain their own licenses. Inside the container, `apk info` lists installed packages and `apk info --license musl` shows the license identifier for musl.

## Web client

The server serves the following files locally. Each notice is available at the indicated path on the same server and in the release archive.

| File | Component | License | Notice |
| --- | --- | --- | --- |
| `web/nacl-fast.min.js` | [TweetNaCl.js](https://github.com/dchest/tweetnacl-js) | Public domain dedication (Unlicense) | [`/nacl-license.txt`](notices/nacl-license.txt) |
| `web/icons.js` | [Lucide](https://lucide.dev/license) icon paths, including designs derived from Feather | ISC and MIT | [`/lucide-license.txt`](notices/lucide-license.txt) |
| `web/dm.woff2` | [DM Sans](https://github.com/google/fonts/tree/main/ofl/dmsans) 4.004 | SIL Open Font License 1.1 | [`/dm-license.txt`](notices/dm-license.txt) |
| `web/rnnoise.wasm` | [RNNoise](notices/rnnoise.md) from `@shiguredo/rnnoise-wasm` 2022.2.0 | BSD 3-Clause for RNNoise, MIT for runtime components, Apache 2.0 for the upstream wrapper | [`/rnnoise-license.txt`](notices/rnnoise-license.txt) |

If you redistribute the web client separately, keep the four `*-license.txt` files in `web/` with the assets. When updating an asset, update its notice in both `web/` and `notices/`.

## Optional Windows desktop app

The x64 desktop app statically links the loader from [Microsoft.Web.WebView2 1.0.4314.35](https://www.nuget.org/packages/Microsoft.Web.WebView2/1.0.4314.35). The SDK's BSD 3-Clause license and third-party notices are in `windows/THIRD-PARTY.txt` and embedded as resource 102 in the executable. Include that file and Harmony's `LICENSE` with desktop distributions. The [WebView2 Runtime](https://learn.microsoft.com/en-us/microsoft-edge/webview2/concepts/distribution) is installed separately.

## External services and tools

The server and desktop executables do not bundle the following software.

- The public hosting configuration in `deploy/` pulls separate images for [Caddy](https://github.com/caddyserver/caddy) (HTTPS) and [coturn](https://github.com/coturn/coturn) (call relay).
- Optional encrypted database backups use the [age command-line tool](https://github.com/FiloSottile/age).
- Browser tests use [Playwright](https://github.com/microsoft/playwright) and a browser installed by the developer.
