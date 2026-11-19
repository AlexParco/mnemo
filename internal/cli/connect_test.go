package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AlexParco/mnemo/internal/access"
	"github.com/AlexParco/mnemo/internal/config"
	"github.com/AlexParco/mnemo/internal/remote"
	"github.com/AlexParco/mnemo/internal/tunnel"
)

// Connecting is tested against a real server with a real forward, because what
// it decides is whether anything is saved — and it decides it from what comes
// back through that forward.
//
// The forward is made by the ssh stand-in from testdata: it reads the -L the
// keeper gives it and listens on this end, which is the whole of what `connect`
// depends on ssh for.
func TestConnectPairsThroughTheTunnelAndSavesOnlyThen(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is put on the PATH as ssh")
	}
	server := serverMachine(t)
	client, env := machine(t, false)
	onPath(t, env, fakeSSH(t, client))
	// Every connect below starts a keeper, and the last one is left connected.
	stopsTheKeeper(t, client)

	// A code the server never issued is refused at once, and nothing is saved:
	// the server answered, and waiting would only delay the same answer.
	forged := pairing{Machine: "vps", Port: server.port, Invitation: "not-an-invitation"}.code()
	started := time.Now()
	out, exit := runMnemoWith(t, env, forged+"\n", "connect", "--pair", "--ssh", "me@vps")
	if exit != 1 {
		t.Fatalf("a made-up invitation exited %d:\n%s", exit, out)
	}
	// At once, not after the timeout. The bound is generous because this is a
	// clock, but it is well under the timeout: without the check it takes the
	// whole of it.
	if took := time.Since(started); took > readyWait-5*time.Second {
		t.Errorf("a refusal that waiting cannot fix took %s, nearly the whole %s timeout", took, readyWait)
	}
	if !strings.Contains(out, "not one this server issued") || !strings.Contains(out, "mnemo server invite") {
		t.Errorf("the refusal does not say what happened:\n%s", out)
	}
	if saved := configOf(t, client); strings.Contains(saved, "[[remotes]]") {
		t.Errorf("a connection was saved although the server refused the code:\n%s", saved)
	}
	// Nor was anything else: a machine that had no config file still has none.
	// Writing the connection and taking it back out leaves an empty file.
	if _, err := os.Stat(configPath(client)); !os.IsNotExist(err) {
		t.Errorf("a refused pairing left a config file behind on a machine that had none (%v):\n%s",
			err, configOf(t, client))
	}

	// With a real code, from stdin, it pairs, and only then is anything written.
	code, invitation := server.invite(t)
	out, exit = runMnemoWith(t, env, code+"\n", "connect", "--pair", "--ssh", "me@vps")
	if exit != 0 {
		t.Fatalf("connect exited %d:\n%s\nconfig:\n%s", exit, out, configOf(t, client))
	}
	for _, want := range []string{"Paired with vps as testbox", "Connected to vps through me@vps",
		"restart open chats"} {
		if !strings.Contains(out, want) {
			t.Errorf("it does not say %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "already had a credential") {
		t.Errorf("a first pairing says it replaced something:\n%s", out)
	}
	saved := configOf(t, client)
	for _, want := range []string{`machine = "vps"`, `ssh = "me@vps"`, "connected = true",
		fmt.Sprintf("server_port = %d", server.port), "token = "} {
		if !strings.Contains(saved, want) {
			t.Errorf("the config does not carry %q:\n%s", want, saved)
		}
	}
	credential := tokenIn(t, saved)
	// The credential is the server's to issue, never the invitation itself.
	if credential == "" || credential == invitation || strings.Contains(saved, invitation) {
		t.Errorf("the saved credential is the invitation, or the invitation was saved:\n%s", saved)
	}
	// The mode every other command reads says the same thing — and nothing
	// secret is in what it prints.
	shown, _ := runMnemo(t, env, "config")
	if !strings.Contains(shown, "connected to vps via me@vps") {
		t.Errorf("mnemo config says:\n%s", shown)
	}
	if strings.Contains(shown, credential) || strings.Contains(shown, invitation) {
		t.Errorf("mnemo config printed a secret:\n%s", shown)
	}

	// The same code a second time is refused — it works once — and the
	// connection that works is left exactly as it was: the file byte for byte,
	// and the tunnel still up.
	before := configOf(t, client)
	out, exit = runMnemoWith(t, env, code+"\n", "connect", "--pair", "--ssh", "me@vps")
	if exit != 1 || !strings.Contains(out, "already used, by testbox") {
		t.Errorf("a used code exited %d:\n%s", exit, out)
	}
	if again := configOf(t, client); again != before {
		t.Errorf("a refused pairing changed the config file:\nbefore:\n%s\nafter:\n%s", before, again)
	}
	if out, exit := runMnemo(t, env, "peers"); exit != 0 || !strings.Contains(out, "mailbox on vps") {
		t.Errorf("after a refused pairing the working connection does not work: peers exited %d:\n%s", exit, out)
	}

	// Pairing again with a new code replaces this machine's credential, and
	// says so.
	code, _ = server.invite(t)
	out, exit = runMnemoWith(t, env, code+"\n", "connect", "--pair", "--ssh", "me@vps")
	if exit != 0 || !strings.Contains(out, "vps already had a credential for testbox; the old one no longer works") {
		t.Errorf("pairing again exited %d:\n%s", exit, out)
	}
	if replaced := tokenIn(t, configOf(t, client)); replaced == credential {
		t.Error("pairing again kept the old credential")
	}
	// And the tunnel is the new connection's: a keeper left forwarding the old
	// one would leave every chat knocking on a port nothing listens on.
	if out, exit := runMnemo(t, env, "peers"); exit != 0 || !strings.Contains(out, "mailbox on vps") {
		t.Errorf("after pairing again, peers exited %d:\n%s", exit, out)
	}

	// Disconnecting keeps the entry, because `mnemo connect` without --pair
	// returns to it, and says plainly which files are in use again.
	out, exit = runMnemo(t, env, "disconnect")
	if exit != 0 {
		t.Fatalf("disconnect exited %d:\n%s", exit, out)
	}
	if !strings.Contains(out, "Local mode") {
		t.Errorf("disconnect says:\n%s", out)
	}
	saved = configOf(t, client)
	if !strings.Contains(saved, "connected = false") || !strings.Contains(saved, `machine = "vps"`) {
		t.Errorf("after disconnect the config is:\n%s", saved)
	}
	if shown, _ := runMnemo(t, env, "config"); !strings.Contains(shown, "disconnected from vps") {
		t.Errorf("mnemo config says:\n%s", shown)
	}

	// And connect with no code returns to it, with the credential it has.
	out, exit = runMnemoWith(t, env, "", "connect")
	if exit != 0 {
		t.Fatalf("reconnecting exited %d:\n%s", exit, out)
	}
	if !strings.Contains(configOf(t, client), "connected = true") {
		t.Errorf("reconnecting did not save it:\n%s", configOf(t, client))
	}

	// Once the server revokes this machine, reconnecting says so, at once, and
	// says what to run where.
	if out, code := runMnemo(t, server.env, "server", "revoke", "testbox"); code != 0 {
		t.Fatalf("revoking exited %d:\n%s", code, out)
	}
	started = time.Now()
	out, exit = runMnemoWith(t, env, "", "connect")
	if exit != 1 || !strings.Contains(out, "mnemo server invite on vps") || !strings.Contains(out, "mnemo connect --pair") {
		t.Errorf("reconnecting after a revoke exited %d:\n%s", exit, out)
	}
	// Said to the person who typed connect, who is the one to run them — not
	// in the words the relay uses to an agent, which has to pass them on.
	if !strings.Contains(out, "Run mnemo server invite on vps") || strings.Contains(strings.ToLower(out), "tell the user") {
		t.Errorf("reconnecting after a revoke speaks to an agent rather than to the person:\n%s", out)
	}
	// Also at once: no amount of waiting makes a revoked credential work.
	if took := time.Since(started); took > readyWait-5*time.Second {
		t.Errorf("a revoked credential took %s to be refused, nearly the whole %s timeout", took, readyWait)
	}
}

// A pairing code is never an argument: an argument lands in the shell's history
// and in every process listing. One given as an argument is refused without
// being repeated, nothing is saved, and the invitation is not spent.
func TestAPairingCodeIsNeverAnArgument(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is put on the PATH as ssh")
	}
	server := serverMachine(t)
	client, env := machine(t, false)
	// Nothing here should reach ssh at all; if a broken connect does, it
	// reaches the stand-in and not a real one, and its keeper is stopped.
	onPath(t, env, fakeSSH(t, client))
	stopsTheKeeper(t, client)
	code, invitation := server.invite(t)

	out, exit := runMnemoWith(t, env, "", "connect", code, "--ssh", "me@vps")
	if exit != 2 {
		t.Errorf("a code as an argument exited %d:\n%s", exit, out)
	}
	if !strings.Contains(out, "never takes a pairing code as one") || !strings.Contains(out, "mnemo connect --pair") {
		t.Errorf("the refusal does not say why, or what to do instead:\n%s", out)
	}
	if strings.Contains(out, code) || strings.Contains(out, invitation) {
		t.Errorf("the refusal repeats the code:\n%s", out)
	}
	if saved := configOf(t, client); saved != "" {
		t.Errorf("something was saved:\n%s", saved)
	}
	if out, _ := runMnemo(t, server.env, "server", "clients"); !strings.Contains(out, "1 pairing code not used yet") {
		t.Errorf("the invitation was spent:\n%s", out)
	}
}

