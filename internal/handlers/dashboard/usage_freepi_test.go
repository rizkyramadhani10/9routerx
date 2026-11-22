package dashboard

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchFreePiUsage_Success(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-fp-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"handle": "testuser",
			"tier": "established",
			"allowance_credits": 15000,
			"remaining_credits_today": 12000,
			"refill_at": "2026-11-23T00:00:00Z",
			"credit_credits": 500,
			"bonus_wallet_credits": 100,
			"request_count_today": 10,
			"prompt_tokens_today": 2000,
			"completion_tokens_today": 500
		}`))
	}))
	defer srv.Close()

	prevURL := freePiStatsURL
	freePiStatsURL = srv.URL
	defer func() { freePiStatsURL = prevURL }()

	res := fetchFreePiUsage(context.Background(), "test-fp-token")
	if res.message != "" && len(res.quotas) == 0 {
		t.Fatalf("unexpected error message: %s", res.message)
	}

	if res.plan != "FreePI (established) · @testuser" {
		t.Errorf("plan = %q, want %q", res.plan, "FreePI (established) · @testuser")
	}

	daily, ok := res.quotas["Daily Credits"].(map[string]any)
	if !ok {
		t.Fatalf("missing Daily Credits quota")
	}
	if daily["total"] != 15000.0 || daily["used"] != 3000.0 {
		t.Errorf("Daily Credits: got used %v, total %v; want 3000, 15000", daily["used"], daily["total"])
	}

	wallet, ok := res.quotas["Credits Wallet"].(map[string]any)
	if !ok {
		t.Fatalf("missing Credits Wallet quota")
	}
	if wallet["total"] != 600.0 {
		t.Errorf("Credits Wallet: got total %v, want 600", wallet["total"])
	}
}

func TestFetchFreePiUsage_Unauthorized(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()

	prevURL := freePiStatsURL
	freePiStatsURL = srv.URL
	defer func() { freePiStatsURL = prevURL }()

	res := fetchFreePiUsage(context.Background(), "bad-token")
	if res.message == "" {
		t.Errorf("expected failure message on 401")
	}
}
