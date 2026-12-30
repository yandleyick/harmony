package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const serverHelp = `Harmony server ` + version + `

Start without arguments to serve the browser app at http://127.0.0.1:9394.
Run it from the same directory each time or set HARMONY_DATA to an absolute path.
Use the private link in data/owner-link.txt once to create the owner account.

  --version           Print the server version and exit
  --help              Show this help
  invite-status       Summarize invitation slots on a stopped server
  migration-check     Check a stopped database and local originals
  member-admin        Inspect, grant or remove a moderator role on a stopped server
  member-visibility   Inspect or set owner-only access on a stopped server
  drive-test          Write, verify and delete a test object in configured Drive
  backups             List local encrypted database snapshots
  restore             Recover a verified snapshot into a new directory

See README.md for setup, docs/server.md for offline commands and deploy/README.md
for internet hosting with HTTPS and authenticated call relaying.
`

func storageCommand(args []string) error {
	if len(args) > 0 && args[0] == "member-admin" {
		return adminCommand(args[1:], os.Stdin, os.Stdout)
	}
	if len(args) > 0 && args[0] == "member-visibility" {
		return visibilityCommand(args[1:], os.Stdin, os.Stdout)
	}
	if len(args) > 0 && args[0] == "invite-status" {
		return inviteSummary(args[1:], os.Stdout)
	}
	if len(args) > 0 && args[0] == "migration-check" {
		return migrationCheck(args[1:], os.Stdout)
	}
	if len(args) < 1 {
		return errors.New("missing command, see --help")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Hour)
	defer cancel()
	if args[0] == "drive-test" && len(args) == 1 {
		return probeStorage(ctx)
	}
	if args[0] != "backups" && args[0] != "restore" {
		return errors.New("unknown command or incorrect arguments, see --help")
	}
	folder := env("BACKUP_DIR", "")
	if _, err := os.Lstat(folder); err != nil {
		return errors.New("set HARMONY_BACKUP_DIR to the snapshot directory")
	}
	dst, err := openBackupStorage(folder)
	if err != nil {
		return err
	}
	objects, _, err := backupInventory(ctx, dst, folder)
	if err != nil {
		return err
	}
	if args[0] == "backups" {
		for _, o := range objects {
			fmt.Printf("%s  %s  %d bytes\n", o.SHA256, o.ID, o.Size)
		}
		return nil
	}
	params := flag.NewFlagSet("restore", flag.ContinueOnError)
	params.SetOutput(io.Discard)
	key := params.String("identity", "", "private age identity")
	dest := params.String("dest", "", "new directory")
	snap := params.String("id", "", "local snapshot filename")
	checksum := params.String("sha256", "", "trusted SHA-256")
	originals := params.String("files", "", "encrypted local originals")
	salvage := params.Bool("salvage", false, "exclude messages and profiles with missing attachments")
	if err = params.Parse(args[1:]); err != nil || params.NArg() != 0 || *key == "" || *dest == "" || *snap == "" || !backupHash(*checksum) {
		return errors.New("restore -id FILENAME -sha256 HEX -dest NEW_DIR -identity KEY_FILE [-files ORIGINALS_DIR] [-salvage]")
	}
	for _, o := range objects {
		if o.ID != *snap || o.SHA256 != *checksum {
			continue
		}
		source, err := configuredStore()
		if err != nil {
			return err
		}
		restore := restoreDrive
		if *salvage {
			restore = restoreDriveSalvage
		}
		var dirs []string
		if *originals != "" {
			dirs = append(dirs, *originals)
		}
		if err = restore(ctx, filepath.Join(folder, *snap), *dest, env("BACKUP_AGE", "age"), *key, source, dirs...); err != nil {
			return err
		}
		fmt.Println("Recovered into a new directory. Review memberships and protect the database before serving.")
		return nil
	}
	return errors.New("snapshot ID or trusted checksum did not match")
}
