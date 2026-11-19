# Sync

How the store travels between machines through a git hub, and how a push is kept from publishing
a secret. This is the same in local and server mode. On a server, it runs against the server's
store.

Merging two memories is reading, not pattern matching, so resolving a conflict stays with the
agent. The git mechanics do not.

## Pull

`mnemo_sync`, under the store lock.

1. **No `origin`:** the result says the store has no remote and there is nothing to sync with.
   It is not an error.
2. **Not settled** (see [Settled](#settled)): the result lists the conflicted files with their
   content. With a rebase in progress it says to finish the rebase first; with files left
   conflicted and no rebase, it says to resolve them before syncing again.
3. **No tracking branch:** nothing is rebased, because guessing a branch could merge two
   unrelated memories. It runs `git fetch -q origin`, bounded like every call to the hub, to learn
   whether the first push really sets tracking up:
   - The fetch fails: `Could not reach the hub:` with git's output.
   - `origin/<branch, or main>` exists: the hub already has memory this store has never merged —
     the store saved before it ever took the hub's history on, so a sync has nothing to rebase
     onto and a push is rejected. The result says so, names the hub, and gives bootstrap's ways to
     reconcile by hand: move this store aside and clone the hub, or push this one over the hub if
     it is the copy to keep. Promising the first push here sent agents round sync and push for
     ever.
   - Otherwise the hub is empty: the result says the remote is wired but the branch tracks nothing
     yet, and that the first push sets it up.
4. Otherwise it runs `git pull --rebase --autostash`.
   - The conflicted files come from `git diff --name-only --diff-filter=U`, each returned with its
     content, conflict markers included. A file that is a symbolic link, or that has a directory
     on its way resolving outside the store, is returned marked as a link and its content is not
     read: git tracks symlinks, so one can arrive from the hub pointing at any file on the
     machine, and reading it would copy that file into the agent's transcript.
   - Success with no conflicts: the result says it pulled, with git's stdout or
     `Already up to date.`.
   - Conflicts with no rebase in progress: the rebase went through and the uncommitted changes
     `--autostash` set aside collided with it when they were put back. Git exits 0 and says to
     run `git stash pop`; the result says instead that the hub's work came in, that this
     machine's uncommitted changes collided with it, and that no rebase is in progress: once the
     files are resolved, the merge is left as uncommitted changes and nothing needs continuing.
     Git keeps its copy of those changes in the stash; mnemo leaves it there.
   - Anything else: the result carries the conflicts, whether a rebase is in progress, and git's
     stderr, else its stdout, else `The pull did not complete.`.

## Settled

The store is **settled** when no rebase is in progress and `git diff --name-only
--diff-filter=U` lists nothing. A store that is not settled has files with conflict markers in
them, so:

- The tools that return memory refuse, because what they read would be half a merge.
- Every write and `mnemo_commit` refuse, because `git add -A` would commit the markers and,
  mid-rebase, a commit is folded into the rebase and lost if it is aborted.
- Each refusal says the way out: with a rebase, `mnemo_sync`, `mnemo_resolve_conflict` for each
  file, then `mnemo_rebase` `continue`; with no rebase, `mnemo_sync` and `mnemo_resolve_conflict`
  alone, and that there is nothing to continue.

Syncing, resolving and rebasing are exempt: they are the way out.

## Resolve one conflicted file

`mnemo_resolve_conflict(file, content)`, under the store lock.

- The path is relative to the store. After cleaning it must stay inside the store, or it is
  refused.
- The file must be one a sync left conflicted, and a file of its own: a symbolic link, or a
  directory on its way that resolves outside the store, is refused as a symbolic link, before the
  secret scan, because the write would follow it. Only the user can fix it, by hand.
- A merge refused for a secret it adds tells the user how to finish by hand: with a rebase in
  progress, edit the file and continue, or abort; with none, edit the file, stage it with
  `git add`, and commit.
- Content with any line starting with `<<<<<<<`, `=======` or `>>>>>>>` is refused, because a
  half-merged memory committed as resolved is worse than a conflict. The message says to merge
  both sides and send the finished file.
- The content is written with a trailing newline added when missing, then `git add -- <file>`.
- The result lists the files still conflicted.

## Continue or abort the rebase

`mnemo_rebase(action)`, with `continue` or `abort`, under the store lock.

- With no rebase in progress, the result says so and nothing runs.
- `continue` while files are still conflicted is refused, and the result names them.
- Otherwise it runs `git rebase --continue` or `git rebase --abort`.
  - Still rebasing with files conflicted: the continue stopped at the next commit that collides.
    The result names those files and says to resolve them and continue again. Git's own text is
    not passed on: it says to run `git rebase --skip`, which drops a saved commit, and it does
    not name the files.
  - No rebase left and files conflicted: the rebase finished and the uncommitted changes the pull
    set aside collided when they were put back. The result names the files and says there is no
    rebase left to continue.
  - Otherwise the result carries git's output, or `Rebase aborted; the store is as it was.` or
    `Rebase continued.`.

## Push

`mnemo_push(acknowledge?)`, under the store lock. Every refusal below is a normal result, not an
error.

1. **No `origin`:** refused as `no-remote`. The store lives only on this machine.
2. **Rebase in progress:** refused as `rebase-in-progress`.
3. **The base** is what the hub already has: the upstream branch when it resolves, else
   `origin/main` when it resolves, else git's empty tree
   `4b825dc642cb6eb9a060e54bf8d69288fbee4904`, so that a first push scans the whole history.
4. **No commits:** refused as `nothing-to-push`, saying the store has no commits yet.
5. **Nothing new:** when `git rev-list --count <base>..HEAD` is 0, refused as `nothing-to-push`,
   saying everything is already on the hub.
6. **The secret scan** runs on every commit that would be published, as
   [Reading the history](#reading-the-history) says. There is no path to the network that skips
   it.
   - With findings and no acknowledgement, the push is refused as `secrets`.
   - With findings and an acknowledgement that does not match, it is refused as
     `bad-acknowledgement`.
   - Either refusal carries the findings and the acknowledgement token.
7. **The push:** one command, chosen before it runs: `git push -q` when there is an upstream,
   else `git push -q -u origin <branch, or main>`.
   - Failure: the result says `git push failed:` with git's output. A first push (no upstream)
     that the hub rejects (`[rejected]`, a non-fast-forward or `fetch first`) is the store that
     never merged the hub's memory: the result gives the explanation of Pull step 3, with git's
     output after it.
   - Success: `Pushed <n> commit(s) to the hub.`.

### Acknowledgement token

The first 12 hex characters of the SHA-256 of the HEAD commit id, a newline, and the findings'
`rule|file|line` lines, sorted and joined by newlines. It changes when the commits or the findings
change. It is never stored.

## Secret scan

**Every commit is scanned, not the two ends.** A push sends the history, so a secret one commit
added and a later one deleted reaches the hub all the same, and a diff of the hub against HEAD
never shows it. Deleting the file and committing again does not make such a push go through.

**Only added lines are scanned.** With the hub's branch as the base, those are exactly what the
push would publish. Removed lines and context lines are already on the hub, and flagging them
would block every future push over an old leak.

**This is the second line, not the first.** The same rules run before a memory or a pending list is
written, as [store.md](store.md#rules-for-every-write) says, so a secret an agent was about to save
never reaches the disk. The scan here catches what that one cannot see: a file the user edited by
hand, and anything written before the rules existed.

### Rules

| Name | Pattern |
|---|---|
| private key block | `(?i)-----BEGIN [A-Z ]*PRIVATE KEY-----` |
| AWS access key id | `\bAKIA[0-9A-Z]{16}\b` |
| GitHub token | `(?i)\b(?:ghp\|gho\|ghu\|ghs\|ghr)_[A-Za-z0-9]{20,}\b` |
| GitHub fine-grained token | `(?i)\bgithub_pat_[A-Za-z0-9_]{20,}\b` |
| Slack token | `(?i)\bxox[baprs]-[A-Za-z0-9-]{8,}` |
| URL with embedded credentials | `(?i)\b[a-z][a-z0-9+.-]*://[^/:@\s]+:[^/@\s]+@` |
| credential assignment | `(?i)(?:\b\|_)(?:password\|passwd\|secret\|token\|api[-_]?key)(?:_[a-z0-9]+)*["'\s]*[:=]["'\s]*([A-Za-z0-9+/_.-]{12,})` |

- The credential assignment rule needs an unbroken token of at least 12 characters. A looser rule
  fires on ordinary notes such as `token: rotate every 15 minutes`, and a false positive blocks
  syncing memory.
- Its keyword may follow `_` and be followed by `_word`s, because `_` is a word character and
  credentials are mostly written as variables: `DB_PASSWORD=…`, `OPENAI_API_KEY=…`,
  `GITHUB_TOKEN=…`, `SECRET_KEY=…`. A `\b` alone misses every one of them.
- All patterns are valid for Go's RE2 engine as written. The `\|` in the table is a `|` in the
  pattern.

### Reading the history

The history is `git log -p --cc --root --format= --no-color --no-ext-diff --text <base>..HEAD`:
each commit's own change, one after another. `--cc` gives a merge commit the combined diff of
what it changed itself, which a plain `log -p` leaves out; `--root` shows the first commit
against nothing whatever `log.showRoot` says; `--text` reads a file marked `-diff` as text. A tree
as the base of the range, the first push's empty tree, excludes nothing. Its lines are read in
order:

1. A line starting with `diff ` opens a file, and what follows it is header.
2. In the header, `+++ b/<path>` sets the current file, and every other line is skipped.
3. `@@ -a[,b] +c[,d] @@` sets the current line number to `c` and ends the header. A combined
   diff's `@@@ -a,b -c,d +e,f @@@` does the same with `e`, and its lines open with one column of
   marks per parent — one fewer than the `@`s — instead of one.
4. After the header, `---` and `+++` are content, not headers: an added line whose text starts
   with `++` reads as `+++…`.
5. A line starting with `\` (`\ No newline at end of file`) is not a line of the file.
6. A line with `-` among its marks is not in the result, and changes nothing.
7. A line with `+` among its marks is scanned without its marks, and the line number advances.
8. Any other line is context, and the line number advances.

### Findings

Each finding has the rule name, the file, the line number in the file as the commit that added it
left it, and an excerpt. A rule that matches a line gives one finding for that line, however many
times it matches.

- **The excerpt never contains the secret.** Every match of every rule on the line is replaced,
  so a second key on the line, or the same key twice, does not show in clear beside the one
  being reported. Matches that overlap are replaced as one. Each is replaced by
  `[redacted <n> chars: <shown>]`. `<shown>` is the first three and last two characters with `…`
  between them when the match is longer than eight characters, else `…`. The excerpt is then
  trimmed and cut to 200 code points, and every finding on the line carries the same one.
- A finding travels through an agent transcript, so echoing the secret would be its own leak.

## Autopush

`store.autopush` changes nothing in the tools. `mnemo_status` reports it:

- on: `autopush: on — the user has opted into pushing without being asked each time`;
- off: `autopush: off — confirm with the user before calling mnemo_push`.

The skills and prompts read that line to decide whether to ask. The secret scan and the conflict
rule apply either way.