// A pairing whose ssh gives up stops as soon as it does, with ssh's own words,
// and leaves the machine as it was: no config file, no keeper, and the
// invitation unspent, because the request never left.
func TestAPairingWhoseSSHFailsStopsAtOnceAndChangesNothing(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the failing ssh is a shell script")
	}
	server := serverMachine(t)
	client, env := machine(t, false)
	bin := filepath.Join(client, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	refused := "#!/bin/sh\necho 'me@vps: Permission denied (publickey).' >&2\nexit 255\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(refused), 0o755); err != nil {
		t.Fatal(err)
	}
	onPath(t, env, bin)
	stopsTheKeeper(t, client)
	code, _ := server.invite(t)

	started := time.Now()
	out, exit := runMnemoWith(t, env, code+"\n", "connect", "--pair", "--ssh", "me@vps")
	if exit != 1 {
		t.Fatalf("a pairing whose ssh failed exited %d:\n%s", exit, out)
	}
	if !strings.Contains(out, "Permission denied (publickey)") || !strings.Contains(out, "nothing was saved") {
		t.Errorf("the failure does not say what ssh said, or that nothing was saved:\n%s", out)
	}
	// ssh is not started again by anything, so there is nothing to wait for.
	if took := time.Since(started); took > readyWait-5*time.Second {
		t.Errorf("an ssh that had already given up was waited on for %s, nearly the whole %s", took, readyWait)
	}
	if _, err := os.Stat(configPath(client)); !os.IsNotExist(err) {
		t.Errorf("a pairing whose ssh failed left a config file (%v):\n%s", err, configOf(t, client))
	}
	if _, err := os.Stat(filepath.Join(client, "state", "mnemo", "tunnel")); !os.IsNotExist(err) {
		t.Errorf("a pairing whose ssh failed started a keeper (%v)", err)
	}
	if out, _ := runMnemo(t, server.env, "server", "clients"); !strings.Contains(out, "1 pairing code not used yet") {
		t.Errorf("the invitation was spent:\n%s", out)
	}
}

