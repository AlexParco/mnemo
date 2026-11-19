package gitx

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Syncing with the hub: pull, conflicts, rebase, push.
//
// Merging two memories is reading, not pattern matching, so resolving a conflict
// stays with the agent. The git mechanics do not, and neither does the secret
// scan: there is no path from here to the network that goes around it.

// A Conflict is a file a merge left for someone to resolve, as git left it.
type Conflict struct {
	File string
	// Content is the file with its conflict markers still in it.
	Content string
	// Link means the file, or a directory on its way, is a symbolic link. Its
	// content is not read: git tracks symlinks, so one can arrive from the hub
	// pointing anywhere on the machine, and reading it would copy that file
	// into the agent's transcript. It cannot be resolved here either.
	Link bool
}

// SyncResult is what a pull did, or why it did nothing.
type SyncResult struct {
	HasRemote bool
	// Pulled is true when the pull ran and left the store clean.
	Pulled    bool
	Conflicts []Conflict
	Rebasing  bool
	Detail    string
}

// ReadConflicts lists the conflicted files with their contents.
func (r *Repo) ReadConflicts() []Conflict {
	var conflicts []Conflict
	for _, file := range r.ConflictedFiles() {
		if r.plainFile(file) != nil {
			conflicts = append(conflicts, Conflict{File: file, Link: true})
			continue
		}
		content, err := os.ReadFile(filepath.Join(r.Dir, file))
		if err != nil {
			continue
		}
		conflicts = append(conflicts, Conflict{File: file, Content: string(content)})
	}
	return conflicts
}

// Pull brings in what the user saved on their other machines.
func (r *Repo) Pull() SyncResult {
	status := r.Status()
	if !status.HasRemote() {
		return SyncResult{Detail: "This store has no remote; there is nothing to sync with."}
	}
	if !status.Settled() {
		detail := "A rebase was already in progress: finish it before syncing again."
		if !status.Rebasing {
			detail = "The last sync left files conflicted: resolve them before syncing again."
		}
		return SyncResult{
			HasRemote: true,
			Conflicts: r.ReadConflicts(),
			Rebasing:  status.Rebasing,
			Detail:    detail,
		}
	}
	// Without a tracking branch there is nothing to rebase onto, and guessing one
	// could merge two unrelated memories into each other. Whether the first push
	// sets it up depends on the hub being empty, which only a fetch can tell: a
	// store that saved before it ever reached the hub has a history of its own,
	// and the hub may already have another.
	if _, ok := r.Upstream(); !ok {
		reaching, done := r.reaching()
		fetch := reaching.Attempt("fetch", "-q", "origin")
		done()
		switch {
		case !fetch.OK:
			return SyncResult{HasRemote: true, Detail: "Could not reach the hub: " + fetch.Detail()}
		case r.hubHasBranch(status.Branch):
			return SyncResult{HasRemote: true, Detail: unadopted(status.Remote)}
		}
		return SyncResult{
			HasRemote: true,
			Detail:    "The remote is wired but this branch tracks nothing yet; the first push will set that up.",
		}
	}

	reaching, done := r.reaching()
	pull := reaching.Attempt("pull", "--rebase", "--autostash")
	done()
	conflicts := r.ReadConflicts()
	if pull.OK && len(conflicts) == 0 {
		detail := pull.Stdout
		if detail == "" {
			detail = "Already up to date."
		}
		return SyncResult{HasRemote: true, Pulled: true, Detail: detail}
	}
	rebasing := r.Status().Rebasing
	detail := pull.Detail()
	switch {
	case len(conflicts) > 0 && !rebasing:
		// The rebase went through and putting the stashed changes back did not.
		// Git says it succeeded and suggests `git stash pop`, neither of which
		// helps: the files carry markers, and resolving them is all there is.
		detail = "The hub's work came in, but this machine's uncommitted changes collided with it when they " +
			"were put back. No rebase is in progress: once the files are resolved, the merge is left as " +
			"uncommitted changes, and nothing needs continuing."
	case detail == "":
		detail = "The pull did not complete."
	}
	return SyncResult{HasRemote: true, Conflicts: conflicts, Rebasing: rebasing, Detail: detail}
}

// hubHasBranch reports whether origin, as last fetched, has the branch a first
// push would create.
func (r *Repo) hubHasBranch(branch string) bool {
	if branch == "" {
		branch = "main"
	}
	_, ok := r.Try("rev-parse", "-q", "--verify", "refs/remotes/origin/"+branch)
	return ok
}

