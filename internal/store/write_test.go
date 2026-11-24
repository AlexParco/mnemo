package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexParco/mnemo/internal/memory"
)

// ready is a store with one project in it, which is what most writes need.
func ready(t *testing.T) *Store {
	t.Helper()
	isolate(t, true)
	s := newStore(t, Options{})
	if _, err := s.UpsertProject(t.Context(), ProjectInput{Slug: "a-project", Name: "A Project"}); err != nil {
		t.Fatalf("creating a project: %v", err)
	}
	return s
}

func TestWriteMemoryHasTheShapeTheContractGives(t *testing.T) {
	s := ready(t)

	got, err := s.WriteMemory(t.Context(), MemoryInput{
		ID:       "token-rotation",
		Projects: []string{"a-project"},
		Services: []string{"api", "workers"},
		Tags:     []string{"auth"},
		Type:     "decision",
		Body:     "  Access tokens rotate every 15 minutes.  ",
	})
	if err != nil {
		t.Fatalf("writing: %v", err)
	}
	if !got.Created {
		t.Error("a new memory was not reported as created")
	}

	want := "---\n" +
		"id: token-rotation\n" +
		"projects: [a-project]\n" +
		"services: [api, workers]\n" +
		"tags: [auth]\n" +
		"type: decision\n" +
		"author: Test\n" +
		"created: 2026-03-04T10:00:00Z\n" +
		"updated: 2026-03-04T10:00:00Z\n" +
		"---\n\n" +
		"Access tokens rotate every 15 minutes.\n"
	if on := read(t, got.Path); on != want {
		t.Errorf("the file is:\n%q\nwant:\n%q", on, want)
	}
}

// Every write is stamped to the second with the machine's offset, so the writes
// of one day can be put in order, and so can two machines in different zones.
// An overwrite moves updated and keeps created; a file written before stamps
// existed is not given a created it never had.
func TestEveryWriteIsStampedAndCreatedStays(t *testing.T) {
	isolate(t, true)
	lima := time.FixedZone("", -5*60*60)
	at := time.Date(2026, 11, 24, 9, 15, 30, 0, lima)
	s := newStore(t, Options{Now: func() time.Time { return at }})
	if _, err := s.UpsertProject(t.Context(), ProjectInput{Slug: "a-project", Name: "A Project"}); err != nil {
		t.Fatal(err)
	}
	in := MemoryInput{ID: "a-fact", Projects: []string{"a-project"}, Type: "decision", Body: "First."}
	if _, err := s.WriteMemory(t.Context(), in); err != nil {
		t.Fatal(err)
	}

	at = at.Add(3*time.Hour + 2*time.Minute)
	in.Body, in.Overwrite = "Corrected.", true
	if _, err := s.WriteMemory(t.Context(), in); err != nil {
		t.Fatal(err)
	}
	fields := memory.ParseDoc(read(t, memory.MemoryPath(s.Dir, "a-fact"))).Fields
	if got := fields.Str("created"); got != "2026-11-24T09:15:30-05:00" {
		t.Errorf("created is %q, want the moment of the first write", got)
	}
	if got := fields.Str("updated"); got != "2026-11-24T12:17:30-05:00" {
		t.Errorf("updated is %q, want the moment of the last write", got)
	}

	t.Run("a memory from before stamps gets no created", func(t *testing.T) {
		old := "---\nid: older\nprojects: [a-project]\ntype: gotcha\nauthor: Test\nupdated: 2026-01-02\n---\n\nOld.\n"
		path := memory.MemoryPath(s.Dir, "older")
		if err := os.WriteFile(path, []byte(old), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := s.WriteMemory(t.Context(), MemoryInput{
			ID: "older", Projects: []string{"a-project"}, Type: "gotcha", Body: "Old, corrected.", Overwrite: true,
		}); err != nil {
			t.Fatal(err)
		}
		fields := memory.ParseDoc(read(t, path)).Fields
		if got := fields.Str("created"); got != "" {
			t.Errorf("created is %q; nobody recorded when it was first written", got)
		}
		if got := fields.Str("updated"); got != "2026-11-24T12:17:30-05:00" {
			t.Errorf("updated is %q", got)
		}
	})
}

func TestWriteMemoryLeavesOutWhatWasNotGiven(t *testing.T) {
	s := ready(t)
	got, err := s.WriteMemory(t.Context(), MemoryInput{
		ID: "bare", Projects: []string{"a-project"}, Type: "todo", Body: "Do the thing.",
	})
	if err != nil {
		t.Fatal(err)
	}
	on := read(t, got.Path)
	if strings.Contains(on, "services:") || strings.Contains(on, "tags:") {
		t.Errorf("optional fields were written anyway:\n%s", on)
	}
}

func TestWriteMemoryRefusesWhatTheContractForbids(t *testing.T) {
	s := ready(t)
	cases := []struct {
		name string
		in   MemoryInput
		says string
	}{
		{"an id that is not kebab-case", MemoryInput{ID: "Not Kebab", Projects: []string{"a-project"}, Type: "decision", Body: "x"}, "kebab-case"},
		{"a type outside the six", MemoryInput{ID: "ok", Projects: []string{"a-project"}, Type: "opinion", Body: "x"}, "not a memory type"},
		{"a body that is only spaces", MemoryInput{ID: "ok", Projects: []string{"a-project"}, Type: "decision", Body: "   \n"}, "needs a body"},
		{"no project at all", MemoryInput{ID: "ok", Projects: nil, Type: "decision", Body: "x"}, "at least one project"},
		{"a project that does not exist", MemoryInput{ID: "ok", Projects: []string{"ghost"}, Type: "decision", Body: "x"}, "never silently"},
		{"an id that climbs out of the store", MemoryInput{ID: "../escape", Projects: []string{"a-project"}, Type: "decision", Body: "x"}, "kebab-case"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := s.WriteMemory(t.Context(), c.in)
			if !IsRefusal(err) {
				t.Fatalf("got %v, want a refusal", err)
			}
			if !strings.Contains(err.Error(), c.says) {
				t.Errorf("the message is %q, want it to mention %q", err, c.says)
			}
		})
	}
}

