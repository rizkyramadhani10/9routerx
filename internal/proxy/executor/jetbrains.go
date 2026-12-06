package executor

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"9routerx/proxy/internal/providers"
	"9routerx/proxy/internal/proxy"
)

const (
	JetBrainsInferenceURL = "https://api.jetbrains.ai/user/v5/llm/openai/v1/chat/completions"
	JetBrainsMaxChars     = 5200000 // ~922K tokens ceiling
)

// ForwardJetBrains routes chat completions to JetBrains AI (Grazie / Junie).
func ForwardJetBrains(w http.ResponseWriter, req *Request) error {
	bodyBytes := req.Body
	if len(bodyBytes) > 0 {
		var payload map[string]any
		if err := json.Unmarshal(bodyBytes, &payload); err == nil {
			// Enforce max character limit
			if msgs, ok := payload["messages"].([]any); ok {
				totalChars := 0
				for _, m := range msgs {
					if mObj, ok := m.(map[string]any); ok {
						if contentStr, ok := mObj["content"].(string); ok {
							totalChars += len(contentStr)
						} else if parts, ok := mObj["content"].([]any); ok {
							for _, p := range parts {
								if pObj, ok := p.(map[string]any); ok {
									if textStr, ok := pObj["text"].(string); ok {
										totalChars += len(textStr)
									}
								}
							}
						}
					}
				}
				if totalChars > JetBrainsMaxChars {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"error": map[string]any{
							"message": "Input tokens exceed the configured limit of 922000 tokens. Please reduce the length of the messages.",
							"type":    "invalid_request_error",
							"code":    "context_length_exceeded",
						},
					})
					return nil
				}
			}

			// Model default
			payload["model"] = "gpt-6-luna"

			// JetBrains requires max_completion_tokens instead of max_tokens
			if maxTok, ok := payload["max_tokens"]; ok {
				payload["max_completion_tokens"] = maxTok
				delete(payload, "max_tokens")
			}

			// Minimum budget for reasoning
			var completionBudget float64 = 4096
			if mct, ok := payload["max_completion_tokens"].(float64); ok && mct >= 500 {
				completionBudget = mct
			}
			payload["max_completion_tokens"] = completionBudget

			// Upstream requires stream_options.include_usage: true on streaming
			if req.IsStream || payload["stream"] == true {
				payload["stream"] = true
				so, ok := payload["stream_options"].(map[string]any)
				if !ok || so == nil {
					so = make(map[string]any)
				}
				so["include_usage"] = true
				payload["stream_options"] = so
			}

			// Tool calling handling: reasoning_effort must be "none" when tools are present
			hasTools := false
			if tools, ok := payload["tools"].([]any); ok {
				if len(tools) == 0 {
					delete(payload, "tools")
				} else {
					hasTools = true
				}
			}
			if fns, ok := payload["functions"].([]any); ok {
				if len(fns) == 0 {
					delete(payload, "functions")
				} else {
					hasTools = true
				}
			}
			if hasTools {
				payload["reasoning_effort"] = "none"
			}

			if modified, err := json.Marshal(payload); err == nil {
				bodyBytes = modified
			}
		}
	}

	cfg := providers.ProviderConfig{
		BaseURL:    JetBrainsInferenceURL,
		AuthHeader: "Grazie-Authenticate-JWT",
		AuthScheme: "raw",
		StaticHeaders: map[string]string{
			"Grazie-Agent":             `{"name":"Pulse","version":"1"}`,
			"X-Forced-License-Free":    "2",
			"X-Accept-EAP-License":     "false",
			"X-Accept-Release-License": "false",
		},
	}

	jwt := ""
	if req.ConnData != nil {
		if gj, ok := req.ConnData["grazieJwt"].(string); ok && strings.TrimSpace(gj) != "" {
			jwt = strings.TrimSpace(gj)
		}
	}
	if jwt == "" {
		jwt = strings.TrimSpace(req.APIKey)
	}
	resp, err := proxy.ForwardOpenAI(reqCtx(req), req.Client, &cfg, jwt, bodyBytes, req.IsStream)
	if err != nil {
		return fmt.Errorf("ForwardJetBrains upstream: %w", err)
	}
	defer resp.Body.Close()

	for k, vv := range resp.Header {
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	if flusher, ok := w.(http.Flusher); ok && req.IsStream {
		flusher.Flush()
		buf := make([]byte, 4096)
		for {
			n, rErr := resp.Body.Read(buf)
			if n > 0 {
				_, _ = w.Write(buf[:n])
				flusher.Flush()
			}
			if rErr != nil {
				break
			}
		}
		return nil
	}

	_, err = io.Copy(w, resp.Body)
	return err
}
