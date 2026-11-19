package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"github.com/AlexParco/mnemo/internal/config"
	"github.com/AlexParco/mnemo/internal/mailbox"
	"github.com/AlexParco/mnemo/internal/remote"
	"github.com/AlexParco/mnemo/internal/service"
	"github.com/AlexParco/mnemo/internal/tunnel"
	"github.com/spf13/cobra"
)

// `mnemo connect` and `mnemo disconnect`: which machine's files this one works
// on.
//
// Nothing is saved until the whole of it has worked. A saved remote that does
// not answer is worse than no remote at all: every chat opened afterwards
// refuses to fall back to local files, which is right, so a machine would be
// left with neither its own memory nor anybody else's.

// readyWait is how long `connect` gives the tunnel to come up before it gives
// up. Longer than the on-demand check, because this one includes ssh
// authenticating for the first time.
const readyWait = 15 * time.Second

func connectCommand() *cobra.Command {
	var sshTarget string
	var yes, pair bool
	command := &cobra.Command{
		Use:   "connect",
		Short: "Use another machine's memory, through an SSH tunnel",
		Long: "With --pair, or when nothing is saved, it reads a pairing code from stdin — it asks for one in a " +
			"terminal, or reads the first line of a pipe — asks for the SSH connection, opens the tunnel, " +
			"trades the code for this machine's own credential, checks the server answers, and only then saves " +
			"anything. The code is never taken as an argument: an argument lands in the shell's history and " +
			"in every process listing on the machine.\n\n" +
			"Without --pair it reopens what was saved. Chats opened from then on use the server; chats that " +
			"are already open keep the files they started with.",
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return nil
			}
			// The argument is not repeated: if it was a code, it is a secret,
			// and this sentence goes to a terminal.
			return usage("mnemo connect takes no arguments, and never takes a pairing code as one: an " +
				"argument lands in the shell's history and in every process listing. Nothing was used or " +
				"saved. Run mnemo connect --pair and paste the code when it asks, or pipe it in: mnemo " +
				"connect --pair < code.txt. If that was a code, it is in this shell's history now: run mnemo " +
				"server invite on the server for a fresh one.")
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			return connectTo(cmd, pair, sshTarget, yes)
		},
	}
	command.Flags().BoolVar(&pair, "pair", false,
		"pair with a server using a code from mnemo server setup or mnemo server invite, read from stdin")
	command.Flags().StringVar(&sshTarget, "ssh", "",
		"the SSH connection to the server: user@host, or an alias from ~/.ssh/config")
	command.Flags().BoolVar(&yes, "yes", false, "replace a saved connection to another server without asking")
	return command
}

func connectTo(cmd *cobra.Command, pair bool, sshTarget string, yes bool) error {
	resolved, err := settings()
	if err != nil {
		return err
	}
	machine, err := resolved.RequireMachine()
	if err != nil {
		return err
	}
	// A server never connects: its files are the ones everybody else reaches,
	// and a server pointed at another server would answer for files it is not
	// looking at.
	if resolved.Server.Set() {
		return fmt.Errorf("this machine runs a server, so it is the one others connect to. Remove it with " +
			"mnemo server remove if this machine should use somebody else's memory instead")
	}
	// ssh is checked before anything else, because without it nothing here can
	// work and the failure would otherwise arrive as a tunnel that never opens.
	if _, err := tunnel.SSH(); err != nil {
		return err
	}

	file, err := config.Load()
	if err != nil {
		return err
	}
	if !pair && len(file.Remotes) > 0 {
		return reopen(cmd, resolved, file, sshTarget)
	}
	return pairWith(cmd, resolved, file, machine, sshTarget, yes)
}

