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
	freePiClientVersion = "0.6.28"
	freePiAdsInterval   = 60 * time.Second
	freePiLaunchTTL     = 55 * time.Minute
	freePiChatURL       = "https://api.freepi.ai/v1/chat/completions"
	freePiNextAdURL     = "https://api.freepi.ai/ads/next?slot=banner"
	freePiImpressionURL = "https://api.freepi.ai/ads/impression"
	freePiMeURL         = "https://api.freepi.ai/me"
)

var (
	freePiSessionMu      sync.Mutex
	freePiSessions       = make(map[string]string)
	freePiLastImpression = make(map[string]time.Time)
	freePiLastLaunch     = make(map[string]time.Time)
	freePiTokenMu        sync.Mutex
	freePiTokenLocks     = make(map[string]*sync.Mutex)
)

func getFreePiTokenLock(token string) *sync.Mutex {
	freePiTokenMu.Lock()
	defer freePiTokenMu.Unlock()
	m, ok := freePiTokenLocks[token]
	if !ok {
		m = &sync.Mutex{}
		freePiTokenLocks[token] = m
	}
	return m
}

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

// launchFreePiHandshake implements the official Session Launch Handshake (session_start) from xrouter PR #19.
// Fetches banner ad with x-ad-trigger: "launch", fires TryGravity tracking pixel, reports impression to
// /ads/impression, and syncs allowance via GET /me with 55m TTL cache.
func launchFreePiHandshake(ctx context.Context, client *http.Client, token, sessionID string) {
	if token == "" {
		return
	}
	freePiSessionMu.Lock()
	last := freePiLastLaunch[token]
	if time.Since(last) < freePiLaunchTTL {
		freePiSessionMu.Unlock()
		return
	}
	freePiLastLaunch[token] = time.Now()
	freePiLastImpression[token] = time.Now()
	freePiSessionMu.Unlock()

	turnID := randomUUID()
	reqCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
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
	adReq.Header.Set("x-ad-trigger", "launch")
	adReq.Header.Set("x-ad-context", "none")

	resp, err := client.Do(adReq)
	if err == nil && resp != nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			var ad freePiAdResponse
			if err := json.Unmarshal(body, &ad); err == nil && ad.AdID != "" {
				// Fire TryGravity tracking pixel
				if ad.ImpURL != "" && strings.HasPrefix(ad.ImpURL, "http") {
					impCtx, impCancel := context.WithTimeout(ctx, 4*time.Second)
					if impReq, err := http.NewRequestWithContext(impCtx, http.MethodGet, ad.ImpURL, nil); err == nil {
						if impResp, err := client.Do(impReq); err == nil && impResp != nil {
							_ = impResp.Body.Close()
						}
					}
					impCancel()
				}

				// Report ad impression back to FreePI
				impPayload, _ := json.Marshal(map[string]any{
					"ad_id":       ad.AdID,
					"click_token": ad.ClickToken,
					"imp_fired":   ad.ImpURL != "",
				})
				repCtx, repCancel := context.WithTimeout(ctx, 5*time.Second)
				if repReq, err := http.NewRequestWithContext(repCtx, http.MethodPost, freePiImpressionURL, bytes.NewReader(impPayload)); err == nil {
					repReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
					repReq.Header.Set("Content-Type", "application/json")
					repReq.Header.Set("x-session-id", sessionID)
					if repResp, err := client.Do(repReq); err == nil && repResp != nil {
						_ = repResp.Body.Close()
					}
				}
				repCancel()
			}
		}
	}

	// Official CLI calls GET /me after launch banner to synchronize quota allowance and reward state
	meCtx, meCancel := context.WithTimeout(ctx, 5*time.Second)
	defer meCancel()
	if meReq, err := http.NewRequestWithContext(meCtx, http.MethodGet, freePiMeURL, nil); err == nil {
		meReq.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
		meReq.Header.Set("Content-Type", "application/json")
		meReq.Header.Set("x-session-id", sessionID)
		if meResp, err := client.Do(meReq); err == nil && meResp != nil {
			_ = meResp.Body.Close()
		}
	}
}

// ForwardFreePi routes a chat request to FreePI with keepalive ad impression, launch handshake, and strict single concurrency.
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

	// 1. Strict single-concurrency lock (limit = 1 per account) with post-stream grace delay (xrouter PR #19)
	if token != "" {
		tLock := getFreePiTokenLock(token)
		tLock.Lock()
		defer func() {
			time.Sleep(500 * time.Millisecond) // post-stream settling delay for upstream socket reset
			tLock.Unlock()
		}()

		// 2. Session Launch Handshake: pre-warm account if not yet performed or expired (55m TTL)
		freePiSessionMu.Lock()
		lastLaunch := freePiLastLaunch[token]
		freePiSessionMu.Unlock()
		if time.Since(lastLaunch) >= freePiLaunchTTL {
			launchFreePiHandshake(context.Background(), client, token, sessionID)
		}

		// 3. Heartbeat: fire ad impression cycle in background if older than 60s
		freePiSessionMu.Lock()
		lastImpression := freePiLastImpression[token]
		freePiSessionMu.Unlock()
		if time.Since(lastImpression) > freePiAdsInterval {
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
		httpReq.Header.Set("x-ad-context", "none")
		httpReq.Header.Set("x-client-os", "windows")
		httpReq.Header.Set("x-client-arch", "amd64")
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

	// 403 ads_required recovery: fire launch handshake and retry once
	if resp.StatusCode == http.StatusForbidden {
		bodyBytes, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		bodyStr := string(bodyBytes)

		if strings.Contains(bodyStr, "ads_required") {
			log.Info("freepi", "detected ads_required (403), triggering ad handshake and retrying")
			launchFreePiHandshake(ctx, client, token, sessionID)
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
		watchdog := time.NewTimer(60 * time.Second)
		defer watchdog.Stop()

		doneChan := make(chan struct{})
		go func() {
			select {
			case <-ctx.Done():
				_ = resp.Body.Close()
			case <-doneChan:
			}
		}()
		defer close(doneChan)

		for {
			if !watchdog.Stop() {
				select {
				case <-watchdog.C:
				default:
				}
			}
			watchdog.Reset(60 * time.Second)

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
