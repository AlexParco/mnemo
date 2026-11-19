// Package remote is the half of a connection that runs on the machine without
// the files: the client that talks to a mnemo server over the tunnel, and the
// relay a coding tool starts instead of a local server.
//
// The one rule that shapes all of it: a connected machine never falls back to
// its own files. A client that quietly wrote to its own mailbox would split the
// conversation in two without anybody noticing, and the two halves would never
// be reconciled — so a call that cannot reach the server is a refusal that says
// so, and never an answer from somewhere else.
package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"

	"github.com/AlexParco/mnemo/internal/build"
	"github.com/AlexParco/mnemo/internal/config"
	"github.com/AlexParco/mnemo/internal/mailbox"
)

// Timeout is how long any one request to the server is given.
//
// Longer than a wait, which the server holds for up to 55 seconds, and short
// enough that a dead tunnel is noticed within a tool call rather than at the
// end of one.
const Timeout = 70 * time.Second

// HealthTimeout is how long the check that the server is there is given. It is
// short because everything does it before anything else: a chat opening, a
// message being sent, a watcher looking.
const HealthTimeout = 2 * time.Second

// Client is one connected machine's way to its server.
type Client struct {
	// Connection is where the server is and this machine's credential for it.
	// It is the resolved config, so nothing here reads the config file itself.
	Connection config.Connection
	// Caller is who this machine says it is, on every request. The machine must
	// be the one the credential was issued to, or the server refuses; the agent
	// is identification and not authorisation.
	Caller mailbox.Caller

	http *http.Client
}

// New builds a client for a connection.
func New(connection config.Connection, caller mailbox.Caller) *Client {
	return &Client{
		Connection: connection,
		Caller:     caller,
		http:       &http.Client{Timeout: Timeout},
	}
}

// Endpoint is where the MCP calls go. It is this end of the tunnel: the server's
// own port is on its loopback and unreachable from here.
func (c *Client) Endpoint() string {
	return "http://" + c.Connection.Address() + "/mcp"
}

// Health is the version and the api number the server answers with.
type Health struct {
	Version string `json:"version"`
	API     int    `json:"api"`
	Machine string `json:"machine"`
}

