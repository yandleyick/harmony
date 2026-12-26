package privatefile

import (
	"os"
	"runtime"
	"testing"
)

func TestAllowedRegularFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CREDENTIALS_DIRECTORY", dir) // Naming a directory does not make it a protected mount.
	f, err := os.CreateTemp(dir, "mock")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if Allowed(nil, nil) || Allowed(f, d) {
		t.Fatal("accepted missing or non-regular metadata")
	}
	for _, mode := range []os.FileMode{0600, 0400, 0440, 0640, 0644, 0666} {
		if err := f.Chmod(mode); err != nil {
			t.Fatal(err)
		}
		info, err := f.Stat()
		if err != nil {
			t.Fatal(err)
		}
		// Windows file mode bits cannot describe its ACLs.
		want := runtime.GOOS == "windows" || mode == 0600 || mode == 0400
		if Allowed(f, info) != want {
			t.Errorf("mode %04o outside systemd: want allowed=%v", mode, want)
		}
	}
}
