# mnemo design

The design of mnemo. Everything here is decided first and the code follows it, so a spec that
disagrees with the code is a bug in one of the two.

## Reading order

| Document | What it covers |
|---|---|
| [cli.md](cli.md) | What mnemo is, the modes, every command, the happy paths |
| [architecture.md](architecture.md) | Packages, dependencies, how a call flows, libraries, build order |
| [specs/config.md](specs/config.md) | Config file, paths, setting resolution, machine label, `mnemo config` |
| [specs/store.md](specs/store.md) | Store format, parsing, writes, bootstrap, rename and forget, lock |
| [specs/card.md](specs/card.md) | The resume card: what it shows and how it is laid out |
| [specs/sync.md](specs/sync.md) | Pull, conflicts, push, secret scan |
| [specs/mailbox.md](specs/mailbox.md) | Addresses, holders, messages, delivery, retention, files |
| [specs/mcp.md](specs/mcp.md) | Instructions, every tool with its texts, rule texts |
| [specs/remote.md](specs/remote.md) | Server service, HTTP interface, invitations and credentials, tunnel, relay |
| [specs/integrations.md](specs/integrations.md) | `mcp add`, `run`, the Claude Code plugin, `watch`, the save reminder |
| [specs/release.md](specs/release.md) | Versions, build, install, update, uninstall, migration |
| [specs/testing.md](specs/testing.md) | Test rules, harness, behaviours to cover, negative controls |
| [ideas.md](ideas.md) | What other memory systems do, what is worth taking, what was turned down |

## Sources

- **Every behaviour written here was verified**, in the code or by running it, not recalled.
- **Behaviours of other tools** that could not be verified here are listed as checks at the end of
  [cli.md](cli.md).

## Decisions taken while writing the specs

These are the calls the specs make beyond what [cli.md](cli.md) already settled. Each one is
explained where it appears.

1. **Settings** live in a TOML file, `~/.config/mnemo/config.toml`. Environment variables override
   it, and `mnemo config` reads and writes it.
2. **Machine labels are normalised** to lower-case letters, digits and dashes. Pending stamps are
   compared normalised too, so a stamp written before the rule existed still matches its machine.
3. **The card lists only what is left to do.** Plain text, no icons: the unchecked items of every
   section of `pending.md`, plus the memories of type `todo`, each showing where it came from and
   which machine it belongs to. Notes, finished work and services are asked for separately. The
   previous layout is not kept.
4. **Only named agents use the mailbox.** There is no registration call and no session addresses: a
   chat opened without `mnemo run` gets memory but no mailbox.
5. **A name is held** by a live process on the mailbox's machine, or by a 45-second lease renewed by
   a heartbeat from another machine. MCP sessions play no part.
6. **The server's MCP endpoint is stateless.** A connected chat's `mnemo serve` answers the handshake
   itself and forwards tool calls, so a server restart does not break open chats.
7. **A connected machine never falls back to its own files** when the server cannot be reached.
8. **A background process keeps the SSH tunnel**, and it is started on demand, so a reboot needs no
   command.
9. **Addressing:** a bare name must match exactly one known agent. A full address to an agent never
   seen is accepted with a warning.
10. **Replies:** several are allowed per message. The groups `@all` and `@<tool>` are kept.
11. **Limits:** a message body is at most 256 KiB, and an agent offline for 90 days with nothing
    unread leaves the peers list.
12. **A mailbox left by an earlier install is moved aside**, and the mailbox starts empty.
13. **Hidden commands:** `serve`, `watch`, `tunnel` and `hook suggest-save` exist but are not listed
    in help.
14. **Each tool's MCP entry sets `MNEMO_TOOL`, and `mnemo run` sets both `MNEMO_AGENT` and
    `MNEMO_TOOL`**, replacing any already in the environment, so a tool opened from inside a chat
    does not inherit the chat's name or label.
15. **Tool configs:** Codex's file is edited as text between marker comments, and opencode's with a
    JSON setter that keeps formatting.
16. **The plugin lives in `plugin/`.** It has no build hook, and the save reminder is in the
    binary.
17. **Store hardening:**
    - files are written atomically;
    - every slug and id is validated before use;
    - forget does not report links from the files it deletes;
    - `MNEMO_AUTOPUSH=0` means off.
