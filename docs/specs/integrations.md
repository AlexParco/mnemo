# Tool integrations

How mnemo is registered in Claude Code, Codex and opencode, how `mnemo run` opens an agent, and
what the Claude Code plugin ships. Each tool is one integration with the same four operations: add,
remove, check and run. Supporting another tool later means adding one more integration.

## Which `mnemo` the entries point at

Codex and opencode entries use an absolute path, because a tool launched from a desktop launcher
may not have `~/.local/bin` on its PATH.

- The path is the one found by looking up `mnemo` on the PATH, when it is the same file as the
  running executable. Otherwise it is the running executable's path.
- Symbolic links are not resolved. A package manager's versioned directory would break the path at
  the next upgrade.

The Claude Code plugin cannot know an absolute path, so it runs `mnemo` from the PATH. `mnemo mcp
add claude` warns when `mnemo` is not found there.

## `mnemo mcp add [claude|codex|opencode] [--path P]`

- **Without a tool name**, each of the three is added when its executable (`claude`, `codex` or
  `opencode`) is on the PATH, and skipped otherwise. The output has one line per tool:
  `added`, `already up to date`, `skipped (not found)`, or the failure.
- **With a tool name**, that tool is added even if its executable is not found, except Claude Code,
  whose plugin needs `claude` to install.
- **Adding is idempotent.** Running it again rewrites mnemo's entry with the current path and
  changes nothing else.
- **A refusal exits 1** and says which tools nothing was written for:
  `refused, so nothing was written for: codex`. The other tools in the same run may have been
  written, and their lines above say so.
- **Every file is written atomically**: to a temporary file beside it, flushed to disk, then renamed
  over it. A temporary file that did not make it is removed.
- **The mode the file had is kept**, whatever the umask, and a symlink is followed rather than
  replaced — a dangling one too, whose target is created: a config fed from a dotfiles repository
  keeps being fed from it, on a fresh machine as well, and a `0600` file carrying provider keys does
  not become world-readable.
- **Before each change, a copy is saved** next to the path given, as `<file>.mnemo-backup`. It is
  the file as the person last left it:
  - it is refreshed before a change when the file has been touched since mnemo last wrote it, because
    a snapshot kept from the first run would have lost every change the person made since;
  - it is kept when the file is still exactly what mnemo last wrote, because replacing it then would
    put mnemo's own output in place of the only copy the person wrote — and the run that needs the
    copy is usually the one after a change that went wrong.

  Which of the two it is, is told by the modification time: after every write, mnemo gives the copy
  the file's modification time, and a file whose time still matches its copy's has not been touched.
  An edit made within the filesystem's clock tick of mnemo's write is not seen.

### Codex

- **File:** `$CODEX_HOME/config.toml`, else `~/.codex/config.toml`, or the `--path` file.
- **Entry**, delimited by marker comments:

  ```toml
  # mnemo: begin — managed by `mnemo mcp add`; remove with `mnemo mcp remove codex`
  [mcp_servers.mnemo]
  command = "/home/me/.local/bin/mnemo"
  args = ["serve"]
  env = { MNEMO_TOOL = "codex" }
  env_vars = ["MNEMO_AGENT"]
  # mnemo: end
  ```

- **Editing is textual**, because TOML libraries drop comments when they rewrite a file. An existing
  marked block is replaced in place. Otherwise the block is appended at the end, after a blank line.
- **Markers are matched as whole lines.** A comment that quotes a marker, or a string value
  containing one, is not a marker: treating it as one would cut out everything between it and the
  real end marker.
- **The block is found by one scan**, used by adding, removing and `mnemo run` alike: the first begin
  line, the first end line after it, and mnemo's table `[mcp_servers.mnemo]` between them. Marker
  lines with no `[mcp_servers.mnemo]` between them — inside a multi-line string, say — are not a
  block.
- **A begin line with no end line after it** is refused, adding and removing alike, and reported as
  mnemo's own block having lost its end line or having been deleted with its first line left behind
  — not as somebody else's entry. Ignoring it let the next block's end line close it, and a remove
  took every table in between.
- **Two begin lines** are refused, adding and removing alike, rather than guessed at. Every whole
  begin line counts, including one inside a multi-line string.
- **Removing is checked the same way adding is:** what would be left is parsed as TOML, and nothing
  is written if it does not parse.
- **An inline `mcp_servers = { … }` at the top level** is refused: TOML closes an inline table where
  its brace does, so a `[mcp_servers.mnemo]` after it is a file Codex will not start with. The
  refusal says to add mnemo to that table by hand or to write the servers as tables. Dotted keys
  (`mcp_servers.other.command = …`) are not refused: a table header may add to those.
