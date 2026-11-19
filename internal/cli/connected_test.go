package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexParco/mnemo/internal/config"
	"github.com/AlexParco/mnemo/internal/remote"
)

// The connected half from the commands' side: a machine that ran `mnemo
// connect` works on the server's store and mailbox, through every command, and
// never on its own files.
//
// Everything here runs the built binary against a real server, also the built
// binary. The tunnel is the one thing that is not real — there is no ssh server
// — so the saved remote's local port is either the server's own port, which is
// what an open tunnel looks like from this end, or a free one with the ssh
// stand-in on the PATH, which is what a tunnel that has to be brought up looks
// like.

// connectedMachine is a client machine labelled label, connected to a server,
// reaching it on localPort. The ssh stand-in is first on the PATH, so whatever
// starts a keeper here never reaches a real ssh, and every keeper is stopped
// when the test ends.
func connectedMachine(t *testing.T, label string, server aServer, localPort int) (home string, env []string) {
	t.Helper()
	home, env = machine(t, false)
	onPath(t, env, fakeSSH(t, home))
	stopsTheKeeper(t, home)
	env = append(env, "MNEMO_MACHINE="+label)
	write(t, filepath.Join(home, "config", "mnemo", "config.toml"), fmt.Sprintf(
		"[[remotes]]\nmachine = \"vps\"\nssh = \"me@vps\"\nserver_port = %d\nlocal_port = %d\ntoken = %q\n"+
			"connected = true\n", server.port, localPort, server.pairedAs(t, label)))
	// A store of its own with a project the server does not have, so an answer
	// that came from here rather than from the server is told apart.
	store := filepath.Join(home, "store")
	write(t, filepath.Join(store, "projects", "only-here", "INDEX.md"),
		"---\nslug: only-here\nname: Only here\nstatus: active\nupdated: 2026-01-02\n---\n\nLocal.\n")
	return home, env
}

// holderOn asks a server's holder endpoint who has an address, with the
// credential of the machine the address is on: a machine looks at its own.
func holderOn(t *testing.T, server aServer, address string) string {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet,
		fmt.Sprintf("http://127.0.0.1:%d/v1/mailbox/holder?address=%s", server.port, address), nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+server.credentials[address[strings.LastIndex(address, "@")+1:]])
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var said strings.Builder
	if _, err := bufio.NewReader(response.Body).WriteTo(&said); err != nil {
		t.Fatal(err)
	}
	return said.String()
}

// A command whose claim reached the server and lost its answer may hold the name
// all the same, so it gives it back on the way out like any other: otherwise the
// name stays taken for the lease, and the chat opened next under it is refused.
func TestACommandWhoseClaimLostItsAnswerStillGivesTheNameBack(t *testing.T) {
	var released atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch r.URL.Path {
		case "/v1/mailbox/heartbeat":
			// Taken in, and the answer lost on the way back.
			connection, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				panic(err)
			}
			connection.Close()
		case "/v1/mailbox/release":
			released.Store(true)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	port, err := strconv.Atoi(server.URL[strings.LastIndex(server.URL, ":")+1:])
	if err != nil {
		t.Fatal(err)
	}
	caller := terminalCaller("laptop1", "alex")
	office := &serverOffice{link: &link{client: remote.New(
		config.Connection{Machine: "vps", LocalPort: port, Token: "t", Connected: true}, caller)}}

	ran := false
	err = office.holding(t.Context(), caller, func() error { ran = true; return nil })
	var noAnswer *remote.NoAnswer
	if !errors.As(err, &noAnswer) {
		t.Fatalf("a claim whose answer was lost gave %T: %v", err, err)
	}
	if ran {
		t.Error("the command ran without knowing it held the name")
	}
	if !released.Load() {
		t.Error("the name the claim may have taken was not given back")
	}
}

