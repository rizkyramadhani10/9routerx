package dashboard

import (
	"net/http"
	"testing"
)

// TestClassifyCodebuddyProbe pins the three business codes that decide whether
// a CodeBuddy connection is usable. The HTTP status alone is not enough: the
// gateway answers 403 for a banned account and 400 for a channel-verification
// rejection, and treating either as "token ok" is what let a banned account
// keep receiving traffic.
func TestClassifyCodebuddyProbe(t *testing.T) {
	cfg := oauthProbeConfig{
		acceptStatuses: []int{http.StatusBadRequest, http.StatusTooManyRequests},
	}

	t.Run("banned account is not valid", func(t *testing.T) {
		got := classifyCodebuddyProbe(http.StatusForbidden,
			[]byte(`{"code":11140,"msg":"request illegal","displayMsg":{"en":"Your account has been restricted due to unusual activity"}}`), cfg)
		if got.valid {
			t.Fatalf("11140 reported valid; message=%q", got.message)
		}
		if got.message == "" {
			t.Fatal("11140 must carry an actionable message")
		}
	})

	t.Run("channel verification rejection is not valid", func(t *testing.T) {
		got := classifyCodebuddyProbe(http.StatusBadRequest,
			[]byte(`{"code":11128,"msg":"request illegal"}`), cfg)
		if got.valid {
			t.Fatalf("11128 reported valid; message=%q", got.message)
		}
	})

	t.Run("credits exhausted is a soft success", func(t *testing.T) {
		got := classifyCodebuddyProbe(http.StatusTooManyRequests,
			[]byte(`{"code":14018,"msg":"Credits exhausted"}`), cfg)
		if !got.valid {
			t.Fatalf("14018 should stay valid with a warning, got message=%q", got.message)
		}
		if got.message == "" {
			t.Fatal("14018 must carry the credits warning")
		}
	})

	t.Run("plain accepted status without a code stays valid", func(t *testing.T) {
		got := classifyCodebuddyProbe(http.StatusBadRequest, []byte(`{"msg":"first message is not system prompt"}`), cfg)
		if !got.valid {
			t.Fatalf("accepted 400 with no business code should be valid, got %q", got.message)
		}
	})

	t.Run("non-JSON body falls back to the generic classifier", func(t *testing.T) {
		got := classifyCodebuddyProbe(http.StatusUnauthorized, []byte(`<html>401</html>`), cfg)
		if got.valid {
			t.Fatal("401 must never be valid")
		}
	})
}

func TestCodebuddyErrorCode(t *testing.T) {
	cases := []struct {
		body string
		want int
	}{
		{`{"code":11140}`, 11140},
		{`{"code":0,"msg":"OK"}`, 0},
		{`{"msg":"no code here"}`, 0},
		{``, 0},
		{`not json`, 0},
	}
	for _, c := range cases {
		if got := codebuddyErrorCode([]byte(c.body)); got != c.want {
			t.Errorf("codebuddyErrorCode(%q) = %d, want %d", c.body, got, c.want)
		}
	}
}
