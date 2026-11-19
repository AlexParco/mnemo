// Package cli is mnemo's commands. It is the only package that writes to a
// terminal and decides what the process does. Settings reach the other packages
// through config, which reads the environment once; the few packages that read a
// variable of their own are listed in docs/architecture.md.
package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"

	"github.com/AlexParco/mnemo/internal/build"
	"github.com/AlexParco/mnemo/internal/config"
	"github.com/AlexParco/mnemo/internal/lock"
	"github.com/AlexParco/mnemo/internal/mailbox"
	"github.com/AlexParco/mnemo/internal/mcpserver"
	"github.com/AlexParco/mnemo/internal/memory"
	"github.com/AlexParco/mnemo/internal/remote"
	"github.com/AlexParco/mnemo/internal/selfupdate"
	"github.com/AlexParco/mnemo/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"
)

// Version is the binary's version. It lives in internal/build, which the HTTP
// server and the relay also read, and is kept here as a name the commands
// already use.
var Version = build.Version

// flags are the overrides every command accepts, because a person debugging
// where their memory went needs to be able to point at another store without
// editing a file.
var flags config.Overrides

// usageError marks a failure that is the caller's typing rather than mnemo's
// doing, so a script can tell them apart.
type usageError struct{ error }

func usage(format string, args ...any) error { return usageError{fmt.Errorf(format, args...)} }

// exactly is cobra's ExactArgs, reporting a usage error rather than a plain one:
// the wrong number of arguments is the caller's typing, not mnemo failing.
func exactly(n int, shape string) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) == n {
			return nil
		}
		return usage("this takes %s, and %d were given", shape, len(args))
	}
}

// noArgs is cobra's NoArgs, as a usage error.
func noArgs(_ *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	return usage("this takes no arguments, and %d were given", len(args))
}

// Execute runs mnemo and returns the process's exit code.
func Execute(ctx context.Context) int {
	// A Windows update leaves the binary it replaced beside the new one,
	// because that process was running out of it. Every command clears what is
	// no longer running; only Windows ever leaves one.
	if runtime.GOOS == "windows" {
		selfupdate.RemoveOldExecutable("")
	}
	root := &cobra.Command{
		Use:   "mnemo",
		Short: "Shared memory and a mailbox for coding agents",
		Long: "mnemo keeps a person's project memory as plain text in a git store of their own, shared across " +
			"their machines, and serves it to coding agents over MCP.\n\n" +
			"Getting started\n" +
			"  mnemo mcp add                          register mnemo in the tools on this machine\n" +
			"  mnemo mcp status                       what is registered, and where the store is\n" +
			"  mnemo config                           where your memory is, and why\n" +
			"  mnemo config set store.remote <url>    a git hub to share it between machines\n" +
			"then open a chat in that tool and ask it to save this project's context.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	// --version prints the same line as the command, because somebody who types
	// one and gets a different answer from the other has to wonder which is true.
	root.SetVersionTemplate(build.Line() + "\n")
	root.Version = build.Version

	root.PersistentFlags().StringVar(&flags.Store, "store", "", "use this store instead of the configured one")
	root.PersistentFlags().StringVar(&flags.Machine, "machine", "", "label for this machine")
	root.PersistentFlags().StringVar(&flags.Lang, "lang", "", "language mnemo writes in: en or es")

	root.AddCommand(configCommand(), connectCommand(), disconnectCommand(), hookCommand(), mcpCommand(),
		peersCommand(), readCommand(), replyCommand(), runCommand(), sendCommand(), serveCommand(),
		serverCommand(), storeCommand(), tunnelCommand(), updateCommand(), versionCommand(),
		watchCommand())

	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "mnemo:", err)
		var wrong usageError
		if errors.As(err, &wrong) {
			return 2
		}
		return 1
	}
	return 0
}

// settings reads the config file and resolves everything once, at the start of
// a command. A setting that did not apply is said out loud on stderr: a value a
// person set and mnemo quietly dropped is worse than a refusal.
func settings() (config.Settings, error) {
	file, err := config.Load()
	if err != nil {
		return config.Settings{}, err
	}
	resolved := config.Resolve(file, flags)
	for _, ignored := range resolved.Ignored {
		fmt.Fprintln(os.Stderr, "mnemo: "+ignored)
	}
	for _, unknown := range file.Unknown() {
		fmt.Fprintf(os.Stderr, "mnemo: %s does not know the setting %q in %s\n", Version, unknown, file.Path())
	}
	return resolved, nil
}