// A chat opened on a connected machine is answered from the server's files, and
// holds its name there while it is open.
func TestAConnectedChatIsAnsweredFromTheServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ssh stand-in is put on the PATH as ssh")
	}
	server := serverMachine(t)
	home, env := connectedMachine(t, "laptop1", server, server.port)

	session, said := serve(t, append(env, "MNEMO_AGENT=chat-a", "MNEMO_TOOL=claude"))

	// The handshake and the list are the relay's own, and they are the same tools.
	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) < 20 {
		t.Errorf("the relay offers %d tools", len(listed.Tools))
	}

	// The projects are the server's: its shop is there, this machine's own is not.
	projects := strings.Join(allText(invoke(t, session, "mnemo_list_projects", nil)), "\n")
	if !strings.Contains(projects, "shop") {
		t.Errorf("the server's project is not in the answer:\n%s\nstderr:\n%s", projects, said)
	}
	if strings.Contains(projects, "only-here") {
		t.Errorf("the answer came from this machine's own store:\n%s", projects)
	}

	// The name is held on the server, by this chat, from before the first call.
	if holder := holderOn(t, server, "chat-a@laptop1"); !strings.Contains(holder, `"held":true`) ||
		!strings.Contains(holder, `"tool":"claude"`) {
		t.Errorf("on the server the name is %s", holder)
	}

	// A message goes into the server's mailbox and nowhere else.
	sent := invoke(t, session, "mailbox_send", map[string]any{"to": "boss@vps", "body": "from laptop1"})
	if sent.IsError {
		t.Fatalf("sending: %s", strings.Join(allText(sent), "\n"))
	}
	if log := read(t, filepath.Join(server.home, "state", "mnemo", "mailbox", "messages.jsonl")); !strings.Contains(log,
		`"from":"chat-a@laptop1"`) {
		t.Errorf("the server's mailbox holds:\n%s", log)
	}
	if _, err := os.Stat(filepath.Join(home, "state", "mnemo", "mailbox")); err == nil {
		t.Error("a connected chat made a mailbox on its own machine")
	}

	// And when the chat closes, the name is given back at once rather than
	// when the lease runs out.
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(holderOn(t, server, "chat-a@laptop1"), `"held":false`) {
		time.Sleep(50 * time.Millisecond)
	}
	if holder := holderOn(t, server, "chat-a@laptop1"); !strings.Contains(holder, `"held":false`) {
		t.Errorf("after the chat closed the name is %s", holder)
	}
}

// Two machines, one server, and a conversation between them from a terminal: a
// message from laptop1 is read on laptop2, and the answer comes back.
func TestTheTerminalCommandsReachAnotherMachineThroughTheServer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ssh stand-in is put on the PATH as ssh")
	}
	server := serverMachine(t)
	laptop1, env1 := connectedMachine(t, "laptop1", server, server.port)
	_, env2 := connectedMachine(t, "laptop2", server, server.port)

	// laptop2's worker has been heard of, so the send is not a guess.
	if out, code := runMnemo(t, env2, "read", "--name", "worker"); code != 0 ||
		!strings.Contains(out, "no new messages for worker@laptop2") {
		t.Fatalf("an empty read on laptop2 exited %d:\n%s", code, out)
	}

	out, code := runMnemo(t, env1, "send", "worker@laptop2", "the parser is yours", "--name", "chat-a")
	if code != 0 {
		t.Fatalf("send exited %d:\n%s", code, out)
	}
	if !strings.Contains(out, "to worker@laptop2 as chat-a@laptop1") {
		t.Errorf("send says:\n%s", out)
	}
	id := idIn(t, out)

	out, code = runMnemo(t, env2, "read", "--name", "worker")
	if code != 0 || !strings.Contains(out, id+" · from chat-a@laptop1 (terminal)") ||
		!strings.Contains(out, "the parser is yours") {
		t.Fatalf("laptop2 read exited %d:\n%s", code, out)
	}

	out, code = runMnemo(t, env2, "reply", id, "done, tests pass", "--name", "worker")
	if code != 0 || !strings.Contains(out, "in reply to "+id+" to chat-a@laptop1 as worker@laptop2") {
		t.Fatalf("reply exited %d:\n%s", code, out)
	}

	out, code = runMnemo(t, env1, "read", "--name", "chat-a")
	if code != 0 || !strings.Contains(out, "from worker@laptop2") || !strings.Contains(out, "in reply to "+id) ||
		!strings.Contains(out, "done, tests pass") {
		t.Fatalf("the answer did not come back to laptop1 (%d):\n%s", code, out)
	}

	// peers says whose mailbox this is, and it is the server's.
	out, code = runMnemo(t, env1, "peers", "--name", "chat-a")
	if code != 0 || !strings.Contains(out, "mailbox on vps (connected through me@vps)") ||
		!strings.Contains(out, "worker@laptop2") {
		t.Errorf("peers exited %d:\n%s", code, out)
	}

	// None of it touched laptop1's own mailbox.
	if _, err := os.Stat(filepath.Join(laptop1, "state", "mnemo", "mailbox")); err == nil {
		t.Error("a connected terminal made a mailbox on its own machine")
	}
	// And every name was given back: a terminal command holds it only while it
	// runs.
	if holder := holderOn(t, server, "chat-a@laptop1"); !strings.Contains(holder, `"held":false`) {
		t.Errorf("after the commands the name is %s", holder)
	}
}

