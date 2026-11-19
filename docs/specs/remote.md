# Server and connection

How one machine's mnemo becomes reachable from others: the server, its HTTP interface, the
invitations and credentials that decide who may use it, the SSH tunnel and the relay a connected
client runs.

## Roles

| Role | Runs | Uses |
|---|---|---|
| Local | `mnemo serve` over stdio, one per chat | this machine's files |
| Server | a service running `mnemo serve --http`, and `mnemo serve` over stdio for its own chats | its own files |
| Connected client | `mnemo serve` over stdio as a relay, and the tunnel keeper | the server's files, through the tunnel |

A machine is a connected client when its config has a remote with `connected = true`. It is a server
when its config has a `[server]` section. A server machine never connects.

## Server

### `mnemo server setup`

1. **It refuses on Windows**, and says that `mnemo serve --http` can still be run by hand.
2. **When a server is already set up**, it says so and whether the service is running, and points
   to `mnemo server invite` for a code for another machine.
3. **The machine label** must resolve.
4. **The port** is 7433, or `--port`. It must be free on 127.0.0.1.
5. It writes `[server]`, which holds only the port, to the config. The server has no token of its
   own: who may use it is decided by the credentials under
   [Invitations and credentials](#invitations-and-credentials).
6. It installs and starts the service for the platform, as described below.
7. **It waits up to 10 seconds for the server to answer.** It asks `GET /v1/health` with no
   credential, and the server is up when the answer is `401` with
   `WWW-Authenticate: Bearer realm="mnemo"`: that is mnemo refusing a request, which only a running
   mnemo server does. No credential exists yet on a new server, and none is made just to be checked
   with. Something else on the port was already refused by step 4.
8. It makes the first invitation and prints its code once, with the next step for the other
   machine: `mnemo connect --pair`, pasting the code when it asks. When the server did not answer,
   no invitation is made — a machine would spend it on something that is not there — and the error
   says to run `mnemo server invite` once it answers.

### Linux

- **The unit file** is `$XDG_CONFIG_HOME/systemd/user/mnemo.service`, else
  `~/.config/systemd/user/mnemo.service`:

  ```
  [Unit]
  Description=mnemo server
  After=network.target

  [Service]
  ExecStart=<absolute path to mnemo> serve --http
  Restart=on-failure
  RestartSec=2

  [Install]
  WantedBy=default.target
  ```

- **Setup** runs `systemctl --user daemon-reload`, then `systemctl --user enable --now mnemo.service`.
- **Lingering:** `loginctl show-user <user> --property=Linger` must say `Linger=yes`. When it does
  not, setup still installs, and it warns that the server stops when the user logs out, printing
  `sudo loginctl enable-linger <user>`. mnemo never runs sudo on Linux.
- **No user systemd:** when `systemctl --user` has no bus to talk to, setup stops and explains why.
- **Restart:** `systemctl --user restart mnemo.service`.
- **Remove:** `systemctl --user disable --now mnemo.service`, delete the unit, then
  `systemctl --user daemon-reload`.

### macOS

- **The plist** is `/Library/LaunchDaemons/io.github.alexparco.mnemo.plist`. It sets:
  - `Label`: `io.github.alexparco.mnemo`;
  - `UserName`: the user;
  - `ProgramArguments`: the absolute path to mnemo, `serve`, `--http`;
  - `EnvironmentVariables`: `HOME` set to the user's home, and a `PATH` of
    `/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin`, so git is found;
  - `RunAtLoad` and `KeepAlive` set to true;
  - `StandardOutPath` and `StandardErrorPath` set to `<state>/logs/server.log`.
- **Setup** writes the plist to a temporary file, then runs
  `sudo install -m 644 -o root -g wheel <tmp> <plist>` and `sudo launchctl bootstrap system <plist>`.
  sudo asks for the password in the terminal.
- **A LaunchAgent is not used.** It only runs while the user is logged in.
- **Restart:** `sudo launchctl kickstart -k system/io.github.alexparco.mnemo`.
- **Remove:** `sudo launchctl bootout system/io.github.alexparco.mnemo`, then delete the plist.

### Other server commands

- **`mnemo server invite`** makes one invitation and prints its code once, with the same next step
  as setup. One per machine to pair: a code is used once.
- **`mnemo server clients`** lists every paired machine and when it paired, and how many
  invitations are still unused and until when the last one is valid. With none it says so and
  points to `mnemo server invite`. It never prints a credential or an invitation: only their
  hashes are stored, so there is nothing to print.
- **`mnemo server revoke <machine>`** deletes that machine's credential. Its next request gets the
  `401` below. A label nobody paired with is an error that lists the labels that did. The service
  is not restarted: the server reads the credentials on every request.
- **There is no `rotate` and no `revoke --all`.** Every machine has its own credential, so a lost
  laptop is one `revoke`, and the others keep working. Cutting everybody off is one `revoke` per
  machine that `clients` lists, which says plainly which machines are being cut off. An invitation
  that got out cannot be revoked; it is used once and expires within the hour, and the machine that
  used it appears in `clients`, from where it can be revoked.
- **`mnemo server restart`** restarts the service. Credentials are files, so nothing about them
  changes.
- **`mnemo server remove`** stops and removes the service, deletes the `[server]` section, and
  deletes `<state>/server/access.json`: every credential and every invitation. A server set up again later
  starts with no paired machines. The store and the mailbox stay.

### The service's environment

- The service does not have the user's shell environment. Its settings come from the config file.
- **Pushing to the hub** from the server needs git's SSH authentication to work without a
  terminal: a key without a passphrase, or an agent the service can reach. Setup checks this by
  running `git ls-remote origin` as the service would, and warns when it fails.

### `mnemo serve --http`

- Reads the port from `[server]`, and refuses to start without it. The credentials are read from
  `<state>/server/` on every request, not at start.
- Listens on `127.0.0.1:<port>` only. There is no option to listen anywhere else. Another machine
  reaches it through SSH.
- Logs to stderr: one line at start with the version, the address, the store and the mailbox, and
  one line per failed request.
- Exits cleanly on SIGINT and SIGTERM.

## HTTP interface

Every request but `POST /v1/pair` needs `Authorization: Bearer <credential>`, the credential this
client machine was given when it paired. The check runs before the body is read, so an
unauthenticated request cannot touch the store or make the server buffer a body.

| Method and path | Purpose |
|---|---|
| `POST /v1/pair` | trade an invitation for a credential; the one request without a credential |
| `POST /mcp` | MCP over Streamable HTTP, stateless, with JSON responses |
| `GET /v1/health` | version check, used by connect, the relay and the tunnel keeper |
| `GET /v1/store/head` | the store's current commit, for the save reminder |
| `POST /v1/mailbox/heartbeat` | claim or renew a name for a remote instance |
| `POST /v1/mailbox/release` | give a name back |
| `GET /v1/mailbox/holder?address=` | whether an address is held, for `mnemo run` |
| `GET /v1/mailbox/unread?address=&after=` | what is waiting, for `mnemo watch` |

- **Credential check:** the server reads `<state>/server/access.json` on every request — no
  credential is held in memory, so a `revoke` applies to the next request — and compares the
  SHA-256 of the presented credential with every stored hash in constant time, without stopping at
  a match. Neither the credential's length nor its content leaks through timing. A file that cannot
  be read is a `500`, never an open door.
- **The machine comes from the credential.** A request is the machine its credential was issued
  to:
  - `X-Mnemo-Machine`, when present, must be that machine, else `403` with
    `this credential was issued to laptop1, and this request says it comes from laptop2. A
    credential belongs to one machine: if this machine's label changed, pair it again with mnemo
    server invite on the server and mnemo connect --pair here.`
  - A heartbeat's `machine` must be that machine, else the same `403`.
  - A release gives back only a name on that machine, whatever instance it names.
  - The address asked about by `holder` and `unread` must be on that machine, else `403`: a client
    looks at its own post, and a machine's post is that machine's to read.
- **Errors:** no credential or an unknown one gives `401` with `WWW-Authenticate: Bearer
  realm="mnemo"` and `this server does not know that credential: it was never issued, or it was
  revoked. Run mnemo server invite on the server, and mnemo connect --pair on this machine.` An
  unknown path gives `404`. A wrong method gives `405` with `Allow`. A body over 4 MiB gives `413`.
  Invalid JSON or parameters give `400`. Bodies are JSON: `{"error": "<message>"}`.
- **DNS rebinding:** the SDK's localhost protection stays on. The credentials cover the rest: a
  browser page aimed at 127.0.0.1 has none.
- **`api` stays 1.** Nothing has been released with another shape of this interface, so the first
  release defines api 1 as it is described here, `/v1/pair` and `/v1/store/head` included.

### `POST /mcp`

- **A name another instance holds is refused here too.** On every request with `X-Mnemo-Agent`, the
  server asks its mailbox whether another live instance holds that address. When one does, the
  request is answered as a stdio chat whose claim was refused: the mailbox tools other than
  `mailbox_peers` refuse with the sentence the claim was refused with, and the identity line carries
  it as a warning. The claim a relay makes is its heartbeat, which a request does not carry, and
  without this a relay whose heartbeat got a `409` could still read the post of the chat that has the
  name, marking it read where that chat never sees it.
- The handler runs in stateless mode with JSON responses. There is no `Mcp-Session-Id`, so a server
  restart does not break a connected chat. That also follows the protocol's move toward sessionless
  operation. `GET` and `DELETE` give `405`.
- **Headers:**
  - `X-Mnemo-Machine` is required, and a missing one gives `400`.
  - `X-Mnemo-Tool` is required.
  - `X-Mnemo-Agent` is optional.
  - `X-Mnemo-Instance` is required whenever `X-Mnemo-Agent` is present.
- mnemo never sends requests from server to client, so stateless mode loses nothing it uses.
- **A cancelled `mailbox_wait`** may run on the server until its own timeout, at most 55 seconds.
  That is accepted.

### `GET /v1/health`

`200 {"version": "0.5.0", "api": 1, "machine": "vps"}`

- `api` is an integer. It changes only when this interface or the relay changes in a way the other
  side cannot handle.
- **A client refuses to work with a server whose `api` differs.** The error names both versions and
  says to run `mnemo update` on the older machine.

### `POST /v1/mailbox/heartbeat`

Request: `{"agent": "chat-a", "machine": "laptop1", "tool": "claude", "instance": "<16 hex>", "pid": 51234}`.

- `200 {"address": "chat-a@laptop1", "lease_seconds": 45}` when the name is claimed or renewed.
- `409 {"error": "<message>", "holder": {"tool": "claude", "since": "…"}}` when another live
  instance holds the name.

### `POST /v1/mailbox/release`

Request: `{"instance": "<16 hex>"}`. Returns `204`, even when that instance held nothing.

Only a name on the machine the credential was issued to is given back. An instance is not a secret
— it travels in every request its machine makes — so another machine's credential naming it frees
nothing, and is answered with the same `204` as an instance that held nothing.

### `GET /v1/mailbox/holder`

Returns `200 {"held": false}`, or `200 {"held": true, "tool": "claude", "since": "…"}`.

`mnemo run` on a connected machine refuses with the holder described the way a local refusal
describes it: the tool and when it opened, and nothing about where. The address it asks about is
`<name>@<this machine>`, so the chat holding it is on the machine the person is typing at.

### `GET /v1/mailbox/unread`

Returns `200 {"last_seq": 57, "messages": [ … ]}`, the result of `peek` in
[mailbox.md](mailbox.md#peekaddress-after). It records nobody and marks nothing read.

### `GET /v1/store/head`

Returns `200 {"head": "<40 hex>"}`, the commit the store's `HEAD` points at, read from the files in
`.git` without running git, the same way the save reminder reads a local store. `{"head": ""}` when
the store is not a repository yet. It is what lets the reminder on a connected machine see a save
made through the server ([integrations.md](integrations.md#mnemo-hook-suggest-save)).

### `POST /v1/pair`

Request: `{"invitation": "<secret>", "machine": "laptop1", "api": 1}`. No `Authorization`: the
invitation is what this request presents. Checked in this order, and the invitation is untouched by
every refusal but the last three, which are about the invitation itself:

1. A body that is not this JSON, or an empty invitation, is `400`.
2. **`api` must be the server's**, else `409` with the update message, so a client that cannot
   work with this server does not spend its invitation finding out.
3. **`machine` must be a label as mnemo normalises one**, non-empty, else `400`.
4. **`machine` must not be the server's own label**, else `409`: every address would collide.
5. Under the lock, the SHA-256 of the invitation is compared in constant time with every stored
   invitation's hash.
   - No match: `403` `that pairing code is not one this server issued, or it expired more than a
     day ago. Run mnemo server invite on the server for a new one.`
   - Expired: `403` `that pairing code expired at <time>. Run mnemo server invite on the server
     for a new one.`
   - Used: `403` `that pairing code was already used, by <machine> at <time>. A code pairs one
     machine once: run mnemo server invite on the server for a new one.`
6. Still under the lock: the invitation is marked used, by that machine, and a credential is made
   for the machine — replacing the one it had, if any — and both are written in one atomic replace
   of the file. The credential is returned once:
   `200 {"credential": "<secret>", "machine": "vps", "replaced": false}`. `machine` is the server's
   label; `replaced` says whether that client label already had a credential, which no longer works.

## Invitations and credentials

A server has no shared token. Each client machine has a credential of its own, which it gets by
trading a one-time invitation for it.

- **An invitation** is 32 random bytes from the operating system's secure source, base64url without
  padding. `mnemo server setup` makes the first, and `mnemo server invite` one more each time. It is
  valid for **one hour** and for **one use**.
- **A credential** is 32 more random bytes, made by the server when an invitation is used, bound to
  the machine label that used it. One per label: pairing a label again replaces its credential, and
  the old one stops working at once.
- **Neither is stored by the server.** It keeps the SHA-256 of each, in hex. Both are 32 random
  bytes, so a plain hash is enough: there is nothing to guess that a slow hash would protect.
- **The file** is `<state>/server/access.json`, mode `0600`, in a directory of mode `0700`:

  ```json
  {
    "invitations": [
      {"hash": "<64 hex>", "created": "…", "expires": "…", "used": "…", "used_by": "laptop1"}
    ],
    "clients": [
      {"machine": "laptop1", "hash": "<64 hex>", "paired": "…"}
    ]
  }
  ```

  `used` and `used_by` are absent until the invitation is used. It is written atomically — a
  temporary file and a rename — under the lock `<state>/locks/` keeps for `<state>/server/`, so two
  machines using one invitation at the same moment get one credential between them. Reads take no
  lock.
- **An invitation is remembered for a day after it expires**, used or not, so a late or reused code
  is told which of the two it is. After that it is dropped at the next write, and the code reads as
  one this server never issued.
- **On the client** the credential is the remote's `token` in the config file, mode `0600`, and
  nowhere else.

### Pairing code

- **Format:** `mnemo2_` followed by base64url, without padding, of
  `{"machine": "vps", "port": 7433, "invitation": "<secret>"}`. Each code is one invitation.
- **The prefix names the format.** A code with another `mnemo<N>_` prefix is refused with
  `that pairing code is from another version of mnemo (mnemo1_). Run mnemo update on both machines,
  then mnemo server invite on the server for a new code.` Anything else is not a code.
- **It is a secret for an hour**, so it is printed once, by `setup` and by `invite`, and never
  logged or stored. It is never taken as a command-line argument: an argument lands in the shell's
  history and in every process listing on the machine.

## Connecting

### `mnemo connect`

`mnemo connect [--pair] [--ssh <target>] [--yes]`. It takes no arguments: a code given as one is
refused with a usage status and a sentence that does not repeat it, and nothing is saved.

- **With a saved remote and no `--pair`**, it reopens what was saved: it writes it with
  `connected = true` and `--ssh`'s target when one is given — the keeper reads which connection to
  keep from the file, so it is written first — stops any keeper already running (it reads the config
  only between ssh runs, so it would go on forwarding the old target and the check would pass
  through it), starts the keeper, checks health with the saved credential and prints the line in
  step 8. When the check fails the file is put back as it was and the keeper is stopped. A `401`
  says the credential was revoked and to pair again, in the person's words
  ([Terminal commands in connected mode](#terminal-commands-in-connected-mode)).
- **With nothing saved, or with `--pair`**, it pairs:

1. **Read the code from stdin.** When stdin is a terminal it asks
   `Pairing code from mnemo server setup or mnemo server invite:`; otherwise it reads the first line,
   so `mnemo connect --pair < code.txt` works. An empty answer is a usage error that says where a
   code comes from. An invalid code is an error, and nothing is saved.
2. **The client's machine label must differ** from the server's.
3. **A saved remote for another server** is replaced only after a yes, or with `--yes`. The answer
   is the next line of stdin; anything but `yes` stops with `nothing was changed; this machine still
   uses <server>`, and the config file is left byte for byte as it was.
4. **The SSH target** comes from `--ssh <target>`, else a prompt:
   `SSH connection to vps (user@host, or an alias from ~/.ssh/config):`. Without a terminal and
   without `--ssh`, it is an error. The answer is the next line of stdin, after the code (and the
   yes of step 3), so both can come down one pipe; a trailing CRLF is not part of it.
5. **The local port** is the server's port, from the code, when that port is free on 127.0.0.1,
   else a free port chosen by the operating system.
6. **Open the forward itself**, then, for up to 15 seconds, wait until a mnemo server answers
   through it — `GET /v1/health` without a credential answered `401` with
   `WWW-Authenticate: Bearer realm="mnemo"`, the same rule `server setup` uses — and only then send
   `POST /v1/pair`. ssh accepts on its end of a forward before it knows the far end is there and
   closes the connection when it is not, after the request was written, so a code sent earlier
   would read as one that may have been spent though no server saw it. A far end that never
   answers as mnemo gets no code: the wait ends with what it answered, and the code was not used.
   Only a request that never reached anything is sent again, so the invitation is spent at most
   once.
   - **Not through the keeper.** The keeper is another process and learns which connection to keep
     from the config file, so pairing through it would mean writing the connection before the
     server has said yes and taking it back out when it says no, which leaves a config file on a
     machine that had none. `connect` runs ssh itself, with the keeper's own command line, keeps
     what ssh writes in memory, and stops it when it is done.
   - **Until the server has paired this machine nothing changes:** no config file is created, an
     existing one is left byte for byte as it was, and a keeper already running — the connection
     this machine has — is left running.
   - When SSH exits, it stops at once, shows the last lines of SSH's error output, and saves
     nothing. Nothing starts that ssh again, so there is nothing to wait for.
   - A refusal from the server stops at once with the server's sentence, and nothing is saved.
   - An answer that was lost after the request was sent is not sent again. It says the code may
     have been spent, and to ask for a new one if it is refused next time — never that the code was
     not used.
7. **Check health with the new credential**, through the same forward, which also checks `api`.
   The forward is then stopped, so the keeper's ssh finds the port free. If the check failed, the
   credential is saved anyway with `connected = false` — the invitation is spent, and the
   credential is the only proof of it — any running keeper is stopped, and the error says
   `mnemo connect` tries again without a new code.
8. **Save the remote** with the credential and `connected = true`, stop any keeper already running
   (it reads the config only between ssh runs, so it would go on forwarding the old connection),
   start the keeper for this one, and print the lines below. A keeper that does not stop is said
   as what it is: the pairing happened and the credential is saved, the keeper's process id to end
   by hand, and `mnemo connect` to run after that.
   `Paired with vps as laptop1.` — followed, when `replaced` was true, by
   `vps already had a credential for laptop1; the old one no longer works.` — and
   `Connected to vps through user@vps. Chats opened from now on use it; restart open chats to
   switch them.`

**Ctrl-C** while `connect` waits on the tunnel stops it at once, not at the end of the 15 seconds:
`interrupted before …`, with what that left — nothing saved, and, during the pairing, the code not
used, since only a request that never left is waiting to be sent again.

### `mnemo disconnect`

- Sets `connected = false` and stops the keeper.
- Prints: `Local mode. Chats opened from now on use this machine's files; restart open chats to
  switch them.`
- The saved remote is kept, so `mnemo connect` without `--pair` returns to it.

### Local files while connected

- This machine's store and mailbox are left untouched while connected, and are used again after
  `disconnect`. Nothing is ever merged into the server.
- Memory from before connecting is shared through the git hub, as always.

## Tunnel keeper

`mnemo tunnel` is a hidden command that runs in the background and keeps the SSH forward open.

- **One per machine.** It holds an operating-system lock on `<state>/tunnel/keeper.lock`. A second
  keeper exits at once, successfully. It writes its process id to `<state>/tunnel/keeper.pid`.
- **Detached** from the terminal that started it. On Unix it gets a new session with its standard
  streams on the null device. On Windows it is started as a detached process in a new process group.
- **The loop:**
  1. Read the config. With no remote, or `connected = false`, exit.
  2. Run:

     ```
     ssh -N -o BatchMode=yes -o ExitOnForwardFailure=yes -o ServerAliveInterval=15
         -o ServerAliveCountMax=3 -L 127.0.0.1:<local_port>:127.0.0.1:<server_port> <ssh target>
     ```

  3. When SSH exits, wait and start again. The waits grow as 1, 2, 4, 8, 16 and 30 seconds, and
     stay at 30. A run that lasted at least 60 seconds resets them.
- **`BatchMode=yes`** means SSH never prompts. Key-based authentication is required, as the command
  reference says.
- **SSH** is the `ssh` on the PATH, or `ssh.exe` on Windows, which ships with the OpenSSH client.
  When it is missing, `connect` says so.
- **Logs** go to `<state>/logs/tunnel.log`. When the file passes 1 MiB it is renamed to
  `tunnel.log.1`, replacing any earlier one.
- **Stopping:** `disconnect` sets `connected = false` and sends the keeper a termination signal; the
  keeper stops SSH before exiting. Windows has no such signal, so there the keeper and the SSH it
  started are ended together (`taskkill /T /F`), and the keeper alone when that cannot run. It waits
  up to 10 seconds, longer than the 5 seconds the keeper gives SSH to exit.

### Bringing the tunnel up on demand

Every part that needs the server first checks `/v1/health` with a 2-second timeout. That covers
`serve`, `watch`, `run`, `peers`, `send`, `reply` and `read`. When the check fails, it starts the
keeper and checks again every 250 ms for up to 10 seconds. After a reboot, opening a chat is enough
to bring the connection back.

That check only asks whether something answers through the forward with the credential. Whether the
server speaks this binary's `api` is asked straight after, by the command or by the relay when it
opens a session, because a tunnel cannot cause that disagreement and the person has to be told to
update rather than to reconnect.

Any answer other than `200` means the tunnel is up, so the check stops there rather than starting
the keeper. A `401` is said as `the server on vps does not accept this machine's credential (it was
revoked, or this label was paired again). Run mnemo server invite on vps, then mnemo connect --pair
on this machine.`: no amount of reconnecting fixes a credential.

When each part does it:

| Part | When | When the server still cannot be reached |
|---|---|---|
| `serve` | before the handshake is answered, so the heartbeat that claims the name gets through | the chat opens anyway, the reason goes to stderr, and every call refuses as below |
| `run` | before it checks the holder | it stops, and the chat is not opened |
| `peers`, `send`, `reply`, `read` | before anything else, including the claim | it stops with the reason |
| `watch` | at its first look, and after a look that failed | the error is said once, and it keeps looking |
| `hook suggest-save` | never | it says nothing about post, and takes the store's HEAD as unchanged |

- **`serve` opens anyway** because a chat that failed to start says nothing to the agent, and the
  agent is the one that has to tell the user. Waiting before the handshake costs up to 10 seconds,
  which is inside the time the tools give a server to start.
- **The hook never brings the tunnel up.** It runs before somebody's edit and must never hold it for
  ten seconds. It asks `/v1/mailbox/unread` and `/v1/store/head` once each, at the same time, within
  one 2-second budget, and a failure is silence; the chat's own relay and its watcher are what bring
  the tunnel back.
- **After a failure, the tunnel is prodded at most once every 10 seconds**, by the relay and by the
  watcher alike: a run of failures is one outage, and every keeper but the first finds the lock
  taken anyway.

## Relay

In a connected client, the `mnemo serve` that a tool starts is a relay.

- **It answers locally** everything that does not touch data: `initialize`, the instructions, the
  tool list and the prompts. They are the same definitions as the server's, because the
  client refuses to work with a server whose `api` differs.
- **It asks the `api` number when it opens a session** with the server, before the first call is
  forwarded, and again whenever a session is made after a failure. A server on another number is
  refused with the update message, and the call is never sent.
- **It forwards every tool call** to the server's `/mcp` through an MCP client session, and returns
  the server's result unchanged, including errors and structured content.
- **Headers** on every forwarded request: the credential, `X-Mnemo-Machine`, `X-Mnemo-Tool`,
  `X-Mnemo-Instance`, and `X-Mnemo-Agent` when `MNEMO_AGENT` is set.
- **The tool** is `MNEMO_TOOL`, which every entry `mnemo mcp add` writes sets. A chat started by hand
  without it says `unknown`: the server requires a tool on every request, and the label the client
  gave itself in the handshake is shown and never recorded, while a header is recorded. `unknown`
  is no group, so no group address reaches it, and the table shows the same word for an address
  with no tool.
- **The client session** uses the Streamable HTTP client transport with its standalone event stream
  disabled. When a call fails at the transport level, the session is dropped and a new one is made
  on the next call.
- **Heartbeat:** when `MNEMO_AGENT` is set, the relay sends a heartbeat at start, before the
  handshake is answered, and every 15 seconds. A `409` does not stop the chat: losing the mailbox is
  not losing the memory. The server is what says so to the agent, because it is the server that
  writes the identity line: it refuses mailbox calls for a name another instance holds and warns in
  the identity line, as described under [`POST /mcp`](#post-mcp).
- **Exit:** when stdin closes, it stops the heartbeat and waits for one already on its way, then
  sends a release with a 1-second timeout and exits. In the other order a heartbeat still in flight
  would claim the name again after the release, for a lease nobody renews.
- **It never falls back to local files.** A client that silently wrote to its own mailbox would
  split the conversation without anyone noticing.

### When the server cannot be reached

A tool call that cannot reach the server returns a refusal. The wording depends on whether the
request was sent, and a request counts as sent once it was written whole: before that the server
cannot have acted on it. A look — a `GET`: health, holder, unread, head — changes nothing on the
server, so its failure is always "not sent", written or not: nothing was done either way, and a
health check that timed out is one the caller simply makes again.

- **Not sent**, because the connection failed or the request was not written whole:
  `mnemo cannot reach the server on <machine> (<reason>). Nothing was done, here or there. The tunnel
  is being restarted; try again in a moment. If it keeps failing, tell the user to run mnemo connect.`
- **Sent, with no answer**, because of a timeout or a cut connection after it was written whole:
  `The connection to the server on <machine> dropped while it was handling this call (<reason>). It may
  or may not have taken effect. Check with mnemo_status or mailbox_peers before trying again.`
- **Refused**, because the server answered `401` — this machine's credential was revoked, or the
  label was paired again from somewhere else — or `403`, the credential being another machine's:
  `The server on <machine> does not accept this machine's credential (it was revoked, or this label
  was paired again). Nothing was done. Tell the user to run mnemo server invite on <machine>, then
  mnemo connect --pair on this machine.`, or for a `403` the server's own sentence. The tunnel is
  fine, so nothing is restarted; reconnecting cannot fix a credential.

These are the agent's wording, and the relay is the only place they are said that way. The client
builds each with the person's wording beside it, from the same sentence, and a terminal prints the
person's: see [Terminal commands in connected mode](#terminal-commands-in-connected-mode).

Each failure also triggers the on-demand tunnel check, at most once every 10 seconds. It runs in the
background: the refusal is the answer the agent needs now, and "the tunnel is being restarted" is
true from the moment it is said.

## Terminal commands in connected mode

`mnemo peers`, `send`, `reply` and `read` use the same relay client. They set the tool to
`terminal`, the agent to `--name` and the instance to the command's own. They call the mailbox tools
and render the structured content for a person. Their output is in [../cli.md](../cli.md).

- **They reach the server first**, as above, and stop with the reason when it cannot be reached.
  Nothing is ever done in this machine's own mailbox instead.
- **`send`, `reply` and `read` hold the name** for as long as they run, with one heartbeat, and give
  it back with a release when they finish, including when they fail — the same rule as in local
  mode, kept by the server. A `409` stops the command with the server's sentence. A heartbeat whose
  answer was lost stops the command too, and is still followed by a release: it may have claimed the
  name, and the server gives back only what this instance holds. `peers` claims nothing.
- **A refusal is the server's own sentence**, with the tool names in it turned into the commands a
  person can type, and the exit status of a refusal. `mnemo_list_projects` is left as it is: in local
  mode it becomes `ls <store>/projects`, which on a connected machine would point at the wrong files.
- **The connection's own refusals speak to the person.** The client writes them for the agent the
  relay hands them to — "tell the user to run …" — and in a terminal the person is the user. Every
  surface that prints one into a terminal — `connect`, `run`, `peers`, `send`, `reply` and `read` —
  prints the person's wording, chosen on the way out the same way the tool names are turned into
  commands:
  - a credential not accepted: `The server on <machine> does not accept this machine's credential
    (it was revoked, or this label was paired again). Nothing was done. Run mnemo server invite on
    <machine>, then mnemo connect --pair on this machine.` A `403` is the server's own sentence,
    which already speaks to the person.
  - a request not sent: `mnemo cannot reach the server on <machine> (<reason>). Nothing was done,
    here or there. Try again in a moment: the next command brings the tunnel back up. If it keeps
    failing, run mnemo connect.` Nothing in a terminal restarts the tunnel when a call fails, so it
    does not say one is being restarted; every command brings the tunnel up before it asks anything.
  - a request sent with no answer: `The connection to the server on <machine> dropped while it was
    handling this call (<reason>). It may or may not have taken effect. Check with mnemo peers
    before running it again: a message that arrived is counted under its recipient's UNREAD until it
    is read.` The person has neither `mnemo_status` nor `mailbox_peers`, and doing it again blind
    could send a message twice.
  - `connect`'s own failure to bring a tunnel up gives only the reason a request was not sent: the
    person is the one who ran `connect`, and nothing is restarting the tunnel.
  The tunnel keeper's on-demand `401` sentence, under
  [Bringing the tunnel up on demand](#bringing-the-tunnel-up-on-demand), is already the person's.
- **The first line of `peers`** names the server and the SSH connection:
  `mailbox on vps (connected through me@vps)`.
- **The watcher and the hook** read `/v1/mailbox/unread` rather than calling a tool: they only look,
  and a look records nobody.

## Security summary

- A client's credential lives only in its config file, with mode `0600`. The server keeps only
  hashes of credentials and invitations. An invitation lives in the pairing code, for one hour and
  one use. None of them is ever in a tool's config, in a process's arguments, in a unit file, in a
  log, or in `mnemo config`'s output.
- The server listens on loopback only, and the port is reached through SSH.
- Each machine has its own credential, so one machine is cut off with `mnemo server revoke` and the
  rest keep working.
- **The machine is the credential's**: a request that names another machine is refused. Whoever
  holds a machine's credential is that machine, and the user. The agent named in a header is
  trusted, and is identification, not authorisation.
- Authorising an agent to act on a message is the user's decision, in the project's rules file.
