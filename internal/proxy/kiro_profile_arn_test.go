// 9RouterX — local patch: Kiro profileArn + client-identity regression tests.
//
// Both defects below were measured against the live data plane on 2026-11-21
// with a real AWS Builder ID token that still had quota:
//
//	header only      -> 400 {"message":"profileArn is required for this request."}
//	body only        -> 400 {"message":"profileArn is required for this request."}
//	header + body    -> 200 application/vnd.amazon.eventstream
//
// and, with the profileArn fixed, the User-Agent gate:
//
//	AWS-SDK-JS/3.0.0 kiro-ide/1.0.0  -> 400 "This version of Kiro is no longer supported."
//	KiroIDE-0.10.32                  -> 400 same
//	KiroIDE-1.0.0                    -> 200
package proxy

import (
	json "encoding/json/v2"
	"strings"
	"testing"
)

func TestResolveKiroProfileARN(t *testing.T) {
	t.Run("a resolved ARN on the connection wins", func(t *testing.T) {
		want := "arn:aws:codewhisperer:eu-west-1:111122223333:profile/OWN"
		got := resolveKiroProfileARN(map[string]any{
			"profileArn": want,
			"authMethod": "builder-id",
		})
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})

	t.Run("builder-id falls back to the shared builder profile", func(t *testing.T) {
		got := resolveKiroProfileARN(map[string]any{"authMethod": "builder-id"})
		if got != kiroDefaultProfileARNBuilder {
			t.Errorf("got %q, want %q", got, kiroDefaultProfileARNBuilder)
		}
	})

	t.Run("social sign-ins fall back to the shared social profile", func(t *testing.T) {
		for _, method := range []string{"google", "github"} {
			got := resolveKiroProfileARN(map[string]any{"authMethod": method})
			if got != kiroDefaultProfileARNSocial {
				t.Errorf("authMethod %q: got %q, want %q", method, got, kiroDefaultProfileARNSocial)
			}
		}
	})

	t.Run("a blank ARN is treated as absent", func(t *testing.T) {
		got := resolveKiroProfileARN(map[string]any{"profileArn": "   ", "authMethod": "builder-id"})
		if got != kiroDefaultProfileARNBuilder {
			t.Errorf("got %q, want the builder default", got)
		}
	})

	t.Run("nil psd still names a profile", func(t *testing.T) {
		if got := resolveKiroProfileARN(nil); got == "" {
			t.Error("expected a non-empty default ARN for a nil psd")
		}
	})
}

func TestKiroInjectProfileArn(t *testing.T) {
	const arn = "arn:aws:codewhisperer:us-east-1:638616132270:profile/AAAACCCCXXXX"

	t.Run("adds the field when the envelope has none", func(t *testing.T) {
		body := []byte(`{"conversationState":{"chatTriggerType":"MANUAL"}}`)
		out := kiroInjectProfileArn(body, arn)
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got, _ := m["profileArn"].(string); got != arn {
			t.Errorf("profileArn = %q, want %q", got, arn)
		}
	})

	t.Run("keeps an ARN the client already sent", func(t *testing.T) {
		const own = "arn:aws:codewhisperer:us-east-1:999988887777:profile/MINE"
		body := []byte(`{"profileArn":"` + own + `","conversationState":{}}`)
		out := kiroInjectProfileArn(body, arn)
		var m map[string]any
		if err := json.Unmarshal(out, &m); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if got, _ := m["profileArn"].(string); got != own {
			t.Errorf("profileArn = %q, want the client's %q", got, own)
		}
	})

	t.Run("an empty ARN leaves the body byte-identical", func(t *testing.T) {
		body := []byte(`{"conversationState":{}}`)
		out := kiroInjectProfileArn(body, "")
		if string(out) != string(body) {
			t.Errorf("body changed: %s", out)
		}
	})

	t.Run("a non-JSON body is passed through untouched", func(t *testing.T) {
		body := []byte("not json at all")
		if out := kiroInjectProfileArn(body, arn); string(out) != string(body) {
			t.Errorf("body changed: %s", out)
		}
	})
}

// The data plane rejects the retired identity strings, so the UA has to carry
// a KiroIDE-<version> token it still accepts.
func TestKiroFingerprintUserAgent(t *testing.T) {
	machine := kiroMachineID(map[string]any{"clientId": "client-abc"}, "token")
	ua, amz := kiroFingerprintUserAgent(machine)

	for _, banned := range []string{"kiro-ide/1.0.0", "KiroIDE-0.10.32"} {
		if strings.Contains(ua, banned) {
			t.Errorf("User-Agent still carries the retired identity %q: %s", banned, ua)
		}
	}
	if !strings.Contains(ua, "KiroIDE-"+kiroIDEVersion+"-"+machine) {
		t.Errorf("User-Agent missing the KiroIDE tag: %s", ua)
	}
	if !strings.Contains(ua, "api/codewhispererruntime#") {
		t.Errorf("User-Agent missing the runtime api token: %s", ua)
	}
	if !strings.Contains(amz, "KiroIDE-"+kiroIDEVersion+"-"+machine) {
		t.Errorf("x-amz-user-agent missing the KiroIDE tag: %s", amz)
	}
}

func TestKiroMachineID(t *testing.T) {
	t.Run("stable for the same account", func(t *testing.T) {
		psd := map[string]any{"clientId": "client-abc"}
		if a, b := kiroMachineID(psd, "tok"), kiroMachineID(psd, "tok"); a != b {
			t.Errorf("machine id is not stable: %q vs %q", a, b)
		}
	})

	t.Run("differs between accounts", func(t *testing.T) {
		a := kiroMachineID(map[string]any{"clientId": "client-abc"}, "tok")
		b := kiroMachineID(map[string]any{"clientId": "client-xyz"}, "tok")
		if a == b {
			t.Error("two accounts produced the same machine id")
		}
	})

	t.Run("falls back to the token then to a literal", func(t *testing.T) {
		if got := kiroMachineID(nil, "tok"); got == "" {
			t.Error("expected a machine id from the token alone")
		}
		if got := kiroMachineID(nil, ""); got == "" {
			t.Error("expected a machine id for an anonymous connection")
		}
	})
}
