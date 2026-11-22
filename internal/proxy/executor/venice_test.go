// 9RouterX — ported & modified by https://github.com/yanstd888/ — https://t.me/aiclub_id
package executor

import (
	"testing"
)

func TestIsVeniceOfficialKey(t *testing.T) {
	cases := []struct {
		key  string
		want bool
	}{
		{"", false},
		{"   ", false},
		{"public", false},
		{"none", false},
		{"default", false},
		{"no-auth", false},
		{"no-auth-virtual", false},
		{"vnc_live_12345", true},
		{"my-custom-paid-key", true},
	}

	for _, c := range cases {
		got := isVeniceOfficialKey(c.key)
		if got != c.want {
			t.Errorf("isVeniceOfficialKey(%q) = %v, want %v", c.key, got, c.want)
		}
	}
}
