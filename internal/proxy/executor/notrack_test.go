package executor

import (
	"testing"
)

func TestResolveNoTrackModelCode(t *testing.T) {
	cases := []struct {
		model string
		want  string
	}{
		{"notrack/chatgpt", "B"},
		{"notrack/b", "B"},
		{"b", "B"},
		{"chatgpt", "B"},
		{"notrack/minimax", "A"},
		{"notrack/a", "A"},
		{"a", "A"},
		{"minimax", "A"},
		{"notrack/notrack", "C"},
		{"notrack/c", "C"},
		{"c", "C"},
		{"", "C"},
	}

	for _, c := range cases {
		got := resolveNoTrackModelCode(c.model)
		if got != c.want {
			t.Errorf("resolveNoTrackModelCode(%q) = %q, want %q", c.model, got, c.want)
		}
	}
}