// The watcher on a connected machine announces what is waiting on the server.
func TestWatchOnAConnectedMachineAnnouncesTheServersPost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ssh stand-in is put on the PATH as ssh")
	}
	server := serverMachine(t)
	_, env := connectedMachine(t, "laptop1", server, server.port)

	// Sent on the server itself, to an address on laptop1.
	out, code := runMnemo(t, server.env, "send", "chat-a@laptop1", "the deploy is green", "--name", "boss")
	if code != 0 {
		t.Fatalf("sending on the server exited %d:\n%s", code, out)
	}
	id := idIn(t, out)

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, built(t), "watch", "--tool", "claude")
	command.Env = append(env, "MNEMO_AGENT=chat-a")
	said := &complaints{}
	command.Stderr = said
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		cancel()
		_ = command.Wait()
	}()

	lines := bufio.NewScanner(stdout)
	if !lines.Scan() {
		t.Fatalf("the watcher said nothing\nstderr:\n%s", said)
	}
	want := fmt.Sprintf("[mnemo] message %s from boss@vps: %q Read it with mailbox_read.", id, "the deploy is green")
	if lines.Text() != want {
		t.Errorf("the watcher said:\n%s\nwant:\n%s", lines.Text(), want)
	}
}

// `mnemo run` on a connected machine asks the server whether the name is free,
// because that is where the chat holding it claimed it.
func TestRunOnAConnectedMachineAsksTheServerWhoHoldsTheName(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake tool is a shell script")
	}
	server := serverMachine(t)
	home, env := connectedMachine(t, "laptop1", server, server.port)
	work := t.TempDir()
	env = append(env, "CODEX_HOME="+filepath.Join(work, "codex"))
	// Beside the ssh stand-in, which is already first on the PATH.
	fake := filepath.Join(home, "bin", "codex")
	write(t, fake, "#!/bin/sh\necho ran\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, code := runMnemo(t, env, "mcp", "add", "codex"); code != 0 {
		t.Fatalf("registering: %d\n%s", code, out)
	}

	// A chat on this machine holds the name — on the server, through its relay.
	chat, _ := serve(t, append(env, "MNEMO_AGENT=alex", "MNEMO_TOOL=claude"))
	out, code := runMnemo(t, env, "run", "codex", work, "--name", "alex")
	if code != 1 || !strings.Contains(out, "alex@laptop1 is already open in claude since") {
		t.Fatalf("run with the name held on the server exited %d:\n%s", code, out)
	}
	if strings.Contains(out, "ran") {
		t.Error("the tool was opened anyway")
	}

	// Once that chat has closed, the name is free and the tool opens.
	if err := chat.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(holderOn(t, server, "alex@laptop1"), `"held":false`) {
		time.Sleep(50 * time.Millisecond)
	}
	out, code = runMnemo(t, env, "run", "codex", work, "--name", "alex")
	if code != 0 || !strings.Contains(out, "ran") {
		t.Errorf("run with the name free exited %d:\n%s", code, out)
	}
}

// After a reboot nothing holds the tunnel open, and nobody has to run a command
// for it: opening a chat brings it back, and so does any command that needs the
// server.
func TestOpeningAChatOrRunningACommandBringsTheTunnelUp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ssh stand-in is put on the PATH as ssh")
	}
	server := serverMachine(t)
	// This end of the tunnel is a port nothing listens on until the keeper's
	// ssh forwards it to the server.
	home, env := connectedMachine(t, "laptop1", server, freePortFor(t))

	// A chat: the tunnel comes up before the handshake is answered, so the
	// first call is answered by the server.
	session, said := serve(t, append(env, "MNEMO_TOOL=claude"))
	projects := invoke(t, session, "mnemo_list_projects", nil)
	if projects.IsError || !strings.Contains(strings.Join(allText(projects), "\n"), "shop") {
		t.Fatalf("the first call after opening a chat with the tunnel down:\n%s\nstderr:\n%s",
			strings.Join(allText(projects), "\n"), said)
	}
	if err := session.Close(); err != nil {
		t.Fatal(err)
	}

	// Down again, as after a reboot.
	if out, code := runMnemo(t, env, "disconnect"); code != 0 {
		t.Fatalf("disconnect: %d\n%s", code, out)
	}
	saved := configOf(t, home)
	write(t, filepath.Join(home, "config", "mnemo", "config.toml"),
		strings.Replace(saved, "connected = false", "connected = true", 1))

	// A terminal command brings it up too, and is answered by the server.
	out, code := runMnemo(t, env, "peers")
	if code != 0 || !strings.Contains(out, "mailbox on vps (connected through me@vps)") {
		t.Errorf("peers with the tunnel down exited %d:\n%s", code, out)
	}
}

