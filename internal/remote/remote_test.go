package remote

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AlexParco/mnemo/internal/access"
	"github.com/AlexParco/mnemo/internal/build"
	"github.com/AlexParco/mnemo/internal/config"
	"github.com/AlexParco/mnemo/internal/httpapi"
	"github.com/AlexParco/mnemo/internal/lock"
	"github.com/AlexParco/mnemo/internal/mailbox"
	"github.com/AlexParco/mnemo/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// credentials is laptop1's credential for each running test server. A stand-in
// server that is not mnemo has none, and is sent a made-up one.
var credentials sync.Map

// keepers is each running test server's own record of who may use it, which is
// what `mnemo server revoke` changes.
var keepers sync.Map

func credentialFor(running *httptest.Server) string {
	if credential, ok := credentials.Load(running.URL); ok {
		return credential.(string)
	}
	return "a-credential-for-a-server-that-is-not-mnemo"
}

// pair is a real server and a client pointed at it.
//
// The server is the actual internal/httpapi, not a stand-in: what is being
// tested is whether the two halves of a connection agree, and two halves tested
// against each other's imitations agree about the imitation.
func pair(t *testing.T, name string) (*httptest.Server, *Client, *mailbox.Mailbox) {
	t.Helper()
	return pairBehind(t, name, nil)
}

