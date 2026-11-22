// 9RouterX — derived from upstream XRouter & Serenhope
package dashboard

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
)

var freePiStatsURL = "https://api.freepi.ai/me/stats"

// fetchFreePiUsage queries GET https://api.freepi.ai/me/stats for daily credit allowance,
// tokens used today, request counts, and wallet balances.
// Parity with upstream open-sse/services/usage/freepi.js.
func fetchFreePiUsage(ctx context.Context, token string) usageResult {
	if strings.TrimSpace(token) == "" {
		return usageResult{message: "FreePI token not available. Connect with GitHub or add token to view usage."}
	}

	status, _, body, err := usageGet(ctx, freePiStatsURL, map[string]string{
		"Authorization": "Bearer " + strings.TrimSpace(token),
		"Accept":        "application/json",
	})
	if err != nil {
		return usageResult{message: "FreePI connection error: " + err.Error()}
	}
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return usageResult{plan: "FreePI", message: "FreePI authentication failed. Check token or sign in again."}
	}
	if status != http.StatusOK {
		return usageResult{plan: "FreePI", message: fmt.Sprintf("FreePI usage error (%d): %s", status, strings.TrimSpace(string(body)))}
	}

	stats := usageJSON(body)
	if stats == nil {
		return usageResult{plan: "FreePI", message: "FreePI invalid stats response"}
	}

	allowance := usageNum(stats["allowance_credits"], 0)
	remaining := usageNum(stats["remaining_credits_today"], allowance)
	usedCredits := math.Max(0, allowance-remaining)
	remPct := 100.0
	if allowance > 0 {
		remPct = math.Round(((allowance - usedCredits) / allowance) * 100.0)
	}

	refillAt, _ := stats["refill_at"].(string)

	quotas := map[string]any{
		"Daily Credits": map[string]any{
			"used":                usedCredits,
			"total":               allowance,
			"remainingPercentage": remPct,
			"resetAt":             refillAt,
			"unlimited":           false,
		},
	}

	reqToday := usageNum(stats["request_count_today"], 0)
	promptTokens := usageNum(stats["prompt_tokens_today"], 0)
	compTokens := usageNum(stats["completion_tokens_today"], 0)
	totalTokens := promptTokens + compTokens

	if reqToday > 0 || totalTokens > 0 {
		quotas["Tokens Today"] = map[string]any{
			"used":                totalTokens,
			"total":               0,
			"remainingPercentage": 100,
			"resetAt":             refillAt,
			"unlimited":           true,
			"unit":                "tokens",
		}
		quotas["Requests Today"] = map[string]any{
			"used":                reqToday,
			"total":               0,
			"remainingPercentage": 100,
			"resetAt":             refillAt,
			"unlimited":           true,
			"unit":                "requests",
		}
	}

	wallet := usageNum(stats["credit_credits"], 0) + usageNum(stats["bonus_wallet_credits"], 0)
	if wallet > 0 {
		quotas["Credits Wallet"] = map[string]any{
			"used":      0,
			"total":     wallet,
			"resetAt":   nil,
			"unlimited": false,
		}
	}

	tier := usageStr(stats["tier"])
	tierLabel := ""
	if tier != "" {
		tierLabel = fmt.Sprintf(" (%s)", tier)
	}
	handle := usageStr(stats["handle"])
	handleLabel := ""
	if handle != "" {
		handleLabel = fmt.Sprintf(" · @%s", handle)
	}

	return usageResult{
		plan:   fmt.Sprintf("FreePI%s%s", tierLabel, handleLabel),
		quotas: quotas,
	}
}
