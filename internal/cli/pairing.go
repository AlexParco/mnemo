package cli

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
)

// The pairing code: everything another machine needs to pair with this one, in
// one string somebody can copy.
//
// It carries an invitation — one use, one hour — and not a credential: the
// machine that uses it gets a credential of its own from the server, and the
// code is worth nothing afterwards. It is still a secret for that hour, so it is
// printed once by `server setup` and by `server invite`, never logged, never
// stored, and never taken as a command-line argument.

// codePrefix names the format so that a code from another version is refused
// with a sentence rather than a decoding error.
const codePrefix = "mnemo2_"

// anyVersion is what a code from any version of mnemo starts with.
var anyVersion = regexp.MustCompile(`^mnemo[0-9]+_`)

// pairing is what a code carries.
type pairing struct {
	Machine    string `json:"machine"`
	Port       int    `json:"port"`
	Invitation string `json:"invitation"`
}

// code is the pairing as the string a person copies.
func (p pairing) code() string {
	// Field order is the struct's, which is why this is a struct and not a map:
	// a map would reorder and two codes for the same server would look
	// different, which somebody comparing them by eye would read as a problem.
	encoded, err := json.Marshal(p)
	if err != nil {
		// Three strings and an integer cannot fail to encode.
		panic("encoding a pairing code: " + err.Error())
	}
	return codePrefix + base64.RawURLEncoding.EncodeToString(encoded)
}

// readCode turns a pasted code back into what it carries.
//
// Everything that can be wrong with it is wrong in a way the person can fix, so
// each is its own sentence: a code from somewhere else, a code that was cut in
// half by a terminal, a code from a version that writes them differently. None
// of them repeats the code: it is a secret, and an error goes to a terminal.
func readCode(given string) (pairing, error) {
	var carried pairing
	given = strings.TrimSpace(given)
	rest, ok := strings.CutPrefix(given, codePrefix)
	if !ok {
		if other := anyVersion.FindString(given); other != "" {
			return carried, usage("that pairing code is from another version of mnemo (%s). Run mnemo "+
				"update on both machines, then mnemo server invite on the server for a new code.", other)
		}
		return carried, usage("that is not a mnemo pairing code: one starts with %s. Run mnemo server "+
			"invite on the machine that keeps the memory, and paste what it prints.", codePrefix)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil {
		return carried, usage("that pairing code is damaged — it may have been cut short when it was " +
			"copied. Paste the whole of it, or run mnemo server invite for a new one.")
	}
	if err := json.Unmarshal(decoded, &carried); err != nil {
		return carried, usage("that pairing code is not one this version understands. Run mnemo update on " +
			"both machines so they are the same version.")
	}
	switch {
	case carried.Machine == "":
		return carried, usage("that pairing code does not say which machine it is for")
	case carried.Port <= 0 || carried.Port > 65535:
		return carried, usage("that pairing code names port %d, which is not a port", carried.Port)
	case carried.Invitation == "":
		return carried, usage("that pairing code carries no invitation, so it cannot pair anything")
	}
	return carried, nil
}

// printCode is how a code is handed over: once, with what to do with it, and
// with a word about what it is.
func printCode(out io.Writer, carried pairing, expires time.Time) error {
	_, err := fmt.Fprintf(out, "  Pairing code for one machine to use with %s. It works once, until %s:\n\n"+
		"    %s\n\n"+
		"  On that machine, run:\n\n"+
		"    mnemo connect --pair\n\n"+
		"  and paste the code when it asks. It is printed once; mnemo server invite prints another, one "+
		"per machine.\n",
		carried.Machine, expires.Local().Format("15:04"), carried.code())
	return err
}