// pairBehind is pair with the server's handler wrapped, for a test that needs
// the connection to fail in a particular way part of the way through.
func pairBehind(t *testing.T, name string, wrap func(http.Handler) http.Handler) (*httptest.Server, *Client,
	*mailbox.Mailbox) {
	t.Helper()
	home := t.TempDir()
	settings := config.Settings{
		Machine: "vps",
		Server:  config.Hosted{Port: 7433},
		Paths: config.Paths{
			Store:   filepath.Join(home, "store"),
			State:   home,
			Locks:   filepath.Join(home, "locks"),
			Mailbox: filepath.Join(home, "mailbox"),
			Access:  filepath.Join(home, "server"),
		},
	}
	for _, sub := range []string{filepath.Join("store", "projects", "shop"),
		filepath.Join("store", "memories"), filepath.Join("store", "shared")} {
		if err := os.MkdirAll(filepath.Join(home, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(settings.Paths.Store, "projects", "shop", "INDEX.md"),
		[]byte("---\nslug: shop\nname: Shop\nstatus: active\nupdated: 2026-01-02\n---\n\nThe shop.\n"),
		0o644); err != nil {
		t.Fatal(err)
	}

	locker := lock.New(settings.Paths.Locks)
	box := mailbox.New(settings.Paths.Mailbox, settings.Machine, mailbox.Options{Locker: locker})
	api, err := httpapi.New(httpapi.Options{
		Settings: settings,
		Store:    store.New(settings.Paths.Store, store.Options{Locker: locker}),
		Mailbox:  box,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := api.Handler()
	if wrap != nil {
		handler = wrap(handler)
	}
	running := httptest.NewServer(handler)
	t.Cleanup(running.Close)

	// laptop1 pairs the way connect does, minus the tunnel.
	keeper := access.New(settings.Paths.Access, access.Options{Locks: settings.Paths.Locks})
	invitation, _, err := keeper.Invite(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	unpaired := clientFor(t, running, name)
	unpaired.Connection.Token = ""
	done, err := unpaired.Pair(t.Context(), invitation)
	if err != nil {
		t.Fatalf("pairing laptop1: %v", err)
	}
	credentials.Store(running.URL, done.Credential)
	keepers.Store(running.URL, keeper)

	return running, clientFor(t, running, name), box
}

// clientFor points a client at a running server. The connection's local port is
// the test server's, which stands for this end of the tunnel.
func clientFor(t *testing.T, running *httptest.Server, name string) *Client {
	t.Helper()
	address := strings.TrimPrefix(running.URL, "http://")
	port, err := strconv.Atoi(address[strings.LastIndex(address, ":")+1:])
	if err != nil {
		t.Fatal(err)
	}
	caller := mailbox.Caller{
		Machine: "laptop1", Tool: "claude", Instance: "1111111111111111", Via: "remote", PID: 4242,
	}
	if name != "" {
		caller.Name = name
	}
	return New(config.Connection{
		Machine: "vps", SSH: "me@vps", ServerPort: 7433, LocalPort: port,
		Token: credentialFor(running), Connected: true,
	}, caller)
}

// The check every part makes before it trusts the server, and the api number is
// the reason it exists.
func TestReachableChecksTheApiAndNotOnlyThatSomethingAnswered(t *testing.T) {
	running, client, _ := pair(t, "")

	health, err := client.Reachable(t.Context())
	if err != nil {
		t.Fatalf("a server that is there: %v", err)
	}
	if health.API != build.API || health.Machine != "vps" {
		t.Errorf("the health is %+v", health)
	}

	// A server speaking another api is refused by number, and the refusal says
	// which machine to update — the one that is older, which is the only thing
	// a person can act on.
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"version":"9.9.9","api":%d,"machine":"vps"}`, build.API+1)
	}))
	defer elsewhere.Close()
	other := clientFor(t, elsewhere, "")
	if _, err := other.Reachable(t.Context()); err == nil {
		t.Error("a server with another api was accepted")
	} else {
		for _, want := range []string{"api", "mnemo update", "vps"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal does not say %q: %v", want, err)
			}
		}
	}

	// A token the server does not know is its own refusal, and it says what to
	// do: the code was probably rotated.
	wrong := clientFor(t, running, "")
	wrong.Connection.Token = "not-the-token"
	if _, err := wrong.Reachable(t.Context()); err == nil {
		t.Error("a wrong token was accepted")
	} else if !strings.Contains(err.Error(), "mnemo connect") {
		t.Errorf("the refusal does not say how to fix it: %v", err)
	}

	// And nothing listening is NotSent: the request never left, so nothing was
	// done, here or there.
	gone := clientFor(t, running, "")
	gone.Connection.LocalPort = freePort(t)
	_, err = gone.Reachable(t.Context())
	var notSent *NotSent
	if err == nil || !asNotSent(err, &notSent) {
		t.Fatalf("a dead port gave %v", err)
	}
	if !strings.Contains(notSent.Error(), "Nothing was done, here or there") {
		t.Errorf("it reads: %v", notSent)
	}
}

// A name is claimed on the server, renewed while the chat is open, and given
// back when it closes. The server frees it on a lease because it cannot see this
// machine's processes.
func TestAHeartbeatHoldsTheNameAndAReleaseGivesItBack(t *testing.T) {
	running, client, box := pair(t, "chat-a")

	refusal, err := client.Heartbeat(t.Context())
	if err != nil {
		t.Fatalf("heartbeat: %v", err)
	}
	if refusal != "" {
		t.Fatalf("the first claim was refused: %s", refusal)
	}
	occupant, live, err := box.Occupied(t.Context(), "chat-a@laptop1")
	if err != nil {
		t.Fatal(err)
	}
	if !live || occupant.Tool != "claude" {
		t.Errorf("the server holds %+v live=%v", occupant, live)
	}

	// A second chat on this machine with the same name is refused, and the
	// refusal is handed back as a message rather than as an error: losing the
	// mailbox is not losing the memory, so the chat carries on and the identity
	// line says why.
	second := clientFor(t, running, "chat-a")
	second.Caller.Instance = "2222222222222222"
	second.Caller.Tool = "codex"
	refusal, err = second.Heartbeat(t.Context())
	if err != nil {
		t.Fatalf("a refused claim came back as an error: %v", err)
	}
	if !strings.Contains(refusal, "already open in claude") {
		t.Errorf("the refusal reads %q", refusal)
	}

	if err := client.Release(t.Context()); err != nil {
		t.Fatalf("release: %v", err)
	}
	if _, live, err := box.Occupied(t.Context(), "chat-a@laptop1"); err != nil {
		t.Fatal(err)
	} else if live {
		t.Error("the name is still held after the chat released it")
	}
}

// What `mnemo run` asks before it opens a chat on this machine, and what a
// watcher asks every two seconds.
func TestTheClientAsksWhoHoldsANameAndWhatIsWaiting(t *testing.T) {
	running, client, box := pair(t, "chat-a")
	client.Heartbeat(t.Context())

	holder, err := client.Holding(t.Context(), "chat-a@laptop1")
	if err != nil {
		t.Fatal(err)
	}
	if !holder.Held || holder.Tool != "claude" {
		t.Errorf("the holder is %+v", holder)
	}
	// The same sentence a person reads when the name is held in a local
	// mailbox: one wording for one fact. The address is the asker's own
	// machine's, so the chat holding it is there too, and it is not described
	// as somewhere else.
	if said := holder.Describe(); !strings.Contains(said, "claude since") || strings.Contains(said, "another machine") {
		t.Errorf("it describes the holder as %q", said)
	}
	if free, err := client.Holding(t.Context(), "nobody@laptop1"); err != nil {
		t.Fatal(err)
	} else if free.Held {
		t.Errorf("a name nobody holds is %+v", free)
	}

	sender := mailbox.Caller{Name: "boss", Machine: "vps", Tool: "claude",
		Instance: "3333333333333333", Via: "local", PID: os.Getpid()}
	if _, err := box.Claim(t.Context(), sender); err != nil {
		t.Fatal(err)
	}
	if _, err := box.Send(t.Context(), sender, "chat-a@laptop1", "the parser is done", ""); err != nil {
		t.Fatal(err)
	}

	waiting, err := client.Unread(t.Context(), "chat-a@laptop1", 0)
	if err != nil {
		t.Fatal(err)
	}
	if waiting.LastSeq != 1 || len(waiting.Messages) != 1 {
		t.Fatalf("what is waiting is %+v", waiting)
	}
	if waiting.Messages[0].Body != "the parser is done" {
		t.Errorf("the message is %+v", waiting.Messages[0])
	}
	// A peek marks nothing: asked again, it is still there.
	if again, err := client.Unread(t.Context(), "chat-a@laptop1", 0); err != nil {
		t.Fatal(err)
	} else if len(again.Messages) != 1 {
		t.Errorf("asking consumed it: %+v", again)
	}
	_ = running
}

// The relay is what a coding tool starts on a connected machine. It offers the
// same tools as a local mnemo and every call goes to the server.
func TestTheRelayOffersTheSameToolsAndForwardsEveryCall(t *testing.T) {
	_, client, box := pair(t, "chat-a")
	relay := NewRelay(client)
	defer relay.Close()

	session := connected(t, relay)

	listed, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	offered := map[string]bool{}
	for _, tool := range listed.Tools {
		offered[tool.Name] = true
	}
	for _, want := range []string{"mnemo_status", "mnemo_load_project", "mailbox_peers", "mailbox_send"} {
		if !offered[want] {
			t.Errorf("the relay does not offer %s", want)
		}
	}

	// A call lands on the server: the answer is about the server's files and
	// says so, and it treats this machine as the caller.
	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "mnemo_status"})
	if err != nil {
		t.Fatalf("a forwarded call: %v", err)
	}
	said := textOf(t, result)
	if !strings.Contains(said, "served by: vps") {
		t.Errorf("the answer is not the server's:\n%s", said)
	}
	if !strings.Contains(said, "machine: laptop1") {
		t.Errorf("the answer does not take this machine as the caller:\n%s", said)
	}

	// And a mailbox call really reaches the server's mailbox, which is the one
	// thing a connected machine must never do locally.
	sender := mailbox.Caller{Name: "boss", Machine: "vps", Tool: "claude",
		Instance: "3333333333333333", Via: "local", PID: os.Getpid()}
	if _, err := box.Claim(t.Context(), sender); err != nil {
		t.Fatal(err)
	}
	result, err = session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "mailbox_send",
		Arguments: map[string]any{"to": "boss@vps", "body": "from the other machine"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("sending through the relay: %s", textOf(t, result))
	}
	delivered, err := box.Read(t.Context(), sender)
	if err != nil {
		t.Fatal(err)
	}
	if len(delivered.Messages) != 1 || delivered.Messages[0].From != "chat-a@laptop1" {
		t.Fatalf("the server's mailbox holds %+v", delivered.Messages)
	}
}

// What the server says comes back exactly as the server said it, including a
// refusal: a relay that reinterpreted an answer would be a second place where
// the contract lives.
func TestARefusalFromTheServerArrivesUnchanged(t *testing.T) {
	_, client, _ := pair(t, "chat-a")
	relay := NewRelay(client)
	defer relay.Close()
	session := connected(t, relay)

	result, err := session.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "mailbox_send",
		Arguments: map[string]any{"to": "nobody-at-all", "body": "hello"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.IsError {
		t.Fatal("a send to nobody was accepted")
	}
	said := textOf(t, result)
	if !strings.Contains(said, "Nobody called 'nobody-at-all' has appeared yet") {
		t.Errorf("the refusal reads:\n%s", said)
	}
}

// A call that cannot reach the server is a refusal that says which of the two
// things happened, because the agent has to do a different thing about each.
func TestACallThatCannotReachTheServerSaysWhetherItWasSent(t *testing.T) {
	_, client, _ := pair(t, "chat-a")
	client.Connection.LocalPort = freePort(t)
	woken := 0
	relay := NewRelay(client)
	relay.WakeTunnel = func(context.Context) { woken++ }
	defer relay.Close()

	result, err := relay.Call(t.Context(), "mnemo_status", nil)
	if err == nil {
		t.Fatalf("a dead server answered: %+v", result)
	}
	var notSent *NotSent
	if !asNotSent(err, &notSent) {
		t.Fatalf("it gave %T: %v", err, err)
	}
	for _, want := range []string{"cannot reach the server on vps", "Nothing was done, here or there",
		"mnemo connect"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}

	// The tunnel is prodded, and a run of failures is one problem rather than
	// twenty: starting the keeper per failed call would launch a process for
	// each one, and they would all find the lock taken anyway.
	for i := 0; i < 5; i++ {
		relay.Call(t.Context(), "mnemo_status", nil)
	}
	if woken != 1 {
		t.Errorf("the tunnel was prodded %d times for one outage", woken)
	}
}

// cut reads a request whole and then drops the connection without a word: the
// request reached the server, and whether it was carried out is not known.
func cut(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, r.Body)
	connection, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		panic(err)
	}
	connection.Close()
}

// A request that left whole and lost its answer, to a cut connection or to the
// time running out, may have been carried out, and is said to be: the caller
// that took it for one never sent would do it again. A look is the exception —
// it changes nothing, so nothing was done either way.
func TestARequestThatLeftAndLostItsAnswerMayHaveTakenEffect(t *testing.T) {
	dropping := httptest.NewServer(http.HandlerFunc(cut))
	defer dropping.Close()
	client := clientFor(t, dropping, "chat-a")

	_, err := client.Heartbeat(t.Context())
	var noAnswer *NoAnswer
	if !errors.As(err, &noAnswer) {
		t.Fatalf("a heartbeat whose connection was cut after it was sent gave %T: %v", err, err)
	}
	if !strings.Contains(err.Error(), "may or may not have taken effect") {
		t.Errorf("it reads: %v", err)
	}

	var notSent *NotSent
	if _, err := client.Holding(t.Context(), "chat-a@laptop1"); !errors.As(err, &notSent) {
		t.Errorf("a look whose connection was cut gave %T: %v", err, err)
	}

	waiting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}))
	defer waiting.Close()
	slow := clientFor(t, waiting, "chat-a")
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if _, err := slow.Heartbeat(ctx); !errors.As(err, &noAnswer) {
		t.Errorf("a heartbeat that was sent and never answered gave %T: %v", err, err)
	}
}

// The same through the relay: a tool call that reached the server and lost its
// answer is not told "nothing was done", because it may have been.
func TestARelayedCallThatLeftAndLostItsAnswerMayHaveTakenEffect(t *testing.T) {
	_, client, _ := pairBehind(t, "", func(api http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"tools/call"`) {
				r.Body = io.NopCloser(bytes.NewReader(body))
				cut(w, r)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			api.ServeHTTP(w, r)
		})
	})
	relay := NewRelay(client)
	defer relay.Close()

	_, err := relay.Call(t.Context(), "mnemo_status", nil)
	var noAnswer *NoAnswer
	if !errors.As(err, &noAnswer) {
		t.Fatalf("a call whose connection was cut after it was sent gave %T: %v", err, err)
	}
	if strings.Contains(err.Error(), "Nothing was done") {
		t.Errorf("it says nothing was done: %v", err)
	}
}

