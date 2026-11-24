package memory

import (
	"strings"
	"time"
)

// A write is stamped to the second, in the writing machine's local time with
// its offset (RFC 3339). Files written before that carry a day alone, and both
// stay readable: nothing is rewritten to invent a time that was never recorded.

// StampTime reads a `created` or `updated` value. A day alone reads as the start
// of that day in UTC. It is false for anything else.
func StampTime(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, true
	}
	if t, err := time.Parse("2006-01-02", value); err == nil {
		return t, true
	}
	return time.Time{}, false
}

// Newer orders two stamps, most recent first. Two machines in different zones
// write offsets that do not sort as text, so stamps are compared as moments;
// a value that is not a stamp falls back to text and sorts after every stamp.
func Newer(a, b string) bool {
	ta, oka := StampTime(a)
	tb, okb := StampTime(b)
	switch {
	case oka && okb:
		return ta.After(tb)
	case oka != okb:
		return oka
	default:
		return b < a
	}
}

// ShortStamp is a stamp as a person reads it on the card: the day and the
// minute, in the writer's own time. A day alone, or anything else, is shown as
// written.
func ShortStamp(value string) string {
	value = strings.TrimSpace(value)
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t.Format("2006-01-02 15:04")
	}
	return value
}