// A field is one `key: value` line of the header. A line break in it ends the
// header or adds keys to it, and a comma or a bracket in a list item splits the
// list or closes it, so each is refused — before the lock, which the test holds
// throughout: a check made under it would time out instead of answering.
func TestAFieldThatWouldNotReadBackIsRefused(t *testing.T) {
	s := ready(t)
	memoryWith := func(edit func(*MemoryInput)) MemoryInput {
		in := MemoryInput{ID: "a-fact", Projects: []string{"a-project"}, Type: "decision", Body: "A fact."}
		edit(&in)
		return in
	}
	memories := []struct {
		name string
		in   MemoryInput
		says string
	}{
		{"an author that adds a key", memoryWith(func(in *MemoryInput) { in.Author = "bot\nprojects: [nope]" }), "line break"},
		{"an author with a carriage return", memoryWith(func(in *MemoryInput) { in.Author = "bot\rx" }), "line break"},
		{"a tag with a comma", memoryWith(func(in *MemoryInput) { in.Tags = []string{"postgres, v15"} }), "comma"},
		{"a tag with a bracket", memoryWith(func(in *MemoryInput) { in.Tags = []string{"a]"} }), "bracket"},
		{"a service with a line break", memoryWith(func(in *MemoryInput) { in.Services = []string{"api\n---"} }), "line break"},
		{"a service with a bracket", memoryWith(func(in *MemoryInput) { in.Services = []string{"[api"} }), "bracket"},
	}
	projects := []struct {
		name string
		in   ProjectInput
		says string
	}{
		{"a name that closes the header", ProjectInput{Slug: "shop", Name: "Shop\n---"}, "line break"},
		{"a service with a comma", ProjectInput{Slug: "shop", Name: "Shop", Services: []string{"api,web"}}, "comma"},
	}

	release, err := s.locker.Acquire(t.Context(), s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()

	check := func(t *testing.T, err error, says string) {
		t.Helper()
		if !IsRefusal(err) {
			t.Fatalf("got %v, want a refusal", err)
		}
		if !strings.Contains(err.Error(), says) {
			t.Errorf("the message is %q, want it to mention %q", err, says)
		}
	}
	for _, c := range memories {
		t.Run(c.name, func(t *testing.T) {
			_, err := s.WriteMemory(ctx, c.in)
			check(t, err, c.says)
			if _, statErr := os.Stat(memory.MemoryPath(s.Dir, c.in.ID)); !os.IsNotExist(statErr) {
				t.Error("the memory was written")
			}
		})
	}
	for _, c := range projects {
		t.Run(c.name, func(t *testing.T) {
			_, err := s.UpsertProject(ctx, c.in)
			check(t, err, c.says)
			if _, statErr := os.Stat(memory.ProjectDir(s.Dir, c.in.Slug)); !os.IsNotExist(statErr) {
				t.Error("the project was written")
			}
		})
	}
}

func TestOverwritingMustBeAskedForAndKeepsWhatItDoesNotTouch(t *testing.T) {
	s := ready(t)
	path := memory.MemoryPath(s.Dir, "note")

	// A memory written by hand, with a key mnemo knows nothing about.
	original := "---\nid: note\nprojects: [a-project]\ntype: gotcha\nauthor: Someone Else\n" +
		"updated: 2026-01-01\nreviewed-by: a-colleague\n---\n\nThe first version.\n"
	if err := os.WriteFile(path, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	in := MemoryInput{ID: "note", Projects: []string{"a-project"}, Type: "gotcha", Body: "The second version."}
	if _, err := s.WriteMemory(t.Context(), in); !IsRefusal(err) {
		t.Fatalf("overwriting without saying so gave %v, want a refusal", err)
	}
	if read(t, path) != original {
		t.Fatal("the refused write changed the file")
	}

	in.Overwrite = true
	if _, err := s.WriteMemory(t.Context(), in); err != nil {
		t.Fatalf("overwriting: %v", err)
	}
	after := read(t, path)
	if !strings.Contains(after, "reviewed-by: a-colleague") {
		t.Errorf("a key mnemo does not understand was dropped:\n%s", after)
	}
	if !strings.Contains(after, "author: Someone Else") {
		t.Errorf("the original author was replaced:\n%s", after)
	}
	if !strings.Contains(after, "updated: 2026-03-04") || !strings.Contains(after, "The second version.") {
		t.Errorf("the update did not land:\n%s", after)
	}
}

func TestNearDuplicatesAreSurfacedNotBlocked(t *testing.T) {
	s := ready(t)
	for _, id := range []string{"token-rotation-policy", "unrelated-thing"} {
		if _, err := s.WriteMemory(t.Context(), MemoryInput{
			ID: id, Projects: []string{"a-project"}, Type: "decision", Body: "Something about " + id + ".",
		}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := s.WriteMemory(t.Context(), MemoryInput{
		ID: "token-rotation-window", Projects: []string{"a-project"}, Type: "decision", Body: "A second note on the same thing.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.Related, ",") != "token-rotation-policy" {
		t.Errorf("related = %q, want the memory that shares its words", got.Related)
	}
}

// The push scan is the last chance to stop a secret. This is the first, and it
// has to leave nothing behind: not the file, not a temporary one.
func TestASecretNeverReachesTheDisk(t *testing.T) {
	s := ready(t)
	secret := "AKIA" + strings.Repeat("Q", 16)

	_, err := s.WriteMemory(t.Context(), MemoryInput{
		ID: "leak", Projects: []string{"a-project"}, Type: "reference", Body: "aws_key = " + secret,
	})
	if !IsRefusal(err) {
		t.Fatalf("got %v, want a refusal", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Error("the refusal repeats the secret it is refusing")
	}
	if !strings.Contains(err.Error(), "AWS access key id") {
		t.Errorf("the refusal does not say what it found: %s", err)
	}

	if _, err := os.Stat(memory.MemoryPath(s.Dir, "leak")); !os.IsNotExist(err) {
		t.Error("the memory was written anyway")
	}
	entries, err := os.ReadDir(memory.MemoriesDir(s.Dir))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), tempPrefix) {
			t.Errorf("a temporary file was left behind: %s", e.Name())
		}
	}
}

func TestASecretInAPendingListIsRefusedAndTheOldListStays(t *testing.T) {
	s := ready(t)
	path := memory.PendingPath(s.Dir, "a-project")
	before := read(t, path)

	_, err := s.WritePending(t.Context(), "a-project", "# Pending\n\n## Next\n- [ ] use token: "+strings.Repeat("k", 16)+"\n", "")
	if !IsRefusal(err) {
		t.Fatalf("got %v, want a refusal", err)
	}
	if read(t, path) != before {
		t.Error("the refused write changed the pending list")
	}
}

func TestSupersedingKeepsBothAndPointsForward(t *testing.T) {
	s := ready(t)
	write := func(id, body, supersedes string) MemoryResult {
		t.Helper()
		got, err := s.WriteMemory(t.Context(), MemoryInput{
			ID: id, Projects: []string{"a-project"}, Type: "decision", Body: body, Supersedes: supersedes,
		})
		if err != nil {
			t.Fatalf("writing %s: %v", id, err)
		}
		return got
	}

	write("rotate-hourly", "Tokens rotate every hour.", "")
	second := write("rotate-quarter-hourly", "Tokens rotate every fifteen minutes.", "rotate-hourly")
	if second.Superseded != "rotate-hourly" {
		t.Errorf("the result does not say what it replaced: %+v", second)
	}

	old := memory.ParseDoc(read(t, memory.MemoryPath(s.Dir, "rotate-hourly")))
	if got := old.Fields.Str("superseded_by"); got != "rotate-quarter-hourly" {
		t.Errorf("the old memory points at %q, want the new one", got)
	}
	if got := old.Fields.Str("updated"); got != "2026-03-04T10:00:00Z" {
		t.Errorf("the old memory's stamp is %q, want the moment it was superseded", got)
	}
	if !strings.Contains(old.Body, "every hour") {
		t.Error("the old memory lost its body; superseding is not deleting")
	}

	// Both are still found: asking why something changed needs both answers.
	if got := memory.Search(s.Dir, memory.SearchOptions{Query: "rotate"}); len(got) != 2 {
		t.Errorf("search found %d memories, want both versions", len(got))
	}

	// A chain is allowed.
	write("rotate-on-use", "Tokens rotate on use.", "rotate-quarter-hourly")
	middle := memory.ParseDoc(read(t, memory.MemoryPath(s.Dir, "rotate-quarter-hourly")))
	if got := middle.Fields.Str("superseded_by"); got != "rotate-on-use" {
		t.Errorf("the middle of the chain points at %q", got)
	}
}

func TestSupersedingRefusals(t *testing.T) {
	s := ready(t)
	if _, err := s.WriteMemory(t.Context(), MemoryInput{
		ID: "first", Projects: []string{"a-project"}, Type: "decision", Body: "One.",
	}); err != nil {
		t.Fatal(err)
	}

	t.Run("a memory that does not exist", func(t *testing.T) {
		_, err := s.WriteMemory(t.Context(), MemoryInput{
			ID: "second", Projects: []string{"a-project"}, Type: "decision", Body: "Two.", Supersedes: "ghost",
		})
		if !IsRefusal(err) {
			t.Fatalf("got %v, want a refusal", err)
		}
		if _, err := os.Stat(memory.MemoryPath(s.Dir, "second")); !os.IsNotExist(err) {
			t.Error("the new memory was written even though the refusal stood")
		}
	})

	t.Run("itself", func(t *testing.T) {
		_, err := s.WriteMemory(t.Context(), MemoryInput{
			ID: "first", Projects: []string{"a-project"}, Type: "decision", Body: "One.", Overwrite: true, Supersedes: "first",
		})
		if !IsRefusal(err) {
			t.Fatalf("got %v, want a refusal", err)
		}
	})

	t.Run("a cycle", func(t *testing.T) {
		if _, err := s.WriteMemory(t.Context(), MemoryInput{
			ID: "second", Projects: []string{"a-project"}, Type: "decision", Body: "Two.", Supersedes: "first",
		}); err != nil {
			t.Fatal(err)
		}
		// first is already superseded by second; second must not close the loop.
		_, err := s.WriteMemory(t.Context(), MemoryInput{
			ID: "first", Projects: []string{"a-project"}, Type: "decision", Body: "One again.", Overwrite: true, Supersedes: "second",
		})
		if !IsRefusal(err) {
			t.Fatalf("got %v, want a refusal", err)
		}
		if !strings.Contains(err.Error(), "close a loop") {
			t.Errorf("the message is %q", err)
		}
	})
}

func TestWritePendingReplacesAndReportsWhatItParsed(t *testing.T) {
	s := ready(t)
	content := "# Pending — A Project\n\n## In progress\n- [ ] one\n- [x] done already\n\n## Blocked\n- [ ] waiting\n"

	got, err := s.WritePending(t.Context(), "a-project", content, "")
	if err != nil {
		t.Fatal(err)
	}
	if read(t, got.Path) != content {
		t.Error("the file is not what was sent")
	}
	if len(got.Sections) != 2 {
		t.Fatalf("sections = %+v, want two", got.Sections)
	}
	if got.Sections[0].Open != 1 || got.Sections[0].Done != 1 {
		t.Errorf("first section = %+v, want one open and one done", got.Sections[0])
	}

	if _, err := s.WritePending(t.Context(), "ghost", "# Pending\n", ""); !IsRefusal(err) {
		t.Errorf("writing to a project that does not exist gave %v, want a refusal", err)
	}
}

// A base that is not the file's version is refused and the file stays; a base
// that is goes through. A missing file is the version of an empty one.
func TestWritePendingRefusesAListThatChangedSinceItsBase(t *testing.T) {
	s := ready(t)
	path := memory.PendingPath(s.Dir, "a-project")
	before := read(t, path)

	if _, err := s.WritePending(t.Context(), "a-project", "# Pending\n\n## Next\n- [ ] mine\n",
		memory.PendingVersion([]byte("something else"))); !IsRefusal(err) {
		t.Fatalf("a stale base gave %v, want a refusal", err)
	}
	if read(t, path) != before {
		t.Error("the refused write changed the file")
	}

	got, err := s.WritePending(t.Context(), "a-project", "# Pending\n", memory.PendingVersion([]byte(before)))
	if err != nil {
		t.Fatalf("the current base was refused: %v", err)
	}
	if got.Version != memory.PendingVersion([]byte("# Pending\n")) {
		t.Errorf("the result's version is %s, not the version of what was written", got.Version)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WritePending(t.Context(), "a-project", "# Pending\n", memory.PendingVersion(nil)); err != nil {
		t.Errorf("the version of no file was refused for a missing file: %v", err)
	}
}

func TestUpsertProject(t *testing.T) {
	isolate(t, true)
	s := newStore(t, Options{})

	description := "What it is."
	got, err := s.UpsertProject(t.Context(), ProjectInput{
		Slug: "new-thing", Name: "New Thing", Services: []string{"api"}, Description: &description,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Created {
		t.Error("a new project was not reported as created")
	}

	want := "---\nslug: new-thing\nname: New Thing\nstatus: active\nservices: [api]\ncreated: 2026-03-04T10:00:00Z\nupdated: 2026-03-04T10:00:00Z\n---\n\n# New Thing\n\nWhat it is.\n"
	if on := read(t, got.Path); on != want {
		t.Errorf("INDEX.md is:\n%q\nwant:\n%q", on, want)
	}
	if on := read(t, memory.PendingPath(s.Dir, "new-thing")); on != "# Pending — New Thing\n" {
		t.Errorf("pending.md is %q", on)
	}

	t.Run("an update touches only what it is given", func(t *testing.T) {
		if _, err := s.UpsertProject(t.Context(), ProjectInput{Slug: "new-thing", Status: "paused"}); err != nil {
			t.Fatal(err)
		}
		after := read(t, got.Path)
		if !strings.Contains(after, "status: paused") || !strings.Contains(after, "name: New Thing") {
			t.Errorf("the update changed the wrong things:\n%s", after)
		}
		if !strings.Contains(after, "What it is.") {
			t.Errorf("the description was dropped:\n%s", after)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		if _, err := s.UpsertProject(t.Context(), ProjectInput{Slug: "Not Kebab", Name: "x"}); !IsRefusal(err) {
			t.Errorf("an invalid slug gave %v", err)
		}
		if _, err := s.UpsertProject(t.Context(), ProjectInput{Slug: "nameless"}); !IsRefusal(err) {
			t.Errorf("creating without a name gave %v", err)
		}
		if _, err := s.UpsertProject(t.Context(), ProjectInput{Slug: "new-thing", Status: "sleeping"}); !IsRefusal(err) {
			t.Errorf("an invalid status gave %v", err)
		}
	})
}

// A pending list with no INDEX.md beside it — left by a merge, or written by
// hand — is somebody's work. Creating the project around it used to replace it
// with the empty heading a new project starts with.
func TestCreatingAProjectKeepsAPendingListAlreadyThere(t *testing.T) {
	isolate(t, true)
	s := newStore(t, Options{})
	pending := memory.PendingPath(s.Dir, "orphan")
	if err := os.MkdirAll(filepath.Dir(pending), 0o755); err != nil {
		t.Fatal(err)
	}
	const mine = "## Next\n\n- [ ] keep me\n"
	if err := os.WriteFile(pending, []byte(mine), 0o644); err != nil {
		t.Fatal(err)
	}

	got, err := s.UpsertProject(t.Context(), ProjectInput{Slug: "orphan", Name: "Orphan"})
	if err != nil {
		t.Fatal(err)
	}
	if !got.Created {
		t.Fatal("the project was not created")
	}
	if on := read(t, pending); on != mine {
		t.Errorf("pending.md is %q, want what was already there", on)
	}
}

func TestCommit(t *testing.T) {
	s := ready(t)

	t.Run("one session, one commit", func(t *testing.T) {
		got, err := s.Commit(t.Context(), "save(a-project): the first batch")
		if err != nil {
			t.Fatal(err)
		}
		if !got.Committed || got.SHA == "" {
			t.Fatalf("commit = %+v, want it recorded", got)
		}
		if len(got.Files) < 2 {
			t.Errorf("files = %q, want everything written so far", got.Files)
		}
		if got.HasRemote {
			t.Error("a store with no hub says it has one")
		}
	})

	t.Run("nothing new is not a failure", func(t *testing.T) {
		got, err := s.Commit(t.Context(), "save: again")
		if err != nil {
			t.Fatalf("committing a clean store: %v", err)
		}
		if got.Committed {
			t.Error("it committed with nothing to commit")
		}
	})

	t.Run("the store never carries a co-author trailer", func(t *testing.T) {
		writeSomething(t, s)
		got, err := s.Commit(t.Context(), "save: work\n\nCo-Authored-By: Some Model <noreply@example.invalid>\n")
		if err != nil {
			t.Fatal(err)
		}
		if got.StrippedTrailers != 1 {
			t.Errorf("stripped %d trailers, want one", got.StrippedTrailers)
		}
		if message, _ := s.Repo().Try("log", "-1", "--format=%B"); strings.Contains(message, "Co-Authored-By") {
			t.Errorf("the trailer reached the history:\n%s", message)
		}
	})

	t.Run("an empty message is refused", func(t *testing.T) {
		if _, err := s.Commit(t.Context(), "  \n"); !IsRefusal(err) {
			t.Errorf("got %v, want a refusal", err)
		}
	})
}

func TestCommitWithoutAnIdentitySaysHowToFixIt(t *testing.T) {
	isolate(t, false)
	s := newStore(t, Options{})
	if _, err := s.UpsertProject(t.Context(), ProjectInput{Slug: "a-project", Name: "A Project"}); err != nil {
		t.Fatal(err)
	}

	_, err := s.Commit(t.Context(), "save")
	if !IsRefusal(err) {
		t.Fatalf("got %v, want a refusal", err)
	}
	if !strings.Contains(err.Error(), "user.email") {
		t.Errorf("the message does not say how to fix it: %s", err)
	}
}

// A reader holds no lock, so it must never catch a file half-written.
func TestAReaderNeverSeesHalfAFile(t *testing.T) {
	s := ready(t)
	body := strings.Repeat("a line of a memory that is long enough to be written in pieces\n", 400)

	first := MemoryInput{ID: "big", Projects: []string{"a-project"}, Type: "reference", Body: body, Overwrite: true}
	second := first
	second.Body = strings.ToUpper(body)
	if _, err := s.WriteMemory(t.Context(), first); err != nil {
		t.Fatal(err)
	}

	path := memory.MemoryPath(s.Dir, "big")
	wantA := s.newMemory(first, "2026-03-04T10:00:00Z")
	wantB := s.newMemory(second, "2026-03-04T10:00:00Z")

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			content, err := os.ReadFile(path)
			if err != nil {
				continue // the rename is atomic, but an open can still race a replace
			}
			if got := string(content); got != wantA && got != wantB {
				t.Errorf("a reader saw a file that is neither version, %d bytes long", len(got))
				return
			}
		}
	}()

	for i := 0; i < 20; i++ {
		in := first
		if i%2 == 1 {
			in = second
		}
		if _, err := s.WriteMemory(t.Context(), in); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	wg.Wait()
}

// Several agents write to one store at once. Every write must land.
func TestConcurrentWritesAllLand(t *testing.T) {
	s := ready(t)

	const writers = 8
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, err := s.WriteMemory(t.Context(), MemoryInput{
				ID:       "fact-" + string(rune('a'+n)),
				Projects: []string{"a-project"},
				Type:     "decision",
				Body:     "One of many written at the same time.",
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent write failed: %v", err)
		}
	}

	found := memory.MemoriesForProject(memory.LoadMemories(s.Dir), "a-project")
	if len(found) != writers {
		t.Errorf("%d memories landed, want %d", len(found), writers)
	}
	if _, err := s.Commit(t.Context(), "save: all of them"); err != nil {
		t.Fatal(err)
	}
	if s.Repo().Status().Dirty {
		t.Error("the tree is dirty after committing everything")
	}
}

// Writing files concurrently is safe on its own: each one lands atomically under
// its own name. Committing is not, because git has one index and one HEAD, and
// two commits at the same time collide on them. This is what the lock is for, and
// it is the failure the previous version of mnemo actually hit.
func TestConcurrentSavesDoNotCollideInGit(t *testing.T) {
	s := ready(t)

	const savers = 6
	var wg sync.WaitGroup
	errs := make(chan error, savers*2)
	for i := 0; i < savers; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, err := s.WriteMemory(t.Context(), MemoryInput{
				ID:       "saved-" + string(rune('a'+n)),
				Projects: []string{"a-project"},
				Type:     "decision",
				Body:     "Written and committed at the same time as the others.",
			})
			errs <- err
			_, err = s.Commit(t.Context(), "save: one of several at once")
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("a concurrent save failed: %v", err)
		}
	}

	if s.Repo().Status().Dirty {
		t.Error("something was written but never committed")
	}
	files, _ := s.Repo().Try("ls-tree", "-r", "--name-only", "HEAD")
	for i := 0; i < savers; i++ {
		want := "memories/saved-" + string(rune('a'+i)) + ".md"
		if !strings.Contains(files, want) {
			t.Errorf("%s is not in the history:\n%s", want, files)
		}
	}
}

func TestStoreFilesAreNeverWrittenOutsideTheStore(t *testing.T) {
	s := ready(t)
	outside := filepath.Join(filepath.Dir(s.Dir), "outside.md")

	for _, slug := range []string{"../outside", "a-project/../../outside"} {
		if _, err := s.WritePending(t.Context(), slug, "# Pending\n", ""); !IsRefusal(err) {
			t.Errorf("a slug that climbs out gave %v, want a refusal", err)
		}
	}
	if _, err := os.Stat(outside); !os.IsNotExist(err) {
		t.Error("something was written outside the store")
	}
}

// Another agent saving right now is not mnemo being broken: it is a reason to
// wait a moment and try again. Reported as an unexpected failure the caller
// would stop instead of retrying.
func TestWaitingTooLongForTheLockIsAdvice(t *testing.T) {
	isolate(t, true)
	s := newStore(t, Options{})
	writeSomething(t, s)

	// Someone else is holding it and will not let go while this runs.
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.locker.Hold(t.Context(), s.Dir, func() error {
			close(held)
			<-release
			return nil
		})
	}()
	<-held
	defer func() { close(release); <-done }()

	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	_, err := s.Commit(ctx, "save: while someone else has it")

	if err == nil {
		t.Fatal("two writers held the store at once")
	}
	if !IsRefusal(err) {
		t.Fatalf("got %T (%v), want a refusal the agent can act on", err, err)
	}
	for _, want := range []string{"Another writer is holding the store", "try again"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
}
