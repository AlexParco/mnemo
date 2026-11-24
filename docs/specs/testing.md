# Testing

The test suite is the executable spec: the store, the card, sync and the mailbox are defined by what
these tests require of them, and this document is the list of those behaviours.

## Rules

- **Every test has a negative control.** A deliberate mutation of the code must make it fail. A test
  that still passes with the behaviour broken proves nothing. The controls are automated; see
  [Negative controls](#negative-controls).
- **Real processes over imports** wherever a boundary exists: the built binary, real MCP clients,
  real git, real HTTP. Unit tests cover parsers and algorithms.
- **Hermetic environment.** No test can reach the developer's store, hub, config, tools or SSH.
  CI runs the suite and the controls with `GIT_CONFIG_GLOBAL=/dev/null` and
  `GIT_CONFIG_NOSYSTEM=1`, as on a machine that has never configured git: hubs created with a bare
  `git init --bare` took the developer's `init.defaultBranch`, and seven tests that push and clone
  `main` passed on every laptop and failed on a fresh one. A test names the branch, as the code does.
- **Nothing a test starts outlives it.** That includes the tunnel keeper, which is detached on
  purpose and so is stopped by nothing else: a test whose commands may start one registers a cleanup
  that stops it, looking twice a moment apart so a keeper started as the test ended is caught too.
  Two `connect` tests once left a keeper and its ssh stand-in running for ever, forwarding to a
  server that was gone. `pgrep -af "mnemo tunnel"` after a run shows nothing new. What a test
  builds goes too: the ssh stand-in is built beside the package's mnemo binary, in the directory
  `TestMain` removes, after one temporary directory per run was once left behind.
- **Race detector on.** The suite runs with `go test -race`.
- **Deterministic.** Clocks and random sources are injected where the behaviour depends on them:
  retention, leases, dates in files, tokens in ids.
- **The docs name what exists.** `internal/archtest` reads `README.md` and every Markdown file
  under `docs/`, and fails on a path of this repository that one names and that is not there — a
  package, a script, a fixture directory. This spec described a harness in a `testutil` package long
  after that package was dropped, and nothing noticed, because no other test reads prose. A path cut
  short by a placeholder is checked up to the placeholder. `docs/ideas.md` is left out: it quotes
  other projects' layouts on purpose.
- **The spec quotes what the code says.** `docs/specs/mcp.md` quotes every tool's description, and
  a test in `internal/mcpserver` fails when one differs from the code's, ignoring line breaks. The
  spec once kept telling agents to rebuild a pending list from the parse, long after the code had
  stopped saying so because that rebuild dropped the user's prose.
- **Skipping is not passing.** A test that needs `git` fails in CI when it is missing, instead of
  skipping.

## Harness

There is no shared harness package: each package keeps the few helpers its tests need, next to them,
so a helper never imports what the dependency table forbids the package itself (see
[architecture.md](../architecture.md)). What they provide:

- **An isolated environment per test**, so nothing of the developer's own store, config or git setup
  leaks in:
  - `isolate` in `internal/gitx` and `internal/store` points `HOME`, `USERPROFILE` and
    `XDG_CONFIG_HOME` at `t.TempDir()`, sets `GIT_CONFIG_GLOBAL` to a temporary file (with a test
    identity when asked) and `GIT_CONFIG_NOSYSTEM=1`, and clears the git identity variables;
    `internal/mcpserver/write_test.go` does the same for its git tests.
  - `isolate` in `internal/config` points `HOME` and `USERPROFILE` at `t.TempDir()` and clears the
    XDG directories and every `MNEMO_*` variable.
  - `machine` in `internal/cli` builds the environment a mnemo process runs with: `HOME` and the
    XDG directories in `t.TempDir()`, a store there when asked; `mailboxEnv` adds a mailbox
    directory to it. Tests that commit add `GIT_CONFIG_GLOBAL` and `GIT_CONFIG_NOSYSTEM=1`.
- **The binary**, built once per package run by `binary` in `internal/cli/serve_test.go` and removed
  by its `TestMain`, for the tests that run mnemo as a process. It is built without the race
  detector; the race detector covers the same code through the in-process tests, because CI runs
  the suite with `go test -race ./...`.
- **The fixture store** in `testdata/store/`, read by the `internal/memory` tests. It is an old store
  and is never modified, so every change is tested against data written before it.
- **Hubs:** bare repositories created with `git init --bare -b main` in temporary directories
  (`newHub` in `internal/gitx` and `internal/store`), with two or more clones acting as machines.
  The branch is named explicitly: a hub that took the machine's default branch passed on every
  laptop set to `main` and failed on a fresh CI runner.
- **An ssh stand-in**, `internal/cli/testdata/fakessh`, built beside the binary. It reads the `-L`
  specification and forwards TCP locally, so the tunnel keeper and `connect` run their real loops
  without an SSH server. `claude`, `codex` and `opencode` are not stubbed: the integrations edit the
  tools' config files, which the tests create in the temporary home, and the one check that needs
  `claude` itself skips when it is not installed.
- **MCP clients:** the SDK's client over the command transport for stdio, and over the Streamable
  HTTP transport for the server.

## What is tested

Each list below is behaviour, not a test-per-function list.

### Store

- The frontmatter round trip is byte-exact for every fixture file, including CRLF line endings and a
  body that contains a `---` rule.
- Frontmatter parsing: lists, scalars, quotes and empty items. A scalar `projects` reads as a list.
  A missing or unterminated block gives nothing.
- Editing one field rewrites only that line, keeps indentation, and appends a missing key.
- Pending parsing: unknown sections are kept in file order, only checkbox items count, items before
  a heading are dropped, a repeated heading accumulates, and core order is deterministic with both
  languages present.
- Machine flags mark only other machines, ignoring padding and case after normalisation.
- Project filtering: a longer slug is not a match, a mention in a body is not a tag, a scalar
  `projects` still matches, dotfile memories are included, and ordering is by type and then stable.
- Summaries strip leading markers, and an empty body has no summary.
- Overview order and counts, including orphans and projects with no memories or pending file.
- Stamps are ordered as moments: a later time of the same day first, two zones compared by the
  moment and not the text, a day alone after a time on that day, and a value that is no stamp
  after every stamp. The overview puts a project stamped in another zone where its moment goes.
- A write is stamped to the second with the machine's offset; an overwrite moves `updated` and
  keeps `created`; a memory written before stamps existed is not given a `created`.
- Search: case-insensitive, a spaced query matches a kebab-case id, every term must appear, filters
  compose, and the limit holds.
- Writing a memory gives exactly the schema shape, and optional fields appear only when given. It
  refuses what the schema forbids, and a project must exist first. An existing id needs overwrite,
  and overwriting keeps unknown keys and the original author. Near-duplicates are reported.
- Pending replacement reports what it parsed and refuses an unknown project.
- Project creation writes both files. An update touches only the given fields. Creating needs a name
  and a valid slug.
- Commit writes one commit per batch and reports that it is not on the hub. It strips
  `Co-Authored-By`, treats a clean store as no commit, and refuses without an identity, saying how to
  fix it.
- Bootstrap provisions a fresh store and is idempotent. The schema it writes is the embedded
  template. A store inside another repository gets its own. A remote is wired without adoption when
  the hub is empty. A hub never overwrites a store with content. An unreachable hub does not block a
  local store. A second machine adopts the hub's memory.
- Destructive operations:
  - the plan separates exclusive memories from shared ones;
  - applying keeps shared memories with exactly what remains;
  - untagging is surgical;
  - a slug in prose and a longer slug survive;
  - dangling links are reported, never repaired;
  - each operation makes its own named commit;
  - unknown targets are refused with the real slugs;
  - a change after planning invalidates the token;
  - a wrong token deletes nothing, and a second apply cannot happen;
  - uncommitted work is never folded in;
  - rename retags keeping overlap and order, leaves prose alone and ignores longer slugs;
  - rename refuses a merge, an invalid slug and a no-op.
- Lock: a second holder waits and times out; releasing lets a waiter in, and releasing twice is
  harmless; two directories do not block each other; a nested acquire times out instead of waiting
  for itself forever; the lock file is outside the directory it guards, and two names for one
  directory share it.
- Lock, across processes: a second process is kept out while this one holds it, and gets in once it
  is released. Running out of time against that process is reported as a lock timeout naming the
  file, never as a context error the caller did not set.
- Lock: below a symbolic link, a store's lock is the same file before the store exists and after.
- Concurrency: many processes writing to one store at once all land, and the tree is left clean.
- Editing one field rewrites the last line of a key written twice, the one the parser reads, so a
  rename retags a memory whose `projects` a merge repeated.
- A pending item too long for the budget keeps its machine stamp: the stamp is found on the whole
  line and only the rest is cut. A text that fits is kept as written.
- Reads refuse a slug that is not kebab-case: `../x` and `./x` read no project, exist as none, render
  no card and load nothing, although both reach real files.
- A directory without an `INDEX.md` is not a project for the orphan count: a memory tagged only with
  one is an orphan.
- The card's header is the project as read: an empty status shows `?`, as everywhere else.
- Creating a project keeps a pending list that is already there.
- A line break in a name, an author or a services or tags item, and a comma or a bracket inside a
  list item, are refused before the lock is taken, proved by holding the lock throughout.
- Bootstrap: a hub unreachable at the first bootstrap is adopted at a later one while the store has
  no commits, its untouched templates making way for the hub's, and the branch then tracks the hub.
- Destructive operations: a rename or a forget that fails halfway puts the store back: the same
  files, a clean tree and no new commit.

### Config

- The defaults with nothing set, every path in the table; asking where the store is does not create
  it. The XDG variables move all of them, and a relative XDG value is ignored and reported.
- A flag beats the environment, which beats the file, which beats the default, for every setting,
  and each one says where its value came from. A variable set to blank counts as unset.
- A path beginning with `~` means the home directory; `~user` is left alone.
- A relative path is pinned to the working directory when it is read.
- `MNEMO_AUTOPUSH` is on for anything but `0`, `false` and `no`. `autopush = false` written in the
  file is a decision and is reported as one; a file that never mentions it reports the default, and
  a save does not invent the key.
- The machine label is normalised, and a label that normalises to nothing says what to type.
- A missing file is not an error. Broken TOML names the file.
- A rewrite keeps every key mnemo does not understand, including fields inside a `[[remotes]]`
  entry, and does not turn mnemo's own keys into unknown ones.
- The file is written `0600` in a `0700` directory, a client's credential survives it, no temporary file is
  left behind, and the destination is replaced by a rename — proved with a hard link, because
  nothing else tells a rename from a write in place after the fact.
- The agent name and the tool come only from the environment and never reach the file.

### Store, concurrency and safety

- Atomic writes: a reader polling during writes never sees a partial file, and stale temporary files
  are cleaned.
- Slug and id validation rejects path traversal in every tool that takes one.
- Broken-link reports exclude the files of the project being deleted.
- Goroutines inside one process serialise through the in-process mutex and the file lock together.
- A reader polling a file while it is rewritten always sees one whole version, never a mixture.
- Saving concurrently does not collide in git: every memory reaches the history and the tree is
  clean afterwards.
- A write carrying a secret is refused, and nothing reaches the disk: the memory file does not
  exist afterwards, and neither does a temporary file. The refusal names the rule and does not
  repeat the value.
- A pending list carrying a secret is refused the same way, and the previous list is untouched.
- Superseding keeps both memories: the old one gains the new one's id and a new date, the new one
  is written, and a search still finds both. A chain of three reads in order, and a memory that
  would supersede something that already supersedes it is refused.
- Superseding something that does not exist is refused, and writes nothing.
- Retiring a store: the plan counts what is there; a confirmation from a plan that no longer matches
  is refused; unpushed commits and a dirty worktree refuse unless forced; the default moves the
  store aside and the copy holds every file; a name already taken gets a counter; purging leaves
  nothing; the state directory is untouched, the store's lock file included; a store with a hub it
  never pushed to (an unknown unpushed count) refuses unless forced, saying mnemo could not tell what
  reached the hub; the hub is never contacted, proved by a bare
  repository that is byte-identical afterwards; the config still points at the same remote, and the
  next save builds a fresh store.

### Rule texts

- Every text is there and none is empty, and a text that ships with a `{{NAME}}` left in it fails.
- `CONFIRMATION_RULE` contains `CONFIRM_NOTE` word for word, and the guide contains each rule word
  for word, with all seven of its headings.
- Inclusion nests, an unknown name is refused, and a cycle is reported instead of recursing until
  the program dies.
- The bindings and the files must match, proved against a `rules/` that is wrong on purpose: a file
  nothing is bound to, and a binding with no file. Both stop the program at startup.
- Every text is bound and none is empty, checked against the names the specs give rather than
  against the table itself: `Names` and `Text` read the same map, so asking whether one knows what
  the other lists is asking a table about itself, and two of that test's three assertions could
  never fire.
- `MAILBOX_RULE` is read for what it says, not only for arriving intact: that the sender's name is
  claimed rather than verified, that silence is not permission, that reading a project is not acting,
  that a group message was not addressed to this agent in particular, and that a sender blocked on
  an answer has to be told the message arrived. It is the only text checked this way, because it is
  the only one an agent reads while deciding what to do about something a stranger sent it.
- Every marked region of every `.md` file of every skill is byte-identical to the text it names.
  Which skill carries which rule is a table, not a global set: two skills quote `SAVE_CRITERION`,
  and either copy could rot while the other kept the check green. A skill missing from the table,
  or a rule a skill quotes that the table does not expect, is reported.
- A region that cannot be read is reported rather than skipped. A trailing space after the marker,
  a CRLF line ending or a misspelt closing marker would otherwise take a wrong copy out of the
  comparison in silence, which is worse than the wrong copy.
- A skill directory that is a symlink is still walked.
- No text contains an emoji.
- The instructions stay under 1400 bytes and still name `mnemo_load_project`, `mnemo_push` and the
  `mailbox_*` tools.

### MCP, the read-only tools

- The card is the first block of a load, and carries no JSON. `detail: card` returns the card and
  the machine block, and nothing else.
- Every unchecked pending item comes back; ticked ones are capped at the 20 most recent, and a
  block says how many were left out and that nothing was deleted.
- An unknown slug is refused and names the real slugs. A missing store is a different refusal from
  an empty one.
- An empty search tells the agent to say so rather than fill the gap; a search that hit its limit
  says it was cut.
- Reading a memory returns the raw file and its fields; a missing one says to search first.
- Status without a slug does not carry a project; with one it reports the counts, what belongs to
  another machine, how many are ticked, and what comes next.
- The machine block carries the machine rule, what belongs elsewhere, and the warning not to read
  the card as a history.
- JSON is indented by two spaces and does not escape `<`, `>` or `&`.
- Every tool has a name, a description, a handler and a closed object schema whose every property
  is described and whose required fields exist.

### The binary over stdio

Against the built binary, started as a tool starts it, with a real MCP client over a pipe. Calling
the command in-process would skip the part most likely to be wrong.

- It offers the memory tools, and loading a project returns the card as its first block, carrying
  what is left and not what is finished.
- The machine label reaches the answer, which is what decides whether a stamped pending item is
  this machine's to act on.
- Starting the server does not create a store: a machine that has never saved is told so, and the
  directory is still absent afterwards.
- Nothing but the protocol reaches stdout. Proved with a setting mnemo cannot honour: the warning
  goes to stderr and the session survives it.
- `mnemo version` prints the version the package carries.

### MCP, the write tools

- Bootstrap says what it created, tells a store with no hub how to get one, and calling it again
  says there was nothing to do. A machine with no git identity is warned then, not at the first
  commit weeks later.
- Creating a project explains its empty pending list; updating one touches only the fields given.
  Both say the work is not committed.
- Writing a memory reports where it went and that it is not committed. An existing id needs
  `overwrite` and the refusal leaves the old body alone. A project that does not exist is refused
  by name and nothing is written.
- A secret is refused before anything reaches the disk, for a memory and for a pending list alike,
  and the refusal never repeats the value.
- Replacing a pending list hands back what mnemo parsed: every section with its open and done
  counts, because the file was replaced wholesale.
- Two chats that loaded the same pending list: the first write is accepted with the version it
  loaded, the second is refused with the same one, the first one's item is still in the file, and
  loading again gives a version that is accepted and keeps both. The version a write hands back is
  the one the next load gives. In the store: a stale base changes nothing, the current one is
  accepted, and a missing file is the version of an empty one.
- A commit names the sha and the files, says a store with no remote lives only on this machine,
  reports a stripped `Co-Authored-By` trailer, and a second commit with nothing to do says so.
- A connection that may read but not write refuses every write tool by saying so, rather than
  crashing on a store that is not there.
- The whole bootstrap report, including the half that only happens on a machine with a hub: the
  hub is named, a store that has one is not advised to set one, and a second machine is told it
  adopted what was already there.
- A write carries every argument it was given: services, tags and author reach the file, overwrite
  really replaces and reports "Updated", and a near-duplicate is named.
- A commit on a machine with a hub says the work has not left it, and names the files.
- The write tools' schemas are enforced too: a missing required argument, a type or a status
  outside its enum, and a memory belonging to no project are all refused before a handler runs.
- End to end through the binary: a whole session — create, write, replace pending, commit — leaves
  the files a later session reads, and the next load shows the open item and not the finished one.

**A refusal and a failure are told apart by what they say**, not by the error flag, which both set.
A helper that only checked the flag would let the whole classification be deleted with every test
still passing, which is how it was found.

### Refusing rather than guessing

- A machine with no home directory has nowhere to keep a store: `mnemo serve` refuses, says why,
  and the directory it was started in is still empty afterwards. Proved against the binary.
- A store with no path is refused by name, with what to set.
- A load carries `pending.md` itself, not only the parse of it: the prose and the full text of a
  long item are in the answer, because the tool that rewrites the file replaces the whole of it.
- The refusal on an existing memory names both ways out — overwrite for a note still true,
  supersede for a fact that changed — and superseding keeps both.
- Waiting too long for the lock is advice, not a failure: another agent is saving and the caller
  should try again.
- A failed answer accepts no further blocks, so a refusal is always exactly one.

### MCP, talking to the hub

Two machines that really collided, one hub, the same line of the same pending list changed on both.

- A sync with conflicts comes back as three blocks: the detail and the file names, the files
  themselves, and the conflict rule. The files travel with the answer because the agent has to
  merge them and one it fetched separately could already have moved.
- Content that still carries conflict markers is refused, and so is a path outside the store.
- Resolving the last file says to call `mnemo_rebase continue`; resolving an earlier one names what
  is still conflicted.
- Continuing too early is a refusal that names the unresolved file. Aborting puts this machine's
  own work back and leaves no markers behind.
- After the merge, a third machine adopting from the hub sees both sides. That is the whole point
  of the rule, and it is checked on the hub rather than locally.
- A push scans first: the refusal is three blocks, the findings name the file, no block repeats the
  value, a wrong acknowledgement is rejected and the right one lets it through.
- No hub is a refusal. Nothing to push is not: the work is already published.

### MCP, the two that can lose memory

- Nothing happens on the first call: the plan reports what would change, carries a confirmation
  value, and ends on the confirm note. The store is untouched afterwards, checked.
- A value that was never issued is refused. The same value cannot be used twice, because applying
  changes the plan it described.
- Renaming keeps overlap, leaves a longer slug that contains the shorter one alone, and says the
  other machines still have the old slug until it is pushed.
- Deleting a project deletes only what was tagged with it alone, and the surviving memories are
  **named**, not counted: a number does not let anyone check the one promise that makes the
  operation safe.
- Links left pointing at a deleted memory are reported and not repaired, and the file that holds
  one still holds it afterwards.
- Deleting a memory does not take its project with it, and an unknown target names the real ones.

### Half a merge

The state a sync leaves behind, and the one where a wrong move loses a session.

- Nothing writes while the store is mid-rebase. Git allows it and says nothing, the commit is
  folded into the rebase, and aborting then destroys it without stashing it — so the whole of a
  session's memory can go because an agent did the two things it was told to do in the wrong order.
- Nothing that returns memory is read either: the files carry conflict markers, and the card an
  agent is told to print verbatim would show a user half a merge as fact.
- `mnemo_status` still answers, and names what to call: it is how a fresh session finds out at all.
- Aborting says what it cost — the hub's memory is still unmerged and the same conflict returns —
  and the store is writable again afterwards.
- Resolving is only for the files a sync left conflicted. Any other path is refused, and a
  committed memory is byte-identical afterwards.
- A merge is not refused for a flagged value that was already in the conflicted file: that value
  came from a commit on one side, so refusing would make the only correct merge impossible and the
  machine could never pull again. A value the merge adds is still refused, and the refusal tells the
  agent not to delete the line to get past it.
- A hub that is gone is a refusal, for a pull and for a push: reported as success the agent tells
  the user their memory is somewhere it is not.
- A file `.gitattributes` marks undiffable is still scanned for secrets.

### MCP, the server

- A client sees every defined tool, with the same description, and each one's annotations match
  the tool table of [mcp.md](mcp.md#tools) rather than matching themselves. The count offered
  equals the count defined.
- The instructions reach the client on the handshake, byte for byte, with the server's name and
  version. They are the only channel that reaches a client supporting neither prompts nor
  resources.
- Arguments are validated against the schema before any handler runs: a value outside an enum, a
  number outside its bounds and an argument the schema does not name are all refused.
- The order of the blocks survives the protocol.
- A refusal arrives as a result with `isError`, not as a protocol error the client reports as a
  broken server.
- A handler that panics is one refusal reading `mnemo failed unexpectedly: ...`, not a dead server.

### Registering mnemo in a tool

Every one of these is a way to damage a file mnemo did not write.

- Codex keeps its comments, its own settings and its trailing comments; the edit is textual for
  exactly that reason, and what is written parses as TOML and says what it should before anything
  reaches the disk.
- **Markers are whole lines, and a block only counts as mnemo's when it contains mnemo's entry.** A
  comment quoting a marker, and marker lines inside a multi-line string, are both left alone —
  matching them as substrings used to cut out everything between them and the real end marker, which
  is most of somebody's configuration.
- One scan finds mnemo's block for adding, removing and `mnemo run`. A begin line with no end line,
  and a second begin line, are refused by add and remove alike. A begin line left behind used to
  reach the end line of a block added after it, and a remove took every table in between.
- A `[mcp_servers.mnemo]` after a top-level inline `mcp_servers = { … }` is refused. TOML forbids it
  and Codex would not start, though the parser used to check the edit accepts it. Dotted keys are
  not refused.
- The mode of the file is kept and a symlink is followed rather than replaced: a config fed from a
  dotfiles repository keeps being fed from it, and a `0600` file carrying provider keys does not
  become world-readable.
- The copy kept beside a config is the file as the person last left it. It is refreshed before a
  change when the file was touched since mnemo last wrote it, and kept when the file is still
  exactly mnemo's own output. A snapshot from the first run loses every later edit, and refreshing
  onto mnemo's own output once replaced the only good copy with a damaged one.
- An `mcpServers.mnemo` in a committed `.mcp.json` that mnemo did not write is refused and never
  deleted — it is usually a teammate's. An `mcp.mnemo` carrying its own flags is somebody's own.
- After installing the plugin, its version is checked against the binary's: a marketplace is a name,
  and a name can serve a different implementation.
- Claude Code's plugin list is read as `claude plugin list --json`, in the shape Claude Code really
  prints. A disabled plugin is neither registered nor added. On a release build, a version that
  cannot be read is a refusal, not an "added". The plugin tests put a stand-in `claude` on the PATH,
  so they run, and their controls fail, on a machine without Claude Code.
- An `.mcp.json` entry with anything in `env` besides `MNEMO_TOOL` is somebody else's, and is neither
  taken over nor deleted.
- JSON edits leave a value that is already right untouched, so a pretty-printed up-to-date entry is
  "already up to date". A new entry goes in indented like its object, with its keys in a fixed
  order. Adding again does not re-enable an opencode entry the person disabled.
- Writing keeps the file's mode whatever the umask, and follows a symlink whose target does not
  exist yet.
- Adding twice says nothing changed. A binary that moved rewrites the one entry and does not
  duplicate it. Removing leaves the person's own settings and says nothing to remove the second
  time.
- An entry mnemo did not write is refused, named, and left byte-identical — for Codex and for
  opencode, adding and removing alike.
- An opencode file that is not plain JSON is left alone, and the refusal shows the entry to paste.
  A missing file is created with its schema.
- Every file is replaced by a rename, proved with a hard link.
- The `.mcp.json` route says what it does not give: no mailbox monitor, no `/mnemo:*` commands.
- A plugin install that fails hands back what the tool said and the two commands to run by hand.
  A marketplace that is already added counts as success.

### Settings, from the terminal

- Usage errors have their own exit code, so a script can tell a mistyped command from one that ran
  and failed. A refusal is not a usage error.
- `mnemo mcp status` says what is registered, where the store is and whether it exists yet, and
  whether anything leaves this machine.
- Skipping every tool says why, and says a tool can be named to register it anyway.
- With no home directory, registering refuses rather than writing into the current directory, and
  the directory is still empty afterwards.
- Unsetting a key that was never set says nothing changed.
- A machine label that normalises to nothing is warned about, with what to type.
- `mnemo config` names where every value came from, never prints a credential, and names the
  config file.
- `config set` validates before writing: a language mnemo cannot render, an autopush that is
  neither true nor false, and a machine label that normalises to nothing are all refused. A label
  is stored normalised. A section another command owns is refused by name.
- A key that is not a setting is refused and the answer lists the ones that are.
- `config unset` really removes the key, so the default applies again and the origin says so.
- `set` says the change does not reach a chat that is already open.
- `mcp add` and `mcp remove` with `--path` and no tool named are a usage error.
- A refusal names the tools nothing was written for, and only those.

### Mailbox

- An agent with no name has memory and no mailbox: sending, reading and claiming are all refused,
  and the refusal says how to get one. That is the whole of the admission control.
- A name with a newline in it is refused by claiming, sending and reading alike, and a record
  written straight into the log with such a `from` is skipped on read. Both reach the line a watcher
  turns into a notification, which is one line by definition.
- A record written straight into the log is read back only as a send could have written it: an `id`
  or `reply_to` not of the id's shape, a `ts` not in the mailbox's layout, a `to` that is neither an
  address nor one of the groups, a `project` that is not kebab-case, or a `tool` with a control
  character in it is skipped. Every one of those is printed outside the fence, and a newline in one
  puts an answer line with another id into the header.
- The liveness check the mailbox uses when nothing is injected sees its own process as alive and a
  child that has exited as gone. On Windows that check opens the process and reads its exit code,
  because `Signal(0)` is refused there and made every holder look dead. The Windows build is vetted
  (`GOOS=windows go vet`) and not run: CI has no Windows runner.
- A prune that drops nothing still counts as the day's prune, so the log is scanned for one at most
  once a day.
- One address, one live instance. A second chat is refused, and the refusal names **the tool that
  has the name**, not the one being turned away, with when it opened. The same instance claiming
  again is a renewal and keeps when it started. Describing a held name, which is what `mnemo run`
  asks before it opens a chat, says the same words, says nothing for a name nobody holds, and says
  nothing for a chat that has gone.
- A caller that does not hold an address cannot retag it: while the holder sits idle, the table
  still names its tool and the next claim refusal still sends the user to the right window.
- A local holder lives while its process does; a remote one lives on a 45-second lease, held while
  the lease lasts and free once it runs out. A closed chat is reaped, so `live` is never inferred.
- Releasing frees a name, and another instance's release does not take one away from its holder.
- A body is trimmed, an empty one is refused, and one over 256 KiB says to send a path instead.
- A group reaches the agents that existed when it was sent, and not one opened afterwards; a direct
  message sent before an agent appeared does wait for it.
- A tool group reaches only that tool, and a tool label derived from a client name never matches one.
- A cursor belongs to the address: a chat that restarts under the same name reads only what arrived
  since, not its whole history.
- A bare name resolves when exactly one address has it, and the refusal for two lists both.
- Sending to yourself, to a group that does not exist, to an address whose name or machine label is
  not lower-case letters, digits and dashes (`bob@Laptop1`, `bob@lap.top`), or with a project that
  does not exist is refused. A reader skips a record whose `to` is not an address, so such a send was
  stored, promised to wait, and never read. An address nobody has used is a warning, not a refusal.
- A reply goes to whoever sent the message, carries the id and inherits the project. Several replies
  are allowed. A message that was not addressed to the caller is refused, and one that is gone says
  how long messages are kept.
- `peers` puts the caller first, then who is there now, then by address, and counts what is waiting
  for each. An address with nothing waiting is forgotten after ninety days; one with unread
  messages never is.
- `peek` reads without the lock, marks nothing read, and gives an unknown address the messages sent
  straight to it and no group messages.
- A line torn by a crash is skipped and the message after it survives. A seq is never reused, even
  after the counter goes backwards.
- A prune never drops a message nobody has read, however old, and never swallows the message being
  sent in the same operation.
- A mailbox left by an earlier install is moved aside, kept, and mentioned once — the second call
  says nothing, because being told at every call is a different thing from being told.
- Waiting returns at once for something already there, times out saying so, and picks up a message
  that arrives while it waits. The ceiling is below the minute a client gives up at.

### MCP, the mailbox tools

- A message crosses from one chat to another and the answer comes back: what the sender is told,
  what the receiver reads, and that reading it is what consumes it — a second read returns nothing
  of the same message, because an agent handed the same request twice acts on it twice.
- The order of the blocks: what happened first, the identity line last. A send says how the answer
  will arrive; a message says how to answer it, by id.
- A message naming a project tells the receiver to load that project's memory before acting, which
  is the whole reason the field exists instead of a pasted body. A reply inherits it.
- Every mailbox answer also carries structured content, which the terminal commands read, and a
  refusal carries none: a command that found some on a refusal would report a message it never sent.
  An empty result is an empty list and never `null`.
- A chat with no name is refused by every tool but `peers`, and told how to get one. `peers` answers,
  because it is how an agent finds out that it has none.
- A chat whose name another live chat holds is refused by every tool but `peers`, with the sentence
  the claim itself was refused with, and its identity line carries that sentence as a warning.
- A delivery carries `MAILBOX_RULE`; an empty read carries nothing but the identity line.
- A body cannot imitate mnemo's framing: a message whose body is nothing but mnemo's own lines — a
  closing fence, a `project:` line naming another project, an answer line with another id, a
  separator, a header from somebody else — comes back with all of it inside the fence, the fence
  appearing exactly once, and the line naming who wrote it outside it.
- A chat whose claim was refused is not told it is that address: no row is marked `(you)`, `you` is
  left out of the structured answer, and the identity line carries the warning instead.
- The mailbox works with no store behind it. The refusal that belongs to a write must never be
  copied into a mailbox handler: a message does not need a place to keep memory.
- A client that did not say which tool it is is still named, from the name it gave itself in the
  handshake, and that name is never recorded on the address — so no group can reach a chat by a
  label the client chose for itself. The labelling itself is checked against its own table.
- `peers` puts the caller first, marks it `(you)`, counts what waits for each address, and explains
  both words: `offline` reads as unreachable and is not.
- Waiting that finds nothing says so without failing, and says how to keep waiting.

### Waking the recipient

- Every answer, from a memory tool as much as a mailbox one, ends on a line naming how many messages
  are waiting and who from. Tested through a real client, because the line is added between a handler
  and the protocol and what matters is that it survives the trip.
- Announcing does not consume: the messages are still there to read afterwards. Once read, the line
  stops rather than nagging.
- A chat with no name, and a chat with an empty mailbox, are told nothing.
- A refusal does not carry it: a refusal is one block by contract, and reading the mailbox has just
  delivered everything there was. Nor does a chat whose claim was refused get it: the post belongs
  to the chat that holds the name, and reading it would be refused.
- The hook measures what it has announced by this chat's own post, so two other agents talking to
  each other do not make it repeat itself at the next edit.

### Card

- The render equals its expected file, byte for byte, for every fixture project, in both languages,
  from a machine that matches the fixture stamps and one that does not.
- Expected files are written by hand from the spec, never regenerated from the render.
- A missing project is an error naming the slug and the store.
- Every rule of the layout has a fixture that exercises it: more tasks than the card shows, none at
  all, tasks bound to one other machine and to several, tasks from the project's own sections,
  tasks written inside notes, a project with no name, and a status outside the known set.
- A memory that is not a task never reaches the card, whatever its type.
- A ticked item never reaches the card.
- A stamp that differs from the machine only in case or separators is not shown as another machine's.
- A project stamped with a time shows the day and the minute, in the time it was written.

### Git, and the secret scan

- Asking git a question either answers or says it cannot. A store with no commits has an unborn
  branch, where `symbolic-ref` answers and `rev-parse HEAD` cannot, which is why the two are asked
  in that order.
- An action that fails carries git's own stderr, so nobody has to guess what it objected to. A
  command that is expected to fail sometimes hands back both streams instead.
- Git never waits for a person: no editor, no credential prompt.
- A directory inside another repository is not a store of its own, and neither is a directory with
  no repository. After an init it is.
- Status through the states of a store: fresh, dirty, committed, mid-rebase, wired to a hub, with a
  known count of what the hub has not seen and an unknown count when nothing tracks the branch.
- A missing committer identity is reported, half an identity counts as missing, and a commit
  without one fails.
- Staging one file and staging everything: what is staged is what the commit carries, and nothing
  is staged after it.
- Every secret rule has a sample, every sample is caught, and a finding locates the line without
  ever repeating what it found.
- A corpus of lines that must not be flagged, ordinary engineering prose included.
- Removed and context lines are not scanned. Line numbers point at the file in the commit that
  added the line. A diff touching several files attributes each finding to its own.
- The push scan reads every commit it would send (`git log -p --cc --root`), not the hub-to-HEAD
  diff: a secret refused and then deleted in a later commit still stops the push, and a line a merge
  commit added itself is scanned.
- `---` and `+++` are headers only before a file's first hunk: inside a hunk, an added line starting
  with `++` is scanned and line numbers do not shift. Combined diffs are read with one mark column
  per parent.
- An excerpt redacts every match of every rule on its line, so a second secret, or the same one
  twice, never shows in clear.
- The credential-assignment rule catches `DB_PASSWORD=`, `OPENAI_API_KEY=`, `GITHUB_TOKEN=` and
  `STRIPE_SECRET=`, and prose with the same names stays clean.
- git commands ignore an inherited `GIT_DIR`, `GIT_WORK_TREE` and `GIT_INDEX_FILE`.
- The scan starts from what the hub already has, so a leak that is already published does not block
  new pushes, and it starts from the empty tree when nothing has been pushed yet.
- The acknowledgement is bound to the commit and to the findings, and stops working when either
  changes.

Sample secrets are assembled at run time. A literal token in a committed file would trip push
protection on mnemo's own repository.

### Pull, conflicts and push

These run against a real hub: a bare repository and two clones of it, which is what two of the
user's machines are.

- A pull with no remote does nothing and does not fail. With a remote but nothing tracking the
  branch and nothing on the hub, it says the first push will set that up.
- A pull brings the other machine's work in, and says there is nothing new the second time.
- Two machines editing the same pending list: the pull reports the conflict with both sides and
  their markers, instead of guessing a winner, and says the store is mid-rebase.
- Resolving with the union of the two sides and continuing keeps both, and leaves the store clean.
- Content that still carries markers is refused, and so is a path that climbs out of the store.
- Continuing is refused while anything is unresolved, and names what. Aborting puts the file back
  exactly as it was.
- A push publishes once, sets the branch to track the hub, and afterwards says there is nothing
  left. It is refused with no remote, with no commits, and while a rebase is in progress.
- A secret stops the push, names the file, offers the value that would let it through, and leaves
  the hub untouched. A wrong value is refused. The one that was issued lets it through. The scan
  runs on a first push too, where there is no upstream to compare against.
- A store with unmerged files and no rebase (an autostash that collided) is not settled: reads and
  writes refuse, resolving needs no `mnemo_rebase`, and the commit carries no markers.
- A continue that stops at the next conflict names the files and never passes on git's `--skip`; a
  continue whose stash collides says the rebase is over.
- A conflicted symlink is neither read into the sync answer nor written through by resolve.
  Resolving one is refused as a symbolic link before the secret scan, whether or not its target
  holds the line the merge adds.
- What the merge scan compares against is the conflicted file gitx read, never the path as given: a
  path outside the store gets the same answer whatever the file it names holds.
- With files left conflicted and no rebase, `mnemo_status` carries a warning that names `mnemo_sync`
  and `mnemo_resolve_conflict`, and not `mnemo_rebase`. A merge refused there for a secret it adds
  says how to finish by hand and `mnemo_commit`, and not `mnemo_rebase`.
- A store that tracks nothing while the hub has history is told it never merged that history and
  how to reconcile, on sync and on a rejected first push. With an empty hub it is still told the
  first push sets tracking up.

### Mailbox

- Addresses: a bare name resolves when unique, is refused when unknown, and is refused with a list
  when ambiguous. An unknown full address is accepted with a warning.
- A message to an address waits for whoever holds it later.
- Two chats of the same tool on one machine are addressed separately.
- A held address is refused to a second instance: by claim, by heartbeat, and by `mnemo run` before
  launching.
- A local holder frees its name when its process exits. A remote holder frees it when its lease
  expires. A local idle holder whose process lives is never expired.
- A restarted chat resumes from its address's cursor.
- Groups reach everyone but the sender, reach by tool, and never reach addresses that appeared later.
- Replies go to the original sender with `reply_to`, only from a recipient, and several are allowed.
- Sending refuses an empty body, an oversized body, a message to yourself, an invalid group and a
  project that does not exist.
- Peers report live, offline and unread without inferring status from old data, and drop long-gone
  addresses.
- Retention: read messages expire after 30 days, unread messages to an address never do, and `seq` is
  never reused, even when the state file is lost.
- A torn last line does not corrupt the next message.
- Wait returns as soon as a message lands, times out empty, and stops when cancelled — and a
  cancelled wait is an empty answer, not a failure, and never a complaint about another agent
  holding the mailbox. A read by a chat that has already gone marks nothing, which the lock
  guarantees: it refuses a cancelled call before anything is read.
- `peek` shows what waits without marking it read or recording anyone.
- Version 1 files are moved aside, and the mailbox starts empty.
- A caller without a name gets the `mnemo run` refusal from every mailbox tool, and memory tools
  still work.
- **Two real `mnemo serve` processes**, which is the test the mailbox exists to pass and the only one
  that proves the parts meet: each says on stderr that it holds its name; a bare name resolves,
  because the other chat claimed it when it started; the message crosses with its project pointed
  at; the reply comes back to exactly the chat that asked; each sees the other live, in the tool it
  really runs in; and a third chat asking for a name that is open is turned away on stderr, keeps
  its memory, is refused by `mailbox_read` with the same sentence, and is told by `mailbox_peers`
  which window to close.
- **Bursts from two processes lose nothing and share no `seq`**, sent at the same time from two
  real `mnemo serve` processes and read back through several bounded reads. A `seq` is what every
  cursor is measured against, so two messages with the same one would make each shadow the other
  for everybody, and nothing in the files prevents it except the lock and the rule that the next
  one is the larger of the counter and the log.
- The tool shown comes from `MNEMO_TOOL`.

### MCP surface

- The whole tool list: names, descriptions, schemas and annotations. The local server and the relay
  list the same definitions.
- The instructions arrive in the handshake and say what the server cannot decide.
- All prompts are exposed and carry their rules.
- The guide names its file, the target changes only the wording, and it covers every rule the other
  channels carry.
- The copies cannot drift: `mnemo_load_project` returns the same machine rule as the guide, the
  destructive tools return the same confirm note, and the skills' marked regions equal the constants.
- Outputs: the card comes first and the rules last; `detail: card` drops the detail block; the
  language follows the request; an unknown slug fails and lists the real ones; search then read
  returns a memory; a missing memory is an error; status with and without a slug, and with an unknown
  slug.
- Bounded answers, against a project built to exceed them: the index lists every memory, the bodies
  stop at the budget, the entries past it are marked as such, and a block says how many came back
  without a body. Under the budget nothing is marked and no such block appears.
- A shared file larger than its cap comes back cut and says so.
- A search that returns nothing says that nothing is saved about it, in as many words. A search that
  hits its limit says there may be more; one that does not, does not say it.
- Loading a project whose pending list has ticked items says how many there are and that the card is
  not a history. With none ticked, that line is absent. The card itself is unchanged either way, and
  no ticked item ever appears on it.
- `mnemo_status` with a slug counts the ticked items separately from the open ones.
- A full save end to end over a real client: bootstrap, refusing a memory before its project,
  writes, one commit, the card reading it back, an empty second commit, and overwrite.
- Publishing end to end: a leaked credential stops the push over the wire, and the acknowledgement
  lets it through.
- Deleting end to end: reports without confirmation, errors on a wrong confirmation, and keeps the
  shared memory with the right one.

### Server and connection

- The server listens on loopback only, and refuses to start without a port.
- No credential or an unknown one gets 401 before any work; malformed requests get the right status;
  unknown paths get 404.
- An authorised client gets the whole surface. Header identity names the caller. A missing machine
  header gets 400.
- A message crosses from a remote instance to a local stdio chat on the server, and the reply comes
  back.
- A restart of the server does not break a connected relay.
- Heartbeat claims and renews, a 409 comes back for a held name, and release frees it.
- Health reports the version and `api`, and a client with a different `api` refuses with the update
  message.
- Pairing codes round-trip, and a malformed code saves nothing.
- `connect` saves nothing when SSH fails, when the server refuses the code, or when the machine
  labels are equal — and "nothing" is the file: a machine that had no config file still has none,
  and one that had a file has it byte for byte.
- The tunnel keeper runs one instance per machine, restarts SSH with backoff, exits when
  disconnected, and is started on demand by `serve`, `watch` and `run`.
- The relay forwards calls and results unchanged. It returns the not-sent and sent-without-answer
  refusals in the right cases, never writes to local files while connected, and releases its name
  on exit.
- The connected half, through the built binary against a real server: a chat on a connected machine
  is answered from the server's store, holds its name there from before the first call and gives it
  back when it closes, and its message lands in the server's mailbox and not in its own. Two
  connected machines hold a conversation from the terminal — a send from one is read on the other
  and the reply comes back — `peers` names the server and the SSH connection, and every name is
  given back. The watcher and the hook on a connected machine announce what waits on the server.
  `run` refuses a name a chat holds on the server, in the same words, and opens once it is free.
  With the tunnel down, opening a chat brings it up before the first call, and so does a terminal
  command.
- The save reminder on a connected machine counts against the server's store: a save made through
  the server resets the count, and this machine's own store decides neither the reset nor whether
  there is anything to nudge about. Against a server that accepts and never answers, the hook holds
  the edit for one health-check timeout at most, and starts no keeper.
- The server's own commands against a running server with two machines paired: `invite` prints a
  code that decodes to the server and is stored only as a hash, `clients` lists both machines and
  the unused code and prints no credential, `revoke` cuts one off — its `peers` is told its
  credential is not accepted and what to run where — while the other keeps working, and revoking a
  label nobody paired with names the ones that did. Without a server, all three say to set one up.
- Service files: the rendered systemd unit and plist match the spec exactly. Actually installing a
  service is part of the release checklist, not of the automated suite.

### Integrations

- `mcp add` for Codex writes the marked block, is idempotent, keeps comments and every other byte,
  refuses an entry it did not write, and validates before writing.
- `mcp add` for opencode creates the file, preserves formatting, refuses a foreign entry, and prints
  the entry when the file is not plain JSON.
- `mcp add` for Claude Code runs the plugin commands in order, prints them when `claude` is missing,
  and writes a `.mcp.json` entry with `--path`.
- `mcp remove` removes only what mnemo wrote.
- `store remove` shows the path, the projects by name with their own counts and whether anything
  else has a copy; refuses an empty answer and a `yes`, leaving the store where it was; refuses a
  store that is the only copy and says `--force`; with `--force` moves it aside, says where it went
  and gives the one line that deletes it for good, and the memories are all in the moved copy; says
  the config is unchanged; and says so with the path when there is no store. `--purge` says it is
  deleting before it asks, deletes, and leaves no copy behind.
- `run` checks everything in order and stops at the first failure with its message: no name, a name
  that cannot be an address, a tool it does not know, a directory that is not one, not registered,
  not on the PATH, and a name a live chat holds — which says which tool holds it and since when,
  because somebody has to know which window to close. Then it really opens a tool: a fake one on
  the PATH that prints where it ran, what the environment says, and what came after `--`.
- A tool `run` opens from inside a chat gets its own `MNEMO_AGENT` and `MNEMO_TOOL`, once each,
  proved with `env` as the tool, because a shell removes the duplicates. A project's own
  `.codex/config.toml` counts with a plain `[mcp_servers.mnemo]`, marked or not.
- The plugin: the manifest is valid, the monitor, hook and MCP server point at hidden commands that
  exist, and all six skills are present with bilingual trigger descriptions.
- `watch` announces each message once, leaves it unread, keeps going through errors without repeating
  them — proved against a state file it cannot read, over ten or more looks — and exits quietly
  without a name. A preview is never cut mid-character.
- `hook suggest-save`: silent when current, nudges at the threshold, resets after a save, prunes old
  state while leaving yesterday's session alone, and never fails.
- The hook also tells a chat it has post, once per message, and marks nothing read: it is the only
  way in that reaches a chat that is neither idle nor calling mnemo. A chat with no name is told
  nothing. The count is everything waiting, not only what is new, because it is the number the next
  `mailbox_read` will hand over. Two senders read as "a and b", the same way the tool answers say
  it: the two surfaces share the rendering, having already drifted once.
- The mailbox from a terminal, in the order somebody uses it: `peers` on an empty mailbox, a `send`
  to a name nobody has used yet and its warning, `peers` showing the caller, `read` which delivers
  and then has nothing, `reply`, and the answer arriving.
- A terminal command refuses the name of an open chat — reading its post would mark it read and that
  chat would never see it — and gives the name back when it finishes. `peers` is never refused,
  because it is how somebody finds out which chat has the name.
- A mailbox command with no name stops with a usage status rather than guessing one, and says both
  ways to give it. The name may come from the environment.
- A refusal and a warning printed from a terminal name `mnemo peers`, not `mailbox_peers`.

### Invitations and credentials

- An invitation pairs one machine once; the second time it is refused, saying it was used and by
  whom, and no second client appears.
- An invitation an hour and a minute old is refused as expired and makes no client; one 59 minutes
  old works.
- A day after it expires an invitation is dropped from the file, and reads as one never issued.
- The file holds hashes and never an invitation or a credential, with mode `0600` in a `0700`
  directory.
- Revoking one machine stops its credential and leaves the other's working; revoking a label nobody
  paired with says so.
- Pairing a label again says it replaced a credential, and the old one stops working.
- A label mnemo would not give, and the server's own label, are refused without spending the
  invitation.
- Eight machines presenting one invitation at the same moment, each through an `Access` of its own
  as each request on a server is, pair exactly one between them; the others are told it was used.
  Every one starts together and the clock each reads between reading the file and writing it back
  takes its time, so without the lock all of them would read the invitation as unused — the race
  is the same on every run, not a matter of luck.
- `Clients` lists who paired and what is pending, and forgetting removes everything.

### The server's HTTP interface

- Nothing is answered without a credential the server issued: no header, an empty one, another
  scheme, a wrong credential, the right one with a character added — each is a 401 with
  `WWW-Authenticate: Bearer realm="mnemo"` and a body of the same shape as every other error, which
  says to run `mnemo server invite` and `mnemo connect --pair`, and none of them carries the
  credential or the server's label back. A lower-case `bearer` is accepted, because a client that
  sends it is not wrong.
- Pairing trades an invitation for a credential without one: a body that is not JSON, no
  invitation, another api, a label mnemo would not give, and the server's own label are each
  refused with their own status and leave the invitation unspent; then it pairs, the credential
  works, the same invitation again is refused naming who used it, and a made-up one is its own
  sentence.
- The machine is the credential's: a header naming another machine, a tool call from another
  machine, a heartbeat for another machine's address, and a look at another machine's post are each
  a 403, while the credential's own machine is answered.
- A revoked credential is refused on the next request, with no restart, and the other machine's
  keeps working.
- `/v1/store/head` is the server's own store's HEAD, and empty for a store that is not a
  repository.
- Health says the version, the api number and the machine. The api number is the point: a client
  checks it before it trusts anything else.
- A heartbeat claims a name on a lease and says how long it is; the same instance again is a renewal;
  another instance is a 409 whose body names the holder's tool and when it opened. A release takes
  only an instance, because that is all a client sends, and releasing nothing is not an error. It
  gives back only a name on the credential's machine: another machine's instance, named with this
  machine's credential, keeps its name.
- The holder endpoint answers what `mnemo run` on another machine asks. Unread is a peek: asked twice
  it answers twice, and an empty answer is an empty list rather than `null`.
- A tool call says which machine and which tool is asking, and an agent without an instance is
  refused: a name is held by an instance. The caller's machine is the caller's and the files are the
  server's, which is what decides whose pending work is whose — the answer says both.
- A wrong path is a 404, a wrong method a 405 with `Allow`, a body over the limit a 413, a body that
  is not the JSON expected a 400. A server section with no port is not a server. It listens on
  loopback and nowhere else.
- The test mailbox fails the test if anything asks whether a process is alive: a remote holder lives
  on a lease, and nothing may fall back to a process check for a machine it cannot see.

### The relay

- Tested against the real server in the same process, not against a stand-in: two halves tested
  against each other's imitations agree about the imitation.
- The check before anything else is the api number, not merely that something answered. A server
  speaking another one is refused by number, and the refusal says to update the older machine. A
  credential the server does not know says what to run to pair again.
- A machine revoked while its chat is open is told on its next call that its credential is not
  accepted, with `mnemo server invite on <server>` and `mnemo connect --pair` — not that the
  connection dropped — and so is its health check.
- A name refused on the server comes back as something to say, not as a failure: the chat carries on
  without a mailbox and the identity line says why. Losing the mailbox is not losing the memory.
- The relay offers the same tools as a local mnemo and forwards every call. What the server said
  arrives unchanged, refusals included.
- A call that cannot reach the server says whether it was sent, because the agent has to do a
  different thing about each. A run of failures prods the tunnel once, not once per call.
- A request written whole whose connection is then cut, or whose time runs out, may have taken
  effect and says so — through the client and through the relay alike — while a dead port is never
  sent. A look cut the same way is not sent either: it changes nothing, so nothing was done.
- A chat that was refused its name does not release somebody else's hold on the way out.
- A chat whose name another instance holds on the server cannot read, send or reply under it, and
  its identity line says why. The post it would have read is still there for the chat that has the
  name.
- The relay asks the api number before it forwards anything, and a server on another number is
  never sent the call.
- A name held through the server is described with its tool and the time, and not as being on
  another machine: the person refused it is on the machine the address names.

### `serve --http`, `connect` and the pairing code

- The server reads its port from the config, answers a credential paired before or after it
  started, logs the version, the address and whose files it answers for, refuses without a server,
  and never writes a credential to its log.
- `server setup` and `restart` count the server as up when it answers a request without a
  credential the way mnemo does — a 401 with mnemo's realm — and something else on the port that
  answers 200, or a 401 from another realm, is not taken for it.
- A pairing code round-trips, carries exactly the three fields the spec gives with the port as a
  number, and survives the whitespace a terminal adds. Every way of being wrong is its own sentence
  and a usage status, and none of them repeats the code: not a code, cut short, not JSON, no
  machine, no invitation, a port that is not one, and a code from another version, which names it.
- A secret is 32 bytes from the operating system, base64url without padding, and never the same
  twice.
- `connect --pair` reads the code from stdin and saves nothing until the server has answered: a
  code the server never issued leaves no config file on a machine that had none — writing the
  connection and taking it back out once left an empty one — and it stops at once rather than
  waiting out the timeout — a refusal that waiting cannot fix is checked for promptness, because
  without that check the test passed and merely took seventeen seconds. With a real code it pairs,
  saves the credential and not the invitation, and `mnemo config` prints neither. The same code
  again is refused as used and leaves the working connection alone: the file byte for byte, and
  `peers` still answered through the tunnel. A new code replaces the credential, says so, and the
  tunnel is the new connection's. After `server revoke`, reconnecting says what to run where, to the
  person: `Run mnemo server invite on vps`, never "tell the user".
- A pairing whose ssh gives up stops as soon as it does, with what ssh said, and leaves no config
  file, no keeper and the invitation unspent.
- A pairing whose answer is cut off after the request went out — a stand-in server that takes it
  and drops the connection halfway through the body — is sent once, says the code may have been
  spent and to run `mnemo server invite`, never that it was not used, and leaves no config file.
- A pairing waits for a mnemo server to answer through the forward before it sends the code: a far
  end that drops every connection for a moment and then is the real server pairs with the code sent
  once, and one that answers but not as mnemo never gets the code, and is said as not used.
- Without `--ssh` the target is the line after the code, CRLF and all. Answering anything but `yes`
  to replacing a connection to another server leaves the config byte for byte and the code unspent,
  and says which server is still in use; `yes` pairs and saves the target as typed.
- `connect --ssh <other>` while a keeper is running for the saved target leaves the keeper
  forwarding through `<other>` — checked in the keeper's log, not in what `connect` prints, which
  named the new target while the old keeper carried on.
- Ctrl-C while `connect` waits on a tunnel that never comes up stops it within seconds, says it
  was interrupted, that nothing was saved and the code not used.
- A keeper that ignores the termination signal after a pairing is said as a pairing that happened:
  the credential saved, the process to end, `mnemo connect` after — never local mode. Stop waits
  longer than a keeper gives its own ssh, so a slow ssh is not that failure.
- The connection's refusals printed into a terminal — a credential not accepted, a request not
  sent — are the person's wording, and are still the refusal they were underneath; the relay's to an
  agent keep "tell the user to run …". A request sent with no answer is too: it sends the person to
  `mnemo peers` and names no tool they cannot call.
- A terminal command whose claim reached the server and lost its answer stops, runs nothing, and
  still gives the name back.
- A code given as an argument is refused with a usage status and a sentence that does not repeat
  it; nothing is saved and the invitation is not spent.
- The happy path runs against a real server through a real forward: the `ssh` stand-in in `testdata`
  reads the `-L` it was given and listens on it, which is also what proves the keeper passes the
  right one. A script that only slept would prove something was started and nothing about whether
  the tunnel asked for is the tunnel got.
- A machine that runs a server refuses to connect to another. A code for this machine's own label is
  refused, because two machines with one label collide on every address. `connect` with no code and
  nothing saved says where a code comes from.
- `disconnect` keeps the entry and says which files are in use again; `connect` without `--pair`
  returns to it. `mnemo config` reports the same mode every other command acts on.

### Config and release

- Resolution order for every setting. Normalisation of the machine label. File mode `0600`.
- `config set` validates, refuses managed sections, and `mnemo config` never prints a credential.
- The config file holds a client's credential, so it is written `0600` in a `0700` directory, with
  the credential in it.
- `update` verifies checksums and changes nothing on a mismatch, against a local fake release server.
- A plain `update` never installs the latest release over a newer version: a pre-release ahead of
  the latest, or `0.10.0` against `0.9.0`, is refused, with `--version` named and nothing
  downloaded. An older version, and a pre-release whose release is out, update. Versions are
  compared as numbers, not as text.
- On Windows, driven by `Options.OS` on any machine: a `mnemo.exe.old` that cannot be deleted,
  standing in for one still running, is left alone and the replaced binary goes aside as
  `mnemo.exe.old-<random>`. A failed move of the new binary into place puts the old one back and
  leaves no temporary file. The cleanup deletes `mnemo.exe.old` and every `mnemo.exe.old-*`, and
  nothing else. That every command runs the cleanup at startup on Windows has no test, because
  nothing here runs Windows.
- `install.sh`, by `scripts/test-install.sh`, under `sh` and under `dash` when it is there: against
  a fake release on disk (`MNEMO_BASE_URL=file://…`), a good archive installs and runs, the latest
  release is what installs by default, an archive that does not match its checksum and one the
  checksums do not list are refused with nothing written, and an older mnemo earlier on the PATH is
  named. `install.ps1` has no test: nothing here runs PowerShell.
- The release itself, by the `snapshot` job of the test workflow: `goreleaser release --snapshot`
  with the release's configuration, then every archive under the name `internal/selfupdate` asks
  for, each listed in `checksums.txt`, and `install.sh` installing the real Linux archive, whose
  `mnemo version` names the snapshot's version.
- A binary built by `go install …@vX.Y.Z`, without the release's `-ldflags`, says `X.Y.Z`; a
  build from a working copy says `dev`, even checked out at a tag.

## Negative controls

- **Every control is a patch** in `testdata/mutations/<name>.patch`, with a header naming the tests
  that must fail.
- **A control counts only when its tests pass without it.** Before a patch goes in, its `Must fail`
  command runs on the unpatched copy, and a failure there is `BASELINE FAILS`, a bad control:
  otherwise a test that is broken already, or that leans on the machine, counts as a control that
  works. Each distinct command runs once per sweep, and only for the patches being checked, so a
  run on a few patches stays as cheap as those patches. Both runs get `-count=1`: a mutation the
  test binary does not link — code reached only through the mnemo binary a test builds for itself —
  leaves that binary identical, and go test answered the mutated run with the baseline's cached
  pass, so six good controls came back `DID NOT FAIL`.
- **A control counts only when the test ran.** A non-zero exit is not enough: a mutation that stops
  the package compiling, and a `Must fail` naming a test that does not exist, both exit non-zero
  while the test binary never ran, and eleven controls were passing that way. The sweep rejects
  `[build failed]`, `[setup failed]` and `no tests to run`, and asks for the `FAIL <package>
  <time>` line a test binary prints when it ran and did not pass, instead of asking for `--- FAIL`,
  because a mutation is allowed to make a test crash rather than fail — one of them removes the
  cycle check and the program recurses until it dies, which is exactly what it claims, and a crash
  prints that line too. A mutation therefore has to compile, which sometimes means one line that
  keeps a variable or an import used without restoring what was removed.
- **The header is two lines.** Line 1 is `Breaks: <what>`, line 2 is `Must fail: go test <package>
  -run '<tests>'`. The runner never evaluates line 2: it splits it into words, takes a word wrapped
  whole in single quotes as one argument, and accepts only `./` packages and the flags a control
  needs (`-run`, `-count`, `-v`, `-short`, `-race`, `-timeout`). Anything else is a bad header, not
  a command to run.
- **`scripts/mutate.sh`** copies the repository — tracked files and untracked ones that are not
  ignored, so uncommitted work is tested as it stands — to a temporary directory, and never touches
  the working tree. For each patch it checks that the patch applies, so a patch whose anchor moved
  fails instead of silently doing nothing. It then runs the named tests there and requires them to
  have run and not passed, and takes the patch back out with `git apply -R` of that same patch.
  `scripts/mutate.sh <patch>…` runs only those; `-j N` runs N at a time, each on its own copy.
  `scripts/mutate.sh --reverse` is the reverse check below. Either exits non-zero on any bad
  control and ends with the count.
- **Stopping a sweep stops everything it started.** Each worker runs in a process group of its
  own, and an interrupt, a `TERM` or a CI cancel kills the groups — the `go test` each was running
  and its test binary — before the temporary directory goes, along with go's own scratch files,
  which are kept inside it. Killing only the workers' shells once left their tests running, writing
  into a directory that had just been deleted.
- **CI runs the controls** before every release, and on every push and pull request — which covers
  any change to a package they cover, without a path filter that would drift from the patches. It
  runs four at a time (`-j 4`).
- **A patch is only ever generated from a clean tree.** A diff taken while other work is in the
  files carries that work too, so the patch stops applying the moment the work is committed — and a
  patch that does not apply is a control that tests nothing.
- **Putting the tree back must not touch what is not the mutation.** Restoring every path, rather
  than only the ones a patch can touch, silently reverts whatever was being written at the time.
  That has cost real work: a fix landed in a commit that carried only its spec, and once a mutation
  itself was committed and broke the save reminder for every session.
- **Every patch is checked in reverse before a release**: a patch that applies backwards means the
  defect it describes is in the code. It is one pass over the whole set, `scripts/mutate.sh
  --reverse`, and it is the only thing that catches a mutation that was committed by accident.

The minimum set. Each control names the behaviour it breaks.

**Written, and each one proved to fail its tests.**

- Let a package import one the table forbids, let the check allow every import, and let it skip a
  package it does not know: the dependency tests fail.
- Change a tool's description in the code only: the spec-quotes test fails.
- Name a package that does not exist in a spec: the documented-paths test fails. Take a path inside
  a URL for one of this repository's: the path-matching test fails.
- Never take the file lock: the two tests that run a second process fail.
- Report a wait that ran out of time as a context error: the contention test fails.
- Parse memories by text search of the slug, count truncation in bytes, cut a string by bytes while
  counting code points, reverse the core section order, drop the one-element list a scalar stands
  for, lose a CRLF ending when rewriting a field, strip only ASCII whitespace from a summary, and
  drop the accents of a machine label: each fails the tests that cover it.
- Treat any directory inside a repository as a store of its own: the own-repo test fails.
- Scan removed lines too: the added-only test and the already-published-leak test fail.
- Put the line as written in the excerpt: the test that the finding never repeats a secret fails.
- Leave the commit out of the acknowledgement: it survives a new commit, and its test fails.
- Always scan from the empty tree: an old leak blocks new pushes, and its test fails.
- Ignore the version Go records for `go install …@vX.Y.Z`, and take it for a working copy checked
  out at a tag as well: the version test fails either way.
- Let the credential rule want a word boundary before its keyword; redact only each rule's first
  match, or only one rule's matches; skip `+++` and `---` inside hunks; drop `--cc`, read combined
  diffs as one column, or scan only the hub-to-HEAD diff: each fails its secret-scan test.
- Run git with the inherited environment: the environment test fails.
- Never mark a store conflicted; pass git's own advice on for an autostash that collided, on pull or
  on continue, or when a continue stops; read a conflicted symlink, write through one, or leave it
  unnamed in the sync answer; read, write or commit a store an autostash left conflicted, or tell
  the agent to rebase after resolving it; leave out how to go on when a continue stops or its stash
  collides: each fails its sync test.
- Promise the first push to a store whose hub has history, answer a rejected first push with git's
  words alone, or take an empty hub for unadopted memory: the unadopted-hub tests fail.
- Leave the status warning out when no rebase is in progress, or give it the rebase's words; scan a
  conflicted symlink before refusing it; compare a merge with the path as given; send a secret in an
  autostash merge to `mnemo_rebase`: each fails its test.
- Accept a send to an address whose machine part is not a machine label; read back a hand-written
  record whatever its id, ts, project, reply_to or tool say; record a prune only when it dropped
  something; let the liveness check say no for a running process, as `Signal(0)` does for every
  process on Windows: each fails its mailbox test.
- Try adoption only when origin is first added, or keep mnemo's own templates in the way of the
  checkout: the late-adoption test fails either way.
- Read an unknown unpushed count as nothing at risk, or delete the lock file after retiring: the
  retire tests fail.
- Write pending.md over one that exists; write header values unchecked, or let a list item carry a
  comma or a bracket; leave a failed rename or forget half done: each fails its store test.
- Skip the check of a pending list's base, drop `base` in the tool, or load a project without a
  `pending_version`: the two-chats tests fail.
- Stamp a write with the day alone or in UTC, set `created` again on an overwrite, write a new
  memory without it, order stamps as text, or show the raw stamp on the card: each fails its test.
- Rewrite the first line of a repeated key, take any slug in a read, cut a pending item before
  finding its stamp, count every directory as a project for orphans, read the card's status from
  the frontmatter, or key a missing directory by its path as written: each fails its test.
- Count a disabled Claude Code plugin as registered, or report it added when its version cannot be
  read; ignore a begin line left behind, or let remove skip the marker check; drop the inline
  `mcp_servers` check; take an `.mcp.json` entry with its own `env` for mnemo's; insert a JSON value
  with a one-line append, or set values that already match; set `enabled` on every add; refresh the
  backup when the file is still mnemo's own output; replace a dangling symlink, or drop the chmod on
  the temporary file: each fails its integration test.
- Accept `--path` with no tool; append `MNEMO_AGENT` and `MNEMO_TOOL` without removing the parent's;
  require markers in a project's `.codex/config.toml`; say "nothing was written" for the whole run:
  each fails its command test.
- Install the latest release over a newer pre-release, compare versions as text, or count a
  pre-release as newer than its release: the newer-than-latest tests fail. Rename over a `.old`
  still in use, delete only `mnemo.exe.old` and not `mnemo.exe.old-<random>`, delete whatever
  starts with `mnemo.exe.old`, or drop the rollback when the new binary cannot be moved into place:
  the Windows replacement tests fail.

**Deliberately absent.** Removing the in-process gate breaks nothing on Linux or macOS, where the
file lock already excludes a second descriptor. It is what keeps a process out of its own lock on
AIX and Solaris, and nothing here can show that, so no control pretends to.

**Also deliberately absent.** The flush before the rename in an integration's write, and removing
the temporary file after a failed write, have no control: a write or sync failure cannot be produced
from a test without a fault-injection hook in production code. Neither has the single push on a
first push: one push and two look the same from outside.

**Also deliberately absent.** The TOML re-parse after removing mnemo's block from a Codex config has
no control. Once markers are matched as whole lines *and* a block only counts as mnemo's when it
contains `[mcp_servers.mnemo]`, every cut is between two whole tables of a file that already parsed,
so nothing reachable leaves invalid TOML behind. The check is kept as the one left standing if that
matching ever loosens again, which is exactly how the damage happened the first time.

**Also deliberately absent.** The symlink guard in `ResolveConflict` has no control. Nothing can
reach it: the check that the file is one a sync left conflicted comes first, and git does not report
a path through a symlink as conflicted. The guard is kept as the one left standing if that first
check ever changes shape, and a test asserts the refusal, but no mutation of it can fail.

**Also deliberately absent.** There is no control for the inverse of the refusal classification —
an internal fault reported as advice the agent could act on. It would need an error out of the
store that is neither a refusal nor reachable from a handler's arguments, and constructing one
means putting the store in a state it cannot be in.

**Also deliberately absent.** The constant-time comparison of credentials and invitations has no
control. Replacing it with an ordinary `!=`, or stopping the loop at the first match, still refuses
every wrong one, so every test still passes: what changes is only how long the refusal takes, and a
timing measurement on a shared machine is a test that fails for the weather. What the tests do pin
is that a refusal never carries a credential back, and that nothing secret is stored.

**Also deliberately absent.** A relay stops its heartbeat, and waits for one already on its way,
before it releases its name: in the other order a heartbeat in flight would claim the name again
for a lease nobody renews. There is no test. Reaching it means a heartbeat in flight at the
instant the chat closes, and heartbeats are fifteen seconds apart; a test would either wait that
long or need a hook in production code whose only purpose is the test. The reason is in a comment
beside the four lines instead.

**What the pairing race control taught.** Two machines presenting one invitation at once had no
test, on the grounds that removing the lock leaves a read-modify-write two goroutines rarely
interleave. They interleave every time once they start together and the clock — read between the
read and the write — is slow: each pairing has its own `Access`, so only the file lock stands
between them, and without it all eight read the invitation as unused.

**Also deliberately absent.** The order of the two steps a wait begins with — sampling the log's
size, then reading — has no test. Sampling after the read would mean a message appended in between
is already in the size the loop compares against, so nothing looks changed and the wait runs its
full length and reports that nothing arrived. Reaching that window from outside means appending
between two statements of one function, a few microseconds apart, and the only way to do it
reliably is a hook in production code whose sole purpose is this test. The reason is in a comment
beside the two lines instead.

**Also deliberately absent.** The walk over the plugin's skills lives entirely in the test: there is
no production code behind it, so the only way to break it is to edit the test, which is not a
control. Its two guards — every directory is resolved with `os.Stat`, so a skill shipped as a
symlink is still visited, and every opening marker the region pattern did not match is reported —
were each proved by hand against a skill made wrong on purpose, and both were green before the
guards existed.

- Write without scanning, adopt a hub with `--force` over local content, keep the co-author
  trailer, delete the memory a supersession replaces, allow a supersession chain to close on
  itself, write a file in place instead of atomically, and take no lock around a save: each fails
  the tests that cover it.
- Accept any confirmation when applying: the stale-plan, wrong-token and second-apply tests fail,
  for rename, for forget and for retiring a store.
- Leave git state out of the clean-tree check: the uncommitted-work test fails.
- Delete shared memories on forget: the overlap and surgical-untagging tests fail.
- Rename by replacing the old slug throughout the text instead of in the `projects` field: the
  test that prose survives fails.
- Retire while this copy is the only one: the tests for no hub, for unpushed commits and for
  uncommitted work fail.
- Push to the hub while retiring: the test that the bare repository is byte-identical afterwards
  fails.
- Change one word of a skill's copy of a rule text, leave an inclusion unresolved, accept a cycle,
  drop a text nothing is bound to, and let a missing text ship as an empty rule: each fails the
  tests that cover it.

**What the lock control taught.** Removing the lock did not fail anything at first: every write
lands atomically under its own name, so files alone do not need it. What needs it is git, which has
one index and one HEAD. The test was rewritten to save concurrently rather than only write, and the
control then failed every time, with git's own `index.lock: File exists`. A control that does not
fail is not a passing control; it is a test that was not testing.

**What the rename control taught.** Rewriting the whole text instead of the one field did not fail
anything at first. The decoys the test was built around are memories the rename never opens, so they
survive either way; the damage lands inside the two memories it does open, whose own prose nobody
was reading. The test now asserts that a retagged memory's body is exactly what the user wrote, and
the control fails.

- Offer the memory tools and no mailbox tools: the test that every specced tool is served fails.
- Attach the message before checking the error, and let a refusal keep its structured form: the
  test that a refusal carries nothing to parse fails.
- Let a chat act under a name another live chat holds, and leave the lost name out of the identity
  line: the taken-name test fails on both counts.
- Deliver a message without saying how to answer it, and name a project without saying to load it:
  the round-trip test fails.
- Take an open chat's name from a terminal, never give a name back, and claim it just to look: the
  three halves of the open-chat test fail.
- Invent a name when none was given: the test that a mailbox command stops rather than guessing
  fails.
- Print nothing for an empty read: the terminal round trip fails.
- Announce every message at every look, die on the first failure, repeat one failure for ever, and
  read instead of peeking: each fails the watch test that covers it.
- Mention the same post before every edit, and mark it read while mentioning it: the busy-chat test
  fails.
- Sweep every session's state rather than the old ones, and sweep none at all: the sweep test fails
  both ways.
- Point the plugin's monitor at a command the binary does not have: the test that every command the
  plugin invokes exists fails.
- Let a caller retag an address it does not hold: the retag test fails on both halves, the table and
  the next refusal.
- Describe a chat that has gone as still holding its name: the describe test fails.
- Say the migration notice at every call: the moved-aside test fails.
- Deliver a message without the rule that says what a message is, and leave its body unfenced inside
  mnemo's own framing: the round-trip test and the forged-body test fail.
- Count only the post that is new rather than all of it: the busy-chat test fails.
- Record the label a client gave itself on the address: the client-label test fails, and with it the
  promise that no group can reach a chat by a name the client chose for itself.
- Tell a chat whose claim was refused that it is the address it asked for: the lost-name test fails.
- Drop from `MAILBOX_RULE` what mnemo cannot verify: the test that reads what the rule says fails.
- Print a refusal into a terminal with the tool names left in it: the test that a terminal names
  commands fails.
- Answer a tool call with no machine header, keep a session on the MCP endpoint, or start a server
  with no server configured at all: each fails the test that covers it. The last one is why every command a test
  runs has a time limit — without one it does not fail, it hangs, and takes the suite with it.
- Accept any api number, turn a refused name into a failure, let the relay clear the error flag on
  the server's answer, save a connection before the server has answered, or wait out a refusal that
  waiting cannot fix: each fails the test that covers it.
- Write the config before the pairing and put it back after a refusal, wait out an ssh that has
  already exited, print the connection's refusals into a terminal in the agent's words, have
  `connect` print them so, or give the relay the person's words: each fails the `connect`, ssh,
  terminal-wording or revoked-machine test that covers it.
- Take a `yes` as the store's path, show nothing of what would go, hide where a retired store went,
  or say `--purge` moves the store aside: each fails the `store remove` test that covers it. The
  first of those was written before the test could tell the difference — the refusal for a store
  that is the only copy ends with the same sentence as a rejected answer, so a `yes` that was
  accepted and then stopped for an unrelated reason read as a pass.
- Hand a watcher the top of the log and no messages for an address nobody has claimed: the test
  that a watcher started before the chat still announces what was waiting fails.
- Forget an address while its messages are still in the log: the test that its finished work is not
  handed to the next chat of that name fails.
- Bound the reader by the size of a body rather than by the size of a line: the all-escapes test
  fails, and with it the mailbox.
- Hand over every waiting message at once: the bounded-read test fails.
- Print a body with its escape sequences intact: the terminal-rewriting test fails.
- Trust the tool label as the environment gives it: the cleaning test fails.
- Announce the post to a chat whose claim was refused: the not-nagged test fails.
- Decide what is new from the top of the whole log: the test that somebody else's traffic does not
  retrigger the hook fails.
- Read everything after `--` as mnemo's own: the `run` test fails on the one thing the dash is for.
- Blame another agent for a call whose chat went away: the cancelled-wait test fails.
- Let a connected chat use its own files, a connected terminal command its own mailbox, a connected
  watcher or hook look at its own mailbox, or a connected `run` ask its own mailbox who holds a
  name: each fails the connected-mode test that covers it. Keep a connected terminal command's name
  after it finishes: the two-machine conversation test fails.
- Open a chat, or run a command, without bringing a tunnel that is down back up: the on-demand test
  fails on the half that covers it.
- Let a chat use a name the server says another instance holds, or let the relay forward to a
  server on another api: each fails the test that covers it. (Describing a holder reached through a
  server as being on another machine had a control too; the occupant no longer carries how it
  reaches the mailbox, so there is nothing left to describe it with.)
- Say a request that left whole and lost its answer was never sent, through the client or through
  the relay; say a look that lost its answer may have taken effect; print a lost answer into a
  terminal in the agent's words; keep a name whose claim lost its answer; release another machine's
  name with this machine's credential; or pair without the lock: each fails the test that covers
  it.
- Accept an expired invitation, accept a used one a second time, store an invitation and a
  credential as they are, keep a revoked credential working, forget no invitation, keep a replaced
  credential working, take any label as it is given, count used codes as pending, or make every
  secret the same: each fails the access test that covers it.
- Take the machine from the header rather than the credential, let in a credential the server never
  issued or revoked, pair a client on another api, or read the head from somewhere that is not the
  store: each fails the HTTP test that covers it.
- Let the relay call a revoked credential a dropped connection: the revoked-machine test fails.
- Take a pairing code as an argument, print the credential in `mnemo config`, repeat a code in its
  refusal, call a code from another version not a code at all, leave a running keeper forwarding
  the old connection when pairing again or when reconnecting through another target, send a
  refused pairing again for fifteen seconds, send a pairing whose answer was lost again, send the code before a mnemo server answers through
  the forward, replace a
  connection to another server without a yes, take the SSH target from somewhere other than the
  line after the code, wait out the fifteen seconds after Ctrl-C, hide a pairing behind a keeper
  that would not stop, give Stop no longer than the keeper gives its ssh, count the
  save reminder against this machine's own store while connected, or ask the server for the post and
  the head one after the other: each fails the test that covers it.
- Revoke nothing when asked to revoke a machine, or run the server's commands on a machine with no
  server: each fails the server-commands test that covers it.
- Drop a remote's credential when the config is written: the private-file test fails.
- Take anything that answers on the port for a mnemo server, or wait for a 200 that a request with
  no credential never gets: each fails the setup health test that covers it.

**Waiting for the packages they test.**

- Do not persist the address cursor: the restart test fails.
- Ignore the group floor: the late-address group test fails.
- Ignore `X-Mnemo-Machine`: the header identity tests fail.
- Never expire leases: the remote holder test fails.
- Expire local holders by time: the idle local holder test fails.
- Fall back to local files when the server is unreachable: the relay test fails.
- Rewrite the Codex file through a TOML encoder: the comment preservation test fails.
- Resolve symlinks for the entry path: the path test fails.