// A chat with a name holds it while it is open, and gives it back when stdin
// closes — and a chat whose name is somebody else's is told, without losing its
// memory over it.
func TestTheRelayHoldsTheNameWhileTheChatIsOpen(t *testing.T) {
	running, client, box := pair(t, "chat-a")

	// Somebody else already has the name on the server.
	other := clientFor(t, running, "chat-a")
	other.Caller.Instance = "9999999999999999"
	other.Caller.Tool = "codex"
	if refusal, err := other.Heartbeat(t.Context()); err != nil || refusal != "" {
		t.Fatalf("the first claim: refusal=%q err=%v", refusal, err)
	}

	relay := NewRelay(client)
	serving, stop := context.WithCancel(t.Context())
	ours, theirs := net.Pipe()
	done := make(chan error, 1)
	go func() { done <- relay.Serve(serving, &mcp.IOTransport{Reader: theirs, Writer: theirs}) }()

	// The claim happens before the handshake is answered, so once the chat is
	// open the refused claim has been made; what the agent is told about it is
	// the server's to say, in TestANameRefusedOnTheServerCannotBeUsedThroughIt.
	tool := mcp.NewClient(&mcp.Implementation{Name: "a-coding-tool", Version: "v0"}, nil)
	session, err := tool.Connect(t.Context(), &mcp.IOTransport{Reader: ours, Writer: ours}, nil)
	if err != nil {
		t.Fatalf("opening the chat: %v", err)
	}
	session.Close()

	stop()
	ours.Close()
	theirs.Close()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the relay did not stop when the chat went away")
	}

	// The name that was not ours is still theirs: a chat that was refused must
	// not release somebody else's hold on the way out.
	if occupant, live, err := box.Occupied(context.Background(), "chat-a@laptop1"); err != nil {
		t.Fatal(err)
	} else if !live || occupant.Tool != "codex" {
		t.Errorf("after our chat closed the holder is %+v live=%v", occupant, live)
	}
}

