package archtest

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The documentation names files and packages of this repository, and a name
// that outlives what it named sends the reader to something that is not there.
// docs/specs/testing.md once described a harness in internal/testutil long after
// that package was dropped, and nothing noticed: no test reads prose.

// repoPath matches a path that starts at one of the repository's top-level
// directories. It must not follow a letter, a dot or a slash, so a URL such as
// platform.claude.com/docs/en/… is not taken for this repository's docs/.
var repoPath = regexp.MustCompile(`(^|[^A-Za-z0-9_./-])((?:cmd|internal|scripts|docs|testdata|templates|plugin|\.github)/[A-Za-z0-9_./-]*)`)

// notOurs are documents that name other people's repositories on purpose.
var notOurs = map[string]bool{
	// Sources from other projects, quoted with their own layouts.
	"docs/ideas.md": true,
}

// missingPaths returns, sorted, one line per repository path a document names
// that does not exist under root.
//
// A path cut short by a placeholder, such as testdata/mutations/<name>.patch,
// is checked up to the placeholder: the directory still has to be there.
func missingPaths(root, doc, text string) []string {
	var out []string
	for n, line := range strings.Split(text, "\n") {
		for _, m := range repoPath.FindAllStringSubmatch(line, -1) {
			path := strings.TrimRight(m[2], ".")
			if path == "" {
				continue
			}
			if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(path))); err != nil {
				out = append(out, fmt.Sprintf("%s:%d names %s, which does not exist", doc, n+1, path))
			}
		}
	}
	sort.Strings(out)
	return out
}

// documents are README.md and every Markdown file under docs/, as paths
// relative to root.
func documents(t *testing.T, root string) []string {
	t.Helper()
	docs := []string{"README.md"}
	err := filepath.WalkDir(filepath.Join(root, "docs"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(path) != ".md" {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		docs = append(docs, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatalf("listing docs: %v", err)
	}
	return docs
}

func TestMissingPaths(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"internal/store", "testdata/mutations", "docs/specs"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "docs/specs/testing.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		text string
		want []string
	}{
		{name: "a package that exists", text: "`internal/store` keeps the files."},
		{name: "a file that exists, at the end of a sentence", text: "See docs/specs/testing.md."},
		{name: "a directory with its slash", text: "under `internal/store/`"},
		{name: "a placeholder is checked up to it", text: "`testdata/mutations/<name>.patch`"},
		{name: "a link target with an anchor", text: "[x](docs/specs/testing.md#harness)"},
		{name: "a URL is not this repository", text: "<https://platform.claude.com/docs/en/test>"},
		{name: "a module path is not this repository", text: "github.com/modelcontextprotocol/go-sdk/internal/x"},
		{
			name: "a package that is gone",
			text: "The harness lives in `internal/testutil`.",
			want: []string{"d.md:1 names internal/testutil, which does not exist"},
		},
		{
			name: "a placeholder under a directory that is gone",
			text: "\n`testdata/controls/<name>.patch`",
			want: []string{"d.md:2 names testdata/controls/, which does not exist"},
		},
		{
			name: "every finding, sorted",
			text: "`scripts/run.sh` and `cmd/other`",
			want: []string{
				"d.md:1 names cmd/other, which does not exist",
				"d.md:1 names scripts/run.sh, which does not exist",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := missingPaths(root, "d.md", c.text)
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("missingPaths:\n got: %q\nwant: %q", got, c.want)
			}
		})
	}
}

// TestDocumentedPathsExist checks every path the documentation names against
// the repository.
func TestDocumentedPathsExist(t *testing.T) {
	root := moduleRoot(t)
	docs := documents(t, root)
	// Guard against a vacuous pass: the spec this test is described in must be
	// among those read, or the walk was not looking at the repository.
	checked := false
	for _, doc := range docs {
		if doc == "docs/specs/testing.md" {
			checked = true
		}
		if notOurs[doc] {
			continue
		}
		text, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(doc)))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range missingPaths(root, doc, string(text)) {
			t.Error(m + ": fix the document, or name what replaced it")
		}
	}
	if !checked {
		t.Fatal("docs/specs/testing.md was not among the documents read")
	}
}
