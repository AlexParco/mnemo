package cli

import (
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"text/tabwriter"

	"github.com/AlexParco/mnemo/internal/access"
	"github.com/AlexParco/mnemo/internal/config"
	"github.com/AlexParco/mnemo/internal/service"
	"github.com/spf13/cobra"
)

// `mnemo server` is the machine that stays on: the one whose memory and mailbox
// the others reach.
//
// Everything here is about the service, because a server that only runs while
// somebody is logged in is not a server, and about who may use it: an invitation
// per machine, a credential per machine, and a way to take one back.

// DefaultPort is where a server listens. It is on loopback, so the only way it
// clashes with anything is another mnemo on the same machine.
const DefaultPort = 7433

func serverCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "server",
		Short: "The machine that stays on, which other machines reach",
		Long: "A server is a mnemo that keeps the memory and answers for it over an SSH tunnel. It runs as a " +
			"service, so it is there after a reboot and while nobody is logged in. Each machine that uses it " +
			"pairs once, with a code from setup or invite, and gets a credential of its own.",
	}
	command.AddCommand(serverSetupCommand(), serverInviteCommand(), serverClientsCommand(),
		serverRevokeCommand(), serverRestartCommand(), serverRemoveCommand())
	return command
}

func serverSetupCommand() *cobra.Command {
	var port int
	command := &cobra.Command{
		Use:   "setup",
		Short: "Install and start the server, and print the first pairing code",
		Long: "It writes the port to the config, installs the service for this platform, waits for the server " +
			"to answer, and prints a pairing code for the first machine. A code works once, for an hour; " +
			"mnemo server invite prints one for each further machine.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return setupServer(cmd, port)
		},
	}
	command.Flags().IntVar(&port, "port", DefaultPort, "the loopback port to listen on")
	return command
}

func setupServer(cmd *cobra.Command, port int) error {
	if runtime.GOOS == "windows" {
		return fmt.Errorf("mnemo cannot install a service on Windows. `mnemo serve --http` still works " +
			"when you run it yourself, with a port in the config file")
	}
	resolved, err := settings()
	if err != nil {
		return err
	}
	machine, err := resolved.RequireMachine()
	if err != nil {
		return err
	}
	if _, err := resolved.RequireStore(); err != nil {
		return err
	}

	out := cmd.OutOrStdout()
	manager := service.New(resolved, mnemoPath())

	// Already set up: say so and say what is running. Another machine pairs
	// with a code of its own, which is what invite is for.
	if state := manager.State(); state.Installed {
		lines := []string{"a server is already set up here: " + state.Path}
		if state.RunningKnown {
			lines = append(lines, "it is "+runningWord(state.Running))
		}
		lines = append(lines,
			"mnemo server invite prints a pairing code for another machine",
			"mnemo server remove takes the service away; the store and the mailbox stay")
		return say(out, lines)
	}

	if err := portFree(port); err != nil {
		return err
	}

	// Written before the service starts, because the service reads it: it has
	// none of this shell's environment, so the config file is the only way to
	// tell it anything.
	file, err := config.Load()
	if err != nil {
		return err
	}
	file.Server.Port = port
	if err := file.Save(); err != nil {
		return err
	}

	installed, err := manager.Install()
	if err != nil {
		return err
	}
	if err := say(out, []string{installed.String()}); err != nil {
		return err
	}
	if installed.Outcome == service.Refused {
		// The port is in the config and nothing is running. Said plainly,
		// because the next command somebody runs decides which of those two
		// they fix.
		return fmt.Errorf("the service was not installed, so nothing is serving yet. The port is in the " +
			"config file: fix what is above and run mnemo server setup again")
	}

	healthy := manager.WaitHealthy(port, service.HealthTimeout)
	if err := say(out, []string{healthy.String()}); err != nil {
		return err
	}
	if healthy.Outcome == service.Refused {
		return fmt.Errorf("the service is installed but it did not answer, so no pairing code was made: a " +
			"machine would spend it on something that is not there. When it answers, run mnemo server invite")
	}
	return invite(cmd, resolved, machine, port)
}

// invite makes one invitation and prints its code.
func invite(cmd *cobra.Command, resolved config.Settings, machine string, port int) error {
	secret, expires, err := accessFor(resolved).Invite(cmd.Context())
	if err != nil {
		return err
	}
	return printCode(cmd.OutOrStdout(), pairing{Machine: machine, Port: port, Invitation: secret}, expires)
}

// accessFor is this machine's record of who may use its server.
func accessFor(resolved config.Settings) *access.Access {
	return access.New(resolved.Paths.Access, access.Options{Locks: resolved.Paths.Locks})
}

func serverInviteCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "invite",
		Short: "Print a pairing code for one more machine; it works once, for an hour",
		Long: "Each machine that uses this server pairs with a code of its own, and gets a credential of its " +
			"own for it, so one machine can later be cut off with mnemo server revoke and the others keep " +
			"working. The code is printed once and only its hash is kept here.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, running, err := hostedServer()
			if err != nil {
				return err
			}
			machine, err := resolved.RequireMachine()
			if err != nil {
				return err
			}
			return invite(cmd, resolved, machine, running.Port)
		},
	}
}

func serverClientsCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "clients",
		Short: "List the machines paired with this server, and when each paired",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, _, err := hostedServer()
			if err != nil {
				return err
			}
			clients, pending, err := accessFor(resolved).Clients()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			var lines []string
			if len(clients) == 0 {
				lines = append(lines, "no machine is paired with this server yet; mnemo server invite prints a "+
					"code for one")
			} else {
				table := &strings.Builder{}
				writer := tabwriter.NewWriter(table, 0, 0, 3, ' ', 0)
				fmt.Fprintln(writer, "MACHINE\tPAIRED")
				for _, known := range clients {
					fmt.Fprintf(writer, "%s\t%s\n", known.Machine, known.Paired.Local().Format("2006-01-02 15:04"))
				}
				if err := writer.Flush(); err != nil {
					return err
				}
				lines = append(lines, strings.Split(strings.TrimRight(table.String(), "\n"), "\n")...)
			}
			switch {
			case pending.Count == 1:
				lines = append(lines, fmt.Sprintf("1 pairing code not used yet, valid until %s",
					pending.Until.Local().Format("15:04")))
			case pending.Count > 1:
				lines = append(lines, fmt.Sprintf("%d pairing codes not used yet, the last valid until %s",
					pending.Count, pending.Until.Local().Format("15:04")))
			}
			return say(out, lines)
		},
	}
}

func serverRevokeCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "revoke <machine>",
		Short: "Cut one machine off: its credential stops working at once",
		Long: "The machine's next request is refused with a sentence telling it to pair again. Every other " +
			"machine keeps working. To cut everybody off, revoke each machine mnemo server clients lists.",
		Args: exactly(1, "the label of one machine, as mnemo server clients shows it"),
		RunE: func(cmd *cobra.Command, args []string) error {
			resolved, _, err := hostedServer()
			if err != nil {
				return err
			}
			keeper := accessFor(resolved)
			revoked, err := keeper.Revoke(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if !revoked {
				clients, _, err := keeper.Clients()
				if err != nil {
					return err
				}
				names := make([]string, 0, len(clients))
				for _, known := range clients {
					names = append(names, known.Machine)
				}
				if len(names) == 0 {
					return fmt.Errorf("no machine called %s is paired with this server; none is", args[0])
				}
				return fmt.Errorf("no machine called %s is paired with this server. Paired: %s",
					args[0], strings.Join(names, ", "))
			}
			return say(cmd.OutOrStdout(), []string{
				args[0] + " can no longer reach this server; the other machines are untouched",
				"to let it back: mnemo server invite here, then mnemo connect --pair on " + args[0],
			})
		},
	}
}

func serverRestartCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "restart",
		Short: "Restart the server; every paired machine stays paired",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, running, err := hostedServer()
			if err != nil {
				return err
			}
			result, err := service.New(resolved, mnemoPath()).Restart()
			if err != nil {
				return err
			}
			lines := []string{result.String()}
			if result.Outcome != service.Refused {
				// Checked rather than assumed: a service that was restarted and
				// did not come back is the one case where saying nothing would
				// leave every connected machine failing with no explanation.
				lines = append(lines, service.New(resolved, mnemoPath()).
					WaitHealthy(running.Port, service.HealthTimeout).String())
			}
			return say(cmd.OutOrStdout(), lines)
		},
	}
}

func serverRemoveCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "remove",
		Short: "Stop and remove the service and every pairing; the store and the mailbox stay",
		Args:  noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := settings()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			result, err := service.New(resolved, mnemoPath()).Remove()
			if err != nil {
				return err
			}
			if err := say(out, []string{result.String()}); err != nil {
				return err
			}

			// Every credential goes with the server: one set up again later
			// starts with nobody paired, rather than letting in machines from a
			// server that was taken down.
			if err := accessFor(resolved).Forget(cmd.Context()); err != nil {
				return err
			}

			// The section goes last: while it is there, `serve --http` still
			// works by hand, which is what somebody whose service removal half
			// failed needs.
			file, err := config.Load()
			if err != nil {
				return err
			}
			file.Server.Port = 0
			if err := file.Save(); err != nil {
				return err
			}
			return say(out, []string{
				"the server section is out of the config, and every paired machine is forgotten",
				"the store and the mailbox are untouched; this machine works on its own files again",
			})
		},
	}
}

// hostedServer is the settings and the server they describe, or the refusal for
// a machine that has none.
func hostedServer() (config.Settings, config.Hosted, error) {
	resolved, err := settings()
	if err != nil {
		return resolved, config.Hosted{}, err
	}
	if !resolved.Server.Set() {
		return resolved, config.Hosted{}, fmt.Errorf("this machine has no server to work on. Set one up " +
			"with: mnemo server setup")
	}
	return resolved, resolved.Server, nil
}

// portFree refuses a port something else is on, before anything is written.
//
// Loopback only, which is where the server listens: a port in use elsewhere on
// the machine is not in the way.
func portFree(port int) error {
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return fmt.Errorf("something is already listening on 127.0.0.1:%d, so mnemo cannot serve there. "+
			"If it is another mnemo, it is already set up; otherwise choose another with --port", port)
	}
	return listener.Close()
}

// mnemoPath is the absolute path of this binary, which is what a unit file and a
// plist have to name: a service has no PATH worth relying on, and `mnemo` by
// name would be found later and be a different binary.
func mnemoPath() string {
	path, err := os.Executable()
	if err != nil {
		return "mnemo"
	}
	return path
}

func runningWord(running bool) string {
	if running {
		return "running"
	}
	return "not running"
}
