package main

import (
	"net/http"

	bolt "go.etcd.io/bbolt"
)

// Public enrollment is a property of the installation, selected when it
// creates its first bucket. The environment can close it but cannot turn a
// private database into a public one. No signup grants invitation rights.
const (
	maxPublicMembers = 40
	enrollmentKey    = "publicEnrollment"
	enrollmentOpen   = "open"
	enrollmentPaused = "paused"
)

type enrollmentStatus struct {
	Limit     int  `json:"limit"`
	Remaining int  `json:"remaining"`
	Paused    bool `json:"paused"`
}

func (s *server) enrollmentStatus(book *inviteBook) *enrollmentStatus {
	if book.enrollment == "" {
		return nil
	}
	return &enrollmentStatus{
		Limit: s.publicLimit, Remaining: max(0, s.publicLimit-book.publicMembers),
		Paused: s.publicLimit == 0 || book.enrollment == enrollmentPaused,
	}
}

// The unauthenticated setup endpoint exposes just the aggregate and public
// sign-in parameters. Member views receive the aggregate only for the owner.
func (s *server) readEnrollment(tx *bolt.Tx, viewer string) (*enrollmentStatus, error) {
	if tx.Bucket([]byte(meta)).Get([]byte(enrollmentKey)) == nil {
		return nil, nil
	}
	book, err := readInviteBook(tx)
	if err != nil || (viewer != "" && viewer != book.owner) {
		return nil, err
	}
	return s.enrollmentStatus(book), nil
}

func (s *server) setEnrollment(w http.ResponseWriter, r *http.Request, who identity) error {
	var change struct {
		Paused *bool `json:"paused"`
	}
	if err := decodeBounded(w, r, &change, 128); err != nil {
		return err
	}
	if change.Paused == nil {
		return problem(400, "Specify whether to pause registration.")
	}
	var status *enrollmentStatus
	err := s.updateAs(who, func(tx *bolt.Tx) error {
		book, err := readInviteBook(tx)
		if err != nil {
			return err
		}
		if who.UID != book.owner || book.enrollment == "" || s.publicLimit == 0 {
			return problem(403, "This account cannot change registration.")
		}
		book.enrollment = enrollmentOpen
		if *change.Paused {
			book.enrollment = enrollmentPaused
		}
		status = s.enrollmentStatus(book)
		return tx.Bucket([]byte(meta)).Put([]byte(enrollmentKey), []byte(book.enrollment))
	})
	if err != nil {
		return err
	}
	s.notifyInvites(who.UID)
	return respond(w, status)
}

// A public signup never uses an invite and can never yield the owner grant.
// Check the count inside the same write transaction as the new account.
// Revoking a member keeps the account record, permanently using its slot.
type registrationGrant struct {
	owner     bool
	invitedBy string
	notify    string
}

func (s *server) registrationGrant(tx *bolt.Tx, public bool, key string) (registrationGrant, error) {
	if !public {
		issuer, err := checkInvite(tx, key)
		if err != nil {
			return registrationGrant{}, err
		}
		return registrationGrant{owner: issuer == "", invitedBy: issuer, notify: issuer}, nil
	}
	book, err := readInviteBook(tx)
	if err != nil {
		return registrationGrant{}, err
	}
	status := s.enrollmentStatus(book)
	if status == nil || status.Paused {
		return registrationGrant{}, problem(403, "Public registration is closed.")
	}
	if status.Remaining == 0 {
		return registrationGrant{}, problem(409, "This server has no registration slots left.")
	}
	return registrationGrant{notify: book.owner}, nil
}
