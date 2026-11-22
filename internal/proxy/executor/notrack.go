// 9RouterX — ported & modified from johsua092-ui/xrouter commit 77956189 — https://t.me/aiclub_id
package executor

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	json "encoding/json/v2"

	"9routerx/proxy/internal/log"
)

const (
	noTrackBaseURL  = "https://notrack.ai"
	noTrackRegister = noTrackBaseURL + "/api/account.php"
	noTrackDispatch = noTrackBaseURL + "/api/dispatch"
	noTrackUA       = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36"
)

var (
	noTrackMu            sync.Mutex
	noTrackActiveCookie  string
	noTrackCookieExpires time.Time
	ntSessionRe          = regexp.MustCompile(`nt_session=([^;]+)`)
)

func getOrCreateNoTrackCookie(ctx context.Context, client *http.Client) (string, error) {
	noTrackMu.Lock()
	if noTrackActiveCookie != "" && time.Now().Before(noTrackCookieExpires) {
		cookie := noTrackActiveCookie
		noTrackMu.Unlock()
		return cookie, nil
	}
	noTrackMu.Unlock()

	randBytes := make([]byte, 4)
	_, _ = rand.Read(randBytes)
	nick := fmt.Sprintf("nt_%x", randBytes)
	pass := fmt.Sprintf("9RX#%x!9", randBytes)

	regPayload, _ := json.Marshal(map[string]any{
		"do":       "register",
		"nickname": nick,
		"password": pass,
		"device":   "web",
	})

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, noTrackRegister, bytes.NewReader(regPayload))
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", noTrackUA)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Requested-With", "nt")
	req.Header.Set("Origin", noTrackBaseURL)
	req.Header.Set("Referer", noTrackBaseURL+"/chat")

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("notrack register connect: %w", err)
	}
	defer resp.Body.Close()

	var cookie string
	for _, c := range resp.Cookies() {
		if c.Name == "nt_session" {
			cookie = fmt.Sprintf("nt_session=%s", c.Value)
			break
		}
	}
	if cookie == "" {
		setCookie := resp.Header.Get("Set-Cookie")
		if m := ntSessionRe.FindStringSubmatch(setCookie); len(m) > 1 {
			cookie = fmt.Sprintf("nt_session=%s", m[1])
		}
	}

	if cookie == "" {
		return "", fmt.Errorf("no nt_session cookie received from notrack register")
	}

	noTrackMu.Lock()
	noTrackActiveCookie = cookie
	noTrackCookieExpires = time.Now().Add(24 * 30 * time.Hour)
	noTrackMu.Unlock()

	return cookie, nil
}

func resolveNoTrackModelCode(model string) string {
	m := strings.ToLower(model)
	if strings.Contains(m, "chatgpt") || m == "b" || strings.HasSuffix(m, "/b") {
		return "B"
	}
	if strings.Contains(m, "minimax") || m == "a" || strings.HasSuffix(m, "/a") {
		return "A"
	}
	return "C"
}

