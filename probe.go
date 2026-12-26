package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// This explicit administrator command tests only a new synthetic file. No
// messages, account details, or existing files participate in the probe.
func probeStorage(ctx context.Context) (out error) {
	dst, err := configuredStore()
	if err != nil {
		return err
	}
	if dst == nil {
		return errors.New("set HARMONY_DRIVE_CREDENTIALS")
	}
	cfg, err := readDriveLimits()
	if err != nil {
		return err
	}
	limit, used, err := dst.Quota(ctx)
	if err != nil {
		return err
	}
	const size int64 = 9<<20 + 173
	if limit <= 0 || used < 0 || limit-used < cfg.headroom+size {
		return errors.New("the connected account has insufficient headroom")
	}
	fmt.Println("Drive access verified. The configured personal reserve fits.")
	folder, err := dst.Folder(ctx, "root", env("DRIVE_FOLDER", "Harmony Private Storage"))
	if err != nil {
		return err
	}
	if _, err = dst.Folder(ctx, folder, "Profiles"); err != nil {
		return err
	}
	parent, err := dst.Folder(ctx, folder, "Attachments")
	if err != nil {
		return err
	}
	src, err := os.CreateTemp("", "harmony-probe-*")
	if err != nil {
		return err
	}
	defer os.Remove(src.Name())
	hash := sha256.New()
	_, err = io.CopyN(io.MultiWriter(hash, src), rand.Reader, size)
	closeErr := src.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	target, err := dst.GenerateID(ctx)
	if err != nil {
		return err
	}
	defer func() {
		reset, stop := context.WithTimeout(context.Background(), time.Minute)
		defer stop()
		if err := dst.Delete(reset, target); err != nil {
			out = errors.Join(out, errors.New("probe object cleanup failed"))
		} else {
			fmt.Println("Probe object removed.")
		}
	}()
	digest, err := dst.Put(ctx, target, parent, "check-"+id()+".bin", src.Name(), size)
	if err != nil {
		return err
	}
	if digest != hex.EncodeToString(hash.Sum(nil)) {
		return errors.New("probe checksum failure")
	}
	hash.Reset()
	for _, bounds := range [][2]int64{{0, 4 << 20}, {4 << 20, size - 4<<20}} {
		body, err := dst.Get(ctx, target, bounds[0], bounds[1])
		if err != nil {
			return err
		}
		n, err := io.Copy(hash, body)
		closeErr := body.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if n != bounds[1] {
			return io.ErrUnexpectedEOF
		}
	}
	if digest != hex.EncodeToString(hash.Sum(nil)) {
		return errors.New("probe download differs")
	}
	fmt.Println("Resumable upload, metadata, range reads and SHA-256 verified.")
	return nil
}
