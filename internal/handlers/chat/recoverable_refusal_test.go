package chat

import (
	"strings"
	"testing"
)

// A provider that gates its free tier on an account *setting* must not have the
// connection pruned. tokenharbor answers 403 free_models_disabled while the API
// key still authenticates (GET /v1/models → 200), so disabling the connection
// throws away a working credential over a dashboard checkbox. 278 of 349
// tokenharbor connections were pruned this way by a handful of requests.
func TestFreeTierConsentRefusalIsRecoverable(t *testing.T) {
	bodies := []string{
		`{"error":{"message":"Please confirm free-model data sharing in your dashboard to keep using this route.","type":"free_models_disabled","code":"free_models_disabled"}}`,
		`{"error":{"message":"Free models are turned off for your account. Turn them on in your dashboard to keep using this route.","type":"free_models_disabled"}}`,
		`{"error":{"message":"Free-model consent has changed. Review and enable free models."}}`,
	}
	for _, body := range bodies {
		if !isRecoverableRefusal(strings.ToLower(body)) {
			t.Errorf("consent refusal should be recoverable, got false for %q", body)
		}
	}
}

// A dead credential must still be pruned: the guard must not become a blanket
// "never disable anything".
func TestDeadCredentialIsNotRecoverable(t *testing.T) {
	bodies := []string{
		`{"error":{"message":"Incorrect API key provided.","type":"invalid_request_error"}}`,
		`{"error":{"message":"Invalid API key","code":"invalid_api_key"}}`,
		`{"error":{"message":"This account has been suspended."}}`,
		`{"error":{"message":"account disabled"}}`,
		`{"error":"invalid_grant","error_description":"refresh token revoked"}`,
	}
	for _, body := range bodies {
		if isRecoverableRefusal(strings.ToLower(body)) {
			t.Errorf("dead credential must stay prunable, got true for %q", body)
		}
	}
}

// The Kiro wording keeps working through the superset.
func TestKiroBearerRefusalStillRecoverable(t *testing.T) {
	body := `{"message":"The bearer token included in the request is invalid."}`
	if !isRecoverableRefusal(strings.ToLower(body)) {
		t.Error("kiro bearer refusal should be recoverable")
	}
}

// An empty body is not a reason to keep a connection: no wording means no
// evidence either way, and the caller's other guards decide.
func TestEmptyRefusalIsNotRecoverable(t *testing.T) {
	if isRecoverableRefusal("") {
		t.Error("empty body must not be treated as recoverable")
	}
}
