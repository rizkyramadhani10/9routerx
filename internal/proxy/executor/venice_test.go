// 9RouterX — ported & modified by https://github.com/yanstd888/ — https://t.me/aiclub_id
package executor

import (
	"strings"
	"testing"
)

func TestIsVeniceOfficialKey(t *testing.T) {
	cases := []struct {
		key  string
		want bool
	}{
		{"", false},
		{"   ", false},
		{"public", false},
		{"none", false},
		{"default", false},
		{"no-auth", false},
		{"no-auth-virtual", false},
		{"VENICE_INFERENCE_KEY_12345", false},
		{"dummy-key", false},
		{"vnc_live_12345", true},
		{"venice-live-key", true},
		{"venice_live_key", true},
		{"random-string", false},
	}

	for _, c := range cases {
		got := isVeniceOfficialKey(c.key)
		if got != c.want {
			t.Errorf("isVeniceOfficialKey(%q) = %v, want %v", c.key, got, c.want)
		}
	}
}

func TestFormatVenicePayload_ToolMode(t *testing.T) {
	body := []byte(`{
		"model": "venice/deepseek-v4-1-flash-uncensored",
		"messages": [
			{"role": "user", "content": "What is the weather?"},
			{"role": "assistant", "content": "Checking...", "tool_calls": [{"id": "c1", "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Jakarta\"}"}}]},
			{"role": "tool", "name": "get_weather", "content": "32C sunny"},
			{"role": "user", "content": "And in Bandung?"}
		],
		"tools": [
			{
				"type": "function",
				"function": {
					"name": "get_weather",
					"description": "Get current weather in a city",
					"parameters": {
						"type": "object",
						"properties": {
							"city": {"type": "string"}
						},
						"required": ["city"]
					}
				}
			}
		]
	}`)

	payloadBytes, resolvedModel, toolMode, err := formatVenicePayload("venice/deepseek-v4-1-flash-uncensored", body)
	if err != nil {
		t.Fatalf("formatVenicePayload failed: %v", err)
	}
	if !toolMode {
		t.Errorf("expected toolMode=true")
	}
	if resolvedModel != "deepseek-v4-1-flash-uncensored" {
		t.Errorf("unexpected model: %s", resolvedModel)
	}

	payloadStr := string(payloadBytes)
	if !strings.Contains(payloadStr, "get_weather") {
		t.Errorf("payload does not contain tool name: %s", payloadStr)
	}
	if !strings.Contains(payloadStr, "systemPrompt") {
		t.Errorf("payload missing systemPrompt: %s", payloadStr)
	}
	if !strings.Contains(payloadStr, "ToolResultMarker") && !strings.Contains(payloadStr, "<<TOOL_RESULT>>") {
		t.Errorf("payload missing tool result marker: %s", payloadStr)
	}
}