// unadopted is what a store is told when it tracks nothing and the hub already
// has memory: neither a sync nor a push can join two histories that never met,
// and which memory survives is the user's decision.
func unadopted(remote string) string {
	return fmt.Sprintf("The hub at %s already has memory that this store has never merged: this store saved "+
		"before it ever took the hub's history on, so a sync has nothing to rebase onto and a push is rejected. "+
		"Reconcile them by hand — move this store aside and clone the hub, or push this one over the hub if it "+
		"is the copy you want to keep.", remote)
}

// ErrOutsideRepo is a path that would write outside the store.
var ErrOutsideRepo = errors.New("the path is outside the store")

// ErrNotConflicted is a file that no sync left conflicted. Resolving is only for
// the files a merge stopped on; anything else would be a whole-file overwrite of
// the user's memory with no confirmation and no validation.
var ErrNotConflicted = errors.New("the file is not conflicted")

// ErrConflictMarkers is content that still carries `<<<<<<<` and its companions.
// A half-merged memory committed as resolved is worse than a conflict: the
// conflict is visible, and the bad merge is not.
var ErrConflictMarkers = errors.New("the content still contains conflict markers")

var markerLine = regexp.MustCompile(`(?m)^(<<<<<<<|=======|>>>>>>>)`)

// ResolveConflict writes the merged version of a conflicted file and stages it.
// It returns the files still left to resolve.
func (r *Repo) ResolveConflict(file, content string) ([]string, error) {
	target := filepath.Join(r.Dir, filepath.Clean(file))
	rel, err := filepath.Rel(r.Dir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("%w: %s", ErrOutsideRepo, file)
	}
	if markerLine.MatchString(content) {
		return nil, fmt.Errorf("%w: %s", ErrConflictMarkers, file)
	}
	if !slices.Contains(r.ConflictedFiles(), rel) {
		return nil, fmt.Errorf("%w: %s", ErrNotConflicted, file)
	}
	if err := r.plainFile(rel); err != nil {
		return nil, err
	}

	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
		return nil, fmt.Errorf("writing the merged file: %w", err)
	}
	if err := r.Stage(rel); err != nil {
		return nil, err
	}
	return r.ConflictedFiles(), nil
}

// plainFile refuses a path that stays inside the store on paper and leaves it on
// disk: a directory on its way that resolves outside, or the file itself being a
// symbolic link, which a write would follow wherever it points. Git tracks
// symlinks, so either can arrive from the hub.
func (r *Repo) plainFile(rel string) error {
	target := filepath.Join(r.Dir, rel)
	root, rootErr := filepath.EvalSymlinks(r.Dir)
	if resolved, err := filepath.EvalSymlinks(filepath.Dir(target)); err == nil && rootErr == nil {
		inside, relErr := filepath.Rel(root, resolved)
		if relErr != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
			return fmt.Errorf("%w: %s", ErrOutsideRepo, rel)
		}
	}
	if info, err := os.Lstat(target); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%w: %s is a symbolic link", ErrOutsideRepo, rel)
	}
	return nil
}

// RebaseAction is what to do with a rebase that a pull started.
type RebaseAction string

const (
	Continue RebaseAction = "continue"
	Abort    RebaseAction = "abort"
)

// RebaseResult is how finishing the rebase went.
type RebaseResult struct {
	Action    RebaseAction
	OK        bool
	Rebasing  bool
	Remaining []string
	Detail    string
}