18. **The server listens on loopback only.** There is no option to listen elsewhere.
19. **`mnemo_guide` has no Cursor target.**
20. **The first release is `v0.5.0`.**
21. **The memory belongs to the person, not to the project.** One store outside every repository,
    shared between the user's machines, rather than notes committed inside a project and reviewed by
    a team. Written down in [cli.md](cli.md#whose-memory-this-is).
22. **A secret is refused when it is written**, not only when it would be published. The push scan
    stays as the second line, for files a person edited by hand.
23. **Every answer an agent gets is bounded and says where it stopped.** Loading a project returns a
    complete index with as many bodies as fit; a search that hit its limit says so.
24. **A fact that changed is superseded, not overwritten.** Both memories stay, the old one points
    at the new one, and neither is hidden from search.
25. **Retiring a whole store is a terminal command and never a tool.** It moves the store aside by
    default, refuses while work has not reached the hub, and never touches the hub itself.
26. **Waking the recipient has three layers, and the first one is the cheapest.** Every tool answer
    ends on a line about waiting post, because an agent working on a project calls mnemo several
    times a minute and that costs nothing; `mnemo watch` as the plugin's monitor reaches a chat
    sitting idle; the save hook reaches one that is working and not calling mnemo. The last row of
    the table in [specs/mailbox.md](specs/mailbox.md#waking-the-recipient) is honest rather than
    solved: a chat in Codex or opencode that is not calling mnemo learns of its post when it next
    speaks to mnemo, and the alternative is owning its terminal.
27. **Looking is not holding.** `mnemo peers` claims no name, and `mailbox_peers` answers a chat
    whose claim was refused. Both are how somebody finds out which chat has a name, so refusing
    them would refuse the answer to the question they raise. Everything else that sends or reads
    holds the name while it runs.
28. **A caller that does not hold an address cannot retag it.** The tool recorded on an address
    decides which group messages reach it and what a refusal names, so only its holder may change
    it.
29. **A message body is fenced, and the fence carries a token made when the answer is written.**
    Four random bytes that do not exist when any body is written, however that body got there. The
    message's own id is not enough: an agent that appends to the log rather than sending picks its
    own id, and would then own its fence.
30. **A client's own name is shown and never recorded.** When nothing says which tool a chat is,
    the name the client gave in the handshake is used in the identity line, and never written onto
    an address: a name a client chose for itself must not be able to make `@claude` reach a chat
    that is not Claude Code.
31. **A refusal printed into a terminal names commands, not tools, and speaks to the person.** The
    mailbox writes one message for both surfaces; the four tool names that have a command are
    translated on the way out, and `mnemo_list_projects`, which has none, becomes
    `ls <store>/projects`. The connection's own refusals — a credential not accepted, a request not
    sent — are written for the agent the relay hands them to ("tell the user to run …"); the client
    builds the person's wording beside each, and a terminal prints that one ("run …").
32. **A read is bounded like every other answer.** At 20 messages or 128 KiB, always at least one,
    saying how many are left, and marking read only what it handed over.
33. **The reader is bounded by what a line can be, not by what a body may hold.** A body is at most
    256 KiB and the JSON it is stored as can be six times that, and a line nothing can read past
    ends the mailbox for everyone on the machine.
34. **What is printed into a terminal carries no control characters.** They come back as the picture
    characters for them, because dropping them would hide that anything was tried.
35. **A local holder is judged by its process id, and that is accepted.** A crashed chat whose id
    was reused looks alive and its name cannot be claimed until that process ends. Telling the two
    apart needs a process start time, and reading one differs on every system; the cost is one name
    on one machine, and the way out is another name.
36. **Every client machine has its own credential, and a pairing code is a one-time invitation.**
    `mnemo server setup` and `mnemo server invite` print a code that works once, for an hour; the
    machine that uses it trades it for a credential bound to its label, and the server keeps only
    hashes of both. A lost machine is one `mnemo server revoke`, there is no shared token to rotate,
    and a request that names another machine than its credential's is refused. The code is read
    from stdin, never from an argument, so it is in no shell history and no process listing. Details
    in [specs/remote.md](specs/remote.md#invitations-and-credentials).
37. **mnemo registers no MCP prompts.** Claude Code is the only one of the three tools that
    surfaces them, and there the plugin's skills already carry the same steps and rule texts;
    Codex and opencode would get nothing from them. The rules reach every tool through the
    instructions, the tool descriptions, the answers that deliver post and `mnemo_guide`. Details
    in [specs/mcp.md](specs/mcp.md#no-prompts).
38. **The backup beside a tool's config is the file as the person last left it.** It is refreshed
    before each change, except when the file is still exactly mnemo's last output, told by a
    modification time mnemo copies onto the backup. mnemo's own output never replaces the person's
    copy. Details in [specs/integrations.md](specs/integrations.md).
39. **A secret is found in the commit that added it, and mnemo does not rewrite history.** The push
    scan reads every commit it would send, so a secret deleted in a later commit still stops the
    push, at the file and line where it was added. Taking it out of what would be pushed means
    rewriting local history, which no mnemo tool does. Details in
    [specs/sync.md](specs/sync.md).
40. **After an autostash collides, git's stash entry is left in place.** The store is not settled
    until the files are resolved and committed, and nothing in the stash is lost. Details in
    [specs/sync.md](specs/sync.md).
41. **Every write carries the moment it was made, and a memory carries when it was first written.**
    `updated` and, on a new memory or project, `created` are stamped to the second in the
    writer's local time with its offset, so the writes of a day can be put in order and so can two
    machines in different zones. Files written before keep their day alone; nothing is rewritten,
    and no `created` is made up. Details in [specs/store.md](specs/store.md#memories).
42. **A pending list is written on top of the version it was read from.** A load hands back
    `pending_version`, and `mnemo_write_pending` refuses a list that changed since, so two chats
    on one project cannot delete each other's items without a word. `base` is optional, so a
    caller that does not send it writes as before. Details in
    [specs/mcp.md](specs/mcp.md#mnemo_write_pending).