// The connection's refusals are written for the agent the relay hands them to —
// "tell the user to run …" — and a terminal is the user. Printed there, they say
// the same thing to the person, who is the one to run it; what they are is kept
// underneath, because connect decides by it whether waiting can help.
func TestAConnectionRefusalIsSaidToThePerson(t *testing.T) {
	revoked := &remote.Unaccepted{Machine: "vps", Status: http.StatusUnauthorized}
	unsent := &remote.NotSent{Machine: "vps", Reason: "nothing is listening on the tunnel's port"}
	for _, c := range []struct {
		refusal error
		want    []string
	}{
		{revoked, []string{"does not accept this machine's credential", "Nothing was done",
			"Run mnemo server invite on vps, then mnemo connect --pair"}},
		{unsent, []string{"cannot reach the server on vps", "nothing is listening on the tunnel's port",
			"Nothing was done", "run mnemo connect"}},
	} {
		// The agent's wording is the one the error carries: the relay returns it
		// unchanged, and it is not this test's to change.
		if !strings.Contains(strings.ToLower(c.refusal.Error()), "tell the user") {
			t.Fatalf("the agent's wording is not what this test assumes: %v", c.refusal)
		}
		said := asCommand(c.refusal)
		for _, want := range c.want {
			if !strings.Contains(said.Error(), want) {
				t.Errorf("printed into a terminal, it does not say %q:\n%v", want, said)
			}
		}
		if strings.Contains(strings.ToLower(said.Error()), "tell the user") {
			t.Errorf("printed into a terminal, it tells the person to tell the user:\n%v", said)
		}
		if !errors.Is(said, c.refusal) {
			t.Errorf("printed into a terminal, it is no longer the refusal it was: %T", said)
		}
	}
	// A relay that failed in a terminal restarts nothing, so the person is not
	// told that something is being restarted.
	if strings.Contains(asCommand(unsent).Error(), "being restarted") {
		t.Errorf("a terminal is told the tunnel is being restarted: %v", asCommand(unsent))
	}
}

