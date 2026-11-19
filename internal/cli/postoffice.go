package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AlexParco/mnemo/internal/config"
	"github.com/AlexParco/mnemo/internal/mailbox"
	"github.com/AlexParco/mnemo/internal/mcpserver"
	"github.com/AlexParco/mnemo/internal/remote"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// postOffice is the mailbox a terminal command acts on: this machine's own, or
// the server's when this machine is connected.
//
// The commands are written once against this, so that what a person sees — the
// table, the sent line, the messages, the refusals translated into commands — is
// the same whichever mailbox answered. Only where the answer comes from differs.
type postOffice interface {
	// where is the first line of `peers`: whose mailbox this is, so there is
	// never a doubt about which one a person is looking at.
	where(machine string) string
	peers(ctx context.Context, caller mailbox.Caller) (mailbox.Peers, error)
	// holding runs fn with the caller's name held, and gives it back after.
	holding(ctx context.Context, caller mailbox.Caller, fn func() error) error
	send(ctx context.Context, caller mailbox.Caller, to, body, project string) (mailbox.Sent, error)
	reply(ctx context.Context, caller mailbox.Caller, id, body string) (mailbox.Sent, error)
	read(ctx context.Context, caller mailbox.Caller) (mailbox.Delivery, error)
	close()
}

// officeFor opens the mailbox for a terminal command.
//
// Connected, the server is reached first — the tunnel brought up if it is down,
// and the api number checked — so that a command that cannot work says why
// before it has claimed anything.
func officeFor(ctx context.Context, resolved config.Settings, caller mailbox.Caller) (postOffice, error) {
	if resolved.Mode() != config.Connected {
		return localOffice{box: mailboxFor(resolved)}, nil
	}
	server := connectedLink(resolved, caller)
	if err := server.reach(ctx); err != nil {
		return nil, err
	}
	return &serverOffice{
		link:       server,
		relay:      remote.NewRelay(server.client),
		connection: *resolved.Connection,
	}, nil
}

// localOffice is this machine's own mailbox, called directly.
type localOffice struct{ box *mailbox.Mailbox }

func (o localOffice) where(machine string) string {
	return "mailbox on " + machine + " (local mode)"
}

func (o localOffice) peers(ctx context.Context, caller mailbox.Caller) (mailbox.Peers, error) {
	return o.box.List(ctx, caller)
}

func (o localOffice) holding(ctx context.Context, caller mailbox.Caller, fn func() error) error {
	return holding(ctx, o.box, caller, fn)
}

func (o localOffice) send(ctx context.Context, caller mailbox.Caller, to, body, project string) (mailbox.Sent, error) {
	return o.box.Send(ctx, caller, to, body, project)
}

func (o localOffice) reply(ctx context.Context, caller mailbox.Caller, id, body string) (mailbox.Sent, error) {
	return o.box.Reply(ctx, caller, id, body)
}

func (o localOffice) read(ctx context.Context, caller mailbox.Caller) (mailbox.Delivery, error) {
	return o.box.Read(ctx, caller)
}

func (o localOffice) close() {}

// serverOffice is the server's mailbox, through the same relay client a chat
// uses: the mailbox tools, called as the tool `terminal`, with their structured
// answers rendered for a person.
//
// The tools rather than endpoints of their own, because the tools are where the
// rules live — who may answer what, which address a bare name means, what a
// project slug must be — and a second way in would be a second copy of them.
type serverOffice struct {
	link       *link
	relay      *remote.Relay
	connection config.Connection
}

func (o *serverOffice) where(string) string {
	return "mailbox on " + o.connection.Machine + " (connected through " + o.connection.SSH + ")"
}

func (o *serverOffice) peers(ctx context.Context, _ mailbox.Caller) (mailbox.Peers, error) {
	var answer mcpserver.PeersOut
	if err := o.call(ctx, "mailbox_peers", nil, &answer); err != nil {
		return mailbox.Peers{}, err
	}
	peers := mailbox.Peers{Machine: answer.Machine}
	for _, row := range answer.Peers {
		var seen time.Time
		if row.LastSeen != "" {
			// A stamp that does not parse is shown as never rather than as a
			// made-up time: it came from the server, and the table is read by eye.
			seen, _ = time.Parse(mailbox.Stamp, row.LastSeen)
		}
		peers.Peers = append(peers.Peers, mailbox.Peer{
			Address: row.Address, Tool: row.Tool, Live: row.Status == "live",
			Unread: row.Unread, LastSeen: seen, Caller: row.You,
		})
	}
	return peers, nil
}