// reopen is the form somebody runs after a reboot, or after a disconnect: what
// was saved, with the credential this machine already has.
func reopen(cmd *cobra.Command, resolved config.Settings, file *config.File, sshTarget string) error {
	saved := file.Remotes[0]
	saved.Connected = true
	if sshTarget != "" {
		saved.SSH = sshTarget
	}
	wanted := config.Connection(saved)
	trying := resolved
	trying.Connection = &wanted
	keeper := tunnel.New(trying.Paths, tunnel.Options{})

	// Written before the keeper starts, because the keeper is another process
	// and reads which connection to keep from the config file. It is put back as
	// it was if the server does not answer through it.
	previous := file.Remotes
	file.Remotes = []config.Remote{saved}
	if err := file.Save(); err != nil {
		return err
	}
	undo := func() {
		file.Remotes = previous
		// Nothing can be done about a failure here, and saying so would bury
		// the real reason this command stopped.
		_ = file.Save()
	}

	// A keeper already running reads the config only between ssh runs, so it
	// would go on forwarding what it was started for — another --ssh, say — and
	// the check below would pass through that old tunnel. Stopped, the keeper
	// started next forwards what was just written.
	if err := keeper.Stop(cmd.Context()); err != nil {
		undo()
		return fmt.Errorf("%w, then run mnemo connect again. Nothing was saved", err)
	}
	if err := keeper.Start(); err != nil {
		undo()
		return err
	}
	health, err := waitForServer(cmd, trying, kept{keeper}, "so nothing was saved")
	if err != nil {
		undo()
		_ = keeper.Stop(cmd.Context())
		return err
	}
	return say(cmd.OutOrStdout(), []string{
		fmt.Sprintf("Connected to %s through %s.", health.Machine, wanted.SSH),
		"Chats opened from now on use it; restart open chats to switch them.",
	})
}

// pairWith reads a code, opens the tunnel, and trades the code's invitation for
// this machine's own credential.
//
// Nothing is written, and the keeper is not touched, until the server has paired
// this machine: a pairing that fails leaves the machine exactly as it was — no
// config file where there was none, the one that was there unchanged, and a
// connection that was working still working. After that the invitation is spent,
// and the credential it bought is the only thing that can show for it, so it is
// kept whatever happens next.
func pairWith(cmd *cobra.Command, resolved config.Settings, file *config.File, machine, sshTarget string,
	yes bool) error {
	given, err := pairingCode(cmd)
	if err != nil {
		return err
	}
	carried, err := readCode(given)
	if err != nil {
		return err
	}
	// Two machines with one label would collide on every address: a message to
	// `chat-a@laptop1` would have two places to go.
	if carried.Machine == machine {
		return fmt.Errorf("that pairing code is for a machine called %q, which is this machine's "+
			"own label. Give one of them another label with: mnemo config set machine <label>", machine)
	}

	// A saved connection to a different server is replaced only on purpose: it
	// is where this machine's chats have been going.
	if len(file.Remotes) > 0 && file.Remotes[0].Machine != carried.Machine && !yes {
		if err := confirmReplacing(cmd, file.Remotes[0].Machine, carried.Machine); err != nil {
			return err
		}
	}

	target := sshTarget
	if target == "" {
		if target, err = askForSSH(cmd, carried.Machine); err != nil {
			return err
		}
	}
	local := carried.Port
	if !portIsFree(local) {
		// The server's own port is the obvious choice for this end too, and
		// when it is taken — often by another tunnel — any free one does.
		if local, err = anyFreePort(); err != nil {
			return err
		}
	}
	// No credential yet: the pairing is how one is got.
	wanted := config.Connection{
		Machine: carried.Machine, SSH: target, ServerPort: carried.Port, LocalPort: local, Connected: true,
	}
	trying := resolved
	trying.Connection = &wanted

	// The forward is held by this command rather than by the keeper. The keeper
	// is another process that reads which connection to keep from the config
	// file, so pairing through it would mean writing the connection down before
	// the server has said yes, and taking it back out when it says no — which
	// leaves a file behind where there was none. A keeper already running is
	// left alone for the same reason: until the pairing has happened, the
	// connection it keeps is still this machine's connection.
	held, err := tunnel.Hold(config.Remote(wanted))
	if err != nil {
		return err
	}
	defer held.Close()
	paired, err := pairThrough(cmd, trying, heldOpen{held}, carried.Invitation)
	if err != nil {
		return err
	}

	// The invitation is spent. From here the credential is saved, whatever the
	// check below says.
	wanted.Token = paired.Credential
	health, checked := waitForServer(cmd, trying, heldOpen{held}, "after the pairing")
	// Closed before the keeper starts, so its ssh finds the port free.
	held.Close()
	wanted.Connected = checked == nil
	file.Remotes = []config.Remote{config.Remote(wanted)}
	if err := file.Save(); err != nil {
		if checked != nil {
			return fmt.Errorf("paired with %s, but the credential it issued could not be saved (%v), and "+
				"the check after pairing failed too (%w). Run mnemo server invite on %s for a new code",
				carried.Machine, err, checked, carried.Machine)
		}
		return fmt.Errorf("paired with %s, but the credential it issued could not be saved (%w). Run mnemo "+
			"server invite on %s for a new code", carried.Machine, err, carried.Machine)
	}
	// A keeper already running reads the config only between ssh runs, so it
	// would go on forwarding whatever it was started for. Stopped now that the
	// config says something else, the one started next forwards this connection.
	keeper := tunnel.New(trying.Paths, tunnel.Options{})
	if err := keeper.Stop(cmd.Context()); err != nil {
		return fmt.Errorf("paired with %s, and its credential is saved, but %w, then run mnemo connect",
			carried.Machine, err)
	}
	if checked != nil {
		return fmt.Errorf("paired with %s, and its credential is saved, but the server did not answer "+
			"with it afterwards (%w). mnemo connect tries again without a new code", carried.Machine, checked)
	}
	if err := keeper.Start(); err != nil {
		return err
	}

	lines := []string{fmt.Sprintf("Paired with %s as %s.", health.Machine, machine)}
	if paired.Replaced {
		lines = append(lines, fmt.Sprintf("%s already had a credential for %s; the old one no longer works.",
			health.Machine, machine))
	}
	return say(cmd.OutOrStdout(), append(lines,
		fmt.Sprintf("Connected to %s through %s.", health.Machine, wanted.SSH),
		"Chats opened from now on use it; restart open chats to switch them.",
	))
}