- **An entry mnemo did not write** is a table `mcp_servers.mnemo` outside the markers. Adding
  refuses, says where it is, and asks the user to remove it first.
- **After editing**, the whole file is parsed as TOML. mnemo checks that `mcp_servers.mnemo.command`
  is the path it wrote. If either check fails, nothing is written.

### opencode

- **File:** `~/.config/opencode/opencode.json`, or the `--path` file.
- **Entry** under `mcp.mnemo`:

  ```json
  {
    "type": "local",
    "command": ["/home/me/.local/bin/mnemo", "serve"],
    "enabled": true,
    "environment": { "MNEMO_TOOL": "opencode" }
  }
  ```

- **A missing file** is created with `"$schema": "https://opencode.ai/config.json"` and the entry.
- **An existing file** is edited with a JSON path setter that keeps the rest of the file's
  formatting. A value that already says what it should is not rewritten, so an entry laid out over
  several lines stays as it is and counts as up to date. A missing one is added as the last member of
  its object, indented like that object's members, in the order shown above.
- **`enabled` is set only on a new entry.** Adding again changes nothing else, and an entry the
  person turned off stays off.
- **An entry mnemo did not write** is an `mcp.mnemo` whose `command` is not exactly a `mnemo`
  executable followed by `serve`. One carrying its own flags belongs to whoever wrote it. Adding
  refuses, and removing leaves it alone.
- **A file that is not plain JSON**, for instance one with comments, is left alone. Adding prints the
  entry for the user to paste.

### Claude Code

1. `claude` must be on the PATH. Otherwise the output is the two commands below for the user to run.
2. mnemo warns when `mnemo` is not on the PATH, because the plugin runs it from there.
3. It runs `claude plugin marketplace add AlexParco/mnemo`. A marketplace that is already added
   counts as success.
4. It runs `claude plugin install mnemo@mnemo`. A plugin that is already installed is updated
   instead.
5. On any failure it shows the command's output and prints the two commands.
6. It reads `claude plugin list --json` and takes the entry whose `id` is `mnemo@mnemo` — the
   enabled one, when it is installed in more than one scope. The plain `claude plugin list` spreads
   one plugin over several lines and is not read.
7. A plugin that is installed but not `enabled` is refused, with `claude plugin enable
   mnemo@mnemo` to run: a chat started then would not have mnemo.

**`--path` names one file, so it needs one tool named**, for `add` and `remove` alike. With no tool,
each of the three would write its own format into the same file. It is a usage error, and nothing is
written.

**An `mcpServers.mnemo` mnemo did not write is refused**, in the file route as much as the others: an
`.mcp.json` is usually committed, so that entry is often a teammate's, with their own store. mnemo's
own is a `mnemo` executable with `args` exactly `["serve"]` and nothing in `env` but `MNEMO_TOOL`; an
entry with any other variable — a `MNEMO_DIR` pointing at a team store — is somebody else's, and
removing leaves it alone too.

**After installing, the plugin's version is checked** against the binary's. A marketplace is a name,
and a name can serve a different implementation than the one running; installing that and reporting
success would hand a chat a mnemo that keeps its memory somewhere else. A mismatch is refused, says
which version was installed, and gives the command to remove it. **A version that cannot be read** —
the list fails, is not JSON, has no `mnemo@mnemo`, or gives it no version — is refused too, on a
release build: saying added would be saying the plugin is this binary's without knowing.

**A build from a working copy has no version to compare**, so nothing is refused — and the install
says which plugin version it got anyway. It is the one case where somebody ends up with a plugin
that is not the code in front of them, and the symptom, a chat whose memory is somewhere else, says
nothing about why.

**With `--path P`**, the plugin is not installed. The file P, shaped like `.mcp.json`, gets:

```json
{ "mcpServers": { "mnemo": { "command": "/home/me/.local/bin/mnemo", "args": ["serve"], "env": { "MNEMO_TOOL": "claude" } } } }
```

The output says that this gives the tools only, without the monitor or the `/mnemo:*` commands.

## `mnemo mcp remove [claude|codex|opencode] [--path P]`

- **Without a tool name**, it removes mnemo from all three.
- **Codex:** it removes the marked block.
- **opencode:** it removes `mcp.mnemo` when mnemo wrote it.
- **Claude Code:** `claude plugin uninstall mnemo@mnemo`, or, with `--path`, the `mcpServers.mnemo`
  key.
- **Nothing to remove** is reported, and the exit code is 0.

## Checking a registration

