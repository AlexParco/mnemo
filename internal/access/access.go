// Package access decides who may use a server: the one-time invitations a
// pairing code carries, and the credential each client machine trades one for.
//
// Nothing secret is kept. The server stores the SHA-256 of every invitation and
// every credential, so a copy of its files lets nobody in, and both are checked
// by hashing what was presented and comparing hashes in constant time. Both are
// 32 random bytes, so a plain hash is enough: there is nothing short enough to
// guess that a slow hash would protect.
//
// Every operation reads the file it needs. A server holds nothing in memory
// between requests, so a revoke takes effect on the very next one, and the
// commands that change the file need no way to tell the server about it.
package access

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/AlexParco/mnemo/internal/lock"
	"github.com/AlexParco/mnemo/internal/memory"
)

// InvitationLifetime is how long a pairing code works. Long enough to walk to
// the other machine and set up SSH; short enough that a code left in a
// scrollback or a chat is worthless by the evening.
const InvitationLifetime = time.Hour

// remembered is how long an invitation is kept after it expires, used or not, so
// that a late or reused code is told which of the two it is rather than that it
// was never issued.
const remembered = 24 * time.Hour

// FileName is the one file this package keeps, in the directory it is given.
const FileName = "access.json"

// Options are what an Access works with besides its directory.
type Options struct {
	// Locks is the directory lock files are kept in, normally <state>/locks. It
	// is required: the lock is what lets one invitation pair one machine.
	Locks string
	// Now is the clock. Expiry depends on it, so a test sets it.
	Now func() time.Time
}

// Access is one server's invitations and credentials, in one directory.
type Access struct {
	dir    string
	locker *lock.Locker
	now    func() time.Time
}

// New returns the Access kept in dir, normally <state>/server.
func New(dir string, opts Options) *Access {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Access{dir: dir, locker: lock.New(opts.Locks), now: now}
}

// Path is the file itself.
func (a *Access) Path() string { return filepath.Join(a.dir, FileName) }

// Refusal is a request this package turned down for a reason the person can act
// on: a code that expired, was used, or was never issued; a label that cannot be
// one. The message is the sentence they read, and the kind says which of those
// it is, for a caller that answers each differently.
type Refusal struct {
	Kind    RefusalKind
	Message string
}

// RefusalKind is what a refusal was about.
type RefusalKind int

const (
	// BadLabel is a machine label mnemo would never give.
	BadLabel RefusalKind = iota
	// ServerLabel is the server's own label, which a client cannot have.
	ServerLabel
	// BadInvitation is an invitation never issued, expired, or already used.
	BadInvitation
)

func (r *Refusal) Error() string { return r.Message }

