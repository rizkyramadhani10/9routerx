// 9RouterX — ported & modified from johsua092-ui/xrouter PR #14 & #16 — https://t.me/aiclub_id
package executor

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	json "encoding/json/v2"

	"9routerx/proxy/internal/log"
)

const (
	freePiClientVersion = "0.6.25"
	freePiAdsInterval   = 60 * time.Second
	freePiChatURL       = "https://api.freepi.ai/v1/chat/completions"
	freePiNextAdURL     = "https://api.freepi.ai/ads/next?slot=banner"
	freePiImpressionURL = "https://api.freepi.ai/ads/impression"
)

var (
	freePiSessionMu      sync.Mutex
	freePiSessions       = make(map[string]string)
	freePiLastImpression = make(map[string]time.Time)
)

func randomUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40 // v4
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32])
}

func getFreePiSessionID(token string) string {
	if token == "" {
		return randomUUID()
	}
	freePiSessionMu.Lock()
	defer freePiSessionMu.Unlock()
	if sid, ok := freePiSessions[token]; ok {
		return sid
	}
	sid := randomUUID()
	freePiSessions[token] = sid
	return sid
}

type freePiAdResponse struct {
	AdID       string `json:"ad_id"`
	ImpURL     string `json:"imp_url"`
	ClickToken string `json:"click_token"`
}

func fireFreePiAdCycle(ctx context.Context, client *http.Client, token, sessionID, turnID string) {
	if token == "" {
		return
	}

	freePiSessionMu.Lock()
	freePiLastImpression[token] = time.Now()
	freePiSessionMu.Unlock()

	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	adReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, freePiNextAdURL, nil)
	if err != nil {
		return
	}
	adReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	adReq.Header.Set("Content-Type", "application/json")
	adReq.Header.Set("x-session-id", sessionID)
	adReq.Header.Set("x-turn-id", turnID)
	adReq.Header.Set("x-client-version", freePiClientVersion)
	adReq.Header.Set("x-client-os", "windows")
	adReq.Header.Set("x-client-arch", "amd64")
	adReq.Header.Set("x-ad-trigger", "user_message")
	adReq.Header.Set("x-ad-context", "none")

	resp, err := client.Do(adReq)
	if err != nil || resp == nil {
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return
	}

	var ad freePiAdResponse
	if err := json.Unmarshal(body, &ad); err != nil || ad.AdID == "" {
		return
	}

	// Fire pixel impression if present
	impFired := false
	if ad.ImpURL != "" && strings.HasPrefix(ad.ImpURL, "http") {
		impCtx, impCancel := context.WithTimeout(ctx, 4*time.Second)
		defer impCancel()
		if impReq, err := http.NewRequestWithContext(impCtx, http.MethodGet, ad.ImpURL, nil); err == nil {
			if impResp, err := client.Do(impReq); err == nil && impResp != nil {
				_ = impResp.Body.Close()
				impFired = true
			}
		}
	}

	// Report ad impression back to FreePI
	impPayload, err := json.Marshal(map[string]any{
		"ad_id":       ad.AdID,
		"click_token": ad.ClickToken,
		"imp_fired":   impFired,
	})
	if err != nil {
		return
	}

	reportCtx, reportCancel := context.WithTimeout(ctx, 5*time.Second)
	defer reportCancel()
	if reportReq, err := http.NewRequestWithContext(reportCtx, http.MethodPost, freePiImpressionURL, bytes.NewReader(impPayload)); err == nil {
		reportReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
		reportReq.Header.Set("Content-Type", "application/json")
		reportReq.Header.Set("x-session-id", sessionID)
		if reportResp, err := client.Do(reportReq); err == nil && reportResp != nil {
			_ = reportResp.Body.Close()
		}
	}
}

// ForwardFreePi routes a chat request to FreePI with keepalive ad impression and 429 auto-retry.
func ForwardFreePi(w http.ResponseWriter, req *Request) error {
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	client := req.Client
	if client == nil {
		client = http.DefaultClient
	}

	token := strings.TrimSpace(req.APIKey)
	sessionID := getFreePiSessionID(token)
	turnID := randomUUID()

	// Heartbeat: fire ad impression cycle in background if older than 60s
	if token != "" {
		freePiSessionMu.Lock()
		last := freePiLastImpression[token]
		freePiSessionMu.Unlock()
		if time.Since(last) > freePiAdsInterval {
			go fireFreePiAdCycle(context.Background(), client, token, sessionID, turnID)
		}
	}

	doAttempt := func() (*http.Response, error) {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, freePiChatURL, bytes.NewReader(req.Body))
		if err != nil {
			return nil, err
		}

		httpReq.Header.Set("Content-Type", "application/json")
		if token != "" {
			httpReq.Header.Set("Authorization", "Bearer "+token)
		}
		httpReq.Header.Set("x-client-version", freePiClientVersion)
		httpReq.Header.Set("x-session-id", sessionID)
		httpReq.Header.Set("x-turn-id", turnID)
		if req.IsStream {
			httpReq.Header.Set("Accept", "text/event-stream")
		} else {
			httpReq.Header.Set("Accept", "application/json")
		}

		return client.Do(httpReq)
	}

	resp, err := doAttempt()
	if err != nil {
		return fmt.Errorf("freepi connect: %w", err)
	}

	// 429 concurrent retry: wait 2.1s and retry up to 2 times
	if resp.StatusCode == http.StatusTooManyRequests {
		bodyBytes, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		bodyStr := string(bodyBytes)

		if strings.Contains(bodyStr, "concurrent") || strings.Contains(bodyStr, "one request at a time") {
			for attempt := 1; attempt <= 2; attempt++ {
				log.Info("freepi", "detected concurrent lock (429), waiting 2.1s before retry", "attempt", attempt)
				select {
				case <-time.After(2100 * time.Millisecond):
				case <-ctx.Done():
					return ctx.Err()
				}
				resp, err = doAttempt()
				if err != nil {
					return fmt.Errorf("freepi retry connect: %w", err)
				}
				if resp.StatusCode != http.StatusTooManyRequests {
					break
				}
				if attempt < 2 {
					_ = resp.Body.Close()
				}
			}
		} else {
			// Write 429 response back
			for k, vv := range resp.Header {
				for _, v := range vv {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(bodyBytes)
			return nil
		}
	}

	// 403 ads_required recovery: fire ad cycle and retry once
	if resp.StatusCode == http.StatusForbidden {
		bodyBytes, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		bodyStr := string(bodyBytes)

		if strings.Contains(bodyStr, "ads_required") {
			log.Info("freepi", "detected ads_required (403), triggering ad impression and retrying")
			fireFreePiAdCycle(ctx, client, token, sessionID, turnID)
			resp, err = doAttempt()
			if err != nil {
				return fmt.Errorf("freepi retry connect after ads: %w", err)
			}
		} else {
			for k, vv := range resp.Header {
				for _, v := range vv {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(resp.StatusCode)
			_, _ = w.Write(bodyBytes)
			return nil
		}
	}

	defer resp.Body.Close()

	for k, vv := range resp.Header {
		for _, v := range vv {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)

	if req.IsStream {
		flusher, _ := w.(http.Flusher)
		buf := make([]byte, 4096)
		for {
			n, rErr := resp.Body.Read(buf)
			if n > 0 {
				_, _ = w.Write(buf[:n])
				if flusher != nil {
					flusher.Flush()
				}
			}
			if rErr != nil {
				break
			}
		}
		return nil
	}

	_, _ = io.Copy(w, resp.Body)
	return nil
}
