# Harmony browser tests

These optional checks run on Windows or Linux with Node.js 20 or newer, npm and an installed Google Chrome. Use the Harmony **server** executable from the same release as these tests. The Windows desktop launcher opens a hosted site and cannot serve this fixture.

From the Harmony source directory, run the following commands. Install dependencies once. The locked Playwright package uses your installed Chrome in headless mode.

```sh
cd tests/browser
npm ci --include=dev --ignore-scripts --no-audit --no-fund
npm test
```

The runner looks for `bin/harmony-server.exe` on Windows or `bin/harmony` on Linux relative to the source directory. On Linux, ensure the binary has execute permission. To use a separate build, supply its absolute local path with `--server` or set `HARMONY_TEST_SERVER`. The command-line path takes precedence. URLs are rejected.

```powershell
npm test -- --server "C:\builds\harmony-server.exe"
```

```sh
HARMONY_TEST_SERVER=/absolute/path/to/harmony npm test
```

## Check the 0.4 features

With [Server 1.3.0](https://yandleyick.com/harmony/#server-downloads) in the default location, run these from `tests/browser` after installing dependencies.

```sh
npm test -- moderation
npm test -- audio-only
```

The [moderation check](moderation.cjs) follows changes between member accounts. The [audio-only check](audio-only.cjs) uses generated tones to test the audio path. To check whether a particular browser can capture your app’s sound, try the [sharing steps](../../docs/0.4.md#audio) in that browser.

## Run a single check

The [runner](run.cjs) starts a separate process for each of the 12 checks. Pass one name to isolate a failure. Add `--server` and the absolute path after that name if you keep the executable elsewhere.

| Command | Coverage |
| --- | --- |
| `npm test -- setup` | Empty server, owner setup, wrong-server links, signup, removal of the setup file and return to the sign-in form. |
| `npm test -- moderation` | Role checks, live mute and deafen, blocked direct calls and attachments, filtered group and lobby history, unblocking, bans and restored sign-in on a local server. |
| `npm test -- audio-only` | Direct and group calls with shared audio, using synthetic media and muted playback. |
| `npm test -- invites` | Owner batch of 20, one direct member’s invitation and a guest with no invitation rights. Checks explicit creation, one-day expiry timestamps, revocation, one-use links, cancellation, clipboard fallback, mobile controls, live counts across tabs, a last-slot race and locking. |
| `npm test -- enrollment` | Public signup before owner setup, a separate reserved owner, no public invitation rights, automatic lobby, stale signups, full and paused states, sign-in and mobile fit. |
| `npm test -- search` | Three pages of encrypted history, Unicode and literal matching, filenames, filters, safe highlights, keyboard and mobile jumps, local-only queries, read receipts, lock, switching conversations, retry and deletion during a delayed response. |
| `npm test -- groups` | Four members and an unrelated fifth account. One-use invites, roster limits, concurrent encrypted sends, per-member access, group search, upload contention and cancellation, multi-chunk downloads, deletion and access removal. |
| `npm test -- calls` | Consent and late join, all twelve receiving paths, mute and deafen, concurrent presenter requests, 1080p on three viewers, simultaneous chat and file delivery, screen switching and handoff, reload and rejoin, encrypted signaling and teardown. |
| `npm test -- channels` | Six accounts. All five voice channels active at once, a full four-person room, a separate pair, 14 audio paths, silent observers, encrypted signaling, one presenter across channels, 1080p handoff, mobile controls, muted moves and seat reuse. |
| `npm test -- noise` | Direct calls, private groups and server voice channels. Checks live RNNoise toggles, raw and processed track identity, a synthetic audio sweep, mute and deafen, saved settings, microphone recovery, local and remote speaker indicators, screen audio isolation and audio resource cleanup. |
| `npm test -- lobby` | Per-recipient encrypted lobby posts, no history before joining, separation from DMs, author-only deletion, delayed acknowledgments and missed-post recovery after a WebSocket reconnect. |
| `npm test -- visibility` | Changes an existing member to owner-only during a test restart. Checks that old views lock, a third member cannot find or reach the private account, the lobby excludes it, and the owner and private member keep their DM history and can still exchange messages and audio. |

The call test pauses a three-chunk file after the first chunk has reached the server. It checks that all twelve audio paths receive packets, all three viewers decode more frames, a chat message reaches everyone and three competing upload requests return HTTP 409. It then resumes the file, verifies all three recipients’ downloads by SHA-256 and checks that the upload slot is free while the original presenter is still sharing.

The `calls`, `channels` and `noise` tests put a 750 Hz signal in the left screen-audio channel and 1,500 Hz in the right. They measure both channels of the decoded receiver track. Each wanted signal must exceed the opposite signal on that channel by 18 dB for three consecutive samples. This catches a mono downmix, swapped channels and silence even if the browser reports a stereo codec. The tests use simulated capture devices and muted output.

For example, run `npm test -- groups --server /absolute/path/to/harmony`. A failed check stops the run with a nonzero exit status.

## Optional 41-account lobby check

Set `HARMONY_TEST_MAX_ROSTER=1` when running the lobby test to exercise the full invitation tree. This replaces the ordinary three-account lobby check for that run. Allow at least a minute because registration pauses at the server's normal 30-per-minute limit.

```sh
HARMONY_TEST_MAX_ROSTER=1 npm test -- lobby
```

```powershell
$env:HARMONY_TEST_MAX_ROSTER = '1'
try { npm test -- lobby } finally { Remove-Item Env:HARMONY_TEST_MAX_ROSTER }
```

The owner, a direct member and an onward guest each send 4,000 emoji (16,000 UTF-8 bytes) from a browser tab. A fourth tab runs Harmony’s key and message code for 38 independent API sessions. The test checks distinct envelopes, exact text and ordering for all 123 deliveries, including live WebSocket events in the three connected tabs.

## Isolation and limits

Each check starts a fresh server on a random `127.0.0.1` port. It creates synthetic accounts in separate browser contexts. Existing Harmony settings, data, invites and relay secrets are excluded. Invitation tests use a page-local clipboard stub. Voice tests supply synthetic audio and a canvas without capturing the microphone or desktop. Chrome exchanges real WebRTC streams locally. The RNNoise check measures signal flow and track selection. It does not rate speech quality.

The channel test uses five individual callers and an observer, then assembles rooms of four and two. It checks the displayed 20-seat limit. A full 20-person load test, public TURN routing, waiting 24 hours for expiry and a full 16 GiB file transfer are outside this suite.

The server database, profiles, downloads and test images live in a unique system temporary directory outside the source tree. Keep more than 2 GiB free on that volume for the server's space guard. The runner cleans up after each check. If a browser check fails, it prints the path to a separate temporary folder containing diagnostic screenshots with password and invitation inputs masked. A forced interruption can leave temporary files behind.
