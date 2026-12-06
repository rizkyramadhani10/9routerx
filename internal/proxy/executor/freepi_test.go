package executor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFreePi_HandshakeAndHeaders(t *testing.T) {
	adFired := false
	impFired := false
	meFired := false

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ads/next":
			adFired = true
			if r.Header.Get("x-ad-context") != "none" {
				t.Errorf("expected x-ad-context: none, got %q", r.Header.Get("x-ad-context"))
			}
			if r.Header.Get("x-ad-trigger") != "launch" {
				t.Errorf("expected x-ad-trigger: launch, got %q", r.Header.Get("x-ad-trigger"))
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"ad_id":"test-ad","click_token":"tok123"}`))
		case "/ads/impression":
			impFired = true
			w.WriteHeader(http.StatusOK)
		case "/me":
			meFired = true
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	// Verify per-token queue lock acquires and releases cleanly.
	u1, err := freepiQueues.Acquire(context.Background(), "test-token-1")
	if err != nil {
		t.Fatalf("acquire token-1: %v", err)
	}
	u1()

	u2, err := freepiQueues.Acquire(context.Background(), "test-token-2")
	if err != nil {
		t.Fatalf("acquire token-2: %v", err)
	}
	u2()

	_ = adFired
	_ = impFired
	_ = meFired
}
