package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Codex's config is TOML that people keep comments in, and every TOML library
// drops comments when it rewrites a file. So the edit is textual, between marker
// comments, and TOML is used only to check afterwards that what was written
// parses and says what it should.

const (
	codexBegin = "# mnemo: begin — managed by `mnemo mcp add`; remove with `mnemo mcp remove codex`"
	codexEnd   = "# mnemo: end"
)

// CodexFile is where Codex keeps its configuration.
func CodexFile() string {
	if dir := strings.TrimSpace(os.Getenv("CODEX_HOME")); dir != "" {
		return filepath.Join(dir, "config.toml")
	}
	if home() == "" {
		return ""
	}
	return filepath.Join(home(), ".codex", "config.toml")
}

func codexEntry(mnemo string) string {
	return strings.Join([]string{
		codexBegin,
		"[mcp_servers.mnemo]",
		fmt.Sprintf("command = %q", mnemo),
		`args = ["serve"]`,
		`env = { MNEMO_TOOL = "codex" }`,
		`env_vars = ["MNEMO_AGENT"]`,
		codexEnd,
	}, "\n")
}

// AddCodex writes mnemo's entry, replacing its own block if it is already there.
func AddCodex(path, mnemo string) (Result, error) {
	result := Result{Tool: "codex", Detail: path}
	content, _, err := read(path)
	if err != nil {
		return result, err
	}

	entry := codexEntry(mnemo)
	markers := scan(content)
	if problem := markers.problem(); problem != "" {
		result.Outcome, result.Advice = Refused, problem
		return result, nil
	}
	if !markers.ours && mentionsCodexMnemo(content, markers) {
		// Somebody else's entry. Rewriting it would silently take over a
		// configuration mnemo did not make.
		result.Outcome, result.Detail = Refused, path
		result.Advice = "There is already an mcp_servers.mnemo in this file that mnemo did not write.\n" +
			"Remove it and run this again, or keep it and mnemo will not manage this file."
		return result, nil
	}

	updated := entry + "\n"
	if markers.ours {
		if strings.TrimSpace(markers.block()) == strings.TrimSpace(entry) {
			result.Outcome = Current
			return result, nil
		}
		updated = joinAround(markers.before(), entry, markers.after())
	} else if strings.TrimSpace(content) != "" {
		updated = strings.TrimRight(content, "\n") + "\n\n" + entry + "\n"
	}

	// Parsed before anything is written, and checked to say what it should: a
	// textual edit that produced invalid TOML would leave Codex unable to start.
	if err := verifyCodex(updated, mnemo); err != nil {
		result.Outcome, result.Advice = Refused, err.Error()+"\nNothing was written."
		return result, nil
	}
	if err := replace(path, []byte(updated)); err != nil {
		return result, err
	}
	result.Outcome = Added
	return result, nil
}

// RemoveCodex takes mnemo's block out and leaves the rest alone.
func RemoveCodex(path string) (Result, error) {
	result := Result{Tool: "codex", Detail: path}
	content, existed, err := read(path)
	if err != nil {
		return result, err
	}
	markers := scan(content)
	if problem := markers.problem(); problem != "" {
		// Cutting on a guess is how a remove took the person's own tables with it.
		result.Outcome, result.Advice = Refused, problem
		return result, nil
	}
	if !existed || !markers.ours {
		result.Outcome = Nothing
		if mentionsCodexMnemo(content, markers) {
			result.Advice = "There is an mcp_servers.mnemo in this file that mnemo did not write; it was left alone."
		}
		return result, nil
	}
	before, after := markers.before(), markers.after()
	cleaned := strings.TrimRight(before, "\n")
	if rest := strings.TrimLeft(after, "\n"); rest != "" {
		cleaned += "\n" + rest
	}
	if strings.TrimSpace(cleaned) == "" {
		cleaned = ""
	} else if !strings.HasSuffix(cleaned, "\n") {
		cleaned += "\n"
	}
	// Checked the same way adding is. Removing used to write blind, so a cut in
	// the wrong place left Codex unable to start and nothing said so.
	if cleaned != "" {
		var parsed map[string]any
		if _, err := toml.Decode(cleaned, &parsed); err != nil {
			result.Outcome = Refused
			result.Advice = fmt.Sprintf("taking mnemo's block out would leave a file that is not valid TOML "+
				"(%v).\nNothing was written; remove the block by hand.", err)
			return result, nil
		}
	}
	if err := replace(path, []byte(cleaned)); err != nil {
		return result, err
	}
	result.Outcome = Removed
	return result, nil
}

// RegisteredCodex reports whether mnemo's block is in the global file.
func RegisteredCodex(path string) bool {
	content, _, err := read(path)
	if err != nil {
		return false
	}
	return scan(content).ours
}

// DeclaresCodex reports whether a file declares mcp_servers.mnemo at all, marked
// or not. That is what a project's own .codex/config.toml needs: a repository
// shares the entry with everybody who clones it, and nobody ran mnemo mcp add to
// write it.
func DeclaresCodex(path string) bool {
	content, _, err := read(path)
	if err != nil {
		return false
	}
	var parsed map[string]any
	if _, err := toml.Decode(content, &parsed); err != nil {
		return false
	}
	servers, _ := parsed["mcp_servers"].(map[string]any)
	_, declared := servers["mnemo"]
	return declared
}

