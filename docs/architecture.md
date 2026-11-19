# Architecture

How the Go code is organised so that the specs in [specs/](specs/) can be built and changed safely:
the packages, what each may import, the main types, how a call flows, and the order the code was
built in. Where the code does not yet do what a spec says, this document says so.

## Principles

- **One binary, one module:** `github.com/AlexParco/mnemo`.
- **The domain does not know how it is reached.** Store, sync and mailbox code never imports the MCP
  SDK, HTTP, Cobra or the terminal. The same domain serves a stdio chat, the HTTP server and the
  terminal commands.
- **Definitions are data.** Tool names, descriptions, schemas, annotations and rule texts live in
  one place, and the local server, the relay and the plugin tests read them from there.
- **Everything outside mnemo is a process or a file.** Git, SSH, `claude`, `systemctl` and
  `launchctl` are run as processes, and tool configs are edited as files. Both are replaced by stubs
  in tests.

## Layout

```
cmd/mnemo/                 main: builds the root command and runs it
internal/build/            version, commit, date and api number, set at build time
internal/cli/              Cobra commands; the only package that prints for people; the save hook
internal/config/           config file, environment overlay, paths, machine label
internal/lock/             file lock plus in-process mutex, keyed by path
internal/memory/           pure parsing and rendering: frontmatter, pending, memories, projects,
                           overview, search, card
internal/store/            the Store: reads through memory, writes, bootstrap, rename, forget, commit
internal/gitx/             git runner, status, pull, resolve, rebase, push, secret scan
internal/mailbox/          the Mailbox: files, addresses, holders, delivery, retention, peek
internal/criterion/        rule texts, server instructions, guide
internal/mcpserver/        tool definitions; handlers over Store and Mailbox; forwarding registration
internal/access/           a server's invitations and client credentials: issue, pair, check, revoke
internal/httpapi/          the server's HTTP handler: auth, /mcp, /v1
internal/remote/           client for /v1 (health, heartbeat, release, holder, unread), relay
internal/tunnel/           the SSH keeper, on-demand start, and the forward connect pairs through
internal/service/          systemd unit and launchd plist: render, install, control
internal/integration/      claude, codex, opencode: add, remove, check (`run` is in cli)
internal/selfupdate/       release lookup, download, verify, replace
internal/archtest/         the tests that hold the docs to the code: the dependency table below, and every path a doc names
templates/                 SCHEMA.md and the package that embeds it
plugin/                    the Claude Code plugin
.claude-plugin/            marketplace catalogue
testdata/                  fixture store, expected cards, mutation patches
.github/workflows/         release.yml: on a tag, check the plugin version, test, then GoReleaser
install.sh, install.ps1, .goreleaser.yaml
```

## Dependencies between packages

An arrow means "may import". Anything not listed may not.

| Package | May import |
|---|---|
| `cmd/mnemo` | `cli` |
| `templates` | standard library |
| `build` | standard library. The version, the commit, the date and the `api` number: three layers need them and none should depend on the others, so they live on their own and everything may import them. |
| `memory` | standard library |
| `lock` | `gofrs/flock` |
| `gitx` | `lock` |
| `store` | `memory`, `gitx`, `lock`, `templates` |
| `mailbox` | `lock` |
| `criterion` | standard library |
| `config` | `memory`, `BurntSushi/toml` |
| `mcpserver` | `store`, `gitx`, `mailbox`, `memory`, `criterion`, `config`, MCP SDK |
| `access` | `lock`, `memory`. Who may use a server: invitations, credentials, and the file that keeps their hashes. Its own package because both the server (checking every request, pairing) and the commands (`server invite`, `clients`, `revoke`) need it, and neither should reach into the other. `memory` is for the machine label's normalisation. |
| `httpapi` | `access`, `mcpserver`, `mailbox`, `config`, `store`, `build`, MCP SDK |
| `remote` | `mcpserver`, `mailbox`, `config`, `build`, MCP SDK. Not `tunnel`: bringing the tunnel up is injected, so the relay does not depend on how that is done and a test does not need one. |
| `tunnel` | `config`, `lock` |
| `service` | `config`. The programs it drives — systemctl, loginctl, launchctl, sudo — go through an injected runner, which is what lets one machine's tests exercise both platforms and neither for real. |
| `integration` | `config`, `mailbox`, `remote`, `sjson`/`gjson`, `BurntSushi/toml` |
| `selfupdate` | standard library. The running version, restarting the server and the tunnel, and updating the plugin arrive through its options: the package that replaces a binary should not also decide what a service is, and a test can then drive every step with no network. |
| `cli` | all of the above, Cobra |
| `archtest` | standard library |

