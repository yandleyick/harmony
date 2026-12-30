# Encrypted Harmony database backups

Harmony can write an encrypted database snapshot to a **private local directory**. It never sends database backups to Google Drive. The snapshot holds accounts, password verifiers, password-protected key material, accepted invitation relationships, groups, encrypted messages, lobby posts, profiles, DM read positions and references to published files. An age identity opens the archive. It cannot recover forgotten account passwords or unlock chat contents by itself.

Snapshots exclude login sessions, unused invitation links, first-owner setup, live calls, voice channel rosters, unfinished uploads, temporary reservations and obsolete indexes. After a restore, everyone must sign in again. Issue replacement links from **Invite a friend** as needed.

**Check owner-only contacts before reopening a restored server.** New snapshots retain the visibility rule on each account. An older snapshot can predate that change, and an older executable can ignore it. Use a compatible build and [verify the saved permissions](docs/server.md#owner-only-contacts) on the stopped, isolated installation first.

**Protect the media separately.** The archive preserves encrypted profile previews but omits original attachments, avatars and banners. Keep corresponding copies of encrypted `files/*.bin` originals for local files and migrations in progress. Cloud-backed snapshots wait for verified transfers of published files and retain the storage folder identity plus each object's ID, size and SHA-256. A later deletion, replacement or migration can leave older snapshots without matching originals. Copy successful archives and the necessary originals to independent protected storage so losing the server does not destroy both copies.

## Configure

1. Install a compatible [age CLI](https://github.com/FiloSottile/age#installation) on the server and recovery machine. Generate a native identity on the **recovery machine** in a private directory. [age 1.4](https://github.com/FiloSottile/age/releases/tag/v1.4.0) defaults to a hybrid recipient. Use compatible versions at both ends.

   ```sh
   umask 077
   age-keygen -o /secure/harmony-age.key
   age-keygen -y /secure/harmony-age.key
   ```

2. Keep the identity file offline, separate from both the archives and the server. Copy only the public recipient printed by the second command to the service configuration. Keep the old identity as long as any backup encrypted to it is retained.

   ```ini
   HARMONY_BACKUP_DIR=/var/lib/harmony/backups
   HARMONY_BACKUP_RECIPIENT=REPLACE_WITH_THE_FULL_age1_PUBLIC_RECIPIENT
   HARMONY_BACKUP_AGE=/usr/bin/age
   HARMONY_BACKUP_MIB=256
   ```

   Use a dedicated writable absolute directory without symlinks, including its ancestors. Its parent must exist. Harmony creates the last directory with mode 0700. With systemd `DynamicUser=yes`, the state directory can appear as a symlink outside the service. Check the real path in each environment. For an offline CLI, use the verified physical directory such as `/var/lib/private/harmony/backups` if applicable. Use a private ACL on Windows. The age executable defaults to `age`. It runs only for backup and restore.

3. Finish owner setup. Registration wakes the backup worker immediately. The first snapshot requires an owner and, when Drive is configured, verified mappings for all published media. Another snapshot is due 24 hours after success. A transfer in progress or storage outage can defer an attempt. Backup failures retry hourly. Check **Settings → Attachment storage** as the owner or use `harmony backups` with the same backup directory. Preserve each exact filename and record its SHA-256 separately in a trusted location. Anyone with a public recipient can create an encrypted archive, so a digest supplied alongside an untrusted archive cannot establish who made it.

The server streams a consistent logical database export through age without a plaintext spool. It verifies the encrypted file before publishing it by rename, then retains one successful snapshot per UTC day for up to seven distinct days. The 256 MiB default budget includes other files and the new encrypted copy **before** rotation. After verifying the committed copy, Harmony keeps recent days that fit while reserving space where possible for another snapshot plus 25% growth (at least 16 MiB at the default budget). The free-space guard applies to the backup filesystem. An interrupted process may leave a `.pending-*.age` file that counts toward the limit. Investigate it with the service stopped. A failed write never prunes earlier copies.

Each lobby post adds its encrypted text and one encrypted key envelope per recipient to future snapshots. Check the last successful backup date and remaining space as history grows. If one snapshot exceeds half the usable budget, another of equal size cannot fit even with just the newest copy retained.

## Compatibility and membership

Public installations use `harmony-snapshot-v2` and preserve their public membership type and saved pause state. Claim the reserved owner account before a logical backup. Restore with this version or newer and configure `HARMONY_PUBLIC_LIMIT` explicitly when restarting. A zero or missing limit closes registrations. Restored members still count toward the cap. A restored database can start accepting accounts immediately if the saved state is open and a positive limit is configured.

Private snapshots use `harmony-snapshot-v1`. The current reader accepts older `harmony-snapshot-v1` archives. New snapshots carry the inviter's account ID on each new non-owner account and an optional section for encrypted lobby history. Use the current reader for these newer archives. An older reader may reject the lobby section or lose invitation relationships.

- **Accepted invitations.** The reader counts account records, including revoked accounts. The owner can invite 20 people. Each direct invitee can invite one person, whose account cannot send invitations. Older non-owner records with no known inviter use an owner slot and receive no invitation privileges. The reader rejects invalid relationships instead of granting new privileges.
- **Pending invitations.** A logical restore starts with no outstanding links. A complete copy of the original `harmony.db` can retain unexpired links and login sessions. Treat a raw database copy as sensitive and use the appropriate recovery method for the intended access policy.
- **Lobby history.** The archive preserves each post's original recipients and ordering. A member can read a restored post only if it originally included an encrypted key for that account. An archive created before the lobby existed starts with an empty lobby. The five voice channels start empty on every server restart.

## Restore on an isolated recovery machine

Keep the live data intact. Use the matching Harmony release. Set `HARMONY_BACKUP_DIR` to the private folder containing the original archive and set `HARMONY_BACKUP_AGE` if needed. For cloud-backed files supply `HARMONY_DRIVE_CREDENTIALS` and, when applicable, `HARMONY_DRIVE_SOCKETS` through the protected environment. Restoration queries remote file metadata without modifying objects. A complete offline set of originals also works.

```sh
harmony backups
harmony restore -id "$ARCHIVE_FILENAME" -sha256 "$TRUSTED_SHA256" \
  -dest /recovery/new-data -identity /secure/harmony-age.key \
  -files /recovery/old-files
```

The destination must **not exist**. Its parent must exist. Allow enough free space for the rebuilt database and any copied originals. The archive budget applies to the encrypted metadata itself. Remote media can total many terabytes without being downloaded during restore. Omit `-files` if every required file has a verified cloud reference. A restored database with remote links remains bound to the original Drive folder. A complete local-only restore drops that binding. Local originals must use their original opaque filenames. Harmony checks sizes and any recorded cloud hashes. Local-only files rely on the client's additional per-chunk authentication when opened.

By default a missing original stops the restore. Only if you accept data loss, repeat with `-salvage` and a fresh destination. This drops each affected file message including its caption, and the entire profile if either media slot is missing. Check the logged counts. Omitting both sources can drop all media. A network failure, mismatched object hash, wrong size or failed archive authentication still stops the restore.

### Verify before reconnecting

Run both commands against the restored directory before starting the service. They open the existing database read-only and print aggregate JSON. The same commands work on a consistent snapshot of an installation or a stopped service's data directory.

```sh
harmony migration-check -data /recovery/new-data
harmony invite-status -data /recovery/new-data
```

Check for a successful exit and `ready: true` from the first command. Compare `accounts`, `groups`, `messages`, `lobbyMessages` and file counts to the expected snapshot. This check inspects the database and required local lengths. It cannot confirm remote access, verify file contents or decrypt history. When `requiresDrive` is true, confirm access to the original storage account and objects separately.

The second command reports invitation totals without printing member names, IDs or links. For a logical restore, expect `owners` to equal 1 and both `pending` and `ownerPending` to equal 0. Check `ownerAccepted`, `ownerRemaining`, `direct`, `secondHop`, `legacy` and `revoked` against the membership at the time of the snapshot.

**Review membership before reconnecting.** Restoring an older snapshot can reinstate removed accounts, older keys and deleted content. It also loses later registrations and invitation use. Restrict access to the owner during review, reapply revocations and verify groups, lobby history, attachments and profiles. Rebuild the service with the intended storage configuration and use the recovered data directory only after a successful restore. Rehearse recovery periodically with a disposable destination.

## Policy data

Server 1.3.0 writes v3 snapshots with roles, moderation settings, contact blocks and group message audiences. Restore with a compatible build. Existing v1 and v2 backups remain readable. See [upgrade guidance](docs/0.4.md).