// Reachable checks that the server is there and speaks the same api.
//
// Every part that needs the server calls this first, which is why it is cheap
// and has its own short timeout. The api check is the reason it returns the
// health rather than only an error: two machines with different numbers cannot
// understand each other's answers, and the one that is older has to be told to
// update rather than left to fail in some other way later.
func (c *Client) Reachable(ctx context.Context) (Health, error) {
	ctx, cancel := context.WithTimeout(ctx, HealthTimeout)
	defer cancel()

	var health Health
	status, body, err := c.do(ctx, http.MethodGet, "/v1/health", nil)
	if err != nil {
		return health, err
	}
	if refused := c.refused(status, body); refused != nil {
		return health, refused
	}
	if status != http.StatusOK {
		return health, fmt.Errorf("the server on %s answered %d to a health check: %s",
			c.Connection.Machine, status, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, &health); err != nil {
		return health, fmt.Errorf("the server on %s answered something that is not a health check: %s",
			c.Connection.Machine, strings.TrimSpace(string(body)))
	}
	if health.API != build.API {
		return health, fmt.Errorf("this machine speaks api %d and the server on %s speaks api %d, so they "+
			"cannot understand each other. Run mnemo update on whichever of the two is older — this one is "+
			"mnemo %s", build.API, c.Connection.Machine, health.API, build.Version)
	}
	return health, nil
}

// Heartbeat claims the caller's name on the server, or renews it.
//
// A remote holder lives on a lease because the server cannot see this machine's
// processes. The refusal, when the name is somebody else's, is handed back as a
// sentence rather than an error: a chat carries on without its mailbox — losing
// the mailbox is not losing the memory — and the server says it in the identity
// line, while a terminal command stops with it.
func (c *Client) Heartbeat(ctx context.Context) (string, error) {
	asked := map[string]any{
		"agent": c.Caller.Name, "machine": c.Caller.Machine, "tool": c.Caller.Tool,
		"instance": c.Caller.Instance, "pid": c.Caller.PID,
	}
	status, body, err := c.do(ctx, http.MethodPost, "/v1/mailbox/heartbeat", asked)
	if err != nil {
		return "", err
	}
	switch status {
	case http.StatusOK:
		return "", nil
	case http.StatusConflict:
		var refused struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(body, &refused); err != nil || refused.Error == "" {
			return "", fmt.Errorf("the server refused the name %s and did not say why", c.Caller.Address())
		}
		// Handed back as the message, not as an error: the caller shows it to
		// the agent and carries on without a mailbox.
		return refused.Error, nil
	default:
		return "", fmt.Errorf("the server on %s answered %d to a heartbeat: %s",
			c.Connection.Machine, status, strings.TrimSpace(string(body)))
	}
}

// Release gives the name back. It is sent when a chat closes, with a short
// timeout: the chat is already going, and the lease would free the name anyway.
func (c *Client) Release(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_, _, err := c.do(ctx, http.MethodPost, "/v1/mailbox/release",
		map[string]any{"instance": c.Caller.Instance})
	return err
}

// Holder says whether an address is held on the server, which is what
// `mnemo run` asks before it opens a chat on this machine.
type Holder struct {
	Held  bool      `json:"held"`
	Tool  string    `json:"tool"`
	Since time.Time `json:"since"`
}

// Describe is the holder in the words a refusal uses, so a person reads the
// same sentence whether the mailbox is local or on the server.
func (h Holder) Describe() string {
	return mailbox.Occupant{Tool: h.Tool, Since: h.Since}.Describe()
}

// Holding asks who has an address.
func (c *Client) Holding(ctx context.Context, address string) (Holder, error) {
	var holder Holder
	status, body, err := c.do(ctx, http.MethodGet, "/v1/mailbox/holder?address="+address, nil)
	if err != nil {
		return holder, err
	}
	if status != http.StatusOK {
		return holder, fmt.Errorf("the server on %s answered %d: %s",
			c.Connection.Machine, status, strings.TrimSpace(string(body)))
	}
	return holder, json.Unmarshal(body, &holder)
}

// Waiting is what a watcher asks for: the top of the log and what is unread.
type Waiting struct {
	LastSeq  int               `json:"last_seq"`
	Messages []mailbox.Message `json:"messages"`
}

// Unread is the server's peek, for `mnemo watch` on a connected machine. It
// records nobody and marks nothing read, exactly as the local one does.
func (c *Client) Unread(ctx context.Context, address string, after int) (Waiting, error) {
	var waiting Waiting
	path := fmt.Sprintf("/v1/mailbox/unread?address=%s&after=%d", address, after)
	status, body, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return waiting, err
	}
	if status != http.StatusOK {
		return waiting, fmt.Errorf("the server on %s answered %d: %s",
			c.Connection.Machine, status, strings.TrimSpace(string(body)))
	}
	return waiting, json.Unmarshal(body, &waiting)
}

// Head is the commit the server's store is at, for the save reminder: a save a
// connected chat makes lands there, and nowhere on this machine.
func (c *Client) Head(ctx context.Context) (string, error) {
	status, body, err := c.do(ctx, http.MethodGet, "/v1/store/head", nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("the server on %s answered %d: %s",
			c.Connection.Machine, status, strings.TrimSpace(string(body)))
	}
	var head struct {
		Head string `json:"head"`
	}
	return head.Head, json.Unmarshal(body, &head)
}

// Paired is what pairing hands back: this machine's credential, the server's
// label, and whether this label had a credential before, which now no longer
// works.
type Paired struct {
	Credential string `json:"credential"`
	Machine    string `json:"machine"`
	Replaced   bool   `json:"replaced"`
}

// Pair trades an invitation for this machine's credential. It is the one request
// sent without a credential, because it is how one is got.
//
// The api number goes with it, so a server this binary cannot work with refuses
// before it spends the invitation.
func (c *Client) Pair(ctx context.Context, invitation string) (Paired, error) {
	var paired Paired
	status, body, err := c.do(ctx, http.MethodPost, "/v1/pair", map[string]any{
		"invitation": invitation, "machine": c.Caller.Machine, "api": build.API,
	})
	if err != nil {
		return paired, err
	}
	if status != http.StatusOK {
		var refused struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(body, &refused) != nil || refused.Error == "" {
			refused.Error = strings.TrimSpace(string(body))
		}
		return paired, &PairRefused{Machine: c.Connection.Machine, Said: refused.Error}
	}
	if err := json.Unmarshal(body, &paired); err != nil || paired.Credential == "" {
		return paired, fmt.Errorf("the server on %s answered the pairing with something that is not a "+
			"credential: %s", c.Connection.Machine, strings.TrimSpace(string(body)))
	}
	return paired, nil
}