// A chat whose name was refused on the server is told so in its identity line,
// and the server refuses its mailbox calls: it may not read the post of the chat
// that has the name, which would mark it read where that chat never sees it.
func TestANameRefusedOnTheServerCannotBeUsedThroughIt(t *testing.T) {
	running, client, box := pair(t, "chat-a")

	other := clientFor(t, running, "chat-a")
	other.Caller.Instance = "9999999999999999"
	other.Caller.Tool = "codex"
	if refusal, err := other.Heartbeat(t.Context()); err != nil || refusal != "" {
		t.Fatalf("the first claim: refusal=%q err=%v", refusal, err)
	}
	sender := mailbox.Caller{Name: "boss", Machine: "vps", Tool: "claude",
		Instance: "3333333333333333", Via: "local", PID: os.Getpid()}
	if _, err := box.Claim(t.Context(), sender); err != nil {
		t.Fatal(err)
	}
	if _, err := box.Send(t.Context(), sender, "chat-a@laptop1", "for the chat that has the name", ""); err != nil {
		t.Fatal(err)
	}

	relay := NewRelay(client)
	defer relay.Close()
	session := connected(t, relay)

	read, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "mailbox_read"})
	if err != nil {
		t.Fatal(err)
	}
	if !read.IsError || !strings.Contains(textOf(t, read), "chat-a@laptop1 is already open in codex since") {
		t.Errorf("a chat that was refused its name read under it:\n%s", textOf(t, read))
	}
	peers, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: "mailbox_peers"})
	if err != nil {
		t.Fatal(err)
	}
	if said := textOf(t, peers); !strings.Contains(said, "warning: chat-a@laptop1 is already open in codex since") {
		t.Errorf("the identity line does not say the name was lost:\n%s", said)
	}

	// The message is still there for the chat that holds the name.
	holder := mailbox.Caller{Name: "chat-a", Machine: "laptop1", Tool: "codex",
		Instance: "9999999999999999", Via: "remote"}
	if got, err := box.Read(t.Context(), holder); err != nil || len(got.Messages) != 1 {
		t.Errorf("the holder's post is %+v, %v", got.Messages, err)
	}
}

