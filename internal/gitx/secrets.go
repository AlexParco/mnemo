package gitx

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The secret scan. Nothing leaves the machine without passing it.
//
// Only added lines are scanned, in every commit the push would send. With the
// hub's branch as the base, those are exactly what this push would publish;
// removed and context lines are already on the hub, and flagging them would
// block every future push over an old leak.

// emptyTree is git's constant for a tree with nothing in it. It is the base when
// nothing has been pushed yet, so a first push scans the whole history.
const emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// A Rule is one thing worth stopping a push for.
type Rule struct {
	Name    string
	Pattern *regexp.Regexp
}

// Rules are deliberately few. A false positive blocks the user from syncing
// their own memory, so each one has to earn its place.
var Rules = []Rule{
	{"private key block", regexp.MustCompile(`(?i)-----BEGIN [A-Z ]*PRIVATE KEY-----`)},
	{"AWS access key id", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"GitHub token", regexp.MustCompile(`(?i)\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`)},
	{"GitHub fine-grained token", regexp.MustCompile(`(?i)\bgithub_pat_[A-Za-z0-9_]{20,}\b`)},
	{"Slack token", regexp.MustCompile(`(?i)\bxox[baprs]-[A-Za-z0-9-]{8,}`)},
	{"URL with embedded credentials", regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^/:@\s]+:[^/@\s]+@`)},
	// The value has to be an unbroken token of at least twelve characters. A
	// looser rule fires on ordinary engineering prose, such as a note saying to
	// rotate a token every fifteen minutes.
	//
	// The keyword may close a name and open one: `_` is a word character, so a
	// \b alone misses DB_PASSWORD, OPENAI_API_KEY and GITHUB_TOKEN — the way
	// most credentials are actually written down — and SECRET_KEY as well.
	{"credential assignment", regexp.MustCompile(`(?i)(?:\b|_)(?:password|passwd|secret|token|api[-_]?key)(?:_[a-z0-9]+)*["'\s]*[:=]["'\s]*([A-Za-z0-9+/_.-]{12,})`)},
}

// A Finding is one place a push would publish something that looks secret.
type Finding struct {
	Rule string
	File string
	// Line is the line number in the file as the commit that added it left it.
	Line int
	// Excerpt is the line with the match replaced. It never carries the secret.
	Excerpt string
}

// scanLine applies every rule to one line and reports, for each rule that
// fires, one finding without a place yet.
//
// Every finding on the line carries the same excerpt, with every match of every
// rule redacted. Hiding only the match a finding is about would show the rest in
// clear: a second key on the same line, or the same key twice.
func scanLine(line string) []Finding {
	var spans [][]int
	var findings []Finding
	for _, rule := range Rules {
		matches := rule.Pattern.FindAllStringIndex(line, -1)
		if len(matches) == 0 {
			continue
		}
		spans = append(spans, matches...)
		findings = append(findings, Finding{Rule: rule.Name})
	}
	if len(findings) == 0 {
		return nil
	}
	excerpt := redact(line, spans)
	for i := range findings {
		findings[i].Excerpt = excerpt
	}
	return findings
}

// redact keeps the shape and drops the payload. A finding travels through an
// agent transcript, so echoing the secret would be its own leak. Spans that
// overlap — a token inside a credential assignment — are hidden as one.
func redact(line string, spans [][]int) string {
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	var b strings.Builder
	done := 0
	for i := 0; i < len(spans); {
		start, end := spans[i][0], spans[i][1]
		for i++; i < len(spans) && spans[i][0] < end; i++ {
			end = max(end, spans[i][1])
		}
		b.WriteString(line[done:start])
		b.WriteString(mask(line[start:end]))
		done = end
	}
	b.WriteString(line[done:])
	return truncate(strings.TrimSpace(b.String()), 200)
}

// mask is what stands in for one match.
func mask(match string) string {
	shown := "…"
	if runes := []rune(match); len(runes) > 8 {
		shown = string(runes[:3]) + "…" + string(runes[len(runes)-2:])
	}
	return "[redacted " + strconv.Itoa(len([]rune(match))) + " chars: " + shown + "]"
}

func truncate(s string, limit int) string {
	if runes := []rune(s); len(runes) > limit {
		return string(runes[:limit])
	}
	return s
}

var (
	fileHeader = regexp.MustCompile(`^\+\+\+ b/(.*)$`)
	// A combined diff, which is how a merge commit shows what it changed itself,
	// opens its hunks with one @ per side plus one: @@@ for two parents.
	hunkHeader = regexp.MustCompile(`^(@@+) (?:-\d+(?:,\d+)? )+\+(\d+)(?:,\d+)? @@+`)
)

// ScanDiff reads a unified diff, or several back to back, and reports what its
// added lines would publish.
//
// `---` and `+++` are headers only between a file's `diff` line and its first
// hunk. Inside a hunk they are content: an added line whose text starts with
// `++` reads as `+++…`, and skipping it would let it through unscanned and shift
// every line number after it.
func ScanDiff(diff string) []Finding {
	var findings []Finding
	file := "?"
	line := 0
	inHunk := false
	// width is how many columns of +, - and space open a line: one per parent.
	width := 1

	for _, raw := range strings.Split(diff, "\n") {
		if strings.HasPrefix(raw, "diff ") {
			inHunk = false
			continue
		}
		if m := hunkHeader.FindStringSubmatch(raw); m != nil {
			line, _ = strconv.Atoi(m[2])
			width = len(m[1]) - 1
			inHunk = true
			continue
		}
		if !inHunk {
			if m := fileHeader.FindStringSubmatch(raw); m != nil {
				file = m[1]
			}
			continue
		}
		if strings.HasPrefix(raw, "\\") {
			continue // "\ No newline at end of file" is not a line of the file
		}
		if len(raw) < width {
			raw += strings.Repeat(" ", width-len(raw))
		}
		marks, content := raw[:width], raw[width:]
		switch {
		case strings.Contains(marks, "-"):
			// A removed line is already on the hub; this push does not publish it.
		case strings.Contains(marks, "+"):
			for _, f := range scanLine(content) {
				f.File, f.Line = file, line
				findings = append(findings, f)
			}
			line++
		default:
			line++ // a context line, which advances the new file's numbering
		}
	}
	return findings
}

// ScanContent applies the rules to text that is about to be written, before any
// of it reaches the disk.
//
// The push scan reads a diff, which is the last chance to stop a secret. This is
// the first: by the time a memory is committed the value is already in the
// store, in the repository's history, and in whatever transcript the agent keeps.
// Line numbers are the lines of the content itself.
func ScanContent(file, content string) []Finding {
	var findings []Finding
	for i, line := range strings.Split(content, "\n") {
		for _, f := range scanLine(line) {
			f.File, f.Line = file, i+1
			findings = append(findings, f)
		}
	}
	return findings
}

// PushBase is what the hub already has, and so what a push would add to. It
// reports false when there is nothing to push at all.
func (r *Repo) PushBase() (string, bool) {
	if !r.HasCommits() {
		return "", false
	}
	if upstream, ok := r.Upstream(); ok {
		if _, exists := r.Try("rev-parse", "-q", "--verify", upstream); exists {
			return upstream, true
		}
	}
	if _, exists := r.Try("rev-parse", "-q", "--verify", "origin/main"); exists {
		return "origin/main", true
	}
	return emptyTree, true
}

// ScanRange scans everything a push would publish.
//
// That is every commit, not the difference between the hub and HEAD: a push
// sends the history, so a secret one commit added and a later one deleted is on
// the hub all the same, and a diff of the two ends never shows it. Each commit is
// read as its own change — a merge as the combined diff of what it changed
// itself (--cc), the first commit against nothing (--root, whatever log.showRoot
// says). A tree as the base of the range, the first push's, excludes nothing.
func (r *Repo) ScanRange() []Finding {
	base, ok := r.PushBase()
	if !ok {
		return nil
	}
	diff, ok := r.Try("log", "-p", "--cc", "--root", "--format=", "--no-color", "--no-ext-diff", "--text",
		base+"..HEAD")
	if !ok || diff == "" {
		return nil
	}
	return ScanDiff(diff)
}

// AcknowledgeToken is the value that unblocks this exact set of findings on this
// exact commit.
//
// It is derived, never stored: it survives a restart, it cannot be replayed
// against different content, and it stops working the moment the commits or the
// findings change.
func (r *Repo) AcknowledgeToken(findings []Finding) string {
	head, _ := r.Try("rev-parse", "HEAD")
	keys := make([]string, 0, len(findings))
	for _, f := range findings {
		keys = append(keys, f.Rule+"|"+f.File+"|"+strconv.Itoa(f.Line))
	}
	sort.Strings(keys)
	sum := sha256.Sum256([]byte(head + "\n" + strings.Join(keys, "\n")))
	return hex.EncodeToString(sum[:])[:12]
}