**Two packages this table used to declare and no longer does.** `hook` was to hold the save
reminder, and it is in `cli` instead, where the command that runs it is — decision 16 says the
reminder is in the binary, and a package for one function that only `cli` calls is a layer with
nothing in it. `testutil` was to hold the mutation sweep, which is a shell script instead,
`scripts/mutate.sh`: it runs `go test` as a person does, and a Go package that shells out to the Go
tool to test the package it lives beside would be the harder of the two to trust.

- **The mailbox does not import the store.** It needs to know whether a project exists, and receives
  that as a function.
- **A test enforces this table.** `internal/archtest` lists every package's direct imports with
  `go list -json ./...`. It fails on an import the table does not allow, and on a package the table
  does not declare, so a new package, subpackages included, must be added here first. The standard
  library is always allowed. Test files are not checked, so a test may import a helper the table
  would not allow in production code.

## Main types

```go
// memory: reads are plain functions over a store directory, and take no lock
func BuildOverview(store string) Overview
func LoadProjectContext(store, slug string, lang Lang, machine string) (ProjectContext, bool)
func Search(store string, opts SearchOptions) []Memory
func RenderCard(store, slug string, opts CardOptions) (string, error)

// store: every write
type Store struct { Dir string; /* git repo, lock, hub remote, clock */ }
func New(dir string, opts Options) *Store
func (s *Store) WriteMemory(ctx context.Context, in MemoryInput) (MemoryResult, error)
func (s *Store) PlanForgetProject(ctx context.Context, slug string) (ForgetProjectPlan, error)
func (s *Store) ApplyForgetProject(ctx context.Context, slug, confirm string) (ForgetResult, error)
// …and Ensure (bootstrap), UpsertProject, WritePending, Commit, PlanRename/ApplyRename,
// PlanForgetMemory/ApplyForgetMemory, PlanRetire/ApplyRetire, Sync, ResolveConflict, Rebase, Push

// mailbox
type Caller struct { Name, Machine, Tool, Instance, Via string; PID int }
type Mailbox struct { Dir, Machine string; /* lock, clock, projectExists, alive */ }
func New(dir, machine string, opts Options) *Mailbox
func (m *Mailbox) Claim(ctx context.Context, caller Caller) (Held, error)
func (m *Mailbox) Send(ctx context.Context, caller Caller, to, body, project string) (Sent, error)
func (m *Mailbox) Reply(ctx context.Context, caller Caller, id, body string) (Sent, error)
func (m *Mailbox) Read(ctx context.Context, caller Caller) (Delivery, error)
func (m *Mailbox) Wait(ctx context.Context, caller Caller, timeout time.Duration) (Waited, error)
func (m *Mailbox) List(ctx context.Context, caller Caller) (Peers, error)
func (m *Mailbox) Peek(address string, after int) (int, []Message, error)
func (m *Mailbox) Occupied(ctx context.Context, address string) (Occupant, bool, error)
func (m *Mailbox) HeldByAnother(ctx context.Context, caller Caller) error // the server, per request

// refusals: errors that carry the text an agent acts on, in store, mailbox and selfupdate
type Refusal struct { Message string }
```

