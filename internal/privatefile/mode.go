// Package privatefile checks credential file access, after the caller verifies
// a regular file was opened without following a final symbolic link.
package privatefile

import (
	"os"
	"runtime"
)

func Allowed(f *os.File, info os.FileInfo) bool {
	if info == nil || !info.Mode().IsRegular() {
		return false
	}
	mode := info.Mode().Perm()
	return runtime.GOOS == "windows" || mode == 0400 || mode == 0600 ||
		(mode == 0440 && protectedCredential(f, info))
}
