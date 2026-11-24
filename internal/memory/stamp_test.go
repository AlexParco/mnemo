package memory

import "testing"

func TestNewer(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{"later the same day", "2026-11-24T12:00:00-05:00", "2026-11-24T09:00:00-05:00", true},
		{"earlier the same day", "2026-11-24T09:00:00-05:00", "2026-11-24T12:00:00-05:00", false},
		// As text, 16:00Z sorts above 12:00-05:00, which is 17:00Z.
		{"zones compared as moments", "2026-11-24T12:00:00-05:00", "2026-11-24T16:00:00Z", true},
		{"a time after a day alone", "2026-11-24T08:00:00-05:00", "2026-11-24", true},
		{"a later day alone", "2026-11-25", "2026-11-24T23:00:00Z", true},
		{"any stamp before something that is not one", "2020-01-01", "someday", true},
		{"not a stamp after a stamp", "someday", "2020-01-01", false},
		{"two equal stamps", "2026-11-24", "2026-11-24", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Newer(c.a, c.b); got != c.want {
				t.Errorf("Newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
			}
		})
	}
}

func TestShortStamp(t *testing.T) {
	for in, want := range map[string]string{
		"2026-11-24T09:15:30-05:00": "2026-11-24 09:15",
		"2026-11-24":                "2026-11-24",
		" whenever ":                "whenever",
	} {
		if got := ShortStamp(in); got != want {
			t.Errorf("ShortStamp(%q) = %q, want %q", in, got, want)
		}
	}
}
