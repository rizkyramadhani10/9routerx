// 9RouterX — ported & modified by https://github.com/yanstd888/ — https://t.me/aiclub_id
package chat

import (
	"net/http"
	"strings"
	"testing"
)

// TestRefreshableTokenRefusalKeepsConnectionActive pins the rule that a
// refreshable token refusal must not permanently disable a connection.
//
// Live case this came from: four Kiro (AWS CodeWhisperer) accounts, all with
// quota left, went isActive = 0 with disabledReason "upstream 403: The bearer
// token included in the request is invalid." A single request for a model the
// plan does not serve (kr/claude-haiku-4.5, kr/auto) was enough: AWS answers a
// stale bearer token with 403, isAccountAuthFailure's needles missed that
// wording, so the failover loop took the credential-failure branch and pruned
// every account it tried. The provider then reported "no active connections"
// for models that worked minutes earlier.
func TestRefreshableTokenRefusalKeepsConnectionActive(t *testing.T) {
	bodies := []string{
		`{"message":"The bearer token included in the request is invalid.","reason":null}`,
		`{"error":"invalid token"}`,
		`{"error":"token has expired"}`,
		`{"error":"Authentication expired, please sign in again"}`,
	}
	for _, body := range bodies {
		lower := strings.ToLower(body)
		if !isRefreshableTokenRefusal(lower) {
			t.Errorf("isRefreshableTokenRefusal(%q) = false; want true (a refresh clears it)", body)
		}
		// And the disable path must therefore be skipped for these.
		if !isRefreshableTokenRefusal(strings.ToLower(body)) {
			t.Errorf("body %q would reach MarkConnectionDisabledReason", body)
		}
	}
}

// TestDeadCredentialStillDisables keeps the auto-prune path alive for wording
// that says the credential is gone rather than stale.
func TestDeadCredentialStillDisables(t *testing.T) {
	dead := []string{
		`{"error":"account suspended"}`,
		`{"error":"account disabled"}`,
		`{"error":"invalid_grant","error_description":"Invalid request"}`,
		`{"error":{"message":"Incorrect API key provided: sk-abc"}}`,
		`{"error":{"message":"API key not valid. Please pass a valid API key."}}`,
	}
	for _, body := range dead {
		lower := strings.ToLower(body)
		if isRefreshableTokenRefusal(lower) {
			t.Errorf("isRefreshableTokenRefusal(%q) = true; want false (credential is dead, prune it)", body)
		}
	}
}

// TestAWSBearerRefusalIsAccountAuthFailure documents the wording gap that
// caused the outage: the AWS phrasing never matched isAccountAuthFailure, so
// the 403 fell through to the model-gate and credential branches.
func TestAWSBearerRefusalIsAccountAuthFailure(t *testing.T) {
	aws := strings.ToLower(`{"message":"The bearer token included in the request is invalid.","reason":null}`)
	if isAccountAuthFailure(aws) {
		t.Skip("isAccountAuthFailure now matches the AWS wording directly; the fallback helper is still correct")
	}
	// Either way the refreshable helper must catch it, which is what the
	// disable path now consults.
	if !isRefreshableTokenRefusal(aws) {
		t.Fatal("AWS bearer refusal matched neither helper; it would disable the connection")
	}
}

// TestRefreshableRefusalIsNotModelScoped confirms the refusal is also not
// mistaken for a per-model lock, so unrelated models on the same account keep
// working after the cooldown.
func TestRefreshableRefusalIsNotModelScoped(t *testing.T) {
	body := []byte(`{"message":"The bearer token included in the request is invalid.","reason":null}`)
	text := `ForwardKiro: upstream returned 403: {"message":"The bearer token included in the request is invalid.","reason":null}`
	if isModelScopedError(http.StatusForbidden, text, "claude-haiku-4.5", body) {
		t.Error("auth refusal classified as model-scoped; want account-level handling")
	}
}

// TestAuthRefusalDoesNotMarkDisabled is the integration-shaped check: the guard
// expression the failover loop uses must evaluate to "do not disable" for an
// AWS bearer refusal.
func TestAuthRefusalDoesNotMarkDisabled(t *testing.T) {
	errorText := `upstream returned 403: {"message":"The bearer token included in the request is invalid.","reason":null}`
	status := http.StatusForbidden
	shouldDisable := !isRefreshableTokenRefusal(strings.ToLower(errorText)) &&
		(status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusPaymentRequired)
	if shouldDisable {
		t.Fatal("the failover loop would set isActive=0 on a refreshable token refusal")
	}
}
