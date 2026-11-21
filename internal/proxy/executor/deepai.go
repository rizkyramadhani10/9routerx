// 9RouterX — ported & modified from serenhope/9router — https://t.me/aiclub_id
package executor

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"

	json "encoding/json/v2"

	"9routerx/proxy/internal/handlerutil"
)

const (
	deepAIEndpoint      = "https://api.deepai.org/hacking_is_a_serious_crime"
	deepAISignatureSalt = "hackers_become_a_little_stinkier_every_time_they_hack"
	deepAIBrowserUA     = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36"
)

func md5Reversed(val string) string {
	h := md5.Sum([]byte(val))
	hexStr := hex.EncodeToString(h[:])
	runes := []rune(hexStr)
	for i, j := 0, len(runes)-1; i < j; i, j = i+1, j-1 {
		runes[i], runes[j] = runes[j], runes[i]
	}
	return string(runes)
}

func buildDeepAIApiKey() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(89999999999))
	randomDigits := fmt.Sprintf("%011d", 10000000000+n.Int64())
	first := md5Reversed(deepAIBrowserUA + randomDigits + deepAISignatureSalt)
	second := md5Reversed(deepAIBrowserUA + first)
	third := md5Reversed(deepAIBrowserUA + second)
	return fmt.Sprintf("tryit-%s-%s", randomDigits, third)
}

