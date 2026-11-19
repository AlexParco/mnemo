package service

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Installing a service says nothing about whether the server came up. systemctl
// and launchctl both succeed as soon as they have handed the process to the
// supervisor, so the only way to know there is a server listening is to ask it.
//
// It is asked without a credential. A new server has none yet — the first
// machine pairs after setup — and making one only to be checked with would be a
// credential nobody holds. What a running mnemo answers a request without one is
// a 401 with mnemo's own realm, and nothing else answers that way.

// HealthTimeout is how long setup waits for the server to answer.
const HealthTimeout = 10 * time.Second

// healthInterval is how often it asks in the meantime. The same quarter second
// the on-demand tunnel check uses.
const healthInterval = 250 * time.Millisecond

// realm is the challenge a mnemo server sends with every 401.
const realm = `Bearer realm="mnemo"`

// WaitHealthy waits for the service to answer as mnemo does, and reports what to
// read when it does not.
//
// The port is passed in rather than read here: it belongs to the config, which
// is written before the service is installed.
func (m *Manager) WaitHealthy(port int, within time.Duration) Result {
	address := "127.0.0.1:" + strconv.Itoa(port)
	result := Result{Detail: address}

	deadline := time.Now().Add(within)
	var reason error
	for {
		// Not mnemo yet is still worth waiting on: a server that is half up
		// answers oddly for a moment.
		if reason = Answers(context.Background(), address); reason == nil {
			result.Outcome = Running
			return result
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(healthInterval)
	}

	result.Outcome = Refused
	result.Detail = fmt.Sprintf("the server did not answer on %s within %s", address, within)
	result.Advice = "The service is installed, so this is the server failing to start or failing to listen (" +
		reason.Error() + ").\nRead why with: " + m.logCommand()
	return result
}

// Answers asks an address once, without a credential, whether a mnemo server is
// what answers there: nil when it is, and the reason when it is not. A GET, so
// asking changes nothing on whatever answers.
//
// `connect` asks it through the forward before it sends a pairing code, because
// ssh accepts on its end of a forward before it knows the far end is there, and
// a code sent into that is a code that may or may not have arrived.
func Answers(ctx context.Context, address string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/v1/health", nil)
	if err != nil {
		return err
	}
	// One request's timeout, not the whole wait's: a server that accepts the
	// connection and then stalls must not swallow the time left for the rest
	// of the attempts.
	client := &http.Client{Timeout: 2 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	response.Body.Close()
	if response.StatusCode == http.StatusUnauthorized && response.Header.Get("WWW-Authenticate") == realm {
		return nil
	}
	return fmt.Errorf("it answered %d, which is not how mnemo answers a request without a credential",
		response.StatusCode)
}

// logCommand is where this platform keeps what the service printed as it failed.
func (m *Manager) logCommand() string {
	switch m.Platform {
	case MacOS:
		return "cat " + m.LogFile()
	case Windows:
		return "mnemo serve --http"
	default:
		return "journalctl --user -u " + UnitName + " -n 50"
	}
}
