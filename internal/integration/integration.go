// Package integration registers mnemo in the tools that run it: Claude Code,
// Codex and opencode.
//
// All three come down to editing a file somebody else owns. That shapes
// everything here: the edit is marked so it can be found again, a copy of the
// file is kept before each change, the write is atomic, and an entry mnemo
// did not write is never touched — it is reported, and the user decides.
package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Outcome is what happened to one tool.
type Outcome string

const (
	Added   Outcome = "added"
	Current Outcome = "already up to date"
	Removed Outcome = "removed"
	Nothing Outcome = "nothing to remove"
	Skipped Outcome = "skipped (not found)"
	Refused Outcome = "refused"
)

// Result is one line of output.
type Result struct {
	Tool    string
	Outcome Outcome
	// Detail says where the file is, or why it was refused.
	Detail string
	// Advice is what the user has to do by hand, when anything is.
	Advice string
}

func (r Result) String() string {
	line := fmt.Sprintf("%-10s %s", r.Tool, r.Outcome)
	if r.Detail != "" {
		line += ": " + r.Detail
	}
	if r.Advice != "" {
		line += "\n  " + strings.ReplaceAll(r.Advice, "\n", "\n  ")
	}
	return line
}

// Names are the tools, in the order they are reported.
var Names = []string{"claude", "codex", "opencode"}

// Executables are what has to be on the PATH for a tool to count as installed.
var executables = map[string]string{"claude": "claude", "codex": "codex", "opencode": "opencode"}

// Executable is what has to be on the PATH for a tool to count as installed.
func Executable(tool string) string { return executables[tool] }

// Installed reports whether a tool is on this machine.
func Installed(tool string) bool {
	_, err := exec.LookPath(executables[tool])
	return err == nil
}

// MnemoPath is the mnemo the entries point at.
//
// Codex and opencode get an absolute path, because a tool started from a desktop
// launcher may not have ~/.local/bin on its PATH. Symbolic links are left
// unresolved on purpose: a package manager's versioned directory would break the
// path at the next upgrade.
func MnemoPath() (string, error) {
	running, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("finding this executable: %w", err)
	}
	onPath, err := exec.LookPath("mnemo")
	if err != nil {
		return running, nil
	}
	// Prefer the name on the PATH when it is this same file, so an entry keeps
	// working after an update that replaces the binary in place.
	if same, err := sameFile(onPath, running); err == nil && same {
		return onPath, nil
	}
	return running, nil
}

func sameFile(a, b string) (bool, error) {
	left, err := os.Stat(a)
	if err != nil {
		return false, err
	}
	right, err := os.Stat(b)
	if err != nil {
		return false, err
	}
	return os.SameFile(left, right), nil
}

// OnPath reports whether `mnemo` can be found by name, which is what the Claude
// Code plugin relies on: a plugin cannot know an absolute path.
func OnPath() bool {
	_, err := exec.LookPath("mnemo")
	return err == nil
}

// backupSuffix marks the copy kept before mnemo changes someone's file.
const backupSuffix = ".mnemo-backup"

// replace changes a file somebody else owns: the copy first, then the write.
func replace(path string, content []byte) error {
	if err := backup(path); err != nil {
		return err
	}
	if err := write(path, content); err != nil {
		return err
	}
	return stamp(path)
}

// backup keeps a copy of the file as the person last left it.
//
// The copy is refreshed before each change, because a snapshot from the first
// run has lost every change the person made since. Except when the file is still
// exactly what mnemo last wrote: then the copy already there is the person's own
// version, and replacing it with mnemo's output would throw away the one thing a
// backup is for — a mnemo edit that went wrong is found on the run after it, and
// refreshing on that run kept only the damaged file. "Still what mnemo wrote" is
// told by the modification time, which stamp copies onto the backup after every
// write.
func backup(path string) error {
	target := path + backupSuffix
	current, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if kept, err := os.Stat(target); err == nil && kept.ModTime().Equal(current.ModTime()) {
		return nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return write(target, content)
}

// stamp gives the backup the modification time of the file mnemo just wrote, so
// the next change can tell whether anybody has touched the file since.
func stamp(path string) error {
	written, err := os.Stat(path)
	if err != nil {
		return err
	}
	err = os.Chtimes(path+backupSuffix, written.ModTime(), written.ModTime())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// write replaces a file in one step, so a tool reading it never sees half.
//
// The mode of the file that was there is kept, whatever the umask: Codex's config
// can carry provider keys, and turning a 0600 file into a 0644 one would publish
// them to every account on the machine. A symlink is followed rather than
// replaced, a dangling one too, because a config fed from a dotfiles repository
// must keep being fed from it — on a fresh machine the link is there before the
// file it points at. The content reaches the disk before the rename, and a temp
// file that did not make it is removed.
func write(path string, content []byte) error {
	path, err := resolve(path)
	if err != nil {
		return err
	}
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("creating %s: %w", dir, err)
	}
	temp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".mnemo-tmp-*")
	if err != nil {
		return fmt.Errorf("writing next to %s: %w", path, err)
	}
	_, err = temp.Write(content)
	if err == nil {
		err = temp.Chmod(mode)
	}
	if err == nil {
		err = temp.Sync()
	}
	if closed := temp.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Rename(temp.Name(), path)
	}
	if err != nil {
		os.Remove(temp.Name())
		return fmt.Errorf("replacing %s: %w", path, err)
	}
	return nil
}

