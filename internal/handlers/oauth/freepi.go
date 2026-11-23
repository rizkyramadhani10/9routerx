// 9RouterX — ported & modified by https://github.com/yanstd888/ — https://t.me/aiclub_id
package oauth

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"9routerx/proxy/internal/log"
)

var (
	freepiAPIBase        = "https://api.freepi.ai"
	freepiDeviceCodeURL  = freepiAPIBase + "/auth/github/device"
	freepiConsentURL     = freepiAPIBase + "/auth/consent"
	freepiTokenURL       = freepiAPIBase + "/auth/token"
	freepiStatsURL       = freepiAPIBase + "/me/stats"
	freepiConsentVersion = "4"
)

func mapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}

func freepiStart(ctx context.Context) (map[string]any, error) {
	data, status, err := postJSON(ctx, freepiDeviceCodeURL, map[string]any{}, nil)
	if err != nil {
		return nil, fmt.Errorf("freepi device request failed: %w", err)
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("freepi device request failed: HTTP %d", status)
	}

	sessionID := strVal(data, "session_id")
	userCode := strVal(data, "user_code")
	verificationURI := strVal(data, "verification_uri")
	verificationURIComplete := strVal(data, "verification_uri_complete")
	if verificationURIComplete == "" {
		verificationURIComplete = verificationURI
	}
	if sessionID == "" || userCode == "" || verificationURI == "" {
		return nil, fmt.Errorf("freepi device response unusable (HTTP %d): session_id=%q user_code=%q", status, sessionID, userCode)
	}

	// Submit consent synchronously first (matching upstream xrouter freepi.js)
	consentCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	cData, cStatus, cErr := postJSON(consentCtx, freepiConsentURL, map[string]any{
		"session_id":      sessionID,
		"consent_version": freepiConsentVersion,
	}, nil)
	cancel()
	if cErr != nil || cStatus != http.StatusOK {
		log.Warn("oauth", "freepi consent initial submit warning", "session", sessionID, "status", cStatus, "err", cErr)
	} else {
		log.Info("oauth", "freepi consent submitted", "session", sessionID, "resp", cData)
	}

	expiresIn := positiveIntOr(data, "expires_in", 899)
	interval := positiveIntOr(data, "interval", 5)

	log.Info("oauth", "freepi device session started", "session", sessionID, "code", userCode, "expiresIn", expiresIn)

	return map[string]any{
		"device_code":               sessionID,
		"user_code":                 userCode,
		"verification_uri":          verificationURI,
		"verification_uri_complete": verificationURIComplete,
		"expires_in":                expiresIn,
		"interval":                  interval,
	}, nil
}

func freepiPoll(ctx context.Context, code string) (deviceTokens, error) {
	var t deviceTokens
	if code == "" {
		return t, fmt.Errorf("authorization_pending")
	}

	payload := map[string]any{
		"session_id": code,
		"timezone":   "UTC",
		"locale":     "en-US",
	}

	data, status, err := postJSON(ctx, freepiTokenURL, payload, nil)
	if err != nil {
		log.Error("oauth", "freepi poll network error", "session", code, "error", err)
		return t, fmt.Errorf("poll_failed: %w", err)
	}

	errCode := strVal(data, "error", "code")
	st := strVal(data, "status")

	log.Info("oauth", "freepi poll response", "session", code, "http_status", status, "status", st, "error", errCode, "keys", mapKeys(data))

	// Handle 403 consent_required by auto-submitting consent and retrying
	if status == http.StatusForbidden && (errCode == "consent_required" || strings.Contains(strVal(data, "message"), "consent")) {
		log.Warn("oauth", "freepi consent required on poll, submitting consent now", "session", code)
		consentCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		_, _, _ = postJSON(consentCtx, freepiConsentURL, map[string]any{
			"session_id":      code,
			"consent_version": freepiConsentVersion,
		}, nil)
		cancel()
		return t, fmt.Errorf("authorization_pending")
	}

	if errCode == "authorization_pending" || st == "pending" {
		return t, fmt.Errorf("authorization_pending")
	}

	if status < 200 || status >= 300 {
		msg := strVal(data, "error_description", "message", "error")
		log.Warn("oauth", "freepi poll rejected", "session", code, "status", status, "msg", msg)
		return t, fmt.Errorf("freepi poll failed (HTTP %d): %s", status, msg)
	}

	token := strVal(data, "token", "access_token", "accessToken", "jwt", "apiKey")
	if token == "" {
		if inner, ok := data["data"].(map[string]any); ok {
			token = strVal(inner, "token", "access_token", "accessToken", "jwt", "apiKey")
		}
	}
	if token == "" {
		if inner, ok := data["user"].(map[string]any); ok {
			token = strVal(inner, "token", "access_token", "accessToken", "jwt")
		}
	}

	if token == "" {
		raw, _ := json.Marshal(data)
		log.Error("oauth", "freepi authorized response missing token", "session", code, "data", string(raw))
		return t, fmt.Errorf("freepi authorized but token missing: %s", string(raw))
	}

	t.access = token
	prefix := token
	if len(prefix) > 10 {
		prefix = prefix[:10]
	}
	log.Info("oauth", "freepi token acquired successfully", "session", code, "token_prefix", prefix)

	// Fetch user stats: GET https://api.freepi.ai/me/stats
	statsCtx, cancelStats := context.WithTimeout(ctx, 5*time.Second)
	defer cancelStats()
	req, reqErr := http.NewRequestWithContext(statsCtx, http.MethodGet, freepiStatsURL, nil)
	if reqErr == nil {
		req.Header.Set("Authorization", "Bearer "+token)
		if sResp, sErr := deviceClient.Do(req); sErr == nil {
			defer sResp.Body.Close()
			if sResp.StatusCode == http.StatusOK {
				var stats struct {
					Handle string `json:"handle"`
					Tier   string `json:"tier"`
				}
				if b, bErr := io.ReadAll(sResp.Body); bErr == nil {
					_ = json.Unmarshal(b, &stats)
					if stats.Handle != "" {
						t.email = stats.Handle + "@github"
						t.name = "@" + stats.Handle
					}
					t.extra = map[string]any{
						"handle": stats.Handle,
						"tier":   stats.Tier,
					}
					log.Info("oauth", "freepi user stats resolved", "handle", stats.Handle, "tier", stats.Tier)
				}
			} else {
				log.Warn("oauth", "freepi user stats non-200", "status", sResp.StatusCode)
			}
		} else {
			log.Warn("oauth", "freepi user stats request failed", "error", sErr)
		}
	}

	return t, nil
}
