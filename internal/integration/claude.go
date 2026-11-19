package integration

import (
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Claude Code is the only one of the three that is not a file mnemo edits. It
// has a plugin, and the plugin carries more than the tools: the mailbox monitor,
// the save reminder and the /mnemo:* commands. So the normal path runs `claude`
// and lets it install, and the file path exists for the case where that cannot
// happen — it gives the tools and nothing else, and says so.

// Marketplace is where the plugin comes from.
const (
	Marketplace = "AlexParco/mnemo"
	PluginRef   = "mnemo@mnemo"
)

// ClaudeCommands are what a person runs by hand when mnemo cannot.
func ClaudeCommands() string {
	return "claude plugin marketplace add " + Marketplace + "\nclaude plugin install " + PluginRef
}

// installed is what Claude Code says about mnemo's plugin.
type installed struct {
	found, enabled bool
	version        string
}

// installedPlugin asks Claude Code about mnemo's plugin, in its JSON form.
//
// The plain `claude plugin list` spreads one plugin over several lines — the id
// on one, `Version:` and `Status:` on the ones under it — and reading it a line at
// a time found no version and no status: a disabled plugin counted as
// registered, and a different implementation was reported as added.
func installedPlugin(run func(args ...string) (string, error)) (installed, error) {
	out, err := run("plugin", "list", "--json")
	if err != nil {
		return installed{}, fmt.Errorf("claude plugin list --json failed: %s", strings.TrimSpace(out))
	}
	list := gjson.Parse(out)
	if !gjson.Valid(out) || !list.IsArray() {
		return installed{}, fmt.Errorf("claude plugin list --json did not answer a JSON list: %s", strings.TrimSpace(out))
	}
	var plugin installed
	for _, entry := range list.Array() {
		if entry.Get("id").String() != PluginRef {
			continue
		}
		// Installed in more than one scope: the enabled one is the one a chat gets.
		if !plugin.found || (!plugin.enabled && entry.Get("enabled").Bool()) {
			plugin = installed{found: true, enabled: entry.Get("enabled").Bool(), version: entry.Get("version").String()}
		}
	}
	return plugin, nil
}

// AddClaude installs the plugin and checks that what got installed is this
// binary's plugin.
//
// The marketplace is a name, and a name can serve a different implementation
// than the one running here — it does today, while this rewrite is unpublished.
// Installing that and reporting success would hand a chat a mnemo that keeps its
// memory somewhere else, and nothing downstream would notice.
func AddClaude(version string, run func(args ...string) (string, error)) (Result, error) {
	result := Result{Tool: "claude"}
	if run == nil {
		run = claudeCommand
	}
	if !Installed("claude") {
		result.Outcome = Skipped
		result.Advice = "Once Claude Code is installed, run:\n" + ClaudeCommands()
		return result, nil
	}
	if !OnPath() {
		// The plugin runs `mnemo` by name, because a plugin cannot know an
		// absolute path. Said now rather than discovered as a broken chat.
		result.Advice = "warning: mnemo is not on the PATH. The plugin runs it by name, so add its directory " +
			"to your PATH or the tools will not start."
	}

	if out, err := run("plugin", "marketplace", "add", Marketplace); err != nil && !alreadyThere(out) {
		result.Outcome, result.Detail = Refused, "adding the marketplace failed"
		result.Advice = strings.TrimSpace(out) + "\nRun these by hand:\n" + ClaudeCommands()
		return result, nil
	}
	out, err := run("plugin", "install", PluginRef)
	if err != nil && alreadyThere(out) {
		// Installed already: updating is what "add" means the second time.
		out, err = run("plugin", "update", PluginRef)
	}
	if err != nil {
		result.Outcome, result.Detail = Refused, "installing the plugin failed"
		result.Advice = strings.TrimSpace(out) + "\nRun these by hand:\n" + ClaudeCommands()
		return result, nil
	}
	plugin, err := installedPlugin(run)
	release := version != "dev"
	switch {
	case err != nil || !plugin.found || (release && plugin.version == ""):
		// Without the version there is nothing to compare, and saying added would
		// be saying the plugin is this binary's without knowing.
		if !release {
			break
		}
		why := "claude plugin list --json does not show " + PluginRef
		if err != nil {
			why = err.Error()
		} else if plugin.found {
			why = "claude plugin list --json shows " + PluginRef + " with no version"
		}
		result.Outcome, result.Detail = Refused, "mnemo could not tell which plugin was installed"
		result.Advice = why + "\nSo mnemo cannot check that the plugin is this binary's (" + version + "). Check with: " +
			"claude plugin list\nOr wire this binary into one project instead:\n" +
			"  mnemo mcp add claude --path <project>/.mcp.json"
		return result, nil
	case !plugin.enabled:
		result.Outcome, result.Detail = Refused, PluginRef+" is installed but disabled"
		result.Advice = "A chat started now would not have mnemo. Enable it with: claude plugin enable " + PluginRef
		return result, nil
	case release && plugin.version != strings.TrimPrefix(version, "v"):
		result.Outcome, result.Detail = Refused, "the marketplace served plugin "+plugin.version
		result.Advice = fmt.Sprintf("This binary is %s, and the plugin that was installed is %s — a different "+
			"implementation, which does not use this binary and does not read the store this binary reads.\n"+
			"Remove it with: claude plugin uninstall %s\n"+
			"Then wire this binary into one project instead:\n"+
			"  mnemo mcp add claude --path <project>/.mcp.json", version, plugin.version, PluginRef)
		return result, nil
	case !release:
		// A build from a working copy cannot match any published version, so
		// there is nothing to compare and nothing to refuse. Said anyway,
		// because this is the one case where somebody gets a plugin that is not
		// the code in front of them, and the symptom — a chat whose memory is
		// somewhere else — says nothing about why.
		result.Advice = fmt.Sprintf("This binary is a build from a working copy and the plugin installed is %s, "+
			"from the marketplace. If that release is not this code, the chat will use the release and not this "+
			"binary.\nTo use this binary in one project: mnemo mcp add claude --path <project>/.mcp.json", plugin.version)
	}
	result.Outcome, result.Detail = Added, PluginRef
	return result, nil
}

// RemoveClaude uninstalls the plugin.
func RemoveClaude(run func(args ...string) (string, error)) (Result, error) {
	result := Result{Tool: "claude"}
	if run == nil {
		run = claudeCommand
	}
	if !Installed("claude") {
		result.Outcome = Nothing
		return result, nil
	}
	out, err := run("plugin", "uninstall", PluginRef)
	if err != nil {
		// Asked, not guessed from the words in the output: plenty of real
		// failures contain "not found", and reporting those as nothing to remove
		// left the plugin installed with nobody the wiser.
		// Installed counts, enabled or not: a disabled plugin is still there.
		if plugin, err := installedPlugin(run); err == nil && !plugin.found {
			result.Outcome = Nothing
			return result, nil
		}
		result.Outcome, result.Detail = Refused, "uninstalling the plugin failed"
		result.Advice = strings.TrimSpace(out) + "\nRun: claude plugin uninstall " + PluginRef
		return result, nil
	}
	result.Outcome, result.Detail = Removed, PluginRef
	return result, nil
}

// AddClaudeFile writes an .mcp.json-shaped file, for the case where the plugin
// cannot be installed. It gives the tools and nothing else.
func AddClaudeFile(path, mnemo string) (Result, error) {
	result := Result{Tool: "claude", Detail: path}
	content, existed, err := read(path)
	if err != nil {
		return result, err
	}

	// A struct, so the entry is written in the same order every time.
	entry := struct {
		Command string            `json:"command"`
		Args    []string          `json:"args"`
		Env     map[string]string `json:"env"`
	}{mnemo, []string{"serve"}, map[string]string{"MNEMO_TOOL": "claude"}}
	if !existed || strings.TrimSpace(content) == "" {
		fresh, err := marshal(map[string]any{"mcpServers": map[string]any{"mnemo": entry}}, "", "  ")
		if err != nil {
			return result, err
		}
		if err := write(path, []byte(fresh+"\n")); err != nil {
			return result, err
		}
		result.Outcome = Added
		result.Advice = "This gives the tools only: no mailbox monitor and no /mnemo:* commands. " +
			"For those, install the plugin with: " + ClaudeCommands()
		return result, nil
	}
	if !gjson.Valid(content) {
		result.Outcome = Refused
		result.Advice = "This file is not plain JSON, so mnemo left it alone."
		return result, nil
	}
	if existing := gjson.Get(content, "mcpServers.mnemo"); existing.Exists() && !oursClaude(existing) {
		// .mcp.json is usually committed, so this entry is often somebody else's
		// — with their own store, their own flags.
		result.Outcome = Refused
		result.Advice = "There is already an mcpServers.mnemo in this file that does not look like mnemo's own " +
			"entry: it may be a teammate's, with its own store.\nRemove it and run this again, or leave it and " +
			"mnemo will not manage this file."
		return result, nil
	}

	updated, err := setJSON(content, []setting{
		{"mcpServers.mnemo.command", entry.Command},
		{"mcpServers.mnemo.args", entry.Args},
		{"mcpServers.mnemo.env.MNEMO_TOOL", "claude"},
	})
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
	result.Advice = "This gives the tools only: no mailbox monitor and no /mnemo:* commands."
	return result, nil
}

// RemoveClaudeFile takes the entry out of an .mcp.json-shaped file.
func RemoveClaudeFile(path string) (Result, error) {
	result := Result{Tool: "claude", Detail: path}
	content, existed, err := read(path)
	if err != nil {
		return result, err
	}
	existing := gjson.Get(content, "mcpServers.mnemo")
	if !existed || !gjson.Valid(content) || !existing.Exists() {
		result.Outcome = Nothing
		return result, nil
	}
	if !oursClaude(existing) {
		result.Outcome = Nothing
		result.Advice = "The mcpServers.mnemo in this file does not look like mnemo's own entry, so it was left alone."
		return result, nil
	}
	updated, err := sjson.Delete(content, "mcpServers.mnemo")
	if err != nil {
		return result, err
	}
	if err := replace(path, []byte(updated)); err != nil {
		return result, err
	}
	result.Outcome = Removed
	return result, nil
}

// RegisteredClaudeFile reports whether a project's own file declares mnemo. A
// repository shares that entry with everybody who clones it, so it counts.
func RegisteredClaudeFile(path string) bool {
	content, _, err := read(path)
	if err != nil || !gjson.Valid(content) {
		return false
	}
	return gjson.Get(content, "mcpServers.mnemo").Exists()
}

// RegisteredClaude reports whether the plugin is installed and enabled.
func RegisteredClaude(run func(args ...string) (string, error)) bool {
	if run == nil {
		run = claudeCommand
	}
	plugin, err := installedPlugin(run)
	return err == nil && plugin.enabled
}

// oursClaude reports whether an entry looks like one mnemo wrote: a mnemo
// executable with exactly `serve`, and nothing in its environment but the tool's
// label. Anything with extra flags, a different command or a store of its own in
// env belongs to whoever put it there.
func oursClaude(entry gjson.Result) bool {
	args := entry.Get("args").Array()
	if len(args) != 1 || args[0].String() != "serve" {
		return false
	}
	env := entry.Get("env")
	if env.Exists() && !env.IsObject() {
		return false
	}
	for key := range env.Map() {
		if key != "MNEMO_TOOL" {
			return false
		}
	}
	command := entry.Get("command").String()
	base := filepath.Base(command)
	return base == "mnemo" || base == "mnemo.exe"
}

// claudeCommand runs claude. What it printed on stderr comes back only when it
// failed, where it is the reason: on success it would be mixed into an answer
// that has to parse, such as the JSON plugin list.
func claudeCommand(args ...string) (string, error) {
	out, err := exec.Command("claude", args...).Output()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		out = append(out, exit.Stderr...)
	}
	return string(out), err
}

// alreadyThere reports whether a command failed only because the thing it would
// create is already there.
func alreadyThere(out string) bool {
	lower := strings.ToLower(out)
	return strings.Contains(lower, "already") || strings.Contains(lower, "exists")
}