// A machine that runs a server is the one others connect to, and a server
// pointed at another server would answer for files it is not looking at.
func TestAServerMachineWillNotConnectToAnother(t *testing.T) {
	home, env := machine(t, false)
	write(t, filepath.Join(home, "config", "mnemo", "config.toml"), "[server]\nport = 7433\n")

	code := pairing{Machine: "elsewhere", Port: 7433, Invitation: "theirs"}.code()
	out, exit := runMnemoWith(t, env, code+"\n", "connect", "--pair", "--ssh", "me@elsewhere")
	if exit != 1 {
		t.Fatalf("it exited %d:\n%s", exit, out)
	}
	if !strings.Contains(out, "mnemo server remove") {
		t.Errorf("the refusal does not say what to do:\n%s", out)
	}
}

// Without a saved connection and without a code there is nothing to do, and the
// answer says where a code comes from.
func TestConnectWithNoCodeAndNothingSavedSaysWhereToGetOne(t *testing.T) {
	_, env := machine(t, false)
	out, exit := runMnemoWith(t, env, "", "connect")
	if exit != 2 {
		t.Errorf("it exited %d:\n%s", exit, out)
	}
	if !strings.Contains(out, "mnemo server invite") || !strings.Contains(out, "mnemo connect --pair < code.txt") {
		t.Errorf("it says:\n%s", out)
	}
}

// tokenIn is the credential a client's config holds.
func tokenIn(t *testing.T, config string) string {
	t.Helper()
	for _, line := range strings.Split(config, "\n") {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "token = "); ok {
			return strings.Trim(value, `"`)
		}
	}
	return ""
}

// aServer is a machine running `mnemo serve --http`: its home, the environment
// its own commands run with, where it listens, and the credential each machine
// that paired with it holds.
type aServer struct {
	home        string
	env         []string
	port        int
	credentials map[string]string
}

// access is the server's own record of who may use it, as its commands reach it.
func (s aServer) access() *access.Access {
	state := filepath.Join(s.home, "state", "mnemo")
	return access.New(filepath.Join(state, "server"), access.Options{Locks: filepath.Join(state, "locks")})
}

// invite is `mnemo server invite`, minus the printing: a code, and the
// invitation inside it.
func (s aServer) invite(t *testing.T) (string, string) {
	t.Helper()
	secret, _, err := s.access().Invite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return pairing{Machine: "vps", Port: s.port, Invitation: secret}.code(), secret
}

// pairedAs pairs a machine without a tunnel, the way the server would if it had
// come through one, and remembers its credential.
func (s aServer) pairedAs(t *testing.T, machine string) string {
	t.Helper()
	_, secret := s.invite(t)
	done, err := s.access().Pair(t.Context(), secret, machine, "vps")
	if err != nil {
		t.Fatal(err)
	}
	s.credentials[machine] = done.Credential
	return done.Credential
}

// serverMachine starts a real mnemo server, labelled vps, on a store of its own.
func serverMachine(t *testing.T) aServer {
	t.Helper()
	home, env := machine(t, true)
	port := freePortFor(t)
	write(t, filepath.Join(home, "config", "mnemo", "config.toml"), fmt.Sprintf("[server]\nport = %d\n", port))
	env = append(env, "MNEMO_MACHINE=vps")

	command := exec.Command(built(t), "serve", "--http")
	command.Env = env
	said := &complaints{}
	command.Stderr = said
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = command.Process.Kill()
		_ = command.Wait()
	})
	waitForPort(t, port, said)
	return aServer{home: home, env: env, port: port, credentials: map[string]string{}}
}

