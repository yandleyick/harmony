# Verify Harmony Server 1.3.0

These files cover the six [Harmony 0.4 Beta server downloads](https://yandleyick.com/harmony/#server-downloads) issued on December 30, 2026. Keep your archive's original name. The two current Windows filenames end in `-signed.zip`. The original Linux and macOS files are unchanged.

## Match the archive to your system

| Server | Intel or AMD x64 | ARM64 |
| --- | --- | --- |
| Linux | `harmony-1.3.0-linux-amd64.tar.gz` | `harmony-1.3.0-linux-arm64.tar.gz` |
| Windows | `harmony-1.3.0-windows-amd64-signed.zip` | `harmony-1.3.0-windows-arm64-signed.zip` |
| macOS | `harmony-1.3.0-macos-amd64.tar.gz` | `harmony-1.3.0-macos-arm64.tar.gz` |

Use the ARM64 column for Apple silicon. The [signed list](SHA256SUMS.txt) names every archive accepted by [the verifier](verify.mjs). For Harmony Desktop 1.7.1, use the [Windows launcher checks](../../windows/README.md#check-your-download).

## Verify one download

1. Download the [verification ZIP](https://yandleyick.com/harmony-releases/v1.3.0-signed/Harmony-1.3.0-verification.zip) and extract it. You can also use this folder from [the source repository](https://github.com/yandleyick/harmony/tree/main/verification/v1.3.0).
2. Compare the public key fingerprint against a trusted copy. The fingerprint is the SHA-256 of the DER-encoded SubjectPublicKeyInfo.
3. Open a terminal in the folder containing `verify.mjs`. With Node.js 18 or later, run the command below. Replace the example path with your downloaded archive. You can supply multiple paths.

```sh
node verify.mjs "../harmony-1.3.0-windows-amd64-signed.zip"
```

The script checks the release key, signed checksum list, archive signature and SHA-256 locally. It never runs the downloaded server or contacts a service. If a check fails, leave the archive closed and check the source and filename.

**Public key fingerprint**

```text
51119d65f1e568a27ff397e702a79217d6c74cebb35dd133e78e822451cd32bf
```

## Verify independently with OpenSSL

This example uses Linux x64. Run it from this directory with the archive one folder above it. The first command should display the fingerprint above. Both signature checks should print `Verified OK`. Compare the last digest with the matching line of the verified checksum list.

```sh
openssl pkey -pubin -in harmony-release-public.pem -outform DER | openssl dgst -sha256
openssl dgst -sha256 -verify harmony-release-public.pem -signature SHA256SUMS.txt.sig SHA256SUMS.txt
openssl dgst -sha256 -verify harmony-release-public.pem -signature harmony-1.3.0-linux-amd64.tar.gz.sig ../harmony-1.3.0-linux-amd64.tar.gz
openssl dgst -sha256 ../harmony-1.3.0-linux-amd64.tar.gz
```

## What is signed

- Each archive and the exact bytes of `SHA256SUMS.txt` have a separate ECDSA P-256 signature with SHA-256, encoded as DER. The release key is controlled by Harmony's publisher. A trusted copy of the key or fingerprint is needed to authenticate the downloads.
- Each `.sig.tsr` is a DigiCert RFC 3161 timestamp response covering the bytes of its corresponding `.sig`. The publisher verified the timestamp chains on Windows. To check a receipt independently, supply your own trusted CA bundle to OpenSSL, for example `openssl ts -verify -data SHA256SUMS.txt.sig -in SHA256SUMS.txt.sig.tsr -CAfile trusted-roots.pem`. Add intermediate certificates with `-untrusted` if your trust environment requires them. The Node script checks archive signatures separately from timestamp trust.
- Windows also verifies the signature of `harmony-server.exe` inside each signed ZIP. Check **Properties → Digital Signatures** for a valid signature from **Julian McLendon** with a Microsoft timestamp. These are server executables. The Windows desktop client remains a separate download.
- The macOS archives have Harmony release signatures. Apple Developer ID signing and notarization are pending. Keep Gatekeeper enabled.
- The original [v1.3.0 source](https://github.com/yandleyick/harmony/tree/v1.3.0) reproduces the server binaries before publisher signing. Repacking Windows changed only the executable inside each ZIP. The bundled source-era README describes the original archives.
- See [the scan report](scan.txt) for the final archive hashes and publisher checks. A signature confirms the signed bytes. Antivirus results cannot guarantee safety.