func deepAIContentToText(content any) string {
	if s, ok := content.(string); ok {
		return s
	}
	if arr, ok := content.([]any); ok {
		var parts []string
		for _, part := range arr {
			if s, ok := part.(string); ok && s != "" {
				parts = append(parts, s)
			} else if m, ok := part.(map[string]any); ok {
				if t, ok := m["text"].(string); ok && t != "" {
					parts = append(parts, t)
				}
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

type deepAIChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func buildDeepAIChatHistory(bodyBytes []byte) []deepAIChatMessage {
	var bodyMap map[string]any
	if err := json.Unmarshal(bodyBytes, &bodyMap); err != nil {
		return []deepAIChatMessage{{Role: "user", Content: "Hello"}}
	}

	rawMessages, _ := bodyMap["messages"].([]any)
	tools, _ := bodyMap["tools"].([]any)
	toolMode := len(tools) > 0

	var instructions string
	var reminder string
	if toolMode {
		instructions = BuildWebCookieToolInstructions(tools, bodyMap["tool_choice"], "fenced")
		rule := ParseToolChoiceRule(bodyMap["tool_choice"])
		reminder = BuildWebCookieToolReminder("fenced", rule)
	}

	var history []deepAIChatMessage
	var systemParts []string

	for _, raw := range rawMessages {
		msg, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)
		if role == "tool" {
			text := deepAIContentToText(msg["content"])
			if text != "" {
				name, _ := msg["name"].(string)
				if name == "" {
					name = "tool"
				}
				history = append(history, deepAIChatMessage{
					Role:    "user",
					Content: fmt.Sprintf("%s %s: %s %s", ToolResultMarker, name, text, ToolResultMarker),
				})
			}
			continue
		}
		if role == "assistant" {
			if toolCalls, ok := msg["tool_calls"].([]any); ok && len(toolCalls) > 0 {
				text := deepAIContentToText(msg["content"])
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
				content := strings.Join(blocks, "\n")
				if text != "" {
					content = text + "\n" + content
				}
				history = append(history, deepAIChatMessage{Role: "assistant", Content: content})
				continue
			}
		}

		text := deepAIContentToText(msg["content"])
		if text == "" {
			continue
		}
		if role == "system" {
			systemParts = append(systemParts, text)
			continue
		}
		if role == "user" || role == "assistant" {
			history = append(history, deepAIChatMessage{Role: role, Content: text})
		}
	}

	if instructions != "" {
		if len(history) > 0 {
			history[0].Content = instructions + "\n\n" + history[0].Content
		} else {
			history = append(history, deepAIChatMessage{Role: "user", Content: instructions})
		}
	}

	if reminder != "" {
		lastIsToolResult := len(history) > 0 && strings.Contains(history[len(history)-1].Content, ToolResultMarker)
		if !lastIsToolResult {
			reanchored := false
			for i := len(history) - 1; i >= 0; i-- {
				if history[i].Role == "user" {
					history[i].Content = history[i].Content + "\n\n" + reminder
					reanchored = true
					break
				}
			}
			if !reanchored {
				history = append(history, deepAIChatMessage{Role: "user", Content: reminder})
			}
		}
	}

	if len(systemParts) > 0 {
		sysText := strings.Join(systemParts, "\n\n")
		if len(history) > 0 {
			history[0].Content = sysText + "\n\n" + history[0].Content
		} else {
			history = append(history, deepAIChatMessage{Role: "user", Content: sysText})
		}
	}

	if len(history) == 0 {
		history = append(history, deepAIChatMessage{Role: "user", Content: "Hello"})
	}

	return history
}

func emitDeepAIToolCallChunks(w io.Writer, calls []WebCookieToolCall, chatID, model string, created int64) {
	for idx, c := range calls {
		callID := GenerateWebCookieToolCallID()
		c1 := map[string]any{
			"id":      chatID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []any{
				map[string]any{
					"index": 0,
					"delta": map[string]any{
						"tool_calls": []map[string]any{
							{
								"index": idx,
								"id":    callID,
								"type":  "function",
								"function": map[string]any{
									"name":      c.Name,
									"arguments": "",
								},
							},
						},
					},
				},
			},
		}
		b1, _ := json.Marshal(c1)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", string(b1))

		argsBytes, _ := json.Marshal(c.Arguments)
		c2 := map[string]any{
			"id":      chatID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []any{
				map[string]any{
					"index": 0,
					"delta": map[string]any{
						"tool_calls": []map[string]any{
							{
								"index": idx,
								"function": map[string]any{
									"arguments": string(argsBytes),
								},
							},
						},
					},
				},
			},
		}
		b2, _ := json.Marshal(c2)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", string(b2))
	}
}

// ForwardDeepAI routes a chat request to DeepAI Free using dynamic MD5 signature auth.
func ForwardDeepAI(w http.ResponseWriter, req *Request) error {
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	client := req.Client
	if client == nil {
		client = http.DefaultClient
	}

	chatHistory := buildDeepAIChatHistory(req.Body)
	historyJSON, err := json.Marshal(chatHistory)
	if err != nil {
		return fmt.Errorf("deepai: marshal history: %w", err)
	}

	model := req.ModelName
	if model == "" {
		model = "standard"
	}
	model = strings.TrimPrefix(model, "deepai/")
	model = strings.TrimPrefix(model, "dai/")

	sessionUUID := req.SessionID
	if sessionUUID == "" {
		sessionUUID = handlerutil.GetSessionID(ctx)
	}
	if sessionUUID == "" {
		sessionUUID = fmt.Sprintf("session-%d", time.Now().UnixNano())
	}

	form := url.Values{}
	form.Set("chat_style", "chat")
	form.Set("model", model)
	form.Set("session_uuid", sessionUUID)
	form.Set("chatHistory", string(historyJSON))

	postBody := form.Encode()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, deepAIEndpoint, strings.NewReader(postBody))
	if err != nil {
		return fmt.Errorf("deepai: create request: %w", err)
	}

	apiKey := buildDeepAIApiKey()
	httpReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	httpReq.Header.Set("User-Agent", deepAIBrowserUA)
	httpReq.Header.Set("api-key", apiKey)
	httpReq.Header.Set("Referer", "https://deepai.org/chat")
	httpReq.Header.Set("Origin", "https://deepai.org")
	httpReq.Header.Set("Accept", "*/*")

	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("deepai connect error: %w", err)
	}
	defer resp.Body.Close()

	bodyBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("deepai read error: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(jsonErrorBody(fmt.Sprintf("DeepAI upstream error %d: %s", resp.StatusCode, string(bodyBytes)), "upstream_error", resp.StatusCode))
		return nil
	}

	rawText := strings.TrimSpace(string(bodyBytes))
	created := time.Now().Unix()
	chatCmplID := fmt.Sprintf("chatcmpl-dai-%d", time.Now().UnixNano())

	var bodyMap map[string]any
	_ = json.Unmarshal(req.Body, &bodyMap)
	tools, _ := bodyMap["tools"].([]any)
	toolMode := len(tools) > 0

	var content string
	var calls []WebCookieToolCall
	if toolMode {
		content, calls = ParseWebCookieToolCallReply(rawText)
	} else {
		content = rawText
	}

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

		// Send initial chunk
		initDelta := map[string]any{"role": "assistant"}
		if len(calls) == 0 || content != "" {
			initDelta["content"] = content
		}
		initChunk := map[string]any{
			"id":      chatCmplID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
			"choices": []any{
				map[string]any{
					"index": 0,
					"delta": initDelta,
				},
			},
		}
		b, _ := json.Marshal(initChunk)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", string(b))
		if flusher != nil {
			flusher.Flush()
		}

		finishReason := "stop"
		if len(calls) > 0 {
			finishReason = "tool_calls"
			emitDeepAIToolCallChunks(w, calls, chatCmplID, model, created)
		}

		finalChunk := map[string]any{
			"id":      chatCmplID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   model,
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

	// Non-stream response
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
		"model":   model,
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