// ForwardNoTrack routes requests to NoTrack AI.
func ForwardNoTrack(w http.ResponseWriter, req *Request) error {
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	client := req.Client
	if client == nil {
		client = http.DefaultClient
	}

	cookie, err := getOrCreateNoTrackCookie(ctx, client)
	if err != nil {
		log.Warn("notrack", "session cookie error", "error", err)
		cookie = ""
	}

	var bodyMap map[string]any
	_ = json.Unmarshal(req.Body, &bodyMap)

	rawTools, _ := bodyMap["tools"].([]any)
	toolMode := len(rawTools) > 0

	rawMessages, _ := bodyMap["messages"].([]any)
	var promptParts []string

	if toolMode {
		instructions := BuildWebCookieToolInstructions(rawTools, bodyMap["tool_choice"], "fenced")
		if instructions != "" {
			promptParts = append(promptParts, instructions)
		}
	}

	for _, raw := range rawMessages {
		msg, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		content := deepAIContentToText(msg["content"])
		if role == "tool" {
			name, _ := msg["name"].(string)
			if name == "" {
				name = "tool"
			}
			promptParts = append(promptParts, fmt.Sprintf("%s %s: %s %s", ToolResultMarker, name, content, ToolResultMarker))
		} else if role == "assistant" {
			if toolCalls, ok := msg["tool_calls"].([]any); ok && len(toolCalls) > 0 {
				var blocks []string
				for _, tc := range toolCalls {
					if tcm, ok := tc.(map[string]any); ok {
						fn, _ := tcm["function"].(map[string]any)
						fnName, _ := fn["name"].(string)
						fnArgs := "{}"
						if a, ok := fn["arguments"].(string); ok && a != "" {
							fnArgs = a
						}
						blocks = append(blocks, fmt.Sprintf("```tool_call\n{\"name\": %q, \"arguments\": %s}\n```", fnName, fnArgs))
					}
				}
				c := strings.Join(blocks, "\n")
				if content != "" {
					c = content + "\n" + c
				}
				promptParts = append(promptParts, fmt.Sprintf("Assistant: %s", c))
			} else if content != "" {
				promptParts = append(promptParts, fmt.Sprintf("Assistant: %s", content))
			}
		} else if role == "system" {
			promptParts = append(promptParts, fmt.Sprintf("[System Instructions]:\n%s", content))
		} else {
			promptParts = append(promptParts, fmt.Sprintf("User: %s", content))
		}
	}

	if toolMode {
		rule := ParseToolChoiceRule(bodyMap["tool_choice"])
		reminder := BuildWebCookieToolReminder("fenced", rule)
		if reminder != "" {
			promptParts = append(promptParts, reminder)
		}
	}

	userInput := strings.Join(promptParts, "\n\n")
	if userInput == "" {
		userInput = "Hello"
	}

	modelCode := resolveNoTrackModelCode(req.ModelName)

	payload := map[string]any{
		"user_input":   userInput,
		"mode":         "usual",
		"model":        modelCode,
		"persona":      "normal",
		"max_turns":    6,
		"chat_id":      nil,
		"attachments":  []any{},
		"regenerate":   false,
		"edit":         false,
		"edit_mid":     nil,
		"via":          "typed",
	}

	payloadBytes, _ := json.Marshal(payload)

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, noTrackDispatch, bytes.NewReader(payloadBytes))
	if err != nil {
		return fmt.Errorf("notrack create request: %w", err)
	}

	httpReq.Header.Set("User-Agent", noTrackUA)
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream, application/json")
	httpReq.Header.Set("X-Requested-With", "nt")
	httpReq.Header.Set("Origin", noTrackBaseURL)
	httpReq.Header.Set("Referer", noTrackBaseURL+"/chat")
	if cookie != "" {
		httpReq.Header.Set("Cookie", cookie)
	}

	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("notrack connect: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(jsonErrorBody(fmt.Sprintf("NoTrack AI Error (%d): %s", resp.StatusCode, string(b)), "upstream_error", resp.StatusCode))
		return nil
	}

	created := time.Now().Unix()
	chatCmplID := fmt.Sprintf("chatcmpl-nt-%d", time.Now().UnixNano())

	// Read full text or stream
	var fullText strings.Builder
	scanner := bufio.NewScanner(resp.Body)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		dataStr := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if dataStr == "" || dataStr == "[DONE]" {
			continue
		}

		var ev struct {
			Type  string `json:"type"`
			Chunk string `json:"chunk"`
		}
		if err := json.Unmarshal([]byte(dataStr), &ev); err == nil {
			if ev.Type == "delta" && ev.Chunk != "" {
				fullText.WriteString(ev.Chunk)
			}
		}
	}

	rawText := fullText.String()
	content, calls := ParseWebCookieToolCallReply(rawText)

	promptTokens := (len(req.Body) + 3) / 4
	outLen := len(content)
	if len(calls) > 0 {
		cb, _ := json.Marshal(calls)
		outLen += len(cb)
	}
	completionTokens := (outLen + 3) / 4
	totalTokens := promptTokens + completionTokens

	usageMap := map[string]any{
		"prompt_tokens":     promptTokens,
		"completion_tokens": completionTokens,
		"total_tokens":      totalTokens,
		"estimated":         true,
	}

	if req.IsStream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)

		flusher, _ := w.(http.Flusher)

		initDelta := map[string]any{"role": "assistant"}
		if len(calls) == 0 || content != "" {
			initDelta["content"] = content
		}
		initChunk := map[string]any{
			"id":      chatCmplID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   req.ModelName,
			"choices": []any{
				map[string]any{
					"index": 0,
					"delta": initDelta,
				},
			},
		}
		ib, _ := json.Marshal(initChunk)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", string(ib))
		if flusher != nil {
			flusher.Flush()
		}

		finishReason := "stop"
		if len(calls) > 0 {
			finishReason = "tool_calls"
			for i, c := range calls {
				argsBytes, _ := json.Marshal(c.Arguments)
				tcChunk := map[string]any{
					"id":      chatCmplID,
					"object":  "chat.completion.chunk",
					"created": created,
					"model":   req.ModelName,
					"choices": []any{
						map[string]any{
							"index": 0,
							"delta": map[string]any{
								"tool_calls": []any{
									map[string]any{
										"index": i,
										"id":    GenerateWebCookieToolCallID(),
										"type":  "function",
										"function": map[string]any{
											"name":      c.Name,
											"arguments": string(argsBytes),
										},
									},
								},
							},
						},
					},
				}
				tcb, _ := json.Marshal(tcChunk)
				_, _ = fmt.Fprintf(w, "data: %s\n\n", string(tcb))
				if flusher != nil {
					flusher.Flush()
				}
			}
		}

		finalChunk := map[string]any{
			"id":      chatCmplID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   req.ModelName,
			"choices": []any{
				map[string]any{
					"index":         0,
					"delta":         map[string]any{},
					"finish_reason": finishReason,
				},
			},
			"usage": usageMap,
		}
		fb, _ := json.Marshal(finalChunk)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", string(fb))
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	choiceMsg := map[string]any{
		"role":    "assistant",
		"content": content,
	}
	finishReason := "stop"
	if len(calls) > 0 {
		finishReason = "tool_calls"
		var toolCallObjs []map[string]any
		for _, c := range calls {
			argsBytes, _ := json.Marshal(c.Arguments)
			toolCallObjs = append(toolCallObjs, map[string]any{
				"id":   GenerateWebCookieToolCallID(),
				"type": "function",
				"function": map[string]any{
					"name":      c.Name,
					"arguments": string(argsBytes),
				},
			})
		}
		choiceMsg["tool_calls"] = toolCallObjs
	}

	respObj := map[string]any{
		"id":      chatCmplID,
		"object":  "chat.completion",
		"created": created,
		"model":   req.ModelName,
		"choices": []any{
			map[string]any{
				"index":         0,
				"message":       choiceMsg,
				"finish_reason": finishReason,
			},
		},
		"usage": usageMap,
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	rb, _ := json.Marshal(respObj)
	_, _ = w.Write(rb)
	return nil
}
