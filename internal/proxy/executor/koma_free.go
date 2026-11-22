// 9RouterX — ported & modified from johsua092-ui/xrouter commit e7e3e273 — https://t.me/aiclub_id
package executor

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"strings"

	json "encoding/json/v2"

	"9routerx/proxy/internal/log"
)

const (
	komaFreeDefaultURL   = "https://koma.run/api/v1/koma-free/chat/completions"
	komaFreeDefaultModel = "koma/apple"
)

func generateKomaUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// ForwardKomaFree handles zero-auth requests to Koma Free.
func ForwardKomaFree(w http.ResponseWriter, req *Request) error {
	ctx := req.Ctx
	if ctx == nil {
		ctx = context.Background()
	}

	client := req.Client
	if client == nil {
		client = http.DefaultClient
	}

	targetURL := req.Config.BaseURL
	if targetURL == "" {
		targetURL = komaFreeDefaultURL
	}

	// Transform request body: if model is empty or default, set to koma/apple
	var bodyMap map[string]any
	if err := json.Unmarshal(req.Body, &bodyMap); err == nil {
		rawModel, _ := bodyMap["model"].(string)
		rawModel = strings.TrimPrefix(rawModel, "koma-free/")
		rawModel = strings.TrimPrefix(rawModel, "koma/")
		if rawModel == "" || rawModel == "apple" {
			bodyMap["model"] = komaFreeDefaultModel
		} else {
			bodyMap["model"] = "koma/" + rawModel
		}
	} else {
		bodyMap = map[string]any{"model": komaFreeDefaultModel}
	}

	bodyBytes, err := json.Marshal(bodyMap)
	if err != nil {
		return fmt.Errorf("koma-free marshal body: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return fmt.Errorf("koma-free create request: %w", err)
	}

	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "koma/0.4.7")
	httpReq.Header.Set("HTTP-Referer", "https://koma.run")
	httpReq.Header.Set("X-Title", "koma")
	httpReq.Header.Set("X-Koma", generateKomaUUID())
	httpReq.Header.Set("X-Session", generateKomaUUID())
	if req.IsStream {
		httpReq.Header.Set("Accept", "text/event-stream")
	} else {
		httpReq.Header.Set("Accept", "application/json")
	}

	log.Debug("koma-free", "forwarding request", "url", targetURL, "model", bodyMap["model"])

	resp, err := client.Do(httpReq)
	if err != nil {
		return fmt.Errorf("koma-free connect error: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(jsonErrorBody(fmt.Sprintf("Koma Free Error (%d): %s", resp.StatusCode, string(b)), "upstream_error", resp.StatusCode))
		return nil
	}

	if req.IsStream {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("Connection", "keep-alive")
		w.WriteHeader(http.StatusOK)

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

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, err = io.Copy(w, resp.Body)
	return err
}