// stopsTheKeeper ends, when the test does, any tunnel keeper a command on this
// machine started.
//
// A keeper is detached on purpose — it outlives the command that started it,
// which is how a tunnel survives the terminal it was opened from — so nothing
// else ever stops it. Left running, it holds its ssh stand-in open for ever,
// forwarding to a server that is gone, with a home directory that no longer
// exists. Registered after the machine's directories, so it runs before they are
// removed: the keeper's process id is in them.
func stopsTheKeeper(t *testing.T, home string) {
	t.Helper()
	state := filepath.Join(home, "state", "mnemo")
	keeper := tunnel.New(config.Paths{
		Tunnel: filepath.Join(state, "tunnel"),
		Logs:   filepath.Join(state, "logs"),
	}, tunnel.Options{})
	t.Cleanup(func() {
		// Twice, a moment apart: a keeper that was started as the test ended
		// writes its process id a few milliseconds later, and the first look
		// would find nothing to stop.
		for round := 0; round < 2; round++ {
			if err := keeper.Stop(context.Background()); err != nil {
				t.Errorf("the tunnel keeper this test started did not stop: %v", err)
			}
			if round == 0 {
				time.Sleep(300 * time.Millisecond)
			}
		}
		if pid, running := keeper.Running(); running {
			t.Errorf("the tunnel keeper this test started is still running as process %d", pid)
		}
	})
}

// fakeSSH is the ssh stand-in from testdata, built once and put in a directory
// of its own so it can go first on the PATH.
//
// It really forwards: it reads the -L the keeper passes and listens on this end,
// which is the whole of what mnemo depends on ssh for. A script that only slept
// would prove the keeper starts something and nothing about whether the tunnel
// it asked for is the tunnel it got.
func fakeSSH(t *testing.T, home string) string {
	t.Helper()
	bin := filepath.Join(home, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	built, err := standInSSH()
	if err != nil {
		t.Fatalf("building the ssh stand-in: %v", err)
	}
	// Copied rather than linked: the PATH entry has to be called `ssh`, and the
	// one build is shared by every test that needs one.
	content, err := os.ReadFile(built)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(bin, "ssh")
	if err := os.WriteFile(path, content, 0o755); err != nil {
		t.Fatal(err)
	}
	return bin
}

// standInSSH builds testdata/fakessh once for the whole package, next to the
// mnemo binary so that TestMain removes the two together.
var standInSSH = sync.OnceValues(func() (string, error) {
	mnemo, err := binary()
	if err != nil {
		return "", err
	}
	path := filepath.Join(filepath.Dir(mnemo), "fakessh")
	build := exec.Command("go", "build", "-o", path, "./testdata/fakessh")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		return "", err
	}
	return path, nil
})

// onPath puts a directory first on the PATH of an environment, in place.
func onPath(t *testing.T, env []string, directory string) {
	t.Helper()
	for i, entry := range env {
		if strings.HasPrefix(entry, "PATH=") {
			env[i] = "PATH=" + directory + string(os.PathListSeparator) + os.Getenv("PATH")
			return
		}
	}
	t.Fatal("the environment has no PATH")
}

// configPath is where a test machine's config file lives.
func configPath(home string) string { return filepath.Join(home, "config", "mnemo", "config.toml") }

func configOf(t *testing.T, home string) string {
	t.Helper()
	content, err := os.ReadFile(configPath(home))
	if err != nil {
		return ""
	}
	return string(content)
}

func waitForPort(t *testing.T, port int, said *complaints) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		connection, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 200*time.Millisecond)
		if err == nil {
			connection.Close()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("nothing is listening on %d\nstderr:\n%s", port, said)
}