// pairingCode reads the code from stdin: asked for in a terminal, the first line
// of anything else, so a code can be piped in from a file. Never from an
// argument, which every process on the machine can read.
func pairingCode(cmd *cobra.Command) (string, error) {
	in := cmd.InOrStdin()
	if isTerminal(in) {
		if _, err := fmt.Fprint(cmd.OutOrStdout(),
			"  Pairing code from mnemo server setup or mnemo server invite: "); err != nil {
			return "", err
		}
	}
	typed, err := line(in)
	if err != nil || typed == "" {
		return "", usage("mnemo connect needs a pairing code, and none was given. Run mnemo server invite " +
			"on the machine that keeps the memory, then mnemo connect --pair here and paste the code when it " +
			"asks, or pipe it in: mnemo connect --pair < code.txt")
	}
	return typed, nil
}

// isTerminal is whether a reader is a terminal somebody is typing at, which is
// when a prompt is worth printing.
func isTerminal(in io.Reader) bool {
	file, ok := in.(*os.File)
	if !ok {
		return false
	}
	info, err := file.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// pairThrough sends the invitation through the tunnel once it is up.
//
// Up means a mnemo server answers through it, asked first with a look that
// changes nothing. ssh accepts on its end of the forward before it knows whether
// the far end is there, and closes the connection when it is not — after the
// request was written, so a code sent into a forward that is still coming up
// would read as one that may have been spent though no server ever saw it.
//
// Only a request that never reached anything is sent again: the invitation
// works once, so a request that may have been answered is never repeated.
func pairThrough(cmd *cobra.Command, trying config.Settings, through forward,
	invitation string) (remote.Paired, error) {
	client := remote.New(*trying.Connection, mailbox.Caller{
		Machine: trying.Machine, Tool: "terminal", Instance: mailbox.Instance(), Via: "remote", PID: os.Getpid(),
	})
	deadline := time.Now().Add(readyWait)
	var last error
	for time.Now().Before(deadline) && !through.gone() {
		if err := service.Answers(cmd.Context(), trying.Connection.Address()); err != nil {
			if !pause(cmd.Context()) {
				return remote.Paired{}, fmt.Errorf("interrupted before the pairing code reached %s, so "+
					"nothing was saved and the code was not used", trying.Connection.Machine)
			}
			last = err
			continue
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), 2*remote.HealthTimeout)
		paired, err := client.Pair(ctx, invitation)
		cancel()
		if err == nil {
			return paired, nil
		}
		var notSent *remote.NotSent
		if errors.As(err, &notSent) {
			// Never sent, so stopping here spends nothing.
			if !pause(cmd.Context()) {
				return paired, fmt.Errorf("interrupted before the pairing code reached %s, so nothing was "+
					"saved and the code was not used", trying.Connection.Machine)
			}
			last = err
			continue
		}
		var noAnswer *remote.NoAnswer
		if errors.As(err, &noAnswer) {
			return paired, fmt.Errorf("the pairing code reached %s, and its answer was lost on the way back "+
				"(%s), so nothing was saved and the code may have been spent. Run mnemo connect --pair with "+
				"it again; if %s says it was already used, run mnemo server invite there for a new one",
				trying.Connection.Machine, noAnswer.Reason, trying.Connection.Machine)
		}
		// The server answered and said no: an expired or used code, a label
		// it cannot take, another api. Waiting cannot change any of those.
		return paired, err
	}
	return remote.Paired{}, tunnelNeverCameUp(trying, through, last,
		"so nothing was saved and the code was not used")
}

