// 9RouterX — JetBrains AI (Grazie) OAuth token + Grazie-Lite JWT refresher.
package oauth

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func init() {
	Register("jetbrains", refreshJetBrains)
}

func refreshJetBrains(ctx context.Context, p *Params) (*TokenResult, error) {
	if strings.TrimSpace(p.RefreshToken) == "" {
		return nil, fmt.Errorf("jetbrains: missing refresh_token")
	}
	client := p.Client
	if client == nil {
		client = &http.Client{Timeout: 15 * time.Second}
	}

	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {"junie-cli"},
		"refresh_token": {p.RefreshToken},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://oauth.account.jetbrains.com/oauth2/token", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("jetbrains token refresh: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("jetbrains token refresh HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var tokens struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tokens); err != nil || tokens.AccessToken == "" {
		return nil, fmt.Errorf("jetbrains token refresh: empty access_token")
	}

	grazieJWT := ""
	if tokens.IDToken != "" {
		gReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.jetbrains.ai/auth/jetbrains-jwt/license/obtain/grazie-lite", strings.NewReader("{}"))
		if err == nil {
			gReq.Header.Set("Authorization", "Bearer "+tokens.IDToken)
			gReq.Header.Set("Content-Type", "application/json")
			gReq.Header.Set("Accept", "application/json")
			if gResp, gErr := client.Do(gReq); gErr == nil {
				defer gResp.Body.Close()
				if gResp.StatusCode == http.StatusOK {
					gb, _ := io.ReadAll(io.LimitReader(gResp.Body, 1<<20))
					var lite struct {
						Token string `json:"token"`
					}
					if json.Unmarshal(gb, &lite) == nil && lite.Token != "" {
						grazieJWT = lite.Token
					}
				}
			}
		}
	}

	return &TokenResult{
		AccessToken:  tokens.AccessToken,
		RefreshToken: tokens.RefreshToken,
		ExpiresIn:    tokens.ExpiresIn,
		APIKey:       grazieJWT,
	}, nil
}