// Reconnecting through another SSH target uses it. A keeper already running
// reads the config only between ssh runs, so one left running would go on
// forwarding the old target, the check would pass through that old tunnel, and
// connect would name a target nothing is using.
func TestReconnectingThroughAnotherTargetUsesIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is put on the PATH as ssh")
	}
	server := serverMachine(t)
	client, env := machine(t, false)
	onPath(t, env, fakeSSH(t, client))
	stopsTheKeeper(t, client)
	write(t, configPath(client), fmt.Sprintf("[[remotes]]\nmachine = \"vps\"\nssh = \"me@vps\"\n"+
		"server_port = %d\nlocal_port = %d\ntoken = %q\nconnected = false\n",
		server.port, freePortFor(t), server.pairedAs(t, "testbox")))

	if out, exit := runMnemoWith(t, env, "", "connect"); exit != 0 || !strings.Contains(out, "through me@vps") {
		t.Fatalf("reconnecting exited %d:\n%s", exit, out)
	}
	// The keeper from the line above is running when this one starts.
	out, exit := runMnemoWith(t, env, "", "connect", "--ssh", "other@vps")
	if exit != 0 || !strings.Contains(out, "Connected to vps through other@vps") {
		t.Fatalf("reconnecting through another target exited %d:\n%s", exit, out)
	}
	if saved := configOf(t, client); !strings.Contains(saved, `ssh = "other@vps"`) {
		t.Errorf("the new target was not saved:\n%s", saved)
	}
	// What the keeper says it forwards through is what ssh was started with.
	logged := lastLines(filepath.Join(client, "state", "mnemo", "logs", "tunnel.log"), 100)
	forwarding := ""
	for _, line := range strings.Split(logged, "\n") {
		if strings.Contains(line, " through ") {
			forwarding = line
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(forwarding), "through other@vps") {
		t.Errorf("connect named other@vps, and the keeper is forwarding: %q\nlog:\n%s", forwarding, logged)
	}
}

// Without --ssh the target is the line after the code, so both can come down
// one pipe, and a terminal's CRLF is not part of it. A saved connection to
// another server is replaced only after a yes: anything else leaves the config
// byte for byte as it was, and the code unspent.
func TestPairingAsksBeforeReplacingAnotherServerAndReadsTheTargetFromStdin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is put on the PATH as ssh")
	}
	server := serverMachine(t)
	client, env := machine(t, false)
	onPath(t, env, fakeSSH(t, client))
	stopsTheKeeper(t, client)
	write(t, configPath(client), "[[remotes]]\nmachine = \"elsewhere\"\nssh = \"me@elsewhere\"\n"+
		"server_port = 7433\nlocal_port = 7433\ntoken = \"theirs\"\nconnected = true\n")
	before := configOf(t, client)
	code, _ := server.invite(t)

	out, exit := runMnemoWith(t, env, code+"\r\nno\r\nme@vps\r\n", "connect", "--pair")
	if exit != 1 || !strings.Contains(out, "Replace it with vps?") ||
		!strings.Contains(out, "nothing was changed; this machine still uses elsewhere") {
		t.Errorf("answering no exited %d:\n%s", exit, out)
	}
	if after := configOf(t, client); after != before {
		t.Errorf("answering no changed the config:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if out, _ := runMnemo(t, server.env, "server", "clients"); !strings.Contains(out, "1 pairing code not used yet") {
		t.Errorf("answering no spent the invitation:\n%s", out)
	}

	out, exit = runMnemoWith(t, env, code+"\r\nyes\r\nme@vps\r\n", "connect", "--pair")
	if exit != 0 || !strings.Contains(out, "SSH connection to vps") || !strings.Contains(out, "Paired with vps") {
		t.Fatalf("answering yes exited %d:\n%s", exit, out)
	}
	saved := configOf(t, client)
	if !strings.Contains(saved, "ssh = \"me@vps\"\n") || strings.Contains(saved, "elsewhere") {
		t.Errorf("the target read from stdin is not what was saved, or the old server is still there:\n%s", saved)
	}
}

// A pairing whose answer is lost after the request went out is not sent again —
// the invitation works once, and it may have been spent — and the person is told
// so, never that the code was not used.
func TestAPairingWhoseAnswerIsLostIsNotSentAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is put on the PATH as ssh")
	}
	client, env := machine(t, false)
	onPath(t, env, fakeSSH(t, client))
	stopsTheKeeper(t, client)

	// A server that answers as mnemo, takes the pairing, starts to answer it and
	// drops the connection halfway through the body.
	port, pairings := farEnd(t, func(request *http.Request, connection net.Conn) {
		if request.URL.Path == "/v1/health" {
			_, _ = connection.Write([]byte(mnemoRefusal))
			return
		}
		_, _ = connection.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{\"credential\":"))
	})
	code := pairing{Machine: "vps", Port: port, Invitation: "spent-on-arrival"}.code()

	out, exit := runMnemoWith(t, env, code+"\n", "connect", "--pair", "--ssh", "me@vps")
	if exit != 1 || !strings.Contains(out, "may have been spent") || !strings.Contains(out, "mnemo server invite") {
		t.Errorf("a lost answer exited %d:\n%s", exit, out)
	}
	if strings.Contains(out, "not used") {
		t.Errorf("a code that may have been spent is said not to have been used:\n%s", out)
	}
	if sent := pairings(); sent != 1 {
		t.Errorf("the pairing was sent %d times, want once", sent)
	}
	if _, err := os.Stat(configPath(client)); !os.IsNotExist(err) {
		t.Errorf("a pairing with no answer left a config file (%v):\n%s", err, configOf(t, client))
	}
}