// The hook on a connected machine tells a busy chat about post waiting on the
// server, which is where its post is.
func TestTheHookTellsAConnectedChatAboutTheServersPost(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ssh stand-in is put on the PATH as ssh")
	}
	server := serverMachine(t)
	home, _ := connectedMachine(t, "testbox", server, server.port)
	watchSettings(t, home, "chat-a")
	t.Setenv("MNEMO_SAVE_EDITS", "500")

	if out, code := runMnemo(t, server.env, "send", "chat-a@testbox", "the deploy is green",
		"--name", "boss"); code != 0 {
		t.Fatalf("sending on the server exited %d:\n%s", code, out)
	}
	got := suggestSave(strings.NewReader(`{"session_id":"connected"}`))
	if !strings.Contains(got, "1 message(s) waiting for you, from boss@vps") {
		t.Errorf("the hook said %q", got)
	}
}

// On a connected machine the save reminder counts against the server's store,
// because that is where a connected chat saves. A save made through the server
// resets the count, and the store this machine kept from before it connected
// decides nothing — neither the reset nor whether there is anything to nudge
// about.
func TestASaveThroughTheServerResetsTheHooksCount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ssh stand-in is put on the PATH as ssh")
	}
	server := serverMachine(t)
	home, _ := connectedMachine(t, "testbox", server, server.port)
	watchSettings(t, home, "")
	// This machine's own store has a history of its own, which never moves.
	own := filepath.Join(home, "store", ".git")
	write(t, filepath.Join(own, "HEAD"), "ref: refs/heads/main\n")
	write(t, filepath.Join(own, "refs", "heads", "main"), "1111111111111111111111111111111111111111\n")

	// Nothing has been saved on the server yet, so there is nothing to nudge
	// about, however many edits — this machine's own store notwithstanding.
	t.Setenv("MNEMO_SAVE_EDITS", "1")
	if got := suggestSave(strings.NewReader(`{"session_id":"before-any-save"}`)); got != "" {
		t.Errorf("it nudged although the server's store has never been saved to: %q", got)
	}

	theirs := filepath.Join(server.home, "store", ".git")
	write(t, filepath.Join(theirs, "HEAD"), "ref: refs/heads/main\n")
	write(t, filepath.Join(theirs, "refs", "heads", "main"), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa\n")
	t.Setenv("MNEMO_SAVE_EDITS", "3")
	input := `{"session_id":"connected-save"}`
	for i := 0; i < 2; i++ {
		if got := suggestSave(strings.NewReader(input)); got != "" {
			t.Fatalf("edit %d nudged: %q", i+1, got)
		}
	}

	// A save through the server: its head moves, and the count starts again.
	write(t, filepath.Join(theirs, "refs", "heads", "main"), "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb\n")
	if got := suggestSave(strings.NewReader(input)); got != "" {
		t.Errorf("it nudged on the edit right after a save through the server: %q", got)
	}
	suggestSave(strings.NewReader(input))
	if got := suggestSave(strings.NewReader(input)); !strings.Contains(got, "3 unsaved edits") {
		t.Errorf("the count did not restart from the save on the server: %q", got)
	}
}