`mnemo run` checks the tool it opens. A tool is registered for a directory when one of these holds:

| Tool | Global | In the directory |
|---|---|---|
| Claude Code | `claude plugin list --json` has `mnemo@mnemo` with `enabled: true` | `.mcp.json` has `mcpServers.mnemo` |
| Codex | the global file has the marked block | `.codex/config.toml` has `mcp_servers.mnemo`, marked or not |
| opencode | the global file has `mcp.mnemo` | `opencode.json` has `mcp.mnemo` |

## `mnemo run <tool> --name <name> [dir] [-- <tool arguments>]`

1. **The name** must match `^[a-z0-9][a-z0-9-]{0,62}$`.
2. **The machine label** must resolve.
3. **The directory** defaults to the current one and must exist.
4. **The registration** must pass the check above. Otherwise it stops:
   `mnemo is not registered in Codex. Run: mnemo mcp add codex`.
5. **The tool's executable** must be on the PATH.
6. **When connected**, the server must answer, bringing the tunnel up if needed, and speak this
   binary's `api`. Otherwise it stops with the reason. A chat that cannot reach its memory is not
   opened.
7. **The address `<name>@<machine>`** must be free: in the local mailbox, or through the holder
   endpoint when connected. Otherwise it stops:
   `worker-api@laptop1 is already open in claude since 14:03. Close that chat, or pick another name.`
8. **It sets `MNEMO_AGENT=<name>` and `MNEMO_TOOL=<tool>`** in the environment, replacing any already
   there. Inside a chat both are set, and with two of a name the first one wins — in glibc, in Go and
   in node — so appending gave a tool opened from a chat the chat's own name.
9. **It opens the tool** in the directory with the arguments after `--`.
   - **Unix:** it changes directory and replaces its own process with the tool, so the terminal and
     signals go straight to the tool.
   - **Windows:** it starts the tool as a child with the same standard streams, waits, and exits
     with the tool's exit code.

Between step 7 and the tool starting, another chat could take the name. The claim made by the
chat's own `mnemo serve` is the one that counts, and the loser sees the identity warning in every
mailbox tool.

## Claude Code plugin

The plugin lives in the repository under `plugin/`. The marketplace catalogue is at the repository
root.

```
.claude-plugin/marketplace.json
plugin/.claude-plugin/plugin.json
plugin/monitors/monitors.json
plugin/hooks/hooks.json
plugin/skills/{forget,list-context,load-context,mem,rename,save-context}/SKILL.md
```

- **`marketplace.json`** names the marketplace `mnemo`, with one plugin `mnemo` whose source is
  `./plugin`.
- **`plugin.json`** carries the name, the version, the description, the author, the homepage, the
  repository, the licence and the keywords. Its MCP server is:

  ```json
  "mcpServers": { "mnemo": { "command": "mnemo", "args": ["serve"], "env": { "MNEMO_TOOL": "claude" } } }
  ```

- **`monitors.json`:**

  ```json
  [{ "name": "mailbox", "command": "mnemo watch --tool claude", "description": "mnemo mailbox: messages sent to this chat" }]
  ```

- **`hooks.json`:** a `PreToolUse` hook matching `Edit|Write` runs `mnemo hook suggest-save`. There
  is no `SessionStart` hook, because there is nothing to build.
- **The skills** are the six skills listed below. Each marked region `<!-- mnemo:rule NAME -->` must
  be identical to the rule text of the same name, and a test enforces it.
- **The plugin's version** equals the release version.
- **Hidden commands are a contract with the plugin.** `serve`, `watch --tool` and
  `hook suggest-save` keep their interface across releases, because a plugin and a binary of
  different versions can meet.

## `mnemo watch`

A hidden command, run by the plugin's monitor. Each line it prints becomes a notification, and a
notification wakes a chat that is idle at the prompt.

- **The name** comes from `MNEMO_AGENT`. Without it, or without a machine label, the command exits
  0 at once, silently: a chat opened without `mnemo run` has no messages to announce, and without a
  label there is no address to watch. A missing label is already said once, by the settings.
- **The address** is the name and this machine's label. `--tool` is accepted because the plugin
  passes it and the interface is a contract, and it does not decide what the watcher sees: a group
  message is matched against the tool recorded on the address when the chat claimed its name, which
  is what the chat actually is rather than what an outside process was told it is.
- **Every 2 seconds** it runs `peek` on the local mailbox, or asks `/v1/mailbox/unread` when
  connected. Connected, it brings the tunnel up at its first look and after a look that failed, at
  most once every 10 seconds. It never looks at a connected machine's own mailbox, which nobody is
  writing to.
