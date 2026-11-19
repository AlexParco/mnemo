package memory

import (
	"path/filepath"
	"regexp"
)

// The store's layout. Every path is derived from the store directory, so nothing
// in this package needs to know where that directory comes from.

var kebab = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// IsKebab reports whether a value may be used as a slug or a memory id. Every
// value that reaches a path is checked with it first, reads included: a slug
// with a slash or a pair of dots would otherwise walk out of the store, and over
// the server that is the server's own disk.
func IsKebab(s string) bool { return kebab.MatchString(s) }

func ProjectsDir(store string) string { return filepath.Join(store, "projects") }

func ProjectDir(store, slug string) string { return filepath.Join(store, "projects", slug) }

func IndexPath(store, slug string) string {
	return filepath.Join(store, "projects", slug, "INDEX.md")
}

func PendingPath(store, slug string) string {
	return filepath.Join(store, "projects", slug, "pending.md")
}

func MemoriesDir(store string) string { return filepath.Join(store, "memories") }

func MemoryPath(store, id string) string {
	return filepath.Join(store, "memories", id+".md")
}

func SharedDir(store string) string { return filepath.Join(store, "shared") }