// The hook runs before somebody's edit. When the server takes its time, the
// edit waits one health-check timeout at most — the post and the head are asked
// at once, not one after the other — and the tunnel is never brought up from
// here.
func TestTheHookWaitsOneTimeoutAtMostForTheServer(t *testing.T) {
	// Something on the tunnel's port that accepts and never answers.
	stalled := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer stalled.Close()
	port, err := strconv.Atoi(stalled.URL[strings.LastIndex(stalled.URL, ":")+1:])
	if err != nil {
		t.Fatal(err)
	}
	home, _ := machine(t, true)
	stopsTheKeeper(t, home)
	write(t, filepath.Join(home, "config", "mnemo", "config.toml"), fmt.Sprintf(
		"[[remotes]]\nmachine = \"vps\"\nssh = \"me@vps\"\nserver_port = 7433\nlocal_port = %d\n"+
			"token = \"a-credential\"\nconnected = true\n", port))
	watchSettings(t, home, "chat-a")

	started := time.Now()
	got := suggestSave(strings.NewReader(`{"session_id":"stalled"}`))
	if took := time.Since(started); took > remote.HealthTimeout+time.Second {
		t.Errorf("an edit waited %s for a server that did not answer; the budget is %s", took, remote.HealthTimeout)
	}
	if got != "" {
		t.Errorf("a hook that could not ask said %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, "state", "mnemo", "tunnel", "keeper.pid")); err == nil {
		t.Error("the hook started the tunnel keeper")
	}
}

// The server's own commands, against a running server with two machines
// paired: invite prints a code that pairs, clients lists who paired, and revoke
// cuts one machine off while the other keeps working.
func TestTheServerInvitesListsAndRevokesItsClients(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ssh stand-in is put on the PATH as ssh")
	}
	server := serverMachine(t)
	_, env1 := connectedMachine(t, "laptop1", server, server.port)
	_, env2 := connectedMachine(t, "laptop2", server, server.port)

	out, code := runMnemo(t, server.env, "server", "invite")
	if code != 0 {
		t.Fatalf("invite exited %d:\n%s", code, out)
	}
	for _, want := range []string{codePrefix, "mnemo connect --pair", "works once"} {
		if !strings.Contains(out, want) {
			t.Errorf("invite does not say %q:\n%s", want, out)
		}
	}
	printed := ""
	for _, field := range strings.Fields(out) {
		if strings.HasPrefix(field, codePrefix) {
			printed = field
		}
	}
	carried, err := readCode(printed)
	if err != nil || carried.Machine != "vps" || carried.Port != server.port {
		t.Fatalf("the printed code reads as %+v %v", carried, err)
	}
	// Only its hash is kept, so the code is printed and stored nowhere.
	if raw := read(t, filepath.Join(server.home, "state", "mnemo", "server", "access.json")); strings.Contains(raw,
		carried.Invitation) {
		t.Errorf("the invitation is stored as it is:\n%s", raw)
	}

	out, code = runMnemo(t, server.env, "server", "clients")
	if code != 0 || !strings.Contains(out, "laptop1") || !strings.Contains(out, "laptop2") ||
		!strings.Contains(out, "1 pairing code not used yet") {
		t.Errorf("clients exited %d:\n%s", code, out)
	}
	for _, credential := range server.credentials {
		if strings.Contains(out, credential) {
			t.Errorf("clients printed a credential:\n%s", out)
		}
	}

	out, code = runMnemo(t, server.env, "server", "revoke", "laptop2")
	if code != 0 || !strings.Contains(out, "laptop2 can no longer reach this server") {
		t.Fatalf("revoke exited %d:\n%s", code, out)
	}
	// laptop2 is told, from a terminal, what happened and what to run where —
	// and not that its tunnel is down.
	out, code = runMnemo(t, env2, "peers")
	if code != 1 || !strings.Contains(out, "does not accept this machine's credential") ||
		!strings.Contains(out, "mnemo server invite on vps") || !strings.Contains(out, "mnemo connect --pair") {
		t.Errorf("peers on the revoked machine exited %d:\n%s", code, out)
	}
	// laptop1 is untouched.
	if out, code := runMnemo(t, env1, "peers"); code != 0 || !strings.Contains(out, "mailbox on vps") {
		t.Errorf("peers on laptop1 after laptop2 was revoked exited %d:\n%s", code, out)
	}
	// A label nobody paired with is an error that says who did.
	out, code = runMnemo(t, server.env, "server", "revoke", "nobody")
	if code != 1 || !strings.Contains(out, "Paired: laptop1") {
		t.Errorf("revoking nobody exited %d:\n%s", code, out)
	}
}

// The server's commands are for a machine that runs one.
func TestTheServerCommandsNeedAServer(t *testing.T) {
	_, env := machine(t, false)
	for _, args := range [][]string{{"server", "invite"}, {"server", "clients"}, {"server", "revoke", "laptop1"}} {
		out, code := runMnemo(t, env, args...)
		if code != 1 || !strings.Contains(out, "mnemo server setup") {
			t.Errorf("mnemo %v without a server exited %d:\n%s", args, code, out)
		}
	}
}
