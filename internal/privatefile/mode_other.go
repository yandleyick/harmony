//go:build !linux

package privatefile

import "os"

func protectedCredential(*os.File, os.FileInfo) bool { return false }