// Ctrl-C while connect waits on a tunnel stops it then, not at the end of the
// fifteen seconds, and says what that left: nothing saved, the code unused.
func TestConnectStopsWhenInterrupted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the ssh stand-in is a shell script, and Ctrl-C is a signal")
	}
	client, env := machine(t, false)
	bin := filepath.Join(client, "bin")
	// An ssh that stays up and forwards nothing: a tunnel that never comes up.
	write(t, filepath.Join(bin, "ssh"), "#!/bin/sh\nexec sleep 30\n")
	if err := os.Chmod(filepath.Join(bin, "ssh"), 0o755); err != nil {
		t.Fatal(err)
	}
	onPath(t, env, bin)
	stopsTheKeeper(t, client)
	code := pairing{Machine: "vps", Port: freePortFor(t), Invitation: "never-sent"}.code()

	command := exec.Command(built(t), "connect", "--pair", "--ssh", "me@vps")
	command.Env = env
	command.Stdin = strings.NewReader(code + "\n")
	said := &complaints{}
	command.Stdout, command.Stderr = said, said
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	t.Cleanup(func() {
		// Left to finish on its own, which also stops its ssh; killed only if it
		// does not.
		select {
		case <-exited:
		case <-time.After(readyWait + 10*time.Second):
			_ = command.Process.Kill()
			<-exited
		}
	})

	time.Sleep(time.Second)
	if err := command.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-exited:
		exited <- err
	case <-time.After(5 * time.Second):
		t.Fatalf("connect was still waiting 5s after Ctrl-C:\n%s", said)
	}
	out := said.String()
	if !strings.Contains(out, "interrupted") || !strings.Contains(out, "nothing was saved and the code was not used") {
		t.Errorf("an interrupted connect says:\n%s", out)
	}
	if _, err := os.Stat(configPath(client)); !os.IsNotExist(err) {
		t.Errorf("an interrupted connect left a config file (%v)", err)
	}
}

// A keeper that will not stop after a pairing does not hide the pairing: the
// credential was saved, so the person is told that, which process to end, and
// what to run after — never that the machine is in local mode.
func TestAPairingWhoseOldKeeperWillNotStopSaysItPaired(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stubborn keeper is a shell script")
	}
	server := serverMachine(t)
	client, env := machine(t, false)
	onPath(t, env, fakeSSH(t, client))
	stopsTheKeeper(t, client)

	// A keeper that ignores the termination signal.
	stubborn := exec.Command("sh", "-c", "trap '' TERM; while :; do sleep 1; done")
	if err := stubborn.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stubborn.Process.Kill()
		_ = stubborn.Wait()
	})
	write(t, filepath.Join(client, "state", "mnemo", "tunnel", "keeper.pid"), fmt.Sprintf("%d\n", stubborn.Process.Pid))

	code, _ := server.invite(t)
	out, exit := runMnemoWith(t, env, code+"\n", "connect", "--pair", "--ssh", "me@vps")
	want := fmt.Sprintf("paired with vps, and its credential is saved, but the tunnel keeper (process %d) did "+
		"not stop within %s; end that process by hand, then run mnemo connect", stubborn.Process.Pid, tunnel.StopWait)
	if exit != 1 || !strings.Contains(out, want) {
		t.Errorf("exited %d, and does not say %q:\n%s", exit, want, out)
	}
	if strings.Contains(out, "local mode") {
		t.Errorf("a machine that was just paired is said to be in local mode:\n%s", out)
	}
	if saved := configOf(t, client); tokenIn(t, saved) == "" || !strings.Contains(saved, "connected = true") {
		t.Errorf("the credential was not saved:\n%s", saved)
	}
}

