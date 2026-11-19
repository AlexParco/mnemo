package mcpserver

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// docs/specs/mcp.md quotes every tool's description, and the quote is the
// contract: an agent reads the code's text, a person reads the spec's. The two
// drifted once without anyone noticing — the spec kept telling agents to rebuild
// a pending list from the parse after the code had stopped saying so, because
// that rebuild drops the user's prose.

// specDescriptions reads, for each `### `name“ section of mcp.md, the block
// quote after "Description:", with its lines joined by single spaces.
func specDescriptions(spec string) map[string]string {
	heading := regexp.MustCompile("^### `([a-z_]+)`$")
	out := map[string]string{}
	lines := strings.Split(spec, "\n")
	for i, line := range lines {
		m := heading.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		for j := i + 1; j < len(lines) && !strings.HasPrefix(lines[j], "#"); j++ {
			if strings.TrimSpace(lines[j]) != "Description:" {
				continue
			}
			k := j + 1
			for k < len(lines) && strings.TrimSpace(lines[k]) == "" {
				k++
			}
			var parts []string
			for ; k < len(lines) && strings.HasPrefix(lines[k], ">"); k++ {
				parts = append(parts, strings.TrimSpace(strings.TrimPrefix(lines[k], ">")))
			}
			out[m[1]] = strings.Join(parts, " ")
			break
		}
	}
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestTheSpecQuotesEveryToolDescriptionAsTheCodeSaysIt(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "specs", "mcp.md"))
	if err != nil {
		t.Fatal(err)
	}
	quoted := specDescriptions(string(raw))
	tools := allTools()
	if len(tools) == 0 {
		t.Fatal("no tools to compare")
	}
	for _, d := range tools {
		got, ok := quoted[d.Tool.Name]
		if !ok {
			t.Errorf("docs/specs/mcp.md has no description for %s", d.Tool.Name)
			continue
		}
		if oneLine(got) != oneLine(d.Tool.Description) {
			t.Errorf("%s: the spec and the code say different things\n spec: %s\n code: %s",
				d.Tool.Name, oneLine(got), oneLine(d.Tool.Description))
		}
	}
}
