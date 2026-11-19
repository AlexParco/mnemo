package integration

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// opencode's config is JSON. It is edited with a path setter rather than decoded
// and re-encoded, so the rest of the file keeps its own formatting and key order:
// a person who lined their config up by hand should not find it reflowed because
// mnemo added one entry.

// OpencodeFile is where opencode keeps its configuration.
func OpencodeFile() string {
	if home() == "" {
		return ""
	}
	return filepath.Join(home(), ".config", "opencode", "opencode.json")
}

const opencodeSchema = "https://opencode.ai/config.json"

// AddOpencode writes mnemo's entry under mcp.mnemo.
func AddOpencode(path, mnemo string) (Result, error) {
	result := Result{Tool: "opencode", Detail: path}
	content, existed, err := read(path)
	if err != nil {
		return result, err
	}

	// A struct, so the entry is written in the same order every time.
	entry := struct {
		Type        string            `json:"type"`
		Command     []string          `json:"command"`
		Enabled     bool              `json:"enabled"`
		Environment map[string]string `json:"environment"`
	}{"local", []string{mnemo, "serve"}, true, map[string]string{"MNEMO_TOOL": "opencode"}}
	shown, err := marshal(map[string]any{"mcp": map[string]any{"mnemo": entry}}, "", "  ")
	if err != nil {
		return result, err
	}

	if !existed || strings.TrimSpace(content) == "" {
		fresh, err := marshal(struct {
			Schema string         `json:"$schema"`
			MCP    map[string]any `json:"mcp"`
		}{opencodeSchema, map[string]any{"mnemo": entry}}, "", "  ")
		if err != nil {
			return result, err
		}
		if err := write(path, []byte(fresh+"\n")); err != nil {
			return result, err
		}
		result.Outcome = Added
		return result, nil
	}

	if !gjson.Valid(content) {
		// A file with comments, or JSON5. Rewriting it would destroy something
		// opencode accepts and mnemo does not understand.
		result.Outcome = Refused
		result.Advice = "This file is not plain JSON, so mnemo left it alone. Add this by hand:\n" + shown
		return result, nil
	}

	existing := gjson.Get(content, "mcp.mnemo")
	if existing.Exists() && !oursOpencode(existing, mnemo) {
		result.Outcome = Refused
		result.Advice = "There is already an mcp.mnemo in this file that does not look like mnemo's.\n" +
			"Remove it and run this again."
		return result, nil
	}

	settings := []setting{
		{"mcp.mnemo.type", entry.Type},
		{"mcp.mnemo.command", entry.Command},
	}
	if !existing.Exists() {
		// Only a new entry is enabled: running add again changes nothing else, and
		// an entry the person turned off stays off.
		settings = append(settings, setting{"mcp.mnemo.enabled", entry.Enabled})
	}
	settings = append(settings, setting{"mcp.mnemo.environment.MNEMO_TOOL", "opencode"})
	updated, err := setJSON(content, settings)
	if err != nil {
		return result, fmt.Errorf("editing %s: %w", path, err)
	}

	if updated == content {
		result.Outcome = Current
		return result, nil
	}
	if err := replace(path, []byte(updated)); err != nil {
		return result, err
	}
	result.Outcome = Added
	return result, nil
}

// RemoveOpencode takes out the entry when mnemo wrote it.
func RemoveOpencode(path string) (Result, error) {
	result := Result{Tool: "opencode", Detail: path}
	content, existed, err := read(path)
	if err != nil {
		return result, err
	}
	if !existed || !gjson.Valid(content) {
		result.Outcome = Nothing
		return result, nil
	}
	existing := gjson.Get(content, "mcp.mnemo")
	if !existing.Exists() {
		result.Outcome = Nothing
		return result, nil
	}
	if !oursOpencode(existing, "") {
		result.Outcome = Nothing
		result.Advice = "The mcp.mnemo in this file does not look like mnemo's, so it was left alone."
		return result, nil
	}
	updated, err := sjson.Delete(content, "mcp.mnemo")
	if err != nil {
		return result, err
	}
	if err := replace(path, []byte(updated)); err != nil {
		return result, err
	}
	result.Outcome = Removed
	return result, nil
}

// RegisteredOpencode reports whether the file declares mnemo.
func RegisteredOpencode(path string) bool {
	content, _, err := read(path)
	if err != nil || !gjson.Valid(content) {
		return false
	}
	return gjson.Get(content, "mcp.mnemo").Exists()
}

// oursOpencode reports whether an entry looks like one mnemo wrote: a mnemo
// executable followed by serve. With an empty want, any mnemo will do, which is
// what removing needs after the binary has moved.
func oursOpencode(entry gjson.Result, want string) bool {
	command := entry.Get("command").Array()
	// Exactly two: a mnemo invoked with its own flags, or a wrapper, belongs to
	// whoever wrote it, and overwriting it would take their store away.
	if len(command) != 2 || command[1].String() != "serve" {
		return false
	}
	first := command[0].String()
	if want != "" && first == want {
		return true
	}
	base := filepath.Base(first)
	return base == "mnemo" || base == "mnemo.exe"
}
