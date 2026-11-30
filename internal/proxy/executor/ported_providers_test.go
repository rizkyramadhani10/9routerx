package executor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9routerx/proxy/internal/providers"
)

func TestPortedProviders_ConfigsAndExecutors(t *testing.T) {
	testCases := []struct {
		id          string
		expectedURL string
		authHeader  string
		authScheme  string
	}{
		{"freepi", "https://api.freepi.ai/v1/chat/completions", "Authorization", "bearer"},
		{"jetbrains", "https://api.jetbrains.ai/user/v5/llm/openai/v1/chat/completions", "Grazie-Authenticate-JWT", "raw"},
		{"atlascloud", "https://api.atlascloud.ai/v1/chat/completions", "Authorization", "bearer"},
		{"lightning", "https://lightning.ai/api/v1/chat/completions", "Authorization", "bearer"},
		{"nararoute", "https://router.bynara.id/v1/chat/completions", "Authorization", "bearer"},
		{"koma-free", "https://koma.run/api/v1/koma-free/chat/completions", "", ""},
		{"notrack", "https://notrack.ai/api/dispatch", "", ""},
	}

	for _, tc := range testCases {
		t.Run(tc.id, func(t *testing.T) {
			cfg, ok := providers.KnownProviders[tc.id]
			if !ok {
				t.Fatalf("provider %s missing from KnownProviders", tc.id)
			}
			if cfg.BaseURL != tc.expectedURL {
				t.Errorf("expected BaseURL %s, got %s", tc.expectedURL, cfg.BaseURL)
			}
			if tc.authHeader != "" && cfg.AuthHeader != tc.authHeader {
				t.Errorf("expected AuthHeader %s, got %s", tc.authHeader, cfg.AuthHeader)
			}
			if tc.authScheme != "" && cfg.AuthScheme != tc.authScheme {
				t.Errorf("expected AuthScheme %s, got %s", tc.authScheme, cfg.AuthScheme)
			}

			// Verify executor is registered
			exec := Get(tc.id)
			if exec == nil {
				t.Errorf("executor for %s is not registered in executor registry", tc.id)
			}
		})
	}
}

func TestJetBrains_ExceedLimit(t *testing.T) {
	rec := httptest.NewRecorder()
	longContent := strings.Repeat("x", JetBrainsMaxChars+100)
	req := &Request{
		Ctx:    context.Background(),
		Client: http.DefaultClient,
		APIKey: "sample-grazie-jwt-token",
		Body:   []byte(`{"model":"gpt-6-luna","messages":[{"role":"user","content":"` + longContent + `"}]}`),
	}

	err := ForwardJetBrains(rec, req)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rec.Code != http.StatusBadRequest {
		t.Errorf("expected status 400 for oversized payload, got %d", rec.Code)
	}
}
