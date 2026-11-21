// 9RouterX — ported & modified by https://github.com/yanstd888/ — https://t.me/aiclub_id
package freeresilience

import (
	"net/http"
	"testing"
	"time"
)

// TestAuthRefusalIsNotATierEvent pins the rule that a credential refusal
// arriving as 403 does not open a tier cooldown.
//
// Live case this came from: AWS CodeWhisperer (Kiro) answers a stale bearer
// token with 403 {"message":"The bearer token included in the request is
// invalid."}. Read by status alone that is a "forbidden" free-tier event, and
// because kiro is catalogued as recurring-monthly the whole provider was
// parked until the 1st of the next month — ten days — while the actual fault
// was one connection whose token needed a refresh.
func TestAuthRefusalIsNotATierEvent(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"aws bearer", `{"message":"The bearer token included in the request is invalid.","reason":null}`},
		{"invalid token", `{"error":"invalid token"}`},
		{"expired token", `{"error":"token has expired"}`},
		{"oidc invalid_grant", `{"error":"invalid_grant","error_description":"Invalid request"}`},
		{"openai bad key", `{"error":{"message":"Incorrect API key provided: sk-abc"}}`},
		{"google bad key", `{"error":{"message":"API key not valid. Please pass a valid API key."}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyFreeTierError(http.StatusForbidden, []byte(tc.body)); got != KindNone {
				t.Errorf("403 %s = %q, want KindNone (auth, not a tier event)", tc.name, got)
			}
		})
	}
}

// TestAuthRefusalDoesNotOverrideRealQuotaSignal keeps the escape hatch: when
// the body actually names a free-tier condition, that verdict stands even if
// the same body happens to mention a token.
func TestAuthRefusalDoesNotOverrideRealQuotaSignal(t *testing.T) {
	body := []byte(`{"error":{"type":"FreeTierError","message":"free allowance exhausted for this token"}}`)
	if got := ClassifyFreeTierError(http.StatusForbidden, body); got != KindQuota {
		t.Errorf("FreeTierError body = %q, want KindQuota", got)
	}
}

// TestForbiddenWithoutAuthVocabularyStaysForbidden guards the other direction:
// a plain 403 with no credential wording is still a free-tier refusal.
func TestForbiddenWithoutAuthVocabularyStaysForbidden(t *testing.T) {
	if got := ClassifyFreeTierError(http.StatusForbidden, []byte(`{"error":"forbidden"}`)); got != KindForbidden {
		t.Errorf("plain 403 = %q, want KindForbidden", got)
	}
	if got := ClassifyFreeTierError(http.StatusForbidden, nil); got != KindForbidden {
		t.Errorf("empty-body 403 = %q, want KindForbidden", got)
	}
}

// TestAuthRefusalDoesNotOpenCooldown drives the whole path: a 403 auth refusal
// recorded through the tracker must leave the provider serving.
func TestAuthRefusalDoesNotOpenCooldown(t *testing.T) {
	store := &fakeStore{}
	tr := NewTracker(FallbackConfig{Enabled: true}, store, func(provider, model string) string {
		return RegimeRecurringMonthly
	})
	now := time.Date(2026, 11, 21, 14, 0, 0, 0, time.UTC)
	tr.SetClock(func() time.Time { return now })

	tr.RecordOutcome("kiro", "claude-sonnet-4.5", http.StatusForbidden,
		[]byte(`{"message":"The bearer token included in the request is invalid.","reason":null}`), 900, nil)

	if cooling, until := tr.IsCooling("kiro"); cooling {
		t.Fatalf("auth refusal opened a cooldown until %s; want provider still serving", until)
	}
	if len(store.events) != 0 {
		t.Fatalf("auth refusal recorded %d limit events; want 0", len(store.events))
	}
}

// TestMonthlyTierStillCoolsOnRealForbidden makes sure the fix did not disable
// the monthly park for a genuine tier refusal.
func TestMonthlyTierStillCoolsOnRealForbidden(t *testing.T) {
	tr := NewTracker(FallbackConfig{Enabled: true}, nil, func(provider, model string) string {
		return RegimeRecurringMonthly
	})
	now := time.Date(2026, 11, 21, 14, 0, 0, 0, time.UTC)
	tr.SetClock(func() time.Time { return now })

	tr.RecordOutcome("kiro", "claude-sonnet-4.5", http.StatusForbidden,
		[]byte(`{"message":"Your monthly credit allowance is exhausted."}`), 900, nil)

	cooling, until := tr.IsCooling("kiro")
	if !cooling {
		t.Fatal("a real monthly refusal must still cool the provider")
	}
	want := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if !until.Equal(want) {
		t.Errorf("cooldown until %s, want %s", until, want)
	}
}
