//go:build unix

package integration

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The mode kept is the mode the file had, whatever the umask: a strict umask
// used to narrow a 0644 config to 0600 on the first edit, and a loose one would
// widen a new file's.
func TestTheModeKeptIsNotTheUmasks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	put(t, path, "model = \"o3\"\n")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	if _, err := AddCodex(path, mnemo); err != nil {
		t.Fatal(err)
	}
	if mode := modeOf(t, path); mode != 0o644 {
		t.Errorf("the file is now %o, want the 644 it had", mode)
	}
}
