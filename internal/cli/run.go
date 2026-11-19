package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"

	"github.com/AlexParco/mnemo/internal/config"
	"github.com/AlexParco/mnemo/internal/integration"
	"github.com/AlexParco/mnemo/internal/mailbox"
	"github.com/spf13/cobra"
)

// `mnemo run` is what gives a chat a name, and a name is the whole of the
// mailbox's admission control.
//
// It checks everything that can be checked before the tool starts, because the
// alternative is a chat that opens, looks fine, and has no memory or no mailbox —
// and nobody finds out until they need one. Then it replaces its own process with
// the tool, so the terminal and every signal go straight there and mnemo is not a
// layer in between.

func runCommand() *cobra.Command {
	var name string
	command := &cobra.Command{
		Use:   "run <claude|codex|opencode> [directory] [-- tool arguments]",
		Short: "Open a coding tool with a mailbox name",
		Long: "Everything that can be checked is checked first: the name, this machine's label, the " +
			"directory, that mnemo is registered in that tool, that the tool is on the PATH, and that the " +
			"address is free. Then mnemo replaces itself with the tool, so the terminal and signals go " +
			"straight to it.\n\n" +
			"Arguments after -- are passed to the tool.",
		Args: func(cmd *cobra.Command, args []string) error {
			mine, _ := split(cmd, args)
			if len(mine) == 0 {
				return usage("name the tool to open: %s", strings.Join(integration.Names, ", "))
			}
			if !contains(integration.Names, mine[0]) {
				return usage("%q is not a tool mnemo knows. It knows: %s", mine[0], strings.Join(integration.Names, ", "))
			}
			if len(mine) > 2 {
				return usage("this takes a tool and an optional directory; put the tool's own arguments after --")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			mine, theirs := split(cmd, args)
			directory := ""
			if len(mine) == 2 {
				directory = mine[1]
			}
			return open(cmd, mine[0], name, directory, theirs)
		},
	}
	command.Flags().StringVar(&name, "name", "", "the mailbox name for this chat, e.g. worker-api")
	return command
}

// split separates mnemo's own arguments from the tool's.
//
// Everything after `--` belongs to the tool, and cobra hands both halves over in
// one slice with a mark at the dash. Reading the slice as mnemo's own made
// `mnemo run codex . -- --resume` a usage error, so the one thing the dash is
// for did not work.
func split(cmd *cobra.Command, args []string) (mine, theirs []string) {
	if dash := cmd.ArgsLenAtDash(); dash >= 0 && dash <= len(args) {
		return args[:dash], args[dash:]
	}
	return args, nil
}

func contains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func open(cmd *cobra.Command, tool, name, directory string, toolArgs []string) error {
	if name == "" {
		return usage("this chat needs a name for the mailbox: mnemo run %s --name <name>", tool)
	}
	if !mailbox.IsName(name) {
		return usage("%q is not a usable name. Use lower-case letters, digits and dashes, starting with a "+
			"letter or a digit, up to 63 characters.", name)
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

	if directory == "" {
		directory, err = os.Getwd()
		if err != nil {
			return err
		}
	}
	directory, err = filepath.Abs(directory)
	if err != nil {
		return err
	}
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		return fmt.Errorf("%s is not a directory mnemo can open", directory)
	}

	// Registered before the tool starts. A chat that opens without mnemo has no
	// memory at all, and the failure is silent from inside it.
	if !registeredFor(tool, directory) {
		return fmt.Errorf("mnemo is not registered in %s. Run: mnemo mcp add %s", tool, tool)
	}
	executable, err := exec.LookPath(integration.Executable(tool))
	if err != nil {
		return fmt.Errorf("%s is not on the PATH, so mnemo cannot open it", integration.Executable(tool))
	}

	// The address has to be free. The claim that counts is the one the chat's own
	// `mnemo serve` makes, so this is a courtesy check that stops the usual
	// collision before a window opens rather than after.
	address := name + "@" + machine
	who, held, err := holderOf(cmd, resolved, machine, address)
	if err != nil {
		return err
	}
	if held {
		// The same sentence the claim would refuse with, with the same facts in
		// it: the tool and when it opened are what somebody needs to find the
		// window they have to close.
		return fmt.Errorf("%s is already open in %s. Close that chat, or pick another name",
			address, who)
	}

	if _, err := fmt.Fprintf(cmd.OutOrStdout(), "Opening %s as %s in %s.\n", tool, address, directory); err != nil {
		return err
	}
	return launch(directory, executable, toolArgs, append(without(os.Environ(), "MNEMO_AGENT", "MNEMO_TOOL"),
		"MNEMO_AGENT="+name, "MNEMO_TOOL="+tool))
}

// without is an environment with the named variables taken out.
//
// Appending is not replacing. Inside a chat both are set already, and with two
// of a name the first one wins — in glibc, in Go and in node — so a tool opened
// from a chat took the chat's own name and label.
func without(environment []string, names ...string) []string {
	kept := environment[:0:0]
	for _, entry := range environment {
		name, _, _ := strings.Cut(entry, "=")
		if !slices.Contains(names, name) {
			kept = append(kept, entry)
		}
	}
	return kept
}

// holderOf says who holds an address, in the words a refusal uses: in this
// machine's mailbox, or on the server when connected.
//
// Connected, the server has to answer first, with the tunnel brought up if it is
// down. A chat that cannot reach its memory is not opened: it would look fine and
// refuse every call, and nobody would find out until they needed it.
func holderOf(cmd *cobra.Command, resolved config.Settings, machine, address string) (string, bool, error) {
	if resolved.Mode() != config.Connected {
		holder, held, err := mailboxFor(resolved).Occupied(cmd.Context(), address)
		return holder.Describe(), held, err
	}
	server := connectedLink(resolved, terminalCaller(machine, ""))
	if err := server.reach(cmd.Context()); err != nil {
		return "", false, fmt.Errorf("the chat was not opened: %w", err)
	}
	holder, err := server.client.Holding(cmd.Context(), address)
	if err != nil {
		return "", false, asCommand(err)
	}
	return holder.Describe(), holder.Held, nil
}

// registeredFor reports whether mnemo is registered for a tool, globally or in
// this directory. A project's own file counts: that is how a repository shares an
// entry with everybody who clones it.
func registeredFor(tool, directory string) bool {
	switch tool {
	case "codex":
		if where, err := configFileFor(tool); err == nil && integration.RegisteredCodex(where) {
			return true
		}
		// The project's own file counts with or without mnemo's markers: it was
		// written by whoever set the repository up, not by mnemo mcp add.
		return integration.DeclaresCodex(filepath.Join(directory, ".codex", "config.toml"))
	case "opencode":
		if where, err := configFileFor(tool); err == nil && integration.RegisteredOpencode(where) {
			return true
		}
		return integration.RegisteredOpencode(filepath.Join(directory, "opencode.json"))
	default:
		if integration.RegisteredClaude(nil) {
			return true
		}
		return integration.RegisteredClaudeFile(filepath.Join(directory, ".mcp.json"))
	}
}

// launch hands the terminal to the tool.
//
// On Unix it replaces this process, so the terminal, the job control and every
// signal belong to the tool and mnemo is not sitting in the middle of them. On
// Windows there is no exec, so it runs as a child with the same streams and exits
// with the tool's own status.
func launch(directory, executable string, args, environment []string) error {
	if err := os.Chdir(directory); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		child := exec.Command(executable, args...)
		child.Dir = directory
		child.Env = environment
		child.Stdin, child.Stdout, child.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := child.Run(); err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				os.Exit(exit.ExitCode())
			}
			return err
		}
		return nil
	}
	return syscall.Exec(executable, append([]string{executable}, args...), environment)
}