// invitation is one code's record. The secret itself is never here.
type invitation struct {
	Hash    string    `json:"hash"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
	Used    time.Time `json:"used,omitzero"`
	UsedBy  string    `json:"used_by,omitempty"`
}

// client is one paired machine. The credential itself is never here either.
type client struct {
	Machine string    `json:"machine"`
	Hash    string    `json:"hash"`
	Paired  time.Time `json:"paired"`
}

// file is access.json as it is written.
type file struct {
	Invitations []invitation `json:"invitations"`
	Clients     []client     `json:"clients"`
}

// Client is a paired machine as the commands show it.
type Client struct {
	Machine string
	Paired  time.Time
}

// Pending is what is known about invitations nobody has used yet.
type Pending struct {
	Count int
	// Until is when the last of them expires.
	Until time.Time
}

// Paired is what pairing hands back: the credential, once, and whether that
// machine had one before, which now no longer works.
type Paired struct {
	Credential string
	Replaced   bool
}

// Invite makes one invitation and returns its secret. The secret is what goes
// into a pairing code; only its hash is kept.
func (a *Access) Invite(ctx context.Context) (secret string, expires time.Time, err error) {
	secret, err = newSecret()
	if err != nil {
		return "", time.Time{}, err
	}
	err = a.change(ctx, func(f *file, now time.Time) error {
		expires = now.Add(InvitationLifetime)
		f.Invitations = append(f.Invitations, invitation{
			Hash: digest(secret), Created: now, Expires: expires,
		})
		return nil
	})
	return secret, expires, err
}

// Pair trades an invitation for a credential bound to machine, under the lock,
// so two machines presenting one invitation at once get one credential between
// them. The invitation is marked used and the credential stored in the same
// write.
//
// server is the server's own label: a client by that name would collide with it
// on every address.
func (a *Access) Pair(ctx context.Context, secret, machine, server string) (Paired, error) {
	var paired Paired
	if machine == "" || memory.NormalizeMachine(machine) != machine {
		return paired, &Refusal{BadLabel, fmt.Sprintf("%q is not a machine label mnemo would give: a label is "+
			"lower-case letters, digits and dashes. Set one on that machine with mnemo config set machine "+
			"<label>", machine)}
	}
	if machine == server {
		return paired, &Refusal{ServerLabel, fmt.Sprintf("%s is this server's own label, so every address on that "+
			"machine would collide with one here. Give one of them another label with: mnemo config set "+
			"machine <label>", machine)}
	}
	credential, err := newSecret()
	if err != nil {
		return paired, err
	}
	presented := digest(secret)
	err = a.change(ctx, func(f *file, now time.Time) error {
		found := -1
		// Every hash is compared, and none of them stops the loop: how long
		// this takes must not say how many invitations came before the match.
		for i := range f.Invitations {
			if same(f.Invitations[i].Hash, presented) && found < 0 {
				found = i
			}
		}
		if found < 0 {
			return &Refusal{BadInvitation, "that pairing code is not one this server issued, or it expired more than a " +
				"day ago. Run mnemo server invite on the server for a new one."}
		}
		invited := &f.Invitations[found]
		if !invited.Used.IsZero() {
			return &Refusal{BadInvitation, fmt.Sprintf("that pairing code was already used, by %s at %s. A code pairs "+
				"one machine once: run mnemo server invite on the server for a new one.",
				invited.UsedBy, invited.Used.Local().Format("2006-01-02 15:04"))}
		}
		if !now.Before(invited.Expires) {
			return &Refusal{BadInvitation, fmt.Sprintf("that pairing code expired at %s. Run mnemo server invite on "+
				"the server for a new one.", invited.Expires.Local().Format("2006-01-02 15:04"))}
		}
		invited.Used, invited.UsedBy = now, machine

		kept := f.Clients[:0]
		for _, known := range f.Clients {
			if known.Machine == machine {
				paired.Replaced = true
				continue
			}
			kept = append(kept, known)
		}
		f.Clients = append(kept, client{Machine: machine, Hash: digest(credential), Paired: now})
		return nil
	})
	if err != nil {
		return Paired{}, err
	}
	paired.Credential = credential
	return paired, nil
}

// Machine is the machine a credential was issued to, and false when no machine
// has it. It reads the file every time: there is no cache for a revoke to wait
// for.
func (a *Access) Machine(credential string) (string, bool, error) {
	f, err := a.read()
	if err != nil {
		return "", false, err
	}
	presented := digest(credential)
	machine, found := "", false
	// As in Pair: every hash is compared, and the loop never stops early.
	for _, known := range f.Clients {
		if same(known.Hash, presented) && !found {
			machine, found = known.Machine, true
		}
	}
	return machine, found, nil
}

// Clients lists the paired machines by label, and what is pending.
func (a *Access) Clients() ([]Client, Pending, error) {
	f, err := a.read()
	if err != nil {
		return nil, Pending{}, err
	}
	out := make([]Client, 0, len(f.Clients))
	for _, known := range f.Clients {
		out = append(out, Client{Machine: known.Machine, Paired: known.Paired})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Machine < out[j].Machine })

	var pending Pending
	now := a.now()
	for _, invited := range f.Invitations {
		if invited.Used.IsZero() && now.Before(invited.Expires) {
			pending.Count++
			if invited.Expires.After(pending.Until) {
				pending.Until = invited.Expires
			}
		}
	}
	return out, pending, nil
}

// Revoke deletes a machine's credential, and says whether there was one.
func (a *Access) Revoke(ctx context.Context, machine string) (bool, error) {
	revoked := false
	err := a.change(ctx, func(f *file, _ time.Time) error {
		kept := f.Clients[:0]
		for _, known := range f.Clients {
			if known.Machine == machine {
				revoked = true
				continue
			}
			kept = append(kept, known)
		}
		f.Clients = kept
		return nil
	})
	return revoked, err
}

// Forget deletes every invitation and every credential, which is what removing a
// server means: one set up again later starts with nobody paired.
func (a *Access) Forget(ctx context.Context) error {
	return a.locker.Hold(ctx, a.dir, func() error {
		err := os.Remove(a.Path())
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing %s: %w", a.Path(), err)
		}
		return nil
	})
}

// change reads the file under the lock, lets fn change it, drops the
// invitations nobody needs remembered any more, and writes it back atomically.
// Nothing is written when fn refuses.
func (a *Access) change(ctx context.Context, fn func(*file, time.Time) error) error {
	return a.locker.Hold(ctx, a.dir, func() error {
		f, err := a.read()
		if err != nil {
			return err
		}
		now := a.now()
		if err := fn(f, now); err != nil {
			return err
		}
		kept := f.Invitations[:0]
		for _, invited := range f.Invitations {
			if now.Before(invited.Expires.Add(remembered)) {
				kept = append(kept, invited)
			}
		}
		f.Invitations = kept
		return a.write(f)
	})
}

// read is the file, or an empty one when there is none yet: a server nobody has
// paired with is a normal state. A file that is there and cannot be read is an
// error, never an empty list — but never an open door either, because an empty
// list lets nobody in.
func (a *Access) read() (*file, error) {
	f := &file{}
	raw, err := os.ReadFile(a.Path())
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", a.Path(), err)
	}
	if err := json.Unmarshal(raw, f); err != nil {
		return nil, fmt.Errorf("%s is not the file mnemo writes: %w", a.Path(), err)
	}
	return f, nil
}

// write replaces the file, 0600 in a 0700 directory, through a temporary file
// and a rename, so a reader never sees half of it.
func (a *Access) write(f *file) error {
	if err := os.MkdirAll(a.dir, 0o700); err != nil {
		return fmt.Errorf("creating %s: %w", a.dir, err)
	}
	// MkdirAll leaves an existing directory as it was; this one holds the only
	// record of who may use the server, so it is made private either way.
	if err := os.Chmod(a.dir, 0o700); err != nil {
		return fmt.Errorf("making %s private: %w", a.dir, err)
	}
	if f.Invitations == nil {
		f.Invitations = []invitation{}
	}
	if f.Clients == nil {
		f.Clients = []client{}
	}
	encoded, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	temporary, err := os.CreateTemp(a.dir, ".access-*")
	if err != nil {
		return fmt.Errorf("writing in %s: %w", a.dir, err)
	}
	defer os.Remove(temporary.Name())
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return err
	}
	if _, err := temporary.Write(append(encoded, '\n')); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporary.Name(), a.Path()); err != nil {
		return fmt.Errorf("replacing %s: %w", a.Path(), err)
	}
	return nil
}

// newSecret is 32 bytes from the operating system, base64url without padding.
// Nothing about it is derived from anything a person could work out.
func newSecret() (string, error) {
	value := make([]byte, 32)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("this machine's source of randomness is not working, so mnemo will not "+
			"invent a secret: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

// digest is what is stored in place of a secret.
func digest(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// same compares two digests in constant time. Both are the hex of a SHA-256, so
// their lengths are equal whatever was presented.
func same(stored, presented string) bool {
	return subtle.ConstantTimeCompare([]byte(stored), []byte(presented)) == 1
}
