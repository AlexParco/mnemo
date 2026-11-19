package tunnel

import (
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/AlexParco/mnemo/internal/config"
)

// Held is one ssh forward run by the calling process itself, for as long as that
// process needs it, and gone with it.
//
// It is what `connect` pairs through. The keeper cannot be used for that: it is
// another process, and it learns which connection to keep from the config file,
// so it could only be started once the connection was written down — and
// whether there is a connection worth writing down is exactly what pairing finds
// out. A forward held here needs nothing on disk, so a pairing that fails leaves
// the machine as it was. It runs the keeper's own command line, so a forward that
// works here is one the keeper can keep.
type Held struct {
	command *exec.Cmd
	said    *lastWords
	done    chan struct{}
}

// Hold starts ssh forwarding for a remote and returns without waiting for the
// forward to come up: the only thing that says it has is the server answering
// through it.
func Hold(remote config.Remote) (*Held, error) {
	program, err := SSH()
	if err != nil {
		return nil, err
	}
	said := &lastWords{}
	command := exec.Command(program, forwardArgs(remote)...)
	// Nothing to type at, as for the keeper: BatchMode never asks, and this is
	// the proof that the keeper, which has no terminal, will get in too.
	command.Stdin = nil
	command.Stdout, command.Stderr = said, said
	command.WaitDelay = stopSSH
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("starting ssh: %w", err)
	}
	held := &Held{command: command, said: said, done: make(chan struct{})}
	go func() {
		_ = command.Wait()
		close(held.done)
	}()
	return held, nil
}

// Gone is whether ssh has exited. Nothing starts it again, so a caller waiting
// on the forward can stop waiting.
func (h *Held) Gone() bool {
	select {
	case <-h.done:
		return true
	default:
		return false
	}
}

// Said is the last lines ssh wrote, which are what says whether a failure is a
// key, a host or a name.
func (h *Held) Said(most int) []string { return h.said.last(most) }

// Close stops ssh and waits for it, so that the port it held is free for the
// keeper that may be started next. An ssh that does not go when asked is killed
// after stopSSH. Closing twice is harmless.
func (h *Held) Close() {
	if h.Gone() {
		return
	}
	_ = terminate(h.command.Process)
	select {
	case <-h.done:
	case <-time.After(stopSSH):
		_ = h.command.Process.Kill()
		<-h.done
	}
}

// lastWords keeps the end of what ssh writes, in memory: it is read once, when
// something failed, and a pairing that fails leaves no log behind.
type lastWords struct {
	mu   sync.Mutex
	text []byte
}

// keep is how much is kept, far more than the few lines anybody is shown.
const keep = 16 << 10

func (w *lastWords) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.text = append(w.text, p...)
	if len(w.text) > keep {
		w.text = append([]byte(nil), w.text[len(w.text)-keep:]...)
	}
	return len(p), nil
}

func (w *lastWords) last(most int) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	trimmed := strings.TrimRight(string(w.text), "\n")
	if trimmed == "" {
		return nil
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) > most {
		lines = lines[len(lines)-most:]
	}
	return lines
}
