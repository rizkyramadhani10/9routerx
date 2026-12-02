// 9RouterX — ported & modified from johsua092-ui/xrouter PR #18 — https://t.me/aiclub_id
package executor

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	json "encoding/json/v2"

	"9routerx/proxy/internal/log"
	"github.com/google/uuid"
)

const (
	veniceOuterfaceURL      = "https://outerface.venice.ai"
	veniceInferenceURL      = veniceOuterfaceURL + "/api/inference/chat"
	veniceMintURL           = veniceOuterfaceURL + "/api/app/user/client_attestation/mint"
	veniceMiddlefaceVersion = "0.1.1267"
	veniceDefaultModel      = "deepseek-v4-1-flash-uncensored"
	veniceOfficialAPIURL    = "https://api.venice.ai/api/v1/chat/completions"
)

var (
	veniceTokenMu sync.Mutex
	veniceTokens  []string
)

func getVeniceAttestationToken(ctx context.Context, client *http.Client) (string, error) {
	veniceTokenMu.Lock()
	if len(veniceTokens) > 0 {
		tok := veniceTokens[0]
		veniceTokens = veniceTokens[1:]
		veniceTokenMu.Unlock()
		return tok, nil
	}
	veniceTokenMu.Unlock()

	mintBody, err := json.Marshal(map[string]any{
		"count": 5,
		"env": map[string]any{
			"nativeIntegrityOk":      true,
			"webdriver":              false,
			"unexpectedGlobalsCount": 0,
		},
	})
	if err != nil {
		return "", err
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	mintReq, err := http.NewRequestWithContext(reqCtx, http.MethodPost, veniceMintURL, bytes.NewReader(mintBody))
	if err != nil {
		return "", err
	}

	mintReq.Header.Set("Content-Type", "application/json")
	mintReq.Header.Set("Accept", "application/json")
	mintReq.Header.Set("Origin", "https://venice.ai")
	mintReq.Header.Set("Referer", "https://venice.ai/chat/v2")
	mintReq.Header.Set("x-venice-middleface-version", veniceMiddlefaceVersion)
	mintReq.Header.Set("x-venice-request-timestamp-ms", fmt.Sprintf("%d", time.Now().UnixMilli()))
	mintReq.Header.Set("Sec-CH-UA", `"Not(A:Brand";v="99", "Google Chrome";v="133", "Chromium";v="133"`)
	mintReq.Header.Set("Sec-CH-UA-Mobile", "?0")
	mintReq.Header.Set("Sec-CH-UA-Platform", `"Windows"`)
	mintReq.Header.Set("Sec-Fetch-Dest", "empty")
	mintReq.Header.Set("Sec-Fetch-Mode", "cors")
	mintReq.Header.Set("Sec-Fetch-Site", "same-site")
	mintReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36")

	resp, err := client.Do(mintReq)
	if err != nil {
		return "", fmt.Errorf("venice mint request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("venice mint failed (HTTP %d): %s", resp.StatusCode, string(b))
	}

	var data struct {
		Token  string `json:"token"`
		Tokens []struct {
			Token string `json:"token"`
		} `json:"tokens"`
	}

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	if err := json.Unmarshal(respBytes, &data); err != nil {
		return "", fmt.Errorf("venice mint unmarshal failed: %w", err)
	}

	var parsed []string
	if len(data.Tokens) > 0 {
		for _, t := range data.Tokens {
			if t.Token != "" {
				parsed = append(parsed, t.Token)
			}
		}
	} else if data.Token != "" {
		parsed = append(parsed, data.Token)
	}

	if len(parsed) == 0 {
		return "", fmt.Errorf("no tokens in venice mint response")
	}

	tok := parsed[0]
	veniceTokenMu.Lock()
	if len(parsed) > 1 {
		veniceTokens = append(veniceTokens, parsed[1:]...)
	}
	veniceTokenMu.Unlock()

	return tok, nil
}

func formatVenicePayload(model string, bodyBytes []byte) ([]byte, string, bool, error) {
	rawModel := strings.TrimPrefix(model, "venice/")
	rawModel = strings.TrimPrefix(rawModel, "venice-ai/")
	rawModel = strings.TrimPrefix(rawModel, "veniceai/")
	if rawModel == "" {
		rawModel = veniceDefaultModel
	}

	var bodyMap map[string]any
	if err := json.Unmarshal(bodyBytes, &bodyMap); err != nil {
		return nil, rawModel, false, err
	}

	rawTools, _ := bodyMap["tools"].([]any)
	toolMode := len(rawTools) > 0

	var instructions string
	var reminder string
	if toolMode {
		instructions = BuildWebCookieToolInstructions(rawTools, bodyMap["tool_choice"], "fenced")
		rule := ParseToolChoiceRule(bodyMap["tool_choice"])
		reminder = BuildWebCookieToolReminder("fenced", rule)
	}

	messages, _ := bodyMap["messages"].([]any)
	var systemParts []string
	var prompt []map[string]any

	for _, m := range messages {
		msg, ok := m.(map[string]any)
		if !ok {
			continue
		}
		role, _ := msg["role"].(string)

		// Tool result turns
		if role == "tool" {
			text := deepAIContentToText(msg["content"])
			if text != "" {
				name, _ := msg["name"].(string)
				if name == "" {
					name = "tool"
				}
				prompt = append(prompt, map[string]any{
					"role":    "user",
					"content": fmt.Sprintf("%s %s: %s %s", ToolResultMarker, name, text, ToolResultMarker),
				})
			}
			continue
		}

		// Assistant turns with tool calls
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
				callContent := strings.Join(blocks, "\n")
				if text != "" {
					callContent = text + "\n" + callContent
				}
				prompt = append(prompt, map[string]any{
					"role":    "assistant",
					"content": callContent,
				})
				continue
			}
		}

		content := deepAIContentToText(msg["content"])
		if role == "system" {
			systemParts = append(systemParts, content)
		} else {
			targetRole := "user"
			if role == "assistant" {
				targetRole = "assistant"
			}
			prompt = append(prompt, map[string]any{
				"role":    targetRole,
				"content": content,
			})
		}
	}

	if instructions != "" {
		systemParts = append([]string{instructions}, systemParts...)
	}

	if reminder != "" {
		reanchored := false
		for i := len(prompt) - 1; i >= 0; i-- {
			if prompt[i]["role"] == "user" {
				prompt[i]["content"] = fmt.Sprintf("%s\n\n%s", prompt[i]["content"], reminder)
				reanchored = true
				break
			}
		}
		if !reanchored {
			prompt = append(prompt, map[string]any{
				"role":    "user",
				"content": reminder,
			})
		}
	}

	if len(prompt) == 0 {
		prompt = append(prompt, map[string]any{
			"role":    "user",
			"content": "Hello",
		})
	}

	payload := map[string]any{
		"requestId":   uuid.NewString(),
		"modelId":     rawModel,
		"prompt":      prompt,
		"temperature": 0.7,
		"topP":        0.9,
		"simpleMode":  false,
	}

	if temp, ok := bodyMap["temperature"].(float64); ok {
		payload["temperature"] = temp
	}
	if topP, ok := bodyMap["top_p"].(float64); ok {
		payload["topP"] = topP
	}
	if len(systemParts) > 0 {
		payload["systemPrompt"] = strings.Join(systemParts, "\n\n")
	}

	b, err := json.Marshal(payload)
	return b, rawModel, toolMode, err
}

