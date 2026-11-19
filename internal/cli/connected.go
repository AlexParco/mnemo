package cli

import (
	"context"
	"os"
	"sync"
	"time"

	"github.com/AlexParco/mnemo/internal/config"
	"github.com/AlexParco/mnemo/internal/mailbox"
	"github.com/AlexParco/mnemo/internal/remote"
	"github.com/AlexParco/mnemo/internal/tunnel"
)

// The connected half, from the commands' side: how `serve`, `watch`, `run`,
// `peers`, `send`, `reply`, `read` and the hook reach the server when this
// machine is connected to one.
//
// Every one of them decides by the mode once, at the start, and a connected
// machine never falls back to its own files: a client that quietly wrote to its
// own mailbox would split the conversation in two, and nobody would notice
// until a reply never arrived.

// unknownTool is what a relay says it is when nothing set MNEMO_TOOL.
//
// The server needs a tool on every request, because it is what a group address
// matches. The label a client gave itself in the handshake is not used: it is
// shown and never recorded, and a header is recorded. Every entry `mnemo mcp add`
// writes sets MNEMO_TOOL, so this is a chat started by hand.
const unknownTool = "unknown"

// wakeEvery is how often a watcher's run of failures may prod the tunnel: once
// per outage rather than once per failure, the same rule the relay keeps.
const wakeEvery = 10 * time.Second

// link is one command's way to the server: the client that talks to it, and
// the keeper that brings the tunnel up when it is down.
type link struct {
	client *remote.Client
	keeper *tunnel.Keeper

	mu       sync.Mutex
	lastWake time.Time
}

// connectedLink builds the link for a connected machine. The caller is who every
// request says it is.
func connectedLink(resolved config.Settings, caller mailbox.Caller) *link {
	return &link{
		client: remote.New(*resolved.Connection, caller),
		keeper: tunnel.New(resolved.Paths, tunnel.Options{}),
	}
}

// terminalCaller is a terminal command on a connected machine: its own instance,
// reaching the mailbox from another machine.
func terminalCaller(machine, name string) mailbox.Caller {
	return mailbox.Caller{
		Name: name, Machine: machine, Tool: "terminal",
		Instance: mailbox.Instance(), Via: "remote", PID: os.Getpid(),
	}
}

// reach is what every part that needs the server does first: the health check,
// the tunnel brought up when that fails, and then the api number.
//
// The keeper's check only asks whether something answers through the forward;
// whether it speaks this binary's api is asked here, because a tunnel cannot
// cause that disagreement and the person has to be told to update instead.
//
// Every caller is a command a person typed, so a refusal comes back in the
// person's words.
func (l *link) reach(ctx context.Context) error {
	if err := l.keeper.Reach(ctx); err != nil {
		return err
	}
	_, err := l.client.Reachable(ctx)
	return asCommand(err)
}

// wake prods the tunnel without waiting for it.
//
// It is the relay's, which has already failed and has an answer to give: a call
// that did not get through says so at once, with "the tunnel is being
// restarted", and that sentence has to be true. Waiting here would hold the
// agent's call for up to ten seconds for a refusal it could have had straight
// away. How often it may run is the relay's to decide, and it decides once
// every ten seconds.
func (l *link) wake(context.Context) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), tunnel.ReadyWait+2*tunnel.HealthTimeout)
		defer cancel()
		_ = l.keeper.Reach(ctx)
	}()
}

// wakeAndWait is wake for a caller with nothing better to do than wait: the
// watcher, which only looks again in two seconds anyway. It keeps the limit
// itself, because no relay stands in front of it.
func (l *link) wakeAndWait(ctx context.Context) {
	l.mu.Lock()
	recently := time.Since(l.lastWake) < wakeEvery
	if !recently {
		l.lastWake = time.Now()
	}
	l.mu.Unlock()
	if !recently {
		_ = l.keeper.Reach(ctx)
	}
}
