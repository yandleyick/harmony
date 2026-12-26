package main

import (
	"encoding/json"
	"errors"
	"io"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Counts only. The CLI never reads credentials, upgrades the DB, creates
// links or emits identifiers. Pending includes all issuers, expired counts
// unpruned expired records without deleting them.
func inviteSummary(args []string, output io.Writer) error {
	db, _, _, err := openInspection("invite-status", args)
	if err != nil {
		return err
	}
	defer db.Close()
	var summary struct {
		Accounts       int   `json:"accounts"`
		Owners         int   `json:"owners"`
		Revoked        int   `json:"revoked"`
		Direct         int   `json:"direct"`
		SecondHop      int   `json:"secondHop"`
		Legacy         int   `json:"legacy"`
		PublicMembers  *int  `json:"publicMembers,omitempty"`
		PublicPaused   *bool `json:"publicPaused,omitempty"`
		OwnerLimit     int   `json:"ownerLimit"`
		OwnerAccepted  int   `json:"ownerAccepted"`
		OwnerPending   int   `json:"ownerPending"`
		OwnerRemaining int   `json:"ownerRemaining"`
		Pending        int   `json:"pending"`
		Expired        int   `json:"expired"`
	}
	err = db.View(func(tx *bolt.Tx) error {
		if tx.Bucket([]byte(accounts)) == nil || tx.Bucket([]byte(invites)) == nil {
			return invalidInviteHistory
		}
		book, err := readInviteBook(tx)
		if err != nil {
			return err
		}
		summary.Accounts, summary.Revoked, summary.Legacy = len(book.members), book.revoked, book.legacy
		summary.Direct, summary.SecondHop = book.direct, book.second
		if book.enrollment != "" {
			paused := book.enrollment == enrollmentPaused
			summary.PublicMembers, summary.PublicPaused = &book.publicMembers, &paused
		}
		if book.owner != "" {
			summary.Owners = 1
			summary.OwnerLimit = book.limit(book.owner)
			summary.OwnerAccepted = book.members[book.owner].accepted
		}
		now := time.Now().Unix()
		return tx.Bucket([]byte(invites)).ForEach(func(k, v []byte) error {
			var rec session
			if json.Unmarshal(v, &rec) != nil || !backupHash(string(k)) || book.members[rec.UID] == nil {
				return invalidInviteHistory
			}
			if rec.Expires <= now {
				summary.Expired++
			} else {
				summary.Pending++
				if rec.UID == book.owner {
					summary.OwnerPending++
				}
			}
			return nil
		})
	})
	if err != nil {
		return invalidInviteHistory
	}
	summary.OwnerRemaining = max(0, summary.OwnerLimit-summary.OwnerAccepted-summary.OwnerPending)
	if json.NewEncoder(output).Encode(summary) != nil {
		return errors.New("cannot write invitation summary")
	}
	return nil
}