// PairRefused is the server turning a pairing down: a code it did not issue, one
// that expired or was used, a label it cannot take, or an api it does not speak.
// Its sentence is the server's, because the server is the one that knows.
type PairRefused struct {
	Machine string
	Said    string
}

func (e *PairRefused) Error() string {
	return fmt.Sprintf("the server on %s refused the pairing: %s", e.Machine, e.Said)
}

// Unaccepted is the server refusing this machine's credential: unknown, which is
// a 401, or another machine's, which is a 403. The tunnel is fine — something
// answered through it — so nothing about the connection can fix it, and the
// sentence says what does.
type Unaccepted struct {
	Machine string
	Status  int
	// Said is the server's own sentence, which for a 403 is the one to show.
	Said string
}

// Error is the refusal as the relay hands it to an agent, which is not the one
// who can pair a machine: it is told to tell the user.
func (e *Unaccepted) Error() string { return e.said("Tell the user to run") }

// ToPerson is the same refusal said to the person at a terminal, who is the one
// to run the commands rather than the one to pass them on. Both wordings are
// built here, from one sentence, so that they cannot drift apart; which of the
// two is shown is decided by whoever prints it.
func (e *Unaccepted) ToPerson() string { return e.said("Run") }

func (e *Unaccepted) said(run string) string {
	if e.Status == http.StatusForbidden && e.Said != "" {
		// The server's own sentence, which already speaks to the person: a
		// machine label that changed is fixed on the machine, by whoever owns it.
		return fmt.Sprintf("The server on %s refused this machine: %s Nothing was done.", e.Machine, e.Said)
	}
	return fmt.Sprintf("The server on %s does not accept this machine's credential (it was revoked, or this "+
		"label was paired again). Nothing was done. %s mnemo server invite on %s, then mnemo connect --pair "+
		"on this machine.", e.Machine, run, e.Machine)
}

// refused is the Unaccepted for a 401 or a 403, and nil for anything else.
func (c *Client) refused(status int, body []byte) error {
	if status != http.StatusUnauthorized && status != http.StatusForbidden {
		return nil
	}
	var said struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(body, &said)
	return &Unaccepted{Machine: c.Connection.Machine, Status: status, Said: said.Error}
}

// do is every request this client makes: the credential, the caller's headers,
// and the answer read whole.
//
// The body is read into memory rather than streamed because nothing here is
// large — the largest is a mailbox read, which the server bounds — and because a
// caller that has to close a body is a caller that will one day forget.
func (c *Client) do(ctx context.Context, method, path string, body any) (int, []byte, error) {
	var payload *strings.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return 0, nil, err
		}
		payload = strings.NewReader(string(encoded))
	}

	var request *http.Request
	var err error
	url := "http://" + c.Connection.Address() + path
	if payload != nil {
		request, err = http.NewRequestWithContext(ctx, method, url, payload)
	} else {
		request, err = http.NewRequestWithContext(ctx, method, url, nil)
	}
	if err != nil {
		return 0, nil, err
	}
	c.Headers(request.Header)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}

	request, failed := watched(request, c.Connection.Machine)
	response, err := c.http.Do(request)
	if err != nil {
		return 0, nil, failed(err)
	}
	defer response.Body.Close()
	said, err := readAll(response)
	if err != nil {
		// The server was answering, so whatever it was asked to do may have
		// happened — unless all it was asked was to look.
		return response.StatusCode, nil, failed(err)
	}
	return response.StatusCode, said, nil
}

// Headers are what every request to the server carries: the credential, and who
// is asking.
//
// The agent is left out when this chat has no name, because a name is what the
// mailbox admits and a chat without one has memory and nothing else. The
// instance always goes with it: a name is held by an instance. A machine that
// has no credential yet — the one request that is pairing — sends none.
func (c *Client) Headers(header http.Header) {
	if c.Connection.Token != "" {
		header.Set("Authorization", "Bearer "+c.Connection.Token)
	}
	header.Set("X-Mnemo-Machine", c.Caller.Machine)
	header.Set("X-Mnemo-Tool", c.Caller.Tool)
	if c.Caller.Name != "" {
		header.Set("X-Mnemo-Agent", c.Caller.Name)
		header.Set("X-Mnemo-Instance", c.Caller.Instance)
	}
}

