package store

import (
	"os"
	"path/filepath"
	"strings"
)

// Head is the commit a store's HEAD points at, read from the files in .git, and
// the empty string when there is none.
//
// Without running git, because two callers are on hot paths: the save reminder
// runs before every edit in somebody's session, and the server answers it for a
// connected machine within the same budget. What it is used for is noticing that
// a save happened, so a value that is merely stable and changes when the history
// does is enough.
func Head(store string) string {
	git := filepath.Join(store, ".git")
	head, err := os.ReadFile(filepath.Join(git, "HEAD"))
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(head))
	ref, isSymbolic := strings.CutPrefix(line, "ref: ")
	if !isSymbolic {
		// Detached: HEAD is the commit itself.
		return line
	}
	if loose, err := os.ReadFile(filepath.Join(git, filepath.FromSlash(ref))); err == nil {
		return strings.TrimSpace(string(loose))
	}
	// A packed ref, which is what a freshly cloned store has.
	packed, err := os.ReadFile(filepath.Join(git, "packed-refs"))
	if err != nil {
		return ""
	}
	for _, packedLine := range strings.Split(string(packed), "\n") {
		fields := strings.Fields(packedLine)
		if len(fields) == 2 && fields[1] == ref {
			return fields[0]
		}
	}
	return ""
}