// waitForServer is the check that decides whether a connection is saved as
// connected: the tunnel is up, the server answers this machine's credential,
// and it speaks the same api.
func waitForServer(cmd *cobra.Command, trying config.Settings, through forward,
	consequence string) (remote.Health, error) {
	client := remote.New(*trying.Connection, mailbox.Caller{
		Machine: trying.Machine, Tool: "terminal", Instance: mailbox.Instance(), Via: "remote", PID: os.Getpid(),
	})

	deadline := time.Now().Add(readyWait)
	var last error
	for time.Now().Before(deadline) && !through.gone() {
		health, err := client.Reachable(cmd.Context())
		if err == nil {
			return health, nil
		}
		last = err
		// A refusal that waiting cannot fix: a credential the server does not
		// know, or an api it does not speak. Trying again for fifteen seconds
		// would only delay the same answer.
		var notSent *remote.NotSent
		if !errors.As(err, &notSent) {
			// Said to the person who ran connect, who is the one to pair again.
			return health, asCommand(err)
		}
		if !pause(cmd.Context()) {
			return health, fmt.Errorf("interrupted before %s answered, %s", trying.Connection.Machine, consequence)
		}
	}
	return remote.Health{}, tunnelNeverCameUp(trying, through, last, consequence)
}

// pause is the wait between two tries, and false when the person pressed
// Ctrl-C: the command stops then, rather than trying on for the rest of
// readyWait.
func pause(ctx context.Context) bool {
	timer := time.NewTimer(250 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// tunnelNeverCameUp is the failure when nothing answered through the forward in
// time, with ssh's own last words: they are what says whether this is a key, a
// host or a name — nothing mnemo could work out for itself.
//
// Of a request that never left only its reason is given. The rest of that
// sentence is for a chat — try again, the tunnel is being restarted — and here
// the person is the one who ran connect, and nothing is being restarted.
func tunnelNeverCameUp(trying config.Settings, through forward, last error, consequence string) error {
	why := "nothing answered"
	var notSent *remote.NotSent
	switch {
	case errors.As(last, &notSent):
		why = notSent.Reason
	case last != nil:
		why = last.Error()
	}
	said := through.said()
	if said != "" {
		said = "\n\nWhat ssh said:\n" + said
	}
	if through.gone() {
		return fmt.Errorf("ssh exited before the tunnel to %s answered, %s (%s).%s",
			trying.Connection.Machine, consequence, why, said)
	}
	return fmt.Errorf("the tunnel to %s did not come up in %s, %s (%s).%s",
		trying.Connection.Machine, readyWait, consequence, why, said)
}

// forward is the tunnel connect waits on, and ssh's account of it.
type forward interface {
	// gone is whether ssh has exited for good, so that waiting on is pointless.
	gone() bool
	// said is the last lines ssh wrote, ready to print.
	said() string
}

// kept is the keeper's tunnel: ssh is started again whenever it exits, and what
// it said is in the keeper's log.
type kept struct{ keeper *tunnel.Keeper }

func (k kept) gone() bool   { return false }
func (k kept) said() string { return lastLines(k.keeper.LogFile(), 10) }

// heldOpen is a forward this command holds itself, which nothing restarts.
type heldOpen struct{ held *tunnel.Held }

func (h heldOpen) gone() bool { return h.held.Gone() }
func (h heldOpen) said() string {
	lines := h.held.Said(10)
	if len(lines) == 0 {
		return ""
	}
	return "    " + strings.Join(lines, "\n    ")
}

func disconnectCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "disconnect",
		Short: "Close the tunnel and go back to this machine's own files",
		Long: "The saved connection is kept, so mnemo connect without --pair returns to it. This machine's " +
			"own store and mailbox are exactly as they were: nothing is ever merged in either direction.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := settings()
			if err != nil {
				return err
			}
			file, err := config.Load()
			if err != nil {
				return err
			}
			if len(file.Remotes) == 0 {
				return say(cmd.OutOrStdout(), []string{
					"this machine has no connection, so it is already working on its own files",
				})
			}

			// Written before the keeper is stopped, so that a keeper which
			// restarts ssh in the same moment reads it and exits of its own
			// accord. The other order leaves a window where it reconnects.
			for i := range file.Remotes {
				file.Remotes[i].Connected = false
			}
			if err := file.Save(); err != nil {
				return err
			}
			if err := tunnel.New(resolved.Paths, tunnel.Options{}).Stop(cmd.Context()); err != nil {
				return fmt.Errorf("%w if the tunnel is still up. mnemo is in local mode anyway", err)
			}
			return say(cmd.OutOrStdout(), []string{
				"Local mode. Chats opened from now on use this machine's files; restart open chats to switch them.",
			})
		},
	}
}

func tunnelCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "tunnel",
		Short: "Keep the SSH tunnel to the server open",
		Long: "Started on demand by anything that needs the server, never by hand. One per machine: a second " +
			"one finds the lock taken and exits at once.",
		// Hidden, and a contract with everything that starts it: its interface
		// has to keep working across releases.
		Hidden: true,
		Args:   noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			resolved, err := settings()
			if err != nil {
				return err
			}
			return tunnel.New(resolved.Paths, tunnel.Options{}).Run(cmd.Context())
		},
	}
}

// askForSSH asks how to reach the server, because mnemo cannot know: the code
// carries a machine label, and a label is not a host. It reads the line after
// the code, so both can come down one pipe.
func askForSSH(cmd *cobra.Command, machine string) (string, error) {
	if _, err := fmt.Fprintf(cmd.OutOrStdout(),
		"  SSH connection to %s (user@host, or an alias from ~/.ssh/config): ", machine); err != nil {
		return "", err
	}
	typed, err := line(cmd.InOrStdin())
	if err != nil || typed == "" {
		return "", usage("mnemo needs the SSH connection to %s. Give it with --ssh user@host, which is also "+
			"how this works without a terminal.", machine)
	}
	return typed, nil
}

// confirmReplacing asks before a machine's chats are pointed somewhere else.
func confirmReplacing(cmd *cobra.Command, from, to string) error {
	if _, err := fmt.Fprintf(cmd.OutOrStdout(),
		"  this machine is connected to %s. Replace it with %s? Type yes to go ahead: ", from, to); err != nil {
		return err
	}
	typed, err := line(cmd.InOrStdin())
	if err != nil || !strings.EqualFold(typed, "yes") {
		return fmt.Errorf("nothing was changed; this machine still uses %s", from)
	}
	return nil
}

func portIsFree(port int) bool {
	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	return listener.Close() == nil
}

func anyFreePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("this machine would not give mnemo a port for its end of the tunnel: %w", err)
	}
	defer listener.Close()
	return listener.Addr().(*net.TCPAddr).Port, nil
}

// lastLines is the end of a log, for a failure whose reason is in it.
func lastLines(path string, most int) string {
	content, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(content), "\n"), "\n")
	if len(lines) > most {
		lines = lines[len(lines)-most:]
	}
	return "    " + strings.Join(lines, "\n    ")
}
