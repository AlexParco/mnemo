package httpapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AlexParco/mnemo/internal/build"
)

// pairRequest is POST /v1/pair with no credential, which is how a client that
// has none yet asks for one.
func pairRequest(t *testing.T, running *httptest.Server, body string) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, running.URL+"/v1/pair",
		strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := running.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	said, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, string(said)
}

// healthWith asks the health endpoint with a credential, and says what came back.
func healthWith(t *testing.T, running *httptest.Server, credential string, headers map[string]string) (int, string) {
	t.Helper()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, running.URL+"/v1/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+credential)
	for name, value := range headers {
		request.Header.Set(name, value)
	}
	response, err := running.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	said, _ := io.ReadAll(response.Body)
	return response.StatusCode, string(said)
}

// An invitation is traded for a credential without a credential, once. Every
// check that is not about the invitation comes first, so a refusal for the api
// or the label does not spend it.
func TestPairingTradesAnInvitationForACredential(t *testing.T) {
	running, _, settings := servedWith(t)
	secret, _, err := accessOf(settings).Invite(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	asking := func(machine string, api int) string {
		return fmt.Sprintf(`{"invitation":%q,"machine":%q,"api":%d}`, secret, machine, api)
	}

	for what, refused := range map[string]struct {
		body   string
		status int
	}{
		"a body that is not JSON":      {"{not json", http.StatusBadRequest},
		"no invitation":                {`{"machine":"laptop2","api":1}`, http.StatusBadRequest},
		"another api":                  {asking("laptop2", build.API+1), http.StatusConflict},
		"a label mnemo would not give": {asking("Laptop 2", build.API), http.StatusBadRequest},
		"the server's own label":       {asking("vps", build.API), http.StatusConflict},
	} {
		status, said := pairRequest(t, running, refused.body)
		if status != refused.status || !strings.Contains(said, `"error"`) {
			t.Errorf("%s got %d: %s", what, status, said)
		}
		if strings.Contains(said, "credential\":") {
			t.Errorf("%s was handed a credential: %s", what, said)
		}
	}

	// Still unspent after all of that.
	status, said := pairRequest(t, running, asking("laptop2", build.API))
	if status != http.StatusOK {
		t.Fatalf("pairing laptop2 got %d: %s", status, said)
	}
	body := decoded(t, said)
	credential, _ := body["credential"].(string)
	if credential == "" || body["machine"] != "vps" || body["replaced"] != false {
		t.Fatalf("pairing answered %s", said)
	}
	if status, said := healthWith(t, running, credential, nil); status != http.StatusOK {
		t.Errorf("the new credential got %d: %s", status, said)
	}

	// Once: the same code again is refused, and says it was used and by whom.
	status, said = pairRequest(t, running, asking("laptop3", build.API))
	if status != http.StatusForbidden || !strings.Contains(said, "already used, by laptop2") {
		t.Errorf("a used invitation got %d: %s", status, said)
	}
	// A code this server never issued is its own sentence.
	status, said = pairRequest(t, running, `{"invitation":"made-up","machine":"laptop3","api":1}`)
	if status != http.StatusForbidden || !strings.Contains(said, "not one this server issued") {
		t.Errorf("a made-up invitation got %d: %s", status, said)
	}
}

// The machine is the credential's. A request that says it comes from another
// one is refused in every place a machine is named: the header, a heartbeat's
// body, and the address a look is about.
func TestTheMachineComesFromTheCredential(t *testing.T) {
	running, _ := served(t)

	status, said := healthWith(t, running, credentialOf(running), map[string]string{"X-Mnemo-Machine": "laptop2"})
	if status != http.StatusForbidden {
		t.Errorf("laptop1's credential claiming laptop2 got %d: %s", status, said)
	}
	for _, want := range []string{"issued to laptop1", "comes from laptop2", "mnemo connect --pair"} {
		if !strings.Contains(said, want) {
			t.Errorf("the refusal does not say %q: %s", want, said)
		}
	}

	response, said := ask(t, running, http.MethodPost, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		map[string]string{
			"Content-Type": "application/json", "Accept": "application/json, text/event-stream",
			"X-Mnemo-Machine": "laptop2", "X-Mnemo-Tool": "claude",
		})
	if response.StatusCode != http.StatusForbidden {
		t.Errorf("a tool call claiming laptop2 got %d: %s", response.StatusCode, said)
	}

	response, said = ask(t, running, http.MethodPost, "/v1/mailbox/heartbeat",
		`{"agent":"chat-a","machine":"laptop2","tool":"claude","instance":"1111111111111111"}`, nil)
	if response.StatusCode != http.StatusForbidden {
		t.Errorf("a heartbeat for chat-a@laptop2 got %d: %s", response.StatusCode, said)
	}

	for _, path := range []string{"/v1/mailbox/unread?address=chat-a@laptop2",
		"/v1/mailbox/holder?address=chat-a@laptop2"} {
		response, said = ask(t, running, http.MethodGet, path, "", nil)
		if response.StatusCode != http.StatusForbidden || !strings.Contains(said, "not an address on laptop1") {
			t.Errorf("%s got %d: %s", path, response.StatusCode, said)
		}
	}

	// Its own machine, named or not, is answered.
	if status, said := healthWith(t, running, credentialOf(running),
		map[string]string{"X-Mnemo-Machine": "laptop1"}); status != http.StatusOK {
		t.Errorf("laptop1 as itself got %d: %s", status, said)
	}
}

// A credential that was revoked stops working on the very next request, with no
// restart: the server reads who may use it every time.
func TestARevokedCredentialIsRefusedAtOnce(t *testing.T) {
	running, _, settings := servedWith(t)
	other := pairedAs(t, settings, "laptop2")
	if status, _ := healthWith(t, running, other, nil); status != http.StatusOK {
		t.Fatalf("laptop2 before the revoke got %d", status)
	}

	if revoked, err := accessOf(settings).Revoke(context.Background(), "laptop2"); err != nil || !revoked {
		t.Fatalf("revoking: %v %v", revoked, err)
	}
	status, said := healthWith(t, running, other, nil)
	if status != http.StatusUnauthorized || !strings.Contains(said, "mnemo connect --pair") {
		t.Errorf("laptop2 after the revoke got %d: %s", status, said)
	}
	// laptop1 is untouched.
	if status, said := healthWith(t, running, credentialOf(running), nil); status != http.StatusOK {
		t.Errorf("laptop1 after laptop2 was revoked got %d: %s", status, said)
	}
}

// The store's head is the server's, which is what the save reminder on a
// connected machine needs to see a save made through here.
func TestTheStoreHeadIsTheServersOwn(t *testing.T) {
	running, _, settings := servedWith(t)
	response, said := ask(t, running, http.MethodGet, "/v1/store/head", "", nil)
	if response.StatusCode != http.StatusOK || decoded(t, said)["head"] != "" {
		t.Errorf("a store that is not a repository answered %d: %s", response.StatusCode, said)
	}

	git := filepath.Join(settings.Paths.Store, ".git")
	write(t, filepath.Join(git, "HEAD"), "ref: refs/heads/main\n")
	write(t, filepath.Join(git, "refs", "heads", "main"), "4444444444444444444444444444444444444444\n")
	_, said = ask(t, running, http.MethodGet, "/v1/store/head", "", nil)
	if decoded(t, said)["head"] != "4444444444444444444444444444444444444444" {
		t.Errorf("the head is %s", said)
	}
}
