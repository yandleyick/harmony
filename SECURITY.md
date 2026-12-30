# Privacy and security

Harmony is designed for small groups whose members trust their server operator. Private installations require individual invitations by default. On an open server anyone can register until the account limit is reached. Other members can see your profile and receive new lobby posts. Public registration has no identity checks. A display name alone is not proof of identity. It has **not had an independent security audit**. A password reset cannot recover a lost encryption key. Use a long, unique passphrase and keep it safe.

## Using more than one server

Each server supplies the web code that handles sign-in and encryption. Verify the address with the operator before entering a password. In the Windows app, use **Servers → Show full address** and choose a different password for each server. Display names are local labels anyone can choose. Only add servers you trust.

Harmony Desktop stores the server names, addresses and current selection in a local file. The list excludes invitation fragments. Each server has a separate WebView2 data folder for its cookies, permissions, cached files and settings. Protect your Windows account and those folders. **Remove from list** only removes a shortcut. Sign out on that server first if you want to end its session.

## What is protected

| Content | How Harmony handles it |
| --- | --- |
| Direct messages and call setup | The client uses authenticated NaCl boxes for messages and peer connection details. Users can compare safety numbers. |
| Groups and lobby | Each group message has a separate encrypted copy for each active member. Each lobby post uses a fresh key wrapped for each current recipient. New members receive no keys for earlier lobby posts. |
| Files and profiles | The browser encrypts the original in chunks. It encrypts filenames, previews and file keys before upload. People who can view a profile can receive its full original, including metadata outside a crop. |
| Calls and screen shares | Each participant pair has its own encrypted [WebRTC media connection](https://www.rfc-editor.org/rfc/rfc8827.html). A TURN relay forwards that media. |
| Search | The unlocked tab searches decrypted history locally. A server can observe requests for history. |
| Account keys | The client generates a long-lived key pair. It stores a password-encrypted key backup on the server. Sign-in uses a separate derivation and a server-side bcrypt verifier. |

The client uses [TweetNaCl.js](https://github.com/dchest/tweetnacl-js) and Web Crypto. The two password derivations use PBKDF2-HMAC-SHA256 with 600,000 iterations and separate salts. See [key handling](https://github.com/yandleyick/harmony/blob/v1.3.0/web/privacy.js), [group messages](https://github.com/yandleyick/harmony/blob/v1.3.0/web/group-messages.js) and [lobby messages](https://github.com/yandleyick/harmony/blob/v1.3.0/web/community-messages.js).

## Where trust is required

- **The operator supplies the client.** A compromised server could change the JavaScript delivered to browsers, installed web apps and the WebView2 client. An unlocked device or a browser extension can also access plaintext.
- **Verify the first key.** Your browser remembers the first public key it sees for a contact. Compare safety numbers over an independent trusted channel, especially on new devices or after clearing site data. A later mismatch blocks messages and calls.
- **Stored messages lack forward secrecy.** There is no message ratchet. A compromised account key can expose previous conversations. Recipients can save or forward anything they receive.
- **Shared messages remain shared.** Blocking a person hides their posts from you. They still receive your posts in common groups and the lobby. Moderation and blocking state is stored on the server. Banning cannot erase copies or revoke keys that were already delivered. See [moderation and blocking](docs/0.4.md).
- **Metadata remains visible.** Operators can observe addresses, account identifiers, display names, public keys, invitation relationships, conversation participants, room rosters, the presenter, timing and encrypted sizes. Members see the directory, presence and shared voice rosters according to their access.
- **Direct calls can reveal IP addresses to other participants.** The [internet configuration](deploy/README.md) sets relay-only transport. The relay can see endpoints and traffic volumes. Revoking an account does not recall saved copies. Issued relay credentials can remain valid for up to 12 hours.
- **Optional storage is a separate trust decision.** Drive can see folder names, object IDs, encrypted sizes, timing and ciphertext digests. It is disabled by default. Database backups require separate protection and matching media originals.

## Operator checklist

1. Keep the one-time owner link, credentials, databases, logs, volume contents, snapshots and relay secrets private. Use a dedicated account and an access-controlled data folder. Keep secrets outside the checkout and web directory.
2. For internet deployments, use a dedicated HTTPS origin with a trusted reverse proxy. Follow the [hosting guide](deploy/README.md). Do not forward the local HTTP port. Verify that real calls use the intended relay.
3. Use a stable address and check the server name before signing in. Keep the server, browser and proxy up to date. Back up a stopped installation and rehearse recovery in isolation.
4. Review membership before reopening a restored database. Old copies may contain active sessions, revoked users and material later deleted.

## Reporting a concern

Use **Security → Report a vulnerability** on [GitHub](https://github.com/yandleyick/harmony/security) if it is available. Otherwise open a public issue asking for a private contact channel without disclosing technical details. Share only a minimal reproduction using disposable accounts. Never include real messages, invitation links, passwords, keys, account databases or raw logs in an issue.