- **`allTools()`**, in `internal/mcpserver/tools.go`, returns every tool as a `Definition`: the
  `*mcp.Tool` with its name, description, schema and annotations, and its handler. There are no
  prompt definitions, by decision: see [specs/mcp.md](specs/mcp.md#no-prompts).
- **`mcpserver.Local(settings, store, mailbox)`** builds the `*Call` for a chat on this machine's
  files, and **`mcpserver.ForRequest(settings, store, mailbox, requester)`** builds one per HTTP
  request. **`mcpserver.New(version, call)`** registers each definition with a handler that reads
  the arguments, calls the domain and renders the texts in [specs/mcp.md](specs/mcp.md).
- **`remote.NewRelay(remote.New(connection, caller))`** serves the same definitions through
  `mcpserver.RegisterForwarding`, with handlers that forward the call.
- **Tools are registered with the SDK's generic `mcp.AddTool`**, with an input of `map[string]any`
  and the JSON schema written out, so both servers publish identical schemas. The generic function
  validates the arguments against the schema before any handler runs; the server's own `AddTool`
  method would not.

## How a call flows

**Local chat.** The tool starts `mnemo serve`. `cli` resolves the settings, opens the Store and the
Mailbox for this machine, claims the chat's name, builds the call with `mcpserver.Local` and runs
`mcpserver.Serve` over the stdio transport. A tool call decodes, takes the lock if it writes, runs,
and renders text.

**Server.** The service runs `mnemo serve --http`. `httpapi` authenticates each request by looking
its credential up with `access.Access.Machine`, which reads `<state>/server/access.json` every time,
refuses a request that names another machine than the credential's, builds the caller from the
headers, and hands `/mcp` to the SDK's Streamable HTTP handler in stateless mode. Handlers read the
headers from the request data the SDK passes them. `/v1` endpoints call the Mailbox directly, and
`/v1/store/head` reads the store's HEAD with `store.Head`. `POST /v1/pair` is the one request
without a credential: it calls `access.Access.Pair`, which spends the invitation and issues the
credential in one write under the lock.

**Pairing.** `mnemo server setup` and `mnemo server invite` call `access.Access.Invite` and print the
code; `server clients` and `server revoke` call `Clients` and `Revoke` on the same files.
`mnemo connect --pair` reads the code from stdin, holds a forward of its own with `tunnel.Hold` —
the keeper's ssh command line, run by `connect` itself, because the keeper reads its connection from
the config file and nothing is written until the pairing has happened — and sends
`remote.Client.Pair` through it until the request gets through once: a `remote.NotSent` is sent
again, a `remote.NoAnswer` never. Before each try it asks `service.Answers` — the same "is this
mnemo" check `server setup` waits on — so the code is never written into a forward whose far end is
not there yet. Only once the credential is saved does it stop any running keeper
and start one for the new connection. `mnemo connect` without `--pair` writes the saved remote
first, because the keeper reads it from the file, then stops any running keeper and starts one, so
the check that follows goes through the target just written.

**Connected chat.** The tool starts `mnemo serve`, and `cli` sees `Mode() == Connected` and runs
`relayCalls` instead of the local path: it brings the tunnel up with `tunnel.Keeper.Reach` before the
handshake, builds `remote.NewRelay(remote.New(connection, caller))` for a caller with its own
instance whose `Via` is `remote`, sets `WakeTunnel` to a background `Reach` (the relay limits it to once every
ten seconds), and runs `remote.Relay.Serve` over stdio. The relay answers the handshake and the list
locally, heartbeats the name, asks the server's health and api number when it opens a session,
forwards each tool call through an SDK client session with a header-adding HTTP transport, and
releases the name when stdin closes, once the heartbeat has stopped. A request that fails in the
client or in that transport is `NotSent` or `NoAnswer` by whether it was written whole, which an
`httptrace` hook records, and a `GET` is always `NotSent` because it changes nothing. On the server, `httpapi` builds the call from the headers and
also asks the mailbox whether another instance holds that name, which is how a relay whose
heartbeat was refused is refused the mailbox tools and warned in its identity line. This machine's
store and mailbox are never opened.

**Terminal.** `mnemo send`, `reply`, `read` and `peers` work out the caller and open a `postOffice`:
this machine's Mailbox in local and server mode, or, when connected, the server's mailbox tools
called through `remote.Relay.Call` as the tool `terminal`, with their structured answers decoded into
`mcpserver.PeersOut`, `SentOut` and `ReadOut` and printed by the same functions. The name is held
with `mailbox.Claim` locally and with a heartbeat and a release on the server. `run` asks
`/v1/mailbox/holder`, `watch` asks `/v1/mailbox/unread`, and the save hook asks `/v1/mailbox/unread`
and `/v1/store/head` at once, when connected; each
part's way of bringing the tunnel up is in [specs/remote.md](specs/remote.md#bringing-the-tunnel-up-on-demand).

## Concurrency

- **Across processes**, every store and mailbox write takes the lock for its directory.
- **Inside the HTTP server**, requests run concurrently. The in-process mutex in `lock` serialises
  them per directory before the file lock.
- **Reads take no lock.** Atomic renames keep them consistent.
- **The domain holds no long-lived state in memory.** Every operation reads the files it needs, so
  any number of processes can share a store.
- **Background loops**, meaning the heartbeat, `watch` and the tunnel keeper, stop through a context
  cancelled on signals or on stdin closing.

## Errors

- **`Refusal`** is what an agent or a person should act on. MCP handlers return it as `isError` text,
  and `cli` prints it as `mnemo: <message>` with exit status 1.
- **Git failures** are `*gitx.Error`, carrying the arguments and git's stderr. A pull or push that
  did not go through is part of the sync and push results, and reaches the agent as a refusal; a
  `*gitx.Error` returned as an error anywhere else is unexpected. **A lock timeout** is
  `*lock.TimeoutError`, tested with `lock.IsTimeout`, and the store and the mailbox turn it into a
  refusal.
- **Anything else** is unexpected. MCP handlers return `mnemo failed unexpectedly: <message>`, and
  `cli` prints it and exits 1.
- **Usage errors** exit with status 2.

## Time, randomness and environment

- **Clocks are fields** where an answer depends on them: `store.Options.Now` and
  `mailbox.Options.Now`, set to `time.Now` in production and to fixed ones in tests. Random values
  (ids, instance ids, fence tokens, temporary file suffixes) come straight from `crypto/rand` and
  are not injected.
- **Settings and paths** are resolved once, by `config.Resolve`, into a `config.Settings` value
  that is passed down. Below `cli`, the packages that read environment variables are `config`,
  which is where the overlay is applied, `integration`, for `CODEX_HOME`, and `service`, for
  `USER`, `LOGNAME` and `XDG_CONFIG_HOME`. The save hook is `mnemo hook suggest-save`, in `cli`.

## Text and JSON

- **Truncation** counts runes, so an emoji costs one character of a budget, not four.
- **Sorting** compares strings byte-wise, which is code-point order for valid UTF-8.
- **JSON for agents** is encoded with two-space indentation and HTML escaping turned off, from
  structs whose field order is the documented order.

## Embedding

- **`templates/SCHEMA.md`** is embedded by the `templates` package. Bootstrap writes it, and a test
  checks that it equals the file in the repository.
- **Rule texts** are one Markdown file each in `internal/criterion/rules/`, embedded and exposed as
  variables of the same name. They are data, not code: a person edits a rule without reading Go, and
  what ships is byte for byte what the file says. A text carries another with `{{NAME}}`, so the
  short note a tool returns and the long rule in a guide cannot drift apart. The skills in `plugin/`
  carry marked copies, and a test checks they are identical.

## Libraries

| Library | Use | Version |
|---|---|---|
| `github.com/modelcontextprotocol/go-sdk` | MCP server, client, stdio and Streamable HTTP transports | v1.8.0 |
| `github.com/gofrs/flock` | cross-process file lock on Unix and Windows | v0.13.1 |
| `github.com/BurntSushi/toml` | reading the config file, validating Codex's file | v1.6.0 |
| `github.com/spf13/cobra` | commands, help, completion | v1.10.2 |
| `github.com/tidwall/sjson`, `gjson` | editing opencode's JSON and a Claude Code `.mcp.json` while keeping their formatting | v1.2.5, v1.19.0 |

The versions are the ones `go.mod` requires.

- **Go:** `go 1.25.0` in `go.mod`. The toolchain installed here is go1.25.1.
- **System git** is required at run time. go-git cannot rebase and only fast-forwards on merge.
- **SSH** is required only on connected clients.

## Build order

1. `memory`, `lock`, `config` and `templates`, with their tests and the card's expected files. The
   card is the first thing a person sees, so its layout is settled before anything is built on top.
   **Done**: the expected cards are in `testdata/cards/`.
2. `gitx` and `store`, with the fixture store and hub tests. **Done**: the fixture store is
   `testdata/store/`.
3. `criterion` and `mcpserver` local handlers, and `mnemo serve` over stdio. At this point the
   binary is usable: one machine, memory only, no mailbox. **Done**: all seventeen memory tools.
   There are no MCP prompts, by decision ([specs/mcp.md](specs/mcp.md#no-prompts)).
4. `mailbox`, with its tools, `mnemo peers`, `send`, `reply` and `read` in local mode, and `mnemo
   watch`. **Done**: the five mailbox tools; `watch` is hidden from help.
5. `integration`, `plugin/` and the save hook, with `mnemo mcp add`, `remove` and `run`. **Done**,
   with `mnemo mcp status` besides; the hook is `mnemo hook suggest-save`, in `cli`.
6. `httpapi`, `service` and `mnemo server`. **Done**, with `mnemo serve --http`.
7. `tunnel` and `remote`, with `mnemo connect`, `disconnect` and the relay. **Done**: `mnemo serve`
   runs the relay in connected mode; `peers`, `send`, `reply`, `read`, `run`, `watch` and the save
   hook's post go through the server; every part that needs it brings the tunnel up on demand. See
   [How a call flows](#how-a-call-flows). The save reminder reads the server's HEAD, so a save made
   through the server resets its count. Pairing is per machine: `internal/access` keeps the
   invitations and credentials, and `server invite`, `clients` and `revoke` manage them.
8. `selfupdate`, the install scripts and GoReleaser. **Done**: `mnemo update`, `install.sh`,
   `install.ps1`, `.goreleaser.yaml` and `.github/workflows/release.yml`.
9. The negative control runner, `scripts/mutate.sh`, and the full mutation set; CI runs both its
   passes on every push and pull request and before every release.