// holding claims the name on the server for as long as the command runs, with
// the heartbeat a chat on this machine claims it with: a terminal command and a
// chat are the same kind of thing, and one refuses the other in the same words.
func (o *serverOffice) holding(ctx context.Context, caller mailbox.Caller, fn func() error) error {
	// Given back on the way out, including on a failure, and with its own short
	// timeout: the lease would free it anyway, but in forty-five seconds rather
	// than now. Registered before the heartbeat's answer is looked at, because a
	// heartbeat whose answer was lost may still have claimed the name; the
	// server gives back only what this instance holds, so a release after a
	// refusal frees nothing that is somebody else's.
	defer func() { _ = o.link.client.Release(context.WithoutCancel(ctx)) }()
	refusal, err := o.link.client.Heartbeat(ctx)
	if err != nil {
		return asCommand(err)
	}
	if refusal != "" {
		return asCommand(&mailbox.Refusal{Message: refusal})
	}
	return fn()
}

func (o *serverOffice) send(ctx context.Context, _ mailbox.Caller, to, body, project string) (mailbox.Sent, error) {
	arguments := map[string]any{"to": to, "body": body}
	if project != "" {
		arguments["project"] = project
	}
	var answer mcpserver.SentOut
	if err := o.call(ctx, "mailbox_send", arguments, &answer); err != nil {
		return mailbox.Sent{}, err
	}
	return mailbox.Sent{Message: answer.Message, Warning: answer.Warning}, nil
}

func (o *serverOffice) reply(ctx context.Context, _ mailbox.Caller, id, body string) (mailbox.Sent, error) {
	var answer mcpserver.SentOut
	if err := o.call(ctx, "mailbox_reply", map[string]any{"id": id, "body": body}, &answer); err != nil {
		return mailbox.Sent{}, err
	}
	return mailbox.Sent{Message: answer.Message, Warning: answer.Warning}, nil
}

func (o *serverOffice) read(ctx context.Context, _ mailbox.Caller) (mailbox.Delivery, error) {
	var answer mcpserver.ReadOut
	if err := o.call(ctx, "mailbox_read", nil, &answer); err != nil {
		return mailbox.Delivery{}, err
	}
	return mailbox.Delivery{Messages: answer.Messages, Left: answer.Left}, nil
}

func (o *serverOffice) close() { _ = o.relay.Close() }

// call runs one mailbox tool on the server and decodes its structured answer.
//
// A refusal is the server's own sentence, kept a refusal so the exit status
// says so; the tool names in it are translated by the command like any other.
// An answer with no structured part is a server this binary does not
// understand, which the api number is meant to prevent, so it is said plainly
// rather than printed as an empty table.
func (o *serverOffice) call(ctx context.Context, tool string, arguments map[string]any, into any) error {
	result, err := o.relay.Call(ctx, tool, arguments)
	if err != nil {
		return err
	}
	if result.IsError {
		said := textOf(result)
		if strings.HasPrefix(said, "mnemo failed unexpectedly") {
			return errors.New(said)
		}
		return &mailbox.Refusal{Message: said}
	}
	if result.StructuredContent == nil {
		return fmt.Errorf("the server on %s answered %s with no structured part, so there is nothing to "+
			"print. Run mnemo update on whichever of the two machines is older", o.connection.Machine, tool)
	}
	encoded, err := json.Marshal(result.StructuredContent)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(encoded, into); err != nil {
		return fmt.Errorf("the server on %s answered %s in a shape this mnemo cannot read: %w",
			o.connection.Machine, tool, err)
	}
	return nil
}

// textOf is the text of a result, block by block.
func textOf(result *mcp.CallToolResult) string {
	var said []string
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			said = append(said, text.Text)
		}
	}
	return strings.Join(said, "\n")
}