// The relay asks the api number before it forwards anything: its tool list is
// its own, and it is the server's only when the numbers agree.
func TestTheRelayRefusesAServerOnAnotherApi(t *testing.T) {
	var forwarded atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mcp" {
			forwarded.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"version":"9.9.9","api":%d,"machine":"vps"}`, build.API+1)
	}))
	defer elsewhere.Close()
	relay := NewRelay(clientFor(t, elsewhere, ""))
	defer relay.Close()

	_, err := relay.Call(t.Context(), "mnemo_status", nil)
	if err == nil || !strings.Contains(err.Error(), "mnemo update") {
		t.Errorf("a server on another api was given the call: %v", err)
	}
	if forwarded.Load() {
		t.Error("the call was sent to a server on another api")
	}
}

// connected opens an in-process MCP client against a relay, which is what a
// coding tool does over stdio.
func connected(t *testing.T, relay *Relay) *mcp.ClientSession {
	t.Helper()
	ours, theirs := net.Pipe()
	go func() {
		// The relay owns one side; its failure is the test's failure only if
		// the client cannot talk to it, which the client reports itself.
		_ = relay.Serve(t.Context(), &mcp.IOTransport{Reader: theirs, Writer: theirs})
	}()
	client := mcp.NewClient(&mcp.Implementation{Name: "a-coding-tool", Version: "v0"}, nil)
	session, err := client.Connect(t.Context(), &mcp.IOTransport{Reader: ours, Writer: ours}, nil)
	if err != nil {
		t.Fatalf("connecting to the relay: %v", err)
	}
	t.Cleanup(func() { session.Close() })
	return session
}

func textOf(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	var said []string
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			said = append(said, text.Text)
		}
	}
	return strings.Join(said, "\n")
}

// freePort is a port nothing is listening on, for the failures that have to be
// tested: a tunnel that is down looks exactly like this.
func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	return port
}

// asNotSent is errors.As, named for what it asks: did the request never leave.
func asNotSent(err error, into **NotSent) bool { return errors.As(err, into) }

// A machine whose credential was revoked is told so, by the relay and by the
// health check alike, with what to run and where — and not that the connection
// dropped, which would send somebody to look at a tunnel that is fine.
func TestARevokedMachineIsToldToPairAgain(t *testing.T) {
	running, client, _ := pair(t, "")
	relay := NewRelay(client)
	defer relay.Close()
	// A session made while the credential still worked: the revoke has to be
	// noticed on a call, not only when a session opens.
	if _, err := relay.Call(t.Context(), "mnemo_status", nil); err != nil {
		t.Fatalf("before the revoke: %v", err)
	}

	keeper, _ := keepers.Load(running.URL)
	if revoked, err := keeper.(*access.Access).Revoke(t.Context(), "laptop1"); err != nil || !revoked {
		t.Fatalf("revoking laptop1: %v %v", revoked, err)
	}

	_, err := relay.Call(t.Context(), "mnemo_status", nil)
	var unaccepted *Unaccepted
	if !errors.As(err, &unaccepted) {
		t.Fatalf("a call after the revoke came back as %T: %v", err, err)
	}
	// Said to the agent, which cannot pair a machine: it is told to tell the user.
	// The person's wording is the terminal's to choose, never the relay's.
	for _, want := range []string{"does not accept this machine's credential",
		"Tell the user to run mnemo server invite on vps", "mnemo connect --pair", "Nothing was done"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the relay's refusal does not say %q: %v", want, err)
		}
	}

	if _, err := client.Reachable(t.Context()); !errors.As(err, &unaccepted) {
		t.Errorf("the health check after the revoke: %v", err)
	}
}
