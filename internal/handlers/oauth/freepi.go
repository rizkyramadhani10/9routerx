// 9RouterX — ported & modified by https://github.com/yanstd888/ — https://t.me/aiclub_id
package oauth

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"time"
)

var (
	freepiAPIBase        = "https://api.freepi.ai"
	freepiDeviceCodeURL  = freepiAPIBase + "/auth/github/device"
	freepiConsentURL     = freepiAPIBase + "/auth/consent"
	freepiTokenURL       = freepiAPIBase + "/auth/token"
	freepiStatsURL       = freepiAPIBase + "/me/stats"
	freepiConsentVersion = "4"
)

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

	// Submit consent automatically for this device session
	go func(sid string) {
		consentCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _, _ = postJSON(consentCtx, freepiConsentURL, map[string]any{
			"session_id":      sid,
			"consent_version": freepiConsentVersion,
		}, nil)
	}(sessionID)

	expiresIn := positiveIntOr(data, "expires_in", 899)
	interval := positiveIntOr(data, "interval", 5)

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
		return t, fmt.Errorf("poll_failed: %w", err)
	}

	errCode := strVal(data, "error")
	st := strVal(data, "status")
	if errCode == "authorization_pending" || st == "pending" || status == http.StatusBadRequest {
		return t, fmt.Errorf("authorization_pending")
	}

	if status < 200 || status >= 300 {
		return t, fmt.Errorf("freepi poll failed (HTTP %d): %s", status, strVal(data, "error_description", "message"))
	}

	token := strVal(data, "token")
	if token == "" {
		token = strVal(data, "access_token")
	}
	if token == "" {
		token = strVal(data, "accessToken")
	}
	if token == "" {
		return t, fmt.Errorf("authorization_pending")
	}

	t.access = token

	// Fetch user stats: GET https://api.freepi.ai/me/stats
	req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, freepiStatsURL, nil)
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
				}
			}
		}
	}

	return t, nil
}
