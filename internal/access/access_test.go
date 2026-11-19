package access

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// clock is a time a test moves by hand.
type clock struct{ at time.Time }

func (c *clock) now() time.Time { return c.at }

func fresh(t *testing.T) (*Access, *clock) {
	t.Helper()
	home := t.TempDir()
	at := &clock{at: time.Date(2026, 10, 27, 14, 0, 0, 0, time.UTC)}
	return New(filepath.Join(home, "server"), Options{Locks: filepath.Join(home, "locks"), Now: at.now}), at
}

// refused is whether err is this package's Refusal, which is what tells a
// caller to show it rather than to report a fault.
func refused(err error) bool {
	var refusal *Refusal
	return errors.As(err, &refusal)
}

func invite(t *testing.T, a *Access) string {
	t.Helper()
	secret, _, err := a.Invite(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return secret
}

// A code pairs one machine, once. The second time it is presented it is refused,
// and the refusal says who used it, so a person who pasted it twice knows it was
// them.
func TestAnInvitationPairsOneMachineOnce(t *testing.T) {
	a, _ := fresh(t)
	secret := invite(t, a)

	paired, err := a.Pair(context.Background(), secret, "laptop1", "vps")
	if err != nil {
		t.Fatalf("a fresh invitation: %v", err)
	}
	if paired.Replaced || paired.Credential == "" || paired.Credential == secret {
		t.Errorf("pairing gave %+v", paired)
	}
	if machine, ok, err := a.Machine(paired.Credential); err != nil || !ok || machine != "laptop1" {
		t.Errorf("the new credential is %q %v %v, want laptop1's", machine, ok, err)
	}

	_, err = a.Pair(context.Background(), secret, "laptop2", "vps")
	if err == nil || !refused(err) {
		t.Fatalf("the same invitation a second time: %v", err)
	}
	for _, want := range []string{"already used", "laptop1", "mnemo server invite"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if clients, _, _ := a.Clients(); len(clients) != 1 {
		t.Errorf("after a reused code the clients are %+v", clients)
	}
}

// Two machines presenting one invitation at the same moment get one credential
// between them, because the pairing reads and writes the file under the lock.
//
// Each pairing is its own Access, as each request on a server is, so nothing in
// this process stands between them but the file lock. They all start together,
// and the clock each one reads between reading the file and writing it back
// takes its time: without the lock every one of them reads the invitation as
// unused before any of them has written, which makes the race the same on every
// run rather than a matter of luck.
func TestOneInvitationPairsOneMachineWhenSeveralPresentItAtOnce(t *testing.T) {
	home := t.TempDir()
	options := Options{Locks: filepath.Join(home, "locks")}
	dir := filepath.Join(home, "server")
	secret := invite(t, New(dir, options))

	slow := options
	slow.Now = func() time.Time {
		time.Sleep(50 * time.Millisecond)
		return time.Now()
	}
	const machines = 8
	start := make(chan struct{})
	results := make(chan error, machines)
	for i := 0; i < machines; i++ {
		go func(label string) {
			<-start
			_, err := New(dir, slow).Pair(context.Background(), secret, label, "vps")
			results <- err
		}(fmt.Sprintf("laptop%d", i+1))
	}
	close(start)

	paired := 0
	for i := 0; i < machines; i++ {
		err := <-results
		switch {
		case err == nil:
			paired++
		case !refused(err) || !strings.Contains(err.Error(), "already used"):
			t.Errorf("a pairing that lost the race: %v", err)
		}
	}
	if paired != 1 {
		t.Errorf("one invitation paired %d machines", paired)
	}
	if clients, _, err := New(dir, options).Clients(); err != nil || len(clients) != 1 {
		t.Errorf("the server knows %d clients (%v), want one", len(clients), err)
	}
}

// An hour, and not a minute more. An expired code is told apart from one never
// issued, because the answer to each is different.
func TestAnExpiredInvitationIsRefused(t *testing.T) {
	a, at := fresh(t)
	late := invite(t, a)
	at.at = at.at.Add(InvitationLifetime + time.Minute)

	_, err := a.Pair(context.Background(), late, "laptop1", "vps")
	if err == nil || !refused(err) || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("an invitation an hour and a minute old: %v", err)
	}
	if clients, _, _ := a.Clients(); len(clients) != 0 {
		t.Errorf("an expired invitation made a client: %+v", clients)
	}

	// One that is still inside its hour works.
	inTime := invite(t, a)
	at.at = at.at.Add(InvitationLifetime - time.Minute)
	if _, err := a.Pair(context.Background(), inTime, "laptop1", "vps"); err != nil {
		t.Errorf("an invitation 59 minutes old: %v", err)
	}
}

// After a day an invitation is forgotten, used or not, and reads as one never
// issued: the file does not grow for ever.
func TestOldInvitationsAreForgotten(t *testing.T) {
	a, at := fresh(t)
	old := invite(t, a)
	at.at = at.at.Add(InvitationLifetime + remembered + time.Minute)
	invite(t, a) // any write tidies up

	raw, err := os.ReadFile(a.Path())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), `"hash"`) != 1 {
		t.Errorf("the old invitation is still kept:\n%s", raw)
	}
	_, err = a.Pair(context.Background(), old, "laptop1", "vps")
	if err == nil || !strings.Contains(err.Error(), "not one this server issued") {
		t.Errorf("a forgotten invitation: %v", err)
	}
}

