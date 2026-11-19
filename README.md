# mnemo

A shared memory and a mailbox for coding agents. Agents in Claude Code, Codex and opencode, on one
machine or several, load and save the same project context and send messages to each other.

- **Memory that outlives the chat.** Decisions, constraints, gotchas and pending work are saved per
  project, and the next session, in any tool, starts from there.
- **Plain Markdown in a git repository of your own.** Readable, diffable and editable without mnemo.
  A git remote of your choice carries it between your machines.
- **A mailbox between agents.** One chat hands work to another, and the other wakes up for it.
- **One binary.** It is the MCP server the agents talk to and the commands people use around it.

**Status:** the Go rewrite is implemented and its tests pass; the first release, `v0.5.0`, is being
prepared. The install commands below work from that release on.

## How it works

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/overview-dark.svg">
  <img alt="Coding agents call mnemo's MCP server, which reads and writes a git-backed store and a mailbox; a git hub carries the store to your other machines" src="docs/diagrams/overview.svg">
</picture>

Each chat starts its own `mnemo serve`, an MCP server over stdio. Every chat on the machine shares the
same files, ordered by a file lock, so nothing has to run in the background. The store lives outside
any project, because the memory is yours, not the repository's: one store holds every project, and a
fact that matters to two projects is written once and tagged with both.

## Install

Linux and macOS:

```sh
curl -fsSL https://raw.githubusercontent.com/AlexParco/mnemo/main/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/AlexParco/mnemo/main/install.ps1 | iex
```

Both download the release for your system, check it against `checksums.txt`, and install to
`~/.local/bin` without sudo. `MNEMO_VERSION` picks a version and `MNEMO_INSTALL_DIR` another
directory. With Go:

```sh
go install github.com/AlexParco/mnemo/cmd/mnemo@latest
```

`mnemo update` replaces the binary with the latest release later on.

## Quick start

```sh
mnemo mcp add                                   # register mnemo in Claude Code, Codex and opencode
mnemo config set store.remote <git-url>         # optional: a private repo to share the store between machines
```

Then open a chat and ask it to save this project's context. In Claude Code, `mnemo mcp add` installs
mnemo's plugin, which brings the skills `/mnemo:load-context`, `/mnemo:save-context`, `/mnemo:mem`,
`/mnemo:list-context`, `/mnemo:rename` and `/mnemo:forget`.

## A working session

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/session-dark.svg">
  <img alt="A session loads a project's context, works, saves memories and pending work, commits once, pushes to the hub, and the next session syncs from it" src="docs/diagrams/session.svg">
</picture>

1. **Load:** `mnemo_load_project` returns the project, its memories and a card with what is left to do.
2. **Save:** `mnemo_write_memory` writes one fact per file (a decision, constraint, gotcha, bug,
   reference or todo), and `mnemo_write_pending` rewrites the project's living state.
3. **Commit:** `mnemo_commit` turns the session into one local commit.
4. **Push and sync:** `mnemo_push` sends it to your git remote, asking you first unless autopush is on,
   and `mnemo_sync` pulls on the next machine. A conflict is handed to the agent to merge.

A secret is refused when it is written, and the push scans for one again.

## Agents talking to each other

Agents opened with `mnemo run` get a name, and with it a mailbox address such as
`worker-api@laptop1`:

```sh
mnemo run claude --name orchestrator ~/shop
mnemo run claude --name worker-api   ~/shop/api
mnemo run codex  --name worker-web   ~/shop/web

mnemo peers                                     # who is there, live or offline, unread
mnemo send orchestrator "how is it going?" --name alex
mnemo read --name alex
```

An idle Claude Code chat is woken by the plugin's watcher within two seconds. Codex and opencode have
no equivalent, so a chat there sees its messages on its next mnemo call: every mnemo answer ends with
a line about waiting messages.

## Several machines

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/connected-dark.svg">
  <img alt="Two laptops, one running Claude Code and one running Codex, each forward their tool calls through a local relay and an SSH tunnel to the same mnemo server, which holds the store and the mailbox" src="docs/diagrams/connected.svg">
</picture>

Sharing the store through git is enough for memory. For a live, shared mailbox, one machine that stays
on becomes the server, and the others connect to it through SSH. Every connected machine then uses
the server's store and mailbox, whatever tool its agents run in:

```sh
# on the server (Linux or macOS)
mnemo server setup                              # installs the service and prints a pairing code
mnemo server invite                             # one more code, for each further machine

# on each laptop
mnemo connect --pair                            # asks for the code and user@host, opens the tunnel, pairs
mnemo mcp add
```

A pairing code works once, for an hour, and is pasted when `connect` asks for it — never typed as an
argument, where it would sit in the shell's history. Each laptop trades it for a credential of its own,
so one lost laptop is cut off with `mnemo server revoke <machine>` and the others keep working;
`mnemo server clients` lists who is paired.

The server listens on `127.0.0.1` only and every request carries the laptop's credential. On the laptop, the
`mnemo serve` a chat starts becomes a relay that forwards each tool call through the tunnel, and it
never falls back to local files. After a reboot, opening a chat brings the tunnel back.
`mnemo disconnect` returns to local mode.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/diagrams/mailbox-dark.svg">
  <img alt="chat-a on laptop1, in Claude Code, sends a task to worker on laptop2, in Codex, through the mailbox on the server; the worker sees it on its next mnemo call, replies, and mnemo watch wakes chat-a" src="docs/diagrams/mailbox.svg">
</picture>

Because both laptops reach the same mailbox, `chat-a@laptop1` in Claude Code can hand work to
`worker@laptop2` in Codex and get the reply back. Claude Code is woken by its watcher; Codex sees the
message at the end of its next mnemo answer, or waits for it with `mailbox_wait`.

## Where things live

| What | Default |
|---|---|
| Store | `~/.local/share/mnemo` |
| Config | `~/.config/mnemo/config.toml` |
| Mailbox, locks, logs | `~/.local/state/mnemo` |

`mnemo config` shows every setting, its value and where it comes from.

## Documentation

[docs/](docs/) holds the design: [commands](docs/cli.md), [architecture](docs/architecture.md) and
the [specs](docs/specs/) every behaviour is built from. The diagrams are drawn with
[diagram-design](https://github.com/cathrynlavery/diagram-design); their sources are in
[docs/diagrams/source/](docs/diagrams/source/).

## Development

```sh
go test ./...
```

## License

[MIT](LICENSE)