// markers is where mnemo's block sits in a file. One scan, used by adding,
// removing and checking alike: four scans that each had their own idea of where
// the block was let a begin line left behind on its own reach to the end marker
// of a block added later, and a remove took every table in between with it.
//
// Markers are whole lines. A substring search was wrong in a way that destroyed
// configurations: a comment that merely quotes the marker, or a string value
// containing it, became the start of "mnemo's block", and everything from there
// to mnemo's real end marker was cut out.
type markers struct {
	lines []string
	// begins counts the begin lines in the whole file.
	begins int
	// start is the first begin line and end the first end line after it, or -1.
	start, end int
	// ours is a begin and an end with mnemo's table between them. Marker lines
	// can appear inside a multi-line string, where they are whole lines and mean
	// nothing; cutting there would change the value the person wrote.
	ours bool
}

func scan(content string) markers {
	m := markers{lines: strings.Split(content, "\n"), start: -1, end: -1}
	for i, line := range m.lines {
		switch strings.TrimSpace(strings.TrimSuffix(line, "\r")) {
		case codexBegin:
			m.begins++
			if m.start == -1 {
				m.start = i
			}
		case codexEnd:
			if m.start != -1 && m.end == -1 {
				m.end = i
			}
		}
	}
	m.ours = m.end != -1 && strings.Contains(m.block(), "[mcp_servers.mnemo]")
	return m
}

// problem is why the markers cannot be trusted to say where the block is, or
// nothing when they can.
func (m markers) problem() string {
	switch {
	case m.begins > 1:
		// A merge or a paste left two blocks, or a begin line was left behind
		// and a block added after it: cutting on either would eat what is
		// between them.
		return "This file has more than one `" + codexBegin + "` line. mnemo will not guess which block is " +
			"its own.\nLeave one and run this again."
	case m.begins == 1 && m.end == -1:
		// Treating it as a foreign entry would tell the person mnemo did not
		// write something mnemo wrote, for ever; ignoring it would let the next
		// block's end marker close it.
		return "mnemo's block in this file has lost its `" + codexEnd + "` line, or the block was deleted and " +
			"its first line left behind, so mnemo cannot tell where the block ends.\nRestore that line, or " +
			"delete what is left of the block by hand, and run this again."
	}
	return ""
}

func (m markers) block() string {
	if m.end == -1 {
		return ""
	}
	return strings.Join(m.lines[m.start:m.end+1], "\n")
}

func (m markers) before() string { return strings.Join(m.lines[:m.start], "\n") }
func (m markers) after() string  { return strings.Join(m.lines[m.end+1:], "\n") }

// joinAround puts the block back between what surrounded it, keeping one blank
// line's worth of separation and no more.
func joinAround(before, entry, after string) string {
	out := strings.TrimRight(before, "\n")
	if out != "" {
		out += "\n\n"
	}
	out += entry + "\n"
	if rest := strings.TrimLeft(after, "\n"); rest != "" {
		out += "\n" + rest
	}
	if !strings.HasSuffix(out, "\n") {
		out += "\n"
	}
	return out
}

// mentionsCodexMnemo reports whether the file declares mnemo outside the markers.
func mentionsCodexMnemo(content string, m markers) bool {
	outside := content
	if m.ours {
		outside = m.before() + "\n" + m.after()
	}
	var parsed map[string]any
	if _, err := toml.Decode(outside, &parsed); err != nil {
		// Unparseable outside our block: treat it as somebody else's, because
		// guessing would mean rewriting a file we cannot read.
		return strings.Contains(outside, "mcp_servers.mnemo")
	}
	servers, _ := parsed["mcp_servers"].(map[string]any)
	_, declared := servers["mnemo"]
	return declared
}

func verifyCodex(content, mnemo string) error {
	var parsed map[string]any
	if _, err := toml.Decode(content, &parsed); err != nil {
		return fmt.Errorf("the edited file is not valid TOML: %w", err)
	}
	if inlineServers(content) {
		return fmt.Errorf("this file sets mcp_servers as an inline table (`mcp_servers = { … }`), and TOML does " +
			"not allow a [mcp_servers.mnemo] table after it, so Codex would refuse the file.\nAdd mnemo to that " +
			"inline table by hand, or write its servers as [mcp_servers.<name>] tables and run this again")
	}
	servers, ok := parsed["mcp_servers"].(map[string]any)
	if !ok {
		return fmt.Errorf("the edited file has no mcp_servers table")
	}
	entry, ok := servers["mnemo"].(map[string]any)
	if !ok {
		return fmt.Errorf("the edited file has no mcp_servers.mnemo entry")
	}
	if command, _ := entry["command"].(string); command != mnemo {
		return fmt.Errorf("the edited file points at %q, not at %q", entry["command"], mnemo)
	}
	return nil
}

// inlineServers reports a top-level `mcp_servers = { … }`.
//
// An inline table is complete where its brace closes, so TOML 1.0 refuses a
// [mcp_servers.mnemo] that comes after it, and so does Codex — but the parser
// used here accepts it, and the check after editing passed a file Codex cannot
// start with. Dotted keys (`mcp_servers.other.command = …`) are a different
// thing: a table header may add a sub-table to those, so they are allowed.
func inlineServers(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") {
			// The top level ends at the first table header.
			return false
		}
		key, _, assigns := strings.Cut(trimmed, "=")
		key = strings.TrimSpace(key)
		if assigns && (key == "mcp_servers" || key == `"mcp_servers"` || key == "'mcp_servers'") {
			return true
		}
	}
	return false
}