// What the server keeps lets nobody in: hashes, never an invitation or a
// credential, in a file only the user can read.
func TestNothingSecretIsStored(t *testing.T) {
	a, _ := fresh(t)
	secret := invite(t, a)
	unused := invite(t, a)
	paired, err := a.Pair(context.Background(), secret, "laptop1", "vps")
	if err != nil {
		t.Fatal(err)
	}

	raw, err := os.ReadFile(a.Path())
	if err != nil {
		t.Fatal(err)
	}
	for what, value := range map[string]string{
		"the used invitation": secret, "the unused one": unused, "the credential": paired.Credential,
	} {
		if strings.Contains(string(raw), value) {
			t.Errorf("%s is in the file as it is:\n%s", what, raw)
		}
	}
	if !strings.Contains(string(raw), digest(paired.Credential)) || !strings.Contains(string(raw), digest(unused)) {
		t.Errorf("the file does not hold the hashes:\n%s", raw)
	}

	if info, err := os.Stat(a.Path()); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("the file is %v %v, want 0600", info.Mode().Perm(), err)
	}
	if info, err := os.Stat(a.dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("its directory is %v %v, want 0700", info.Mode().Perm(), err)
	}
}

// Revoking one machine leaves the others working, which is the whole reason each
// has its own credential.
func TestARevokedCredentialIsNoLongerAccepted(t *testing.T) {
	a, _ := fresh(t)
	one, err := a.Pair(context.Background(), invite(t, a), "laptop1", "vps")
	if err != nil {
		t.Fatal(err)
	}
	two, err := a.Pair(context.Background(), invite(t, a), "laptop2", "vps")
	if err != nil {
		t.Fatal(err)
	}

	if revoked, err := a.Revoke(context.Background(), "laptop2"); err != nil || !revoked {
		t.Fatalf("revoking laptop2: %v %v", revoked, err)
	}
	if _, ok, _ := a.Machine(two.Credential); ok {
		t.Error("laptop2's credential still works after it was revoked")
	}
	if machine, ok, _ := a.Machine(one.Credential); !ok || machine != "laptop1" {
		t.Error("revoking laptop2 cut laptop1 off too")
	}
	if revoked, err := a.Revoke(context.Background(), "nobody"); err != nil || revoked {
		t.Errorf("revoking a label nobody paired with: %v %v", revoked, err)
	}
	clients, _, _ := a.Clients()
	if len(clients) != 1 || clients[0].Machine != "laptop1" {
		t.Errorf("after the revoke the clients are %+v", clients)
	}
}

// Pairing a label again replaces its credential, says so, and the old one stops
// working: a machine has one credential, not a collection.
func TestPairingALabelAgainReplacesItsCredential(t *testing.T) {
	a, _ := fresh(t)
	first, err := a.Pair(context.Background(), invite(t, a), "laptop1", "vps")
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.Pair(context.Background(), invite(t, a), "laptop1", "vps")
	if err != nil {
		t.Fatal(err)
	}
	if !second.Replaced {
		t.Error("pairing laptop1 again did not say it replaced a credential")
	}
	if _, ok, _ := a.Machine(first.Credential); ok {
		t.Error("the replaced credential still works")
	}
	if _, ok, _ := a.Machine(second.Credential); !ok {
		t.Error("the new credential does not work")
	}
}

// A label a machine would never have, and the server's own, are refused before
// the invitation is spent.
func TestALabelThatCannotBeAClientsIsRefused(t *testing.T) {
	a, _ := fresh(t)
	secret := invite(t, a)
	for _, label := range []string{"", "Laptop 1", "vps"} {
		if _, err := a.Pair(context.Background(), secret, label, "vps"); err == nil || !refused(err) {
			t.Errorf("the label %q: %v", label, err)
		}
	}
	if _, err := a.Pair(context.Background(), secret, "laptop1", "vps"); err != nil {
		t.Errorf("the invitation was spent by a refusal: %v", err)
	}
}

// The list says who is paired and what is still waiting to be used.
func TestClientsSaysWhoIsPairedAndWhatIsPending(t *testing.T) {
	a, at := fresh(t)
	if clients, pending, err := a.Clients(); err != nil || len(clients) != 0 || pending.Count != 0 {
		t.Fatalf("a server nobody paired with: %+v %+v %v", clients, pending, err)
	}
	if _, err := a.Pair(context.Background(), invite(t, a), "laptop2", "vps"); err != nil {
		t.Fatal(err)
	}
	invite(t, a)
	at.at = at.at.Add(time.Minute)
	invite(t, a)
	clients, pending, err := a.Clients()
	if err != nil {
		t.Fatal(err)
	}
	if len(clients) != 1 || clients[0].Machine != "laptop2" || clients[0].Paired.IsZero() {
		t.Errorf("clients: %+v", clients)
	}
	if pending.Count != 2 || !pending.Until.Equal(at.at.Add(InvitationLifetime)) {
		t.Errorf("pending: %+v", pending)
	}

	// Forgetting is everything at once.
	if err := a.Forget(context.Background()); err != nil {
		t.Fatal(err)
	}
	if clients, pending, _ := a.Clients(); len(clients) != 0 || pending.Count != 0 {
		t.Errorf("after forgetting: %+v %+v", clients, pending)
	}
}

// Invitations and credentials are the whole of what protects a store, so they
// come from the operating system and nothing about them is derived from
// anything.
func TestASecretIsThirtyTwoRandomBytesAndNeverTheSameTwice(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		secret, err := newSecret()
		if err != nil {
			t.Fatal(err)
		}
		if seen[secret] {
			t.Fatalf("the same secret twice: %s", secret)
		}
		seen[secret] = true
		decoded, err := base64.RawURLEncoding.DecodeString(secret)
		if err != nil {
			t.Fatalf("a secret that is not base64url without padding: %q", secret)
		}
		if len(decoded) != 32 {
			t.Errorf("a secret of %d bytes", len(decoded))
		}
	}
}