// A code is sent only once a mnemo server answers through the forward. ssh
// accepts on its end before it knows the far end is there and closes the
// connection when it is not — after the request was written — so a code sent
// into a forward still coming up reads as one that may have been spent. Here the
// far end drops every connection for a moment, the way ssh does while the
// server is not listening, and then is the real server.
func TestAPairingWaitsForTheServerBeforeSendingTheCode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is put on the PATH as ssh")
	}
	server := serverMachine(t)
	client, env := machine(t, false)
	onPath(t, env, fakeSSH(t, client))
	stopsTheKeeper(t, client)

	opened := time.Now().Add(time.Second)
	port, pairings := farEnd(t, func(request *http.Request, connection net.Conn) {
		if time.Now().Before(opened) {
			return
		}
		upstream, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", server.port))
		if err != nil {
			return
		}
		defer upstream.Close()
		request.Close = true
		if request.Write(upstream) == nil {
			_, _ = io.Copy(connection, upstream)
		}
	})
	code, _ := server.invite(t)
	code = retarget(t, code, port)

	out, exit := runMnemoWith(t, env, code+"\n", "connect", "--pair", "--ssh", "me@vps")
	if exit != 0 || !strings.Contains(out, "Paired with vps") {
		t.Errorf("a pairing through a forward that came up late exited %d:\n%s", exit, out)
	}
	if sent := pairings(); sent != 1 {
		t.Errorf("the code was sent %d times, want once", sent)
	}
}

// A forward whose far end never answers as mnemo gets no code at all: it stops
// when the wait is over, says the code was not used, and the code is not used.
func TestAPairingNeverSendsTheCodeToSomethingThatIsNotMnemo(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ssh is put on the PATH as ssh")
	}
	client, env := machine(t, false)
	onPath(t, env, fakeSSH(t, client))
	stopsTheKeeper(t, client)
	port, pairings := farEnd(t, func(_ *http.Request, connection net.Conn) {
		_, _ = connection.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"))
	})
	code := pairing{Machine: "vps", Port: port, Invitation: "kept-back"}.code()

	out, exit := runMnemoWith(t, env, code+"\n", "connect", "--pair", "--ssh", "me@vps")
	if exit != 1 || !strings.Contains(out, "the code was not used") ||
		!strings.Contains(out, "not how mnemo answers") {
		t.Errorf("a far end that is not mnemo exited %d:\n%s", exit, out)
	}
	if sent := pairings(); sent != 0 {
		t.Errorf("the code was sent %d times to something that is not mnemo", sent)
	}
	if _, err := os.Stat(configPath(client)); !os.IsNotExist(err) {
		t.Errorf("it left a config file (%v)", err)
	}
}

// mnemoRefusal is how a mnemo server answers a request without a credential.
const mnemoRefusal = "HTTP/1.1 401 Unauthorized\r\nWWW-Authenticate: Bearer realm=\"mnemo\"\r\n" +
	"Content-Length: 0\r\nConnection: close\r\n\r\n"

// farEnd is a stand-in for whatever the forward reaches: each connection's
// request is read and handed to answer, and the connection is closed after. It
// returns its port, and how many pairings reached it.
func farEnd(t *testing.T, answer func(*http.Request, net.Conn)) (int, func() int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mutex sync.Mutex
	var wait sync.WaitGroup
	pairings := 0
	t.Cleanup(func() {
		listener.Close()
		wait.Wait()
	})
	wait.Add(1)
	go func() {
		defer wait.Done()
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			wait.Add(1)
			go func() {
				defer wait.Done()
				defer connection.Close()
				_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
				request, err := http.ReadRequest(bufio.NewReader(connection))
				if err != nil {
					return
				}
				if request.Method == http.MethodPost && request.URL.Path == "/v1/pair" {
					mutex.Lock()
					pairings++
					mutex.Unlock()
				}
				answer(request, connection)
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port, func() int {
		mutex.Lock()
		defer mutex.Unlock()
		return pairings
	}
}

// retarget is a code with another port in it: the same server, reached
// somewhere else.
func retarget(t *testing.T, code string, port int) string {
	t.Helper()
	carried, err := readCode(code)
	if err != nil {
		t.Fatal(err)
	}
	carried.Port = port
	return carried.code()
}
