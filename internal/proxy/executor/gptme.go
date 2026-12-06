// 9RouterX — native executor for GPT.me keyless web chat (Luna / Terra).
// Ported from xrouter open-sse/executors/gptme.js.
package executor

import (
	"bufio"
	"bytes"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"9routerx/proxy/internal/proxy"
	"9routerx/proxy/internal/translator"
)

const (
	gptmeDefaultURL = "https://gpt.me/api/chat"
	gptmeDefaultMod = "gpt-6-luna"
	gptmeLockedMod  = "gpt-6-sol"
	gptmeBrowserUA  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
)

var gptmeModelAliases = map[string]string{
	"gpt-6-luna":    "gpt-6-luna",
	"luna":          "gpt-6-luna",
	"gpt-6":         "gpt-6-luna",
	"gpt-6.0":       "gpt-6-luna",
	"gpt-6-1-terra": "gpt-6-1-terra",
	"terra":         "gpt-6-1-terra",
	"gpt-6.1":       "gpt-6-1-terra",
	"gpt-6.1-terra": "gpt-6-1-terra",
	"gpt-6-terra":   "gpt-6-1-terra",
	"gpt-6-sol":     "gpt-6-sol",
	"sol":           "gpt-6-sol",
	"gpt-6.1-sol":   "gpt-6-sol",
}

func resolveGptmeModel(model string) string {
	s := strings.ToLower(strings.TrimSpace(model))
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.NewReplacer(" ", "-", "_", "-").Replace(s)
	if m, ok := gptmeModelAliases[s]; ok {
		return m
	}
	return gptmeDefaultMod
}

// ForwardGptme forwards an OpenAI-format chat completion to https://gpt.me/api/chat.
func ForwardGptme(w http.ResponseWriter, req *Request) error {
	ctx := reqCtx(req)
	body := req.Body
	if req.ClaudeClient {
		converted, err := translator.TranslateClaudeToOpenAI(body)
		if err != nil {
			return proxy.UpstreamFailure(http.StatusBadRequest, "translate Claude request: "+err.Error())
		}
		body = converted
	}
	if translator.IsResponsesClient(ctx) {
		converted, err := translator.ResponsesToChatRequest(body)
		if err != nil {
			return proxy.UpstreamFailure(http.StatusBadRequest, "translate Responses request: "+err.Error())
		}
		body = converted.Body
		ctx = translator.WithResponsesBridge(ctx)
		if len(converted.CustomToolNames) > 0 {
			ctx = translator.WithCustomToolNames(ctx, converted.CustomToolNames)
		}
	}
	req.Ctx = ctx

	var parsed struct {
		Model    string           `json:"model"`
		Messages []map[string]any `json:"messages"`
		Tools    []any            `json:"tools"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return proxy.UpstreamFailure(http.StatusBadRequest, "invalid request body: "+err.Error())
	}

	model := resolveGptmeModel(parsed.Model)
	if model == gptmeLockedMod {
		return proxy.UpstreamFailure(http.StatusForbidden, "GPT-6 Sol is app-only upstream (model_locked)")
	}

	var sysParts []string
	type turn struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}
	var turns []turn
	for _, m := range parsed.Messages {
		role, _ := m["role"].(string)
		role = strings.ToLower(strings.TrimSpace(role))
		content := m["content"]
		switch role {
		case "system", "developer":
			if txt := extractGptmeText(content); txt != "" {
				sysParts = append(sysParts, txt)
			}
		case "tool":
			if txt := extractGptmeText(content); txt != "" {
				turns = append(turns, turn{Role: "user", Content: txt})
			}
		case "user", "assistant":
			if s, ok := content.(string); ok && strings.TrimSpace(s) == "" {
				continue
			}
			if len(turns) > 0 && turns[len(turns)-1].Role == role {
				prevStr, prevOK := turns[len(turns)-1].Content.(string)
				curStr, curOK := content.(string)
				if prevOK && curOK {
					turns[len(turns)-1].Content = prevStr + "\n\n" + curStr
					continue
				}
			}
			turns = append(turns, turn{Role: role, Content: content})
		}
	}
	for len(turns) > 0 && turns[0].Role != "user" {
		turns = turns[1:]
	}
	if len(turns) == 0 {
		turns = append(turns, turn{Role: "user", Content: "Hello"})
	}

	if len(parsed.Tools) > 0 {
		if inst := BuildWebCookieToolInstructions(parsed.Tools, nil, "markdown"); inst != "" {
			sysParts = append(sysParts, inst)
		}
	}

	payload := map[string]any{
		"model":    model,
		"role":     strings.Join(sysParts, "\n\n"),
		"messages": turns,
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return proxy.UpstreamFailure(http.StatusInternalServerError, err.Error())
	}

	endpoint := gptmeDefaultURL
	if req.Config != nil && req.Config.BaseURL != "" {
		endpoint = req.Config.BaseURL
	}

	doPost := func(targetURL string, bodyBytes []byte) (*http.Response, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream")
		httpReq.Header.Set("Origin", "https://gpt.me")
		httpReq.Header.Set("Referer", "https://gpt.me/chat")
		httpReq.Header.Set("User-Agent", gptmeBrowserUA)
		return req.Client.Do(httpReq)
	}

	resp, err := doPost(endpoint, payloadBytes)
	if err != nil {
		return proxy.UpstreamFailure(http.StatusBadGateway, "gpt.me request failed: "+err.Error())
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		if strings.Contains(string(errBytes), `"limit"`) {
			// Attempt one-time +5 bonus unlock per IP, then retry.
			if uResp, uErr := doPost(endpoint+"?unlock=1", []byte(`{}`)); uErr == nil {
				uResp.Body.Close()
			}
			resp, err = doPost(endpoint, payloadBytes)
			if err != nil {
				return proxy.UpstreamFailure(http.StatusBadGateway, "gpt.me retry failed: "+err.Error())
			}
		} else {
			return proxy.UpstreamFailure(http.StatusTooManyRequests, "gpt.me rate limit hit")
		}
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return proxy.UpstreamFailure(resp.StatusCode, fmt.Sprintf("gpt.me HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBytes))))
	}

	clientModel := parsed.Model
	if clientModel == "" {
		clientModel = model
	}

	if req.IsStream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" {
				continue
			}
			// Skip gpt.me metadata frame ({"credits":N,"bonus":"..."}) that lacks OpenAI choices.
			if strings.HasPrefix(line, "data:") && strings.Contains(line, `"credits"`) && !strings.Contains(line, `"choices"`) {
				continue
			}
			_, _ = io.WriteString(w, line+"\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		}
		return nil
	}

	// Non-streaming: collect delta.content from SSE lines.
	var fullText strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err == nil {
			for _, c := range chunk.Choices {
				fullText.WriteString(c.Delta.Content)
			}
		}
	}

	out := map[string]any{
		"id":      fmt.Sprintf("chatcmpl-gm-%d", time.Now().UnixMilli()),
		"object":  "chat.completion",
		"created": time.Now().Unix(),
		"model":   clientModel,
		"choices": []map[string]any{
			{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": fullText.String(),
				},
				"finish_reason": "stop",
			},
		},
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	b, _ := json.Marshal(out)
	_, _ = w.Write(b)
	return nil
}

func extractGptmeText(content any) string {
	switch v := content.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		var parts []string
		for _, item := range v {
			if m, ok := item.(map[string]any); ok {
				if t, ok := m["text"].(string); ok && strings.TrimSpace(t) != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}