// resolve follows symbolic links to the file a path names, whether or not that
// file exists yet.
func resolve(path string) (string, error) {
	given := path
	for range 40 {
		info, err := os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			return path, nil
		}
		link, err := os.Readlink(path)
		if err != nil {
			return "", fmt.Errorf("reading the link %s: %w", path, err)
		}
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(path), link)
		}
		path = link
	}
	return "", fmt.Errorf("%s: too many levels of symbolic links", given)
}

func read(path string) (string, bool, error) {
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(content), true, nil
}

// home is the user's home directory, for the default locations.
func home() string {
	dir, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return dir
}

// setting is one value mnemo puts in a JSON config, by its gjson/sjson path.
type setting struct {
	path  string
	value any
}

// setJSON puts each value at its path, in the order given, and leaves alone any
// that already holds it.
//
// A value that is already right is not rewritten, so an entry somebody laid out
// across several lines is not squeezed onto one and reported as changed. One
// that is missing is added as the last member of its object, laid out the way
// that object already is.
func setJSON(content string, settings []setting) (string, error) {
	for _, s := range settings {
		current := gjson.Get(content, s.path)
		var err error
		switch {
		case !current.Exists():
			content, err = insertJSON(content, s.path, s.value)
		case !sameJSON(current, s.value):
			content, err = sjson.Set(content, s.path, s.value)
		}
		if err != nil {
			return "", err
		}
	}
	return content, nil
}

func sameJSON(current gjson.Result, want any) bool {
	encoded, err := json.Marshal(want)
	if err != nil {
		return false
	}
	return reflect.DeepEqual(current.Value(), gjson.ParseBytes(encoded).Value())
}

// insertJSON adds a value whose path does not exist yet, creating the objects on
// the way to it, as the last member of the deepest object that does exist.
func insertJSON(content, path string, value any) (string, error) {
	keys := strings.Split(path, ".")
	parent := len(keys) - 1
	for parent > 0 && !gjson.Get(content, strings.Join(keys[:parent], ".")).Exists() {
		parent--
	}
	for i := len(keys) - 1; i > parent; i-- {
		value = map[string]any{keys[i]: value}
	}

	object := gjson.Parse(content)
	start, end := strings.IndexByte(content, '{'), strings.LastIndexByte(content, '}')
	if parent > 0 {
		object = gjson.Get(content, strings.Join(keys[:parent], "."))
		start, end = object.Index, object.Index+len(object.Raw)-1
	}
	if !object.IsObject() || start < 0 || end <= start || content[start] != '{' || content[end] != '}' {
		return "", fmt.Errorf("%s is not a JSON object", strings.Join(append([]string{"the file"}, keys[:parent]...), "."))
	}

	empty := strings.TrimSpace(content[start+1:end]) == ""
	comma := ","
	if empty {
		comma = ""
	}
	name, err := marshal(keys[parent], "", "")
	if err != nil {
		return "", err
	}
	if !strings.Contains(content[start:end+1], "\n") {
		// An object on one line stays on one line.
		raw, err := marshal(value, "", "")
		if err != nil {
			return "", err
		}
		return content[:end] + comma + name + ":" + raw + content[end:], nil
	}

	// The new member is indented like the first one there, or a step further in
	// than the closing brace when there is none to copy.
	body := content[start+1 : end]
	first := start + 1 + len(body) - len(strings.TrimLeft(body, " \t\r\n"))
	closing := indentBefore(content, end)
	inner := closing + "  "
	if !empty && strings.Contains(content[start+1:first], "\n") {
		inner = indentBefore(content, first)
	}
	unit := strings.TrimPrefix(inner, closing)
	if unit == "" || unit == inner {
		unit = "  "
	}
	raw, err := marshal(value, inner, unit)
	if err != nil {
		return "", err
	}
	kept := strings.TrimRight(content[:end], " \t\r\n")
	return kept + comma + "\n" + inner + name + ": " + raw + "\n" + closing + content[end:], nil
}

// indentBefore is the run of spaces and tabs between the start of the line and
// position at, or nothing when anything else comes first.
func indentBefore(content string, at int) string {
	lineStart := strings.LastIndexByte(content[:at], '\n') + 1
	if indent := content[lineStart:at]; strings.Trim(indent, " \t") == "" {
		return indent
	}
	return ""
}

// marshal is JSON without HTML escaping, indented when an indent is given.
func marshal(value any, prefix, indent string) (string, error) {
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent(prefix, indent)
	if err := encoder.Encode(value); err != nil {
		return "", err
	}
	return strings.TrimSuffix(out.String(), "\n"), nil
}