// serve answers tool calls until the client goes away.
//
// The name is claimed before the handshake is answered, so a second chat opened
// with the same name fails at the moment somebody tries rather than later, when a
// reply has two places to go. A chat that never touches the mailbox still holds
// its name for as long as it is open.
func answerCalls(cmd *cobra.Command, resolved config.Settings) error {
	box := mailboxFor(resolved)
	call := mcpserver.Local(resolved, memoryStore(resolved), box)

	if resolved.Agent != "" && resolved.Machine != "" {
		held, err := box.Claim(cmd.Context(), call.Caller())
		if err != nil {
			// Refused because somebody else has the name: said on stderr and the
			// chat still gets its memory. Losing the mailbox is not losing the
			// memory, and refusing to start would be the worse of the two.
			fmt.Fprintln(os.Stderr, "mnemo: "+err.Error())
			// Carried into the call so the agent is told too. stderr reaches a
			// person reading logs; the agent would otherwise send under a name
			// whose replies go to the chat that holds it. Only a refusal is
			// carried: a lock that timed out is this one moment failing, not a
			// name that belongs to somebody else.
			if mailbox.IsRefusal(err) {
				call.ClaimRefusal = err.Error()
			}
		} else {
			fmt.Fprintf(os.Stderr, "mnemo: holding %s for this chat.\n", held.Address)
			defer func() { _ = box.Release(context.Background(), call.Caller()) }()
		}
	}
	return mcpserver.Serve(cmd.Context(), Version, call, &mcp.StdioTransport{})
}

// relayCalls is `mnemo serve` on a connected machine: the relay, over stdio.
//
// The tunnel is brought up before the handshake is answered, because the claim
// on the name is made then and a claim that cannot get through leaves the name
// free for fifteen seconds. A server that cannot be reached does not stop the
// chat from opening: the relay still answers the handshake and the tool list,
// and every call says the server cannot be reached until it can. A chat that
// failed to start would say nothing at all to the agent, and the agent is the
// one who has to tell the user.
func relayCalls(cmd *cobra.Command, resolved config.Settings) error {
	machine, err := resolved.RequireMachine()
	if err != nil {
		return err
	}
	tool := resolved.Tool
	if tool == "" {
		tool = unknownTool
	}
	server := connectedLink(resolved, mailbox.Caller{
		Name: resolved.Agent, Machine: machine, Tool: tool,
		Instance: mailbox.Instance(), Via: "remote", PID: os.Getpid(),
	})
	if err := server.keeper.Reach(cmd.Context()); err != nil {
		// stderr reaches a person reading the tool's logs; the agent hears it
		// from the first call it makes.
		fmt.Fprintln(os.Stderr, "mnemo: "+err.Error())
	}

	relay := remote.NewRelay(server.client)
	relay.WakeTunnel = server.wake
	defer relay.Close()
	return relay.Serve(cmd.Context(), &mcp.StdioTransport{})
}

// mailboxFor builds this machine's mailbox.
//
// Built here for the same reason the store is: choosing where the lock lives and
// which machine this is are facts about the machine, not about the mailbox.
func mailboxFor(resolved config.Settings) *mailbox.Mailbox {
	return mailbox.New(resolved.Paths.Mailbox, resolved.Machine, mailbox.Options{
		Locker: lock.New(resolved.Paths.Locks),
		// The mailbox does not read the store; it asks.
		ProjectExists: func(slug string) bool {
			return memory.ProjectExists(resolved.Paths.Store, slug)
		},
	})
}

// memoryStore builds the store the write tools act through.
//
// It is built here and not inside mcpserver because building one means choosing
// where the lock file lives, and that is a fact about this machine. A server
// answering for other machines makes the same choice for itself.
func memoryStore(resolved config.Settings) *store.Store {
	return store.New(resolved.Paths.Store, store.Options{
		Locker: lock.New(resolved.Paths.Locks),
		Remote: resolved.Remote,
	})
}

func serveCommand() *cobra.Command {
	var overHTTP bool
	command := &cobra.Command{
		Use:   "serve",
		Short: "Answer MCP tool calls on stdin and stdout",
		Long: "Started by the tool that opened the chat, never by hand. stdout carries the protocol, so nothing " +
			"else may be written there; anything mnemo has to say goes to stderr.",
		// Hidden, and a contract with the plugin: the interface of this command
		// has to keep working across releases, because a plugin and a binary of
		// different versions can meet.
		Hidden: true,
		Args:   noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := settings()
			if err != nil {
				return err
			}
			// Refuse rather than serve against nowhere. Serving would answer
			// every call successfully while writing into the directory the
			// agent was started in.
			if _, err := resolved.RequireStore(); err != nil {
				return err
			}
			// The store is not created here. A chat that only reads gets an
			// answer saying there is nothing saved yet, which is true, and the
			// first write is what brings a store into being.
			if overHTTP {
				return serveOverHTTP(cmd, resolved)
			}
			// Decided once, here: a chat keeps the mode it opened in, and a
			// connected one never touches this machine's files.
			if resolved.Mode() == config.Connected {
				return relayCalls(cmd, resolved)
			}
			return answerCalls(cmd, resolved)
		},
	}
	command.Flags().BoolVar(&overHTTP, "http", false,
		"answer on 127.0.0.1 for other machines, instead of on stdin and stdout")
	return command
}

func versionCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print mnemo's version",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), build.Line())
			return err
		},
	}
}