func isVeniceOfficialKey(key string) bool {
	k := strings.TrimSpace(key)
	if k == "" || k == "public" || k == "none" || k == "default" ||
		strings.HasPrefix(k, "no-auth") ||
		strings.HasPrefix(k, "VENICE_INFERENCE_KEY_") ||
		strings.HasPrefix(k, "dummy") {
		return false
	}
	// Official Venice paid keys start with vnc_ or venice- or venice_
	if strings.HasPrefix(k, "vnc_") || strings.HasPrefix(k, "venice-") || strings.HasPrefix(k, "venice_") {
		return true
	}
	return false
}

// ForwardVenice routes requests to Venice AI.
// When an API key is present, it uses the official OpenAI-compatible endpoint.
// When no API key is present, it uses the outerface keyless inference API with Chrome 133 attestation.
func ForwardVenice(w http.ResponseWriter, req *Request) error {
	// 1. If user provided a paid/custom API key, route via official API endpoint
	if isVeniceOfficialKey(req.APIKey) {
		req.Config.BaseURL = veniceOfficialAPIURL
		req.Config.AuthHeader = "Authorization"
		req.Config.AuthScheme = "bearer"
		return ForwardOpenAI(w, req)
	}

	// 2. Free / Keyless Webchat inference via outerface
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	client := req.Client
	if client == nil {
		client = http.DefaultClient
	}

	token, err := getVeniceAttestationToken(ctx, client)
	if err != nil {
		log.Warn("venice", "attestation mint error", "error", err)
		return fmt.Errorf("venice attestation mint failed: %w", err)
	}

	payloadBytes, resolvedModel, toolMode, err := formatVenicePayload(req.ModelName, req.Body)
	if err != nil {
		return fmt.Errorf("venice format payload: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, veniceInferenceURL, bytes.NewReader(payloadBytes))
	if err != nil {
		return fmt.Errorf("venice create request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "text/event-stream, application/json, */*")
	httpReq.Header.Set("Origin", "https://venice.ai")
	httpReq.Header.Set("Referer", "https://venice.ai/chat/v2")
	httpReq.Header.Set("x-venice-middleface-version", veniceMiddlefaceVersion)
	httpReq.Header.Set("x-venice-request-timestamp-ms", fmt.Sprintf("%d", time.Now().UnixMilli()))
	httpReq.Header.Set("x-venice-client-attestation", token)
	httpReq.Header.Set("Sec-CH-UA", `"Not(A:Brand";v="99", "Google Chrome";v="133", "Chromium";v="133"`)
	httpReq.Header.Set("Sec-CH-UA-Mobile", "?0")
	httpReq.Header.Set("Sec-CH-UA-Platform", `"Windows"`)
	httpReq.Header.Set("Sec-Fetch-Dest", "empty")
	httpReq.Header.Set("Sec-Fetch-Mode", "cors")
	httpReq.Header.Set("Sec-Fetch-Site", "same-site")
	httpReq.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/133.0.0.0 Safari/537.36")

	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("venice connect error: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(jsonErrorBody(fmt.Sprintf("Venice AI Error (%d): %s", resp.StatusCode, string(b)), "upstream_error", resp.StatusCode))
		return nil
	}

	created := time.Now().Unix()
	chatCmplID := fmt.Sprintf("chatcmpl-vnc-%d", time.Now().UnixNano())

	// If tools were provided in the request, bridge model output into tool_calls
	if toolMode {
		var fullText strings.Builder
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var obj map[string]any
			if err := json.Unmarshal([]byte(line), &obj); err == nil {
				if t, ok := obj["text"].(string); ok {
					fullText.WriteString(t)
				} else if delta, ok := obj["delta"].(string); ok {
					fullText.WriteString(delta)
				} else if c, ok := obj["content"].(string); ok {
					fullText.WriteString(c)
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
				"model":   resolvedModel,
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
						"model":   resolvedModel,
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
				"model":   resolvedModel,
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

		// Non-stream with tools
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
			"model":   resolvedModel,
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

	if req.IsStream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)

		flusher, _ := w.(http.Flusher)
		scanner := bufio.NewScanner(resp.Body)

		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}

			// Parse NDJSON lines from Venice outerface
			var obj map[string]any
			if err := json.Unmarshal([]byte(line), &obj); err != nil {
				continue
			}

			var text string
			if t, ok := obj["text"].(string); ok {
				text = t
			} else if delta, ok := obj["delta"].(string); ok {
				text = delta
			} else if c, ok := obj["content"].(string); ok {
				text = c
			}

			if text != "" {
				chunk := map[string]any{
					"id":      chatCmplID,
					"object":  "chat.completion.chunk",
					"created": created,
					"model":   resolvedModel,
					"choices": []any{
						map[string]any{
							"index": 0,
							"delta": map[string]any{
								"content": text,
							},
						},
					},
				}
				cb, _ := json.Marshal(chunk)
				_, _ = fmt.Fprintf(w, "data: %s\n\n", string(cb))
				if flusher != nil {
					flusher.Flush()
				}
			}
		}

		finalChunk := map[string]any{
			"id":      chatCmplID,
			"object":  "chat.completion.chunk",
			"created": created,
			"model":   resolvedModel,
			"choices": []any{
				map[string]any{
					"index":         0,
					"delta":         map[string]any{},
					"finish_reason": "stop",
				},
			},
		}
		fb, _ := json.Marshal(finalChunk)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", string(fb))
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		return nil
	}

	// Non-stream: read all text
	var fullText strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(line), &obj); err == nil {
			if t, ok := obj["text"].(string); ok {
				fullText.WriteString(t)
			} else if delta, ok := obj["delta"].(string); ok {
				fullText.WriteString(delta)
			} else if c, ok := obj["content"].(string); ok {
				fullText.WriteString(c)
			}
		}
	}

	answer := fullText.String()
	promptTokens := (len(req.Body) + 3) / 4
	completionTokens := (len(answer) + 3) / 4

	respObj := map[string]any{
		"id":      chatCmplID,
		"object":  "chat.completion",
		"created": created,
		"model":   resolvedModel,
		"choices": []any{
			map[string]any{
				"index": 0,
				"message": map[string]any{
					"role":    "assistant",
					"content": answer,
				},
				"finish_reason": "stop",
			},
		},
		"usage": map[string]any{
			"prompt_tokens":     promptTokens,
			"completion_tokens": completionTokens,
			"total_tokens":      promptTokens + completionTokens,
		},
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	rb, _ := json.Marshal(respObj)
	_, _ = w.Write(rb)
	return nil
}