// Rebase finishes the rebase a pull started, or puts the store back as it was.
func (r *Repo) Rebase(action RebaseAction) RebaseResult {
	if !r.Status().Rebasing {
		return RebaseResult{Action: action, Detail: "No rebase is in progress."}
	}
	if remaining := r.ConflictedFiles(); action == Continue && len(remaining) > 0 {
		return RebaseResult{
			Action:    action,
			Rebasing:  true,
			Remaining: remaining,
			Detail:    "Still unresolved: " + strings.Join(remaining, ", ") + ". Resolve them before continuing.",
		}
	}

	res := r.Attempt("rebase", "--"+string(action))
	rebasing, remaining := r.Status().Rebasing, r.ConflictedFiles()
	detail := res.Detail()
	switch {
	case len(remaining) > 0 && rebasing:
		// The next commit collided too. Git's own text says to run
		// `git rebase --skip`, which drops that commit — a saved memory — and
		// it does not say which files.
		detail = "Continued, and stopped at the next commit that collides: " + strings.Join(remaining, ", ") +
			". Resolve them, then continue again."
	case len(remaining) > 0:
		// The rebase finished and the stashed uncommitted changes did not go
		// back cleanly. Git says to run `git stash pop` or `drop`; neither helps.
		detail = "The rebase finished, but this machine's uncommitted changes collided with it when they were " +
			"put back: " + strings.Join(remaining, ", ") + ". Resolve them; there is no rebase left to continue."
	case detail == "":
		detail = map[RebaseAction]string{
			Continue: "Rebase continued.",
			Abort:    "Rebase aborted; the store is as it was.",
		}[action]
	}
	return RebaseResult{
		Action:    action,
		OK:        res.OK,
		Rebasing:  rebasing,
		Remaining: remaining,
		Detail:    detail,
	}
}

// PushRefusal says why a push did not happen. An empty value means it did.
type PushRefusal string

const (
	RefusedNoRemote       PushRefusal = "no-remote"
	RefusedRebasing       PushRefusal = "rebase-in-progress"
	RefusedNothingToPush  PushRefusal = "nothing-to-push"
	RefusedSecrets        PushRefusal = "secrets"
	RefusedBadAcknowledge PushRefusal = "bad-acknowledgement"
)

// PushResult is what a push did, or why it refused.
type PushResult struct {
	Pushed   bool
	Refused  PushRefusal
	Findings []Finding
	// Acknowledge is the value that would let this exact set of findings through.
	Acknowledge string
	// Commits counts what would be, or was, published.
	Commits int
	Detail  string
}

// Push publishes local commits, after scanning what they would publish.
//
// A refusal is a normal result, not an error: every one of them is something the
// user can act on, and the agent has to be able to show it.
func (r *Repo) Push(acknowledge string) PushResult {
	status := r.Status()
	if !status.HasRemote() {
		return PushResult{Refused: RefusedNoRemote, Detail: "This store has no remote, so it lives only on this machine."}
	}
	if status.Rebasing {
		return PushResult{Refused: RefusedRebasing, Detail: "A rebase is in progress; finish or abort it before pushing."}
	}

	base, ok := r.PushBase()
	if !ok {
		return PushResult{Refused: RefusedNothingToPush, Detail: "The store has no commits yet."}
	}
	commits := 0
	if count, ok := r.Try("rev-list", "--count", base+"..HEAD"); ok {
		commits, _ = strconv.Atoi(count)
	}
	if commits == 0 {
		return PushResult{Refused: RefusedNothingToPush, Detail: "Everything is already on the hub."}
	}

	// The scan is not a step that can be skipped: this is the only way out.
	if findings := r.ScanRange(); len(findings) > 0 {
		token := r.AcknowledgeToken(findings)
		if acknowledge != token {
			refused := RefusedSecrets
			detail := fmt.Sprintf("%d possible secret(s) in what would be published. Nothing was pushed.", len(findings))
			if acknowledge != "" {
				refused = RefusedBadAcknowledge
				detail = "That acknowledgement does not match these findings: they changed, or it was not the one issued. Nothing was pushed."
			}
			return PushResult{Refused: refused, Findings: findings, Acknowledge: token, Commits: commits, Detail: detail}
		}
	}

	reaching, done := r.reaching()
	defer done()
	push := []string{"push", "-q"}
	_, hasUpstream := r.Upstream()
	if !hasUpstream {
		// Nothing tracks this branch yet, which is every store's first push. The
		// push sets the tracking up, so the next one needs no arguments.
		branch := status.Branch
		if branch == "" {
			branch = "main"
		}
		push = append(push, "-u", "origin", branch)
	}
	res := reaching.Attempt(push...)
	if !res.OK {
		detail := "git push failed: " + res.Detail()
		if !hasUpstream && strings.Contains(res.Stderr, "[rejected]") {
			// A first push the hub refuses as not a fast-forward: it already has
			// a history this one is not built on.
			detail = unadopted(status.Remote) + " (" + detail + ")"
		}
		return PushResult{Commits: commits, Detail: detail}
	}
	return PushResult{
		Pushed:  true,
		Commits: commits,
		Detail:  fmt.Sprintf("Pushed %d commit(s) to the hub.", commits),
	}
}
