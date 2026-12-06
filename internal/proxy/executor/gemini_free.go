// 9RouterX — native executor for Gemini Free anonymous relay (https://leovandyz.web.id/api/chat/stream).
// Ported from serenhope/9router open-sse/executors/gemini-free.js.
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
	geminiFreeRelayURL   = "https://leovandyz.web.id/api/chat/stream"
	geminiFreeDefaultMod = "gemini-3.1-flash-lite"
)

var geminiFreePresets = map[string]string{
	"1":                         "gemini-3.1-pro",
	"2":                         "gemini-3.1-flash",
	"3":                         "gemini-3.1-flash-lite",
	"4":                         "gemini-2.5-pro",
	"5":                         "gemini-2.5-flash",
	"6":                         "gemini-2.0-flash-thinking",
	"gemini-3.1-pro":            "gemini-3.1-pro",
	"gemini-3.1-flash":          "gemini-3.1-flash",
	"gemini-3.1-flash-lite":     "gemini-3.1-flash-lite",
	"gemini-2.5-pro":            "gemini-2.5-pro",
	"gemini-2.5-flash":          "gemini-2.5-flash",
	"gemini-2.0-flash-thinking": "gemini-2.0-flash-thinking",
}

var geminiFreeUpstreamAlias = map[string]string{
	"gemini-2.5-pro":   "gemini-3.1-pro",
	"gemini-2.5-flash": "gemini-3.1-flash",
}

var geminiFreeDefaultSystem = map[string]string{
	"gemini-3.1-pro":   "You are Google Gemini 3.1 Pro. Provide deep, accurate, and comprehensive responses.",
	"gemini-3.1-flash": "You are Google Gemini 3.1 Flash. Respond quickly, clearly, and accurately.",
}

// ForwardGeminiFree translates OpenAI/Claude/Responses requests to the Gemini Free relay
// and converts its {"type":"chunk","text":...} SSE frames back to OpenAI format.
func ForwardGeminiFree(w http.ResponseWriter, req *Request) error {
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
		Model     string           `json:"model"`
		Prompt    string           `json:"prompt"`
		System    any              `json:"system"`
		Messages  []map[string]any `json:"messages"`
		WebSearch bool             `json:"webSearch"`
		WebSrch2  bool             `json:"web_search"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return proxy.UpstreamFailure(http.StatusBadRequest, "invalid request body: "+err.Error())
	}

	rawModel := strings.TrimSpace(parsed.Model)
	if idx := strings.LastIndexByte(rawModel, '/'); idx >= 0 {
		rawModel = rawModel[idx+1:]
	}
	wanted := rawModel
	if p, ok := geminiFreePresets[wanted]; ok {
		wanted = p
	}
	upstreamModel := geminiFreeDefaultMod
	if wanted != "" {
		if _, known := geminiFreePresets[wanted]; known {
			if aliased, ok := geminiFreeUpstreamAlias[wanted]; ok {
				upstreamModel = aliased
			} else {
				upstreamModel = wanted
			}
		}
	}

	var sysParts []string
	if defSys, ok := geminiFreeDefaultSystem[wanted]; ok {
		sysParts = append(sysParts, defSys)
	}

	type relayMsg struct {
		Role        string `json:"role"`
		Content     string `json:"content"`
		Attachments []any  `json:"attachments"`
	}
	var messages []relayMsg
	if strings.TrimSpace(parsed.Prompt) != "" {
		messages = append(messages, relayMsg{Role: "user", Content: parsed.Prompt, Attachments: []any{}})
	}
	for _, m := range parsed.Messages {
		role, _ := m["role"].(string)
		role = strings.ToLower(strings.TrimSpace(role))
		txt := extractGptmeText(m["content"])
		if role == "system" || role == "developer" {
			if txt != "" {
				sysParts = append(sysParts, txt)
			}
			continue
		}
		if txt == "" {
			continue
		}
		rRole := "user"
		if role == "assistant" {
			rRole = "assistant"
		}
		messages = append(messages, relayMsg{Role: rRole, Content: txt, Attachments: []any{}})
	}
	if len(messages) == 0 {
		return proxy.UpstreamFailure(http.StatusBadRequest, "Gemini Free: empty messages")
	}

	if sysStr, ok := parsed.System.(string); ok && strings.TrimSpace(sysStr) != "" {
		sysParts = append(sysParts, strings.TrimSpace(sysStr))
	}

	endpoint := geminiFreeRelayURL
	if req.Config != nil && req.Config.BaseURL != "" {
		endpoint = req.Config.BaseURL
	}

	payload := map[string]any{
		"messages":          messages,
		"systemInstruction": strings.Join(sysParts, "\n\n"),
		"webSearch":         parsed.WebSearch || parsed.WebSrch2,
		"customModelId":     upstreamModel,
	}
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return proxy.UpstreamFailure(http.StatusInternalServerError, err.Error())
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payloadBytes))
	if err != nil {
		return proxy.UpstreamFailure(http.StatusInternalServerError, err.Error())
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream")
	httpReq.Header.Set("User-Agent", gptmeBrowserUA)

	resp, err := req.Client.Do(httpReq)
	if err != nil {
		return proxy.UpstreamFailure(http.StatusBadGateway, "gemini-free relay failed: "+err.Error())
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return proxy.UpstreamFailure(resp.StatusCode, fmt.Sprintf("gemini-free HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(errBytes))))
	}

	clientModel := parsed.Model
	if clientModel == "" {
		clientModel = upstreamModel
	}
	cmplID := fmt.Sprintf("chatcmpl-gf-%d", time.Now().UnixMilli())
	created := time.Now().Unix()

	if req.IsStream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		emitChunk := func(delta map[string]any, finish *string) {
			frame := map[string]any{
				"id":      cmplID,
				"object":  "chat.completion.chunk",
				"created": created,
				"model":   clientModel,
				"choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}},
			}
			b, _ := json.Marshal(frame)
			_, _ = w.Write([]byte("data: "))
			_, _ = w.Write(b)
			_, _ = w.Write([]byte("\n\n"))
			if flusher != nil {
				flusher.Flush()
			}
		}

		roleSent := false
		scanner := bufio.NewScanner(resp.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			rawData := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if rawData == "" {
				continue
			}
			var msg struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Message string `json:"message"`
			}
			if json.Unmarshal([]byte(rawData), &msg) != nil {
				continue
			}
			switch msg.Type {
			case "chunk":
				if msg.Text != "" {
					if !roleSent {
						roleSent = true
						emitChunk(map[string]any{"role": "assistant", "content": ""}, nil)
					}
					emitChunk(map[string]any{"content": msg.Text}, nil)
				}
			case "error":
				if !roleSent {
					roleSent = true
					emitChunk(map[string]any{"role": "assistant", "content": ""}, nil)
				}
				emitChunk(map[string]any{"content": "\n[upstream error] " + msg.Message}, nil)
			case "done":
				stop := "stop"
				emitChunk(map[string]any{}, &stop)
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
				if flusher != nil {
					flusher.Flush()
				}
				return nil
			}
		}
		stop := "stop"
		emitChunk(map[string]any{}, &stop)
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	var fullText strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		rawData := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		var msg struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(rawData), &msg) != nil {
			continue
		}
		if msg.Type == "chunk" {
			fullText.WriteString(msg.Text)
		} else if msg.Type == "error" && fullText.Len() == 0 {
			return proxy.UpstreamFailure(http.StatusBadGateway, "gemini-free error: "+msg.Message)
		} else if msg.Type == "done" {
			break
		}
	}

	out := map[string]any{
		"id":      cmplID,
		"object":  "chat.completion",
		"created": created,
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
