// 9RouterX — ported & modified by https://github.com/yanstd888/ — https://t.me/aiclub_id
package oauth

import (
	"context"
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFreepiDeviceFlow(t *testing.T) {
	mux := http.NewServeMux()

	// Device endpoint
	mux.HandleFunc("/auth/github/device", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, map[string]any{
			"session_id":                "sess_xyz123",
			"user_code":                 "ABCD-1234",
			"verification_uri":          "https://github.com/login/device",
			"verification_uri_complete": "https://github.com/login/device?user_code=ABCD-1234",
			"expires_in":                899,
			"interval":                  5,
		})
	})

	// Consent endpoint
	mux.HandleFunc("/auth/consent", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// Token endpoint (pending then authorized)
	pollCount := 0
	mux.HandleFunc("/auth/token", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		pollCount++
		if pollCount == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"authorization_pending"}`))
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.MarshalWrite(w, map[string]any{
			"token":  "fp_token_live_abc",
			"status": "authorized",
		})
	})

	// Stats endpoint
	mux.HandleFunc("/me/stats", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.MarshalWrite(w, map[string]any{
			"handle": "testuser",
			"tier":   "free",
		})
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	oldClient := deviceClient
	oldTokenURL := freepiTokenURL
	oldStatsURL := freepiStatsURL
	deviceClient = ts.Client()
	freepiTokenURL = ts.URL + "/auth/token"
	freepiStatsURL = ts.URL + "/me/stats"
	defer func() {
		deviceClient = oldClient
		freepiTokenURL = oldTokenURL
		freepiStatsURL = oldStatsURL
	}()

	// Poll pending
	_, pendingErr := freepiPoll(context.Background(), "sess_xyz123")
	if pendingErr == nil || pendingErr.Error() != "authorization_pending" {
		t.Fatalf("expected authorization_pending on first poll, got %v", pendingErr)
	}

	// Poll success
	tokens, authErr := freepiPoll(context.Background(), "sess_xyz123")
	if authErr != nil {
		t.Fatalf("poll failed: %v", authErr)
	}
	if tokens.access != "fp_token_live_abc" {
		t.Errorf("expected access token fp_token_live_abc, got %q", tokens.access)
	}
	if tokens.email != "testuser@github" {
		t.Errorf("expected email testuser@github, got %q", tokens.email)
	}
	if tokens.extra["handle"] != "testuser" {
		t.Errorf("expected handle testuser, got %v", tokens.extra["handle"])
	}
}
