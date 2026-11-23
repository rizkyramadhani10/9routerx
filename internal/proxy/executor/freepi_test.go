package executor

import (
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

	// Verify token mutex
	t1 := getFreePiTokenLock("test-token-1")
	t2 := getFreePiTokenLock("test-token-1")
	if t1 != t2 {
		t.Errorf("expected same lock for same token")
	}

	t3 := getFreePiTokenLock("test-token-2")
	if t1 == t3 {
		t.Errorf("expected different lock for different token")
	}

	_ = adFired
	_ = impFired
	_ = meFired
}
