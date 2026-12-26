//go:build linux || darwin || freebsd || dragonfly

package main

import (
	"errors"
	"math"
	"syscall"
)

func freeDiskBytes(dir string) (uint64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(dir, &stat); err != nil {
		return 0, err
	}
	if stat.Bavail <= 0 || stat.Bsize <= 0 {
		return 0, nil
	}
	if uint64(stat.Bavail) > math.MaxUint64/uint64(stat.Bsize) {
		return 0, syscall.EOVERFLOW
	}
	return uint64(stat.Bavail) * uint64(stat.Bsize), nil
}
func diskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