- **It announces each waiting message once** per run, starting with what is already waiting when it
  starts. It never marks anything read and never claims the name.
- **Line format:**

  ```
  [mnemo] message <id> from <from>[ in reply to <reply_to>]: "<preview>" Read it with mailbox_read.
  ```

  The preview is the body with runs of whitespace collapsed to one space and trimmed. Past 120 code
  points it is cut to 119 followed by `…`.
- **Errors** go to stderr as `mnemo watch: <message>`, once per distinct error, and the watch
  continues. A tunnel that drops for a minute must not end it. It names itself rather than saying
  `mnemo:` like every other command, because its stderr goes into a plugin log several mnemo
  processes write to at once.
- **It exits** on SIGINT or SIGTERM, and when stdout is closed.

## `mnemo hook suggest-save`

A hidden command that ports the plugin's save reminder. It nudges toward `/mnemo:save-context` when
unsaved work piles up, and never blocks an edit.

- **Input:** the hook's JSON on stdin, with `session_id` and `transcript_path`. Without a session id
  it does nothing.
- **It does nothing about saving** when there is no store to save to yet: in local and server mode
  when the store directory does not exist, and on a connected machine when the server has reported
  no commit, now or at any earlier call of the session. It still says what is below about waiting
  messages, which has nothing to do with the store.
- **Settings**, from the environment only:

  | Variable | Default | Meaning |
  |---|---|---|
  | `MNEMO_SAVE_EDITS` | 40 | unsaved edits before a nudge, and between nudges; 0 turns it off |
  | `MNEMO_SAVE_TOKENS` | 0 | context size in tokens that also nudges; 0 is off |
  | `MNEMO_SAVE_TOKENS_STEP` | 60000 | tokens between context nudges |

- **Language:** Spanish when the resolved `lang` is `es`, else English.
- **State per session:** `<state>/suggest-save/<session_id>.json` holds `edits`, `editsAtLastNudge`,
  `tokensAtLastNudge`, `storeHead` and `announcedPost`. Files older than 7 days are deleted; a file
  from yesterday is somebody's work in progress and is left alone.
- **A save resets the count.** When the store's HEAD differs from the stored one, the unsaved
  count starts again.
  - **Local and server mode:** the HEAD is read from the files in `.git` without running git.
  - **Connected:** the store a chat saves to is the server's, so the HEAD is the server's, from
    `GET /v1/store/head` ([remote.md](remote.md#get-v1storehead)). This machine's own store is never
    read: a save made through the server resets the count, and a store this machine kept from before
    connecting neither resets it nor decides whether it nudges. The request shares one 2-second
    budget with the look at the post below — the two are sent at once, not one after the other — and
    the tunnel is never brought up from here. When it fails, the HEAD is taken as unchanged.
- **Edit signal:** every call counts one edit. When the unsaved edits reach the threshold, it nudges
  and marks the point.
- **Context signal**, when enabled: the last usage entry in the transcript gives input tokens plus
  cache-read tokens plus cache-creation tokens. It nudges when that total is at least the threshold
  and at least one step above the last context nudge. The transcript format is Claude Code's own and
  may change, which is why this signal is off by default.
- **Output** when nudging, as JSON on stdout:
  `{"systemMessage": m, "hookSpecificOutput": {"hookEventName": "PreToolUse", "additionalContext": m}}`
  - English: `mnemo: <reason> this session. Consider /mnemo:save-context <project> so you don't lose progress.`
    The reason is `<n> unsaved edit` or `<n> unsaved edits`, or `context at ~<k>k tokens`.
  - Spanish: `mnemo: <reason> en esta sesión. Considera /mnemo:save-context <proyecto> para no perder el avance.`
    The reason is `1 edición sin guardar`, `<n> ediciones sin guardar`, or `contexto en ~<k>k
    tokens`. Both languages have a singular, because a threshold of one is allowed.
- **Waiting messages** are mentioned too, which is the third way a message reaches a chat and the
  only one that reaches a chat that is working rather than idle. The sentence is the one on every
  tool answer, prefixed with `mnemo: `, and it is said once per message rather than before every
  edit until it is read. It reads with `peek`, so it takes no lock and marks nothing: the chat still
  reads with `mailbox_read`. With no name there is nothing to say. On a connected machine it asks the
  server's `/v1/mailbox/unread` once, within the 2-second budget it shares with the HEAD, and never
  brings the tunnel up: it must not hold an edit for ten seconds, and a hook that could not ask says
  nothing.
- **It never fails.** Every error ends silently with exit code 0. A broken hook must not get in the
  way of work.
