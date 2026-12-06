package executor

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"9routerx/proxy/internal/providers"
)

func TestForwardGeminiFree_StreamAndNonStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(": connected\n\n"))
		_, _ = w.Write([]byte("data: {\"type\":\"chunk\",\"text\":\"Hello\"}\n\n"))
		_, _ = w.Write([]byte("data: {\"type\":\"chunk\",\"text\":\" world\"}\n\n"))
		_, _ = w.Write([]byte("data: {\"type\":\"done\"}\n\n"))
	}))
	defer srv.Close()

	cfg := &providers.ProviderConfig{BaseURL: srv.URL, NoAuth: true}

	// Non-streaming
	rec := httptest.NewRecorder()
	err := ForwardGeminiFree(rec, &Request{
		Ctx:      context.Background(),
		Client:   srv.Client(),
		Config:   cfg,
		Provider: "gemini-free",
		Body:     []byte(`{"model":"gemini-3.1-flash-lite","messages":[{"role":"user","content":"hi"}]}`),
		IsStream: false,
	})
	if err != nil {
		t.Fatalf("ForwardGeminiFree non-stream err: %v", err)
	}
	if !strings.Contains(rec.Body.String(), "Hello world") {
		t.Fatalf("expected aggregated content 'Hello world', got: %s", rec.Body.String())
	}

	// Streaming
	recS := httptest.NewRecorder()
	err = ForwardGeminiFree(recS, &Request{
		Ctx:      context.Background(),
		Client:   srv.Client(),
		Config:   cfg,
		Provider: "gemini-free",
		Body:     []byte(`{"model":"gemini-3.1-flash-lite","messages":[{"role":"user","content":"hi"}],"stream":true}`),
		IsStream: true,
	})
	if err != nil {
		t.Fatalf("ForwardGeminiFree stream err: %v", err)
	}
	body := recS.Body.String()
	if !strings.Contains(body, `"content":"Hello"`) || !strings.Contains(body, "data: [DONE]") {
		t.Fatalf("unexpected SSE output: %s", body)
	}
}

func TestForwardGptme_SkipsCreditsAndRejectsLocked(t *testing.T) {
	recLocked := httptest.NewRecorder()
	err := ForwardGptme(recLocked, &Request{
		Ctx:      context.Background(),
		Client:   http.DefaultClient,
		Provider: "gptme",
		Body:     []byte(`{"model":"gpt-6-sol","messages":[{"role":"user","content":"hi"}]}`),
	})
	if err == nil || !strings.Contains(err.Error(), "model_locked") {
		t.Fatalf("expected model_locked error for gpt-6-sol, got: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"credits\":4,\"bonus\":\"locked\"}\n\n"))
		_, _ = w.Write([]byte("data: {\"id\":\"1\",\"choices\":[{\"delta\":{\"content\":\"Hi!\"}}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	rec := httptest.NewRecorder()
	err = ForwardGptme(rec, &Request{
		Ctx:      context.Background(),
		Client:   srv.Client(),
		Config:   &providers.ProviderConfig{BaseURL: srv.URL, NoAuth: true},
		Provider: "gptme",
		Body:     []byte(`{"model":"gpt-6-luna","messages":[{"role":"user","content":"hi"}],"stream":true}`),
		IsStream: true,
	})
	if err != nil {
		t.Fatalf("ForwardGptme stream err: %v", err)
	}
	if strings.Contains(rec.Body.String(), `"credits"`) {
		t.Fatalf("credits frame should have been filtered from SSE: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `"Hi!"`) {
		t.Fatalf("expected Hi! in SSE: %s", rec.Body.String())
	}
}
