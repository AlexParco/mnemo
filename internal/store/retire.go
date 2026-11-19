package store

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/AlexParco/mnemo/internal/memory"
)

// Retiring a store: the one destructive operation no agent can reach.
//
// Forgetting a project is behind a confirmation an agent has to show a person.
// Removing everything is a different category, it has no undo, and no prompt
// should be able to get to it. It is driven from the terminal, and what the user
// types is in docs/cli.md.

// ProjectCount is one project and how many memories are tagged with it.
type ProjectCount struct {
	Slug     string `json:"slug"`
	Memories int    `json:"memories"`
}

// RetirePlan is everything that would go.
type RetirePlan struct {
	Store  string `json:"store"`
	Exists bool   `json:"exists"`
	// Projects is every project with its own count, so the person recognises what
	// they are about to lose by name rather than by number.
	Projects    []ProjectCount `json:"projects"`
	Memories    int            `json:"memories"`
	SharedFiles int            `json:"sharedFiles"`
	// Remote is the hub, which is the copy that survives this.
	Remote        string `json:"remote"`
	Unpushed      int    `json:"unpushed"`
	UnpushedKnown bool   `json:"unpushedKnown"`
	// Dirty is work that is not even committed, and exists nowhere else at all.
	Dirty   bool   `json:"dirty"`
	Confirm string `json:"-"`
}

// AtRisk reports whether anything here may exist only in this copy. A count of
// unpushed commits nobody can take is not a count of zero: nothing here tracks a
// branch on the hub, which is exactly what a store that never pushed looks like.
func (p RetirePlan) AtRisk() bool {
	return p.Dirty || p.Memories > 0 && (p.Remote == "" || !p.UnpushedKnown) || p.UnpushedKnown && p.Unpushed > 0
}

// RetireOptions change what applying does.
type RetireOptions struct {
	// Purge deletes the store instead of moving it aside.
	Purge bool
	// Force goes ahead even though work has not reached the hub.
	Force bool
}

// RetireResult is what was done.
type RetireResult struct {
	Store string
	// MovedTo is where the store went, empty when it was purged.
	MovedTo string
	Purged  bool
	// Remote is the hub that still has whatever was pushed to it.
	Remote string
}

// PlanRetire reports what retiring this store would take with it.
func (s *Store) PlanRetire(ctx context.Context) (RetirePlan, error) {
	var plan RetirePlan
	err := s.hold(ctx, func() error {
		var err error
		plan, err = s.buildRetirePlan()
		return err
	})
	return plan, err
}

func (s *Store) buildRetirePlan() (RetirePlan, error) {
	plan := RetirePlan{Store: s.Dir}
	if _, err := os.Stat(s.Dir); err != nil {
		return RetirePlan{}, refuse("There is no store at %s, so there is nothing to retire.", s.Dir)
	}
	plan.Exists = true

	memories := memory.LoadMemories(s.Dir)
	plan.Memories = len(memories)
	plan.SharedFiles = len(memory.SharedFiles(s.Dir))
	for _, slug := range memory.ProjectSlugs(s.Dir) {
		if !memory.ProjectExists(s.Dir, slug) {
			continue
		}
		count := 0
		for _, m := range memories {
			if slices.Contains(m.Projects, slug) {
				count++
			}
		}
		plan.Projects = append(plan.Projects, ProjectCount{Slug: slug, Memories: count})
	}

	status := s.repo.Status()
	plan.Remote, plan.Dirty = status.Remote, status.Dirty
	plan.Unpushed, plan.UnpushedKnown = status.Unpushed, status.UnpushedKnown

	confirm, err := confirmFor(plan)
	if err != nil {
		return RetirePlan{}, err
	}
	plan.Confirm = confirm
	return plan, nil
}

// ApplyRetire moves the store aside, or deletes it.
func (s *Store) ApplyRetire(ctx context.Context, confirm string, opts RetireOptions) (RetireResult, error) {
	var result RetireResult
	err := s.hold(ctx, func() error {
		plan, err := s.buildRetirePlan()
		if err != nil {
			return err
		}
		if err := requireFresh(plan.Confirm, confirm, "retired"); err != nil {
			return err
		}
		if err := requireSafeToRetire(plan, opts.Force); err != nil {
			return err
		}

		result = RetireResult{Store: s.Dir, Remote: plan.Remote, Purged: opts.Purge}
		if opts.Purge {
			if err := os.RemoveAll(s.Dir); err != nil {
				return fmt.Errorf("deleting the store: %w", err)
			}
			return nil
		}

		// The new name sits next to the old one, so the rename stays on one
		// filesystem and cannot half-copy a store.
		target := retiredName(s.Dir, s.Today())
		if err := os.Rename(s.Dir, target); err != nil {
			return fmt.Errorf("moving the store aside: %w", err)
		}
		result.MovedTo = target
		return nil
	})
	if err != nil {
		return RetireResult{}, err
	}
	// The lock file stays. Deleting it let two writers in at once: one still
	// waiting on the deleted file, one on the new file the next writer creates.
	// It is empty, and the next store at this path takes it again.
	return result, nil
}

// requireSafeToRetire refuses while this copy is the only one.
func requireSafeToRetire(plan RetirePlan, force bool) error {
	if force || !plan.AtRisk() {
		return nil
	}
	switch {
	case plan.Dirty:
		return refuse("The store has changes that are not even committed, so they exist nowhere else. "+
			"Commit and push them first, or retire it anyway with --force. Nothing was done. (%s)", plan.Store)
	case plan.Remote == "":
		return refuse("This store has no hub, so %s exist only here and retiring it would be the end of them. "+
			"Set a hub and push first, or retire it anyway with --force. Nothing was done.",
			memoriesCount(plan.Memories))
	case !plan.UnpushedKnown:
		return refuse("This store has a hub, but nothing here tracks a branch on it, so mnemo could not tell how "+
			"much has reached it — a store that was never pushed looks exactly like this, and then %s exist only "+
			"here. Push first, or retire it anyway with --force. Nothing was done.", memoriesCount(plan.Memories))
	default:
		return refuse("%d commit(s) have not reached the hub, so that work exists only here. Push first, or retire "+
			"it anyway with --force. Nothing was done.", plan.Unpushed)
	}
}

// memoriesCount is the count as a person reads it, because the one place this
// appears is the sentence somebody reads before they lose everything.
func memoriesCount(n int) string {
	if n == 1 {
		return "its 1 memory"
	}
	return fmt.Sprintf("these %d memories", n)
}

// retiredName is where a retired store goes, with a counter when a store was
// already retired today.
func retiredName(dir, day string) string {
	base := dir + ".retired-" + day
	if _, err := os.Stat(base); os.IsNotExist(err) {
		return base
	}
	for n := 2; ; n++ {
		candidate := base + "." + strconv.Itoa(n)
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
}

// RetiredStores lists what previous retirements left next to this store, so the
// command can print the one line that deletes them for good.
func (s *Store) RetiredStores() []string {
	parent := filepath.Dir(s.Dir)
	entries, err := os.ReadDir(parent)
	if err != nil {
		return nil
	}
	prefix := filepath.Base(s.Dir) + ".retired-"
	var out []string
	for _, e := range entries {
		if e.IsDir() && len(e.Name()) > len(prefix) && e.Name()[:len(prefix)] == prefix {
			out = append(out, filepath.Join(parent, e.Name()))
		}
	}
	return out
}
