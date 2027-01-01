# Harmony Drive client

The package uses the Go standard library. It accepts an existing, dedicated [OAuth offline grant](https://developers.google.com/identity/protocols/oauth2/web-server#offline) for the single [Drive file scope](https://developers.google.com/workspace/drive/api/guides/api-specific-auth). It rejects access tokens whose returned scope is missing or broader. Only the access token is cached in memory.

Keep the credentials outside Harmony's data, source and backup directories. `Load` reads a regular JSON file with three string fields, `client_id`, `client_secret` and `refresh_token`. On Unix use mode `0600` or `0400`. On Windows restrict the ACL to the service identity. Never send the file or a resumable session URL to a browser.

The default transport connects directly over HTTPS without environment proxies or redirects. To use isolated egress, call `client.UnixSockets(absoluteDirectory)` immediately after `Load` or `New` and check the error before first use. The sockets `oauth2.googleapis.com.sock` and `www.googleapis.com.sock` must forward raw TCP to the corresponding hostname on port 443. Go still verifies the TLS certificate against the original hostname. Socket failures have no direct network fallback.

## Object lifecycle

1. Use `Folder(ctx, "", name)` once for a private folder in My Drive. Use the returned ID as the parent for a nested folder or for `Put` and `List`. Folder creation is serialized per client. Use one writer for provisioning. Existing IDs work after a process restart.
2. Generate an ID with `GenerateID` and persist it before uploading. Drive supports retries with [pre-generated IDs](https://developers.google.com/workspace/drive/api/guides/create-file). Provide an opaque object name and an immutable, already encrypted regular file. Names, folder layout, sizes, timestamps and ciphertext hashes are visible to the storage provider.
3. `Put` reads the source once to hash it and streams it in 8 MiB blocks using [resumable uploads](https://developers.google.com/workspace/drive/api/guides/manage-uploads). An interrupted request probes the server cursor. A restarted process starts a new session with the same ID or verifies a previously committed file. A conflict alone never counts as success.
4. `List` returns direct private blobs from a single folder. `Stat` compares Drive's SHA-256 with the private creation marker. Keep the independently recorded checksum and authenticate decrypted content in the caller. `Get` requires a positive exact range. Keep the context alive while reading and close the stream. A truncated stream returns an error. Retry the remaining range with a fresh call.
5. `Delete` permanently removes a private marked object by ID. It refuses folders, foreign objects, shared or trashed items and mismatched digests. Drive can also return a 404 when access is lost. The client treats 404 as an absent object for cleanup. `Quota` returns the [account-wide total usage](https://developers.google.com/workspace/drive/api/reference/rest/v3/about) and uses zero for an omitted unlimited quota.

## Test recovery locally

From the Harmony source directory, run `go test ./driveapi` for the full package. To check the two recovery paths after a dropped response or an expired upload session, run the following with the [Go version used by Harmony](../go.mod).

```sh
go test ./driveapi -run 'TestUploadResumeLostResponseAndIdempotency|TestRestartExpiredSessionAndVerifyConflict' -count=1 -v
```

The [upload tests](upload_test.go) use synthetic objects and a loopback server. They require no Google account. The [object tests](objects_test.go) cover exact byte ranges and partial listings. For a server backup or restore, follow the [operator guide](../drive_backup.md).