func readAll(response *http.Response) ([]byte, error) {
	// Bounded, because the thing answering may not be mnemo at all: a proxy or
	// a captive portal on the way can answer anything, and an answer read for
	// ever is a chat that never comes back.
	const most = 8 << 20
	return io.ReadAll(io.LimitReader(response.Body, most))
}

// watched is a request that notes whether it was written in full, and failed is
// what a failure of it is: NotSent or NoAnswer.
//
// The two are told apart by what the caller has to do, and only one thing makes
// it NoAnswer: a request that can change something left whole. Before that the
// server cannot have acted on it — a connection that failed, or a body cut short
// — so nothing was done, here or there. After it, a timeout or a cut connection
// says nothing about whether it was carried out. A look (a GET: health, holder,
// unread, head) changes nothing on the server, so whether it was written does
// not matter and it is never NoAnswer: a health check that timed out did
// nothing anywhere, and a caller that only looked can simply look again.
func watched(request *http.Request, machine string) (*http.Request, func(error) error) {
	var wrote atomic.Bool
	trace := &httptrace.ClientTrace{
		// Each attempt starts unwritten: the transport may send a request again
		// on a new connection when the first never carried it.
		GetConn:      func(string) { wrote.Store(false) },
		WroteRequest: func(info httptrace.WroteRequestInfo) { wrote.Store(info.Err == nil) },
	}
	request = request.WithContext(httptrace.WithClientTrace(request.Context(), trace))
	return request, func(err error) error {
		if wrote.Load() && request.Method != http.MethodGet {
			return &NoAnswer{Machine: machine, Reason: reason(err)}
		}
		return &NotSent{Machine: machine, Reason: reason(err)}
	}
}

// NotSent is a call that never reached the server.
type NotSent struct {
	Machine string
	Reason  string
}

// Error is the refusal as the relay hands it to an agent. The relay prods the
// tunnel on every failure, which is what makes "is being restarted" true.
func (e *NotSent) Error() string {
	return fmt.Sprintf("mnemo cannot reach the server on %s (%s). Nothing was done, here or there. "+
		"The tunnel is being restarted; try again in a moment. If it keeps failing, tell the user to run "+
		"mnemo connect.", e.Machine, e.Reason)
}

// ToPerson is the same refusal said to the person at a terminal. Nothing there
// restarts the tunnel when a call fails; the next command does, because every
// one of them brings the tunnel up before it asks anything, so that is what the
// person is told to rely on.
func (e *NotSent) ToPerson() string {
	return fmt.Sprintf("mnemo cannot reach the server on %s (%s). Nothing was done, here or there. "+
		"Try again in a moment: the next command brings the tunnel back up. If it keeps failing, run "+
		"mnemo connect.", e.Machine, e.Reason)
}

// NoAnswer is a call that was sent and whose answer never came. It is a
// different sentence from NotSent because the caller has to do a different
// thing: what was asked for may have happened.
type NoAnswer struct {
	Machine string
	Reason  string
}

// Error is the agent's wording, which the relay hands over.
func (e *NoAnswer) Error() string {
	return e.said("Check with mnemo_status or mailbox_peers before trying again.")
}

// ToPerson is the same sentence said to the person at a terminal, who has
// neither tool: what they can look at is the table, where a message that arrived
// is counted until it is read. Doing it again blind could send it twice.
func (e *NoAnswer) ToPerson() string {
	return e.said("Check with mnemo peers before running it again: a message that arrived is counted " +
		"under its recipient's UNREAD until it is read.")
}

func (e *NoAnswer) said(check string) string {
	return fmt.Sprintf("The connection to the server on %s dropped while it was handling this call (%s). "+
		"It may or may not have taken effect. %s", e.Machine, e.Reason, check)
}

// reason is the short form of a network failure, for a sentence a person reads.
func reason(err error) string {
	var dns *net.DNSError
	switch {
	case err == nil:
		return "no reason given"
	case errors.As(err, &dns):
		return "the name " + dns.Name + " does not resolve"
	case strings.Contains(err.Error(), "connection refused"):
		return "nothing is listening on the tunnel's port"
	case strings.Contains(err.Error(), "context deadline exceeded"):
		return "it did not answer in time"
	default:
		return trimURL(err.Error())
	}
}

// trimURL takes the URL out of a network error, because it carries the tunnel's
// port and a path nobody reading the sentence needs.
func trimURL(said string) string {
	if at := strings.LastIndex(said, ": "); at > 0 {
		return said[at+2:]
	}
	return said
}
