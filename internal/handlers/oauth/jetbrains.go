// 9RouterX — JetBrains AI (Grazie) PKCE OAuth handler with localhost:62345 loopback listener.
// Ported from xrouter src/lib/oauth/providers/jetbrains.js.
package oauth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"9routerx/proxy/internal/handlerutil"
)

const (
	jetbrainsRedirectURI  = "http://localhost:62345"
	jetbrainsLoopbackPort = 62345
	jetbrainsClientID     = "junie-cli"
	jetbrainsScope        = "offline_access openid jb-authn-service"
	jetbrainsAuthorizeURL = "https://junie.jetbrains.com/cli-auth"
	jetbrainsTokenURL     = "https://oauth.account.jetbrains.com/oauth2/token"
	jetbrainsAIBase       = "https://api.jetbrains.ai"
)

var jetbrainsHTTPClient = &http.Client{Timeout: 15 * time.Second}

type jetbrainsAuthSession struct {
	verifier string
	created  time.Time
}

var jetbrainsLogin = struct {
	sync.Mutex
	sessions map[string]jetbrainsAuthSession
}{sessions: make(map[string]jetbrainsAuthSession)}

var jetbrainsProxy = struct {
	sync.Mutex
	listener net.Listener
	server   *http.Server
	status   string // "idle" | "waiting" | "authorized" | "error"
	errMsg   string
	connID   string
	verifier string
	state    string
}{status: "idle"}

// HandleJetbrainsAuthorize handles GET /api/oauth/jetbrains/authorize.
func (h *OAuthHandler) HandleJetbrainsAuthorize(w http.ResponseWriter, r *http.Request) {
	var raw [96]byte
	if _, err := rand.Read(raw[:]); err != nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "could not create JetBrains authorization verifier")
		return
	}
	verifier := base64.RawURLEncoding.EncodeToString(raw[:])
	state := randomString(32)

	jetbrainsLogin.Lock()
	for k, s := range jetbrainsLogin.sessions {
		if time.Since(s.created) > 10*time.Minute {
			delete(jetbrainsLogin.sessions, k)
		}
	}
	if len(jetbrainsLogin.sessions) >= 64 {
		jetbrainsLogin.Unlock()
		handlerutil.WriteJSONError(w, http.StatusTooManyRequests, "too many pending JetBrains authorizations")
		return
	}
	jetbrainsLogin.sessions[state] = jetbrainsAuthSession{verifier: verifier, created: time.Now()}
	jetbrainsLogin.Unlock()

	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {jetbrainsClientID},
		"redirect_uri":          {jetbrainsRedirectURI},
		"scope":                 {jetbrainsScope},
		"code_challenge":        {sha256Base64(verifier)},
		"code_challenge_method": {"S256"},
		"state":                 {state},
	}
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"url":          jetbrainsAuthorizeURL + "?" + q.Encode(),
		"state":        state,
		"codeVerifier": verifier,
		"redirectUri":  jetbrainsRedirectURI,
	})
}

func claimJetbrainsState(state, verifier string) bool {
	jetbrainsLogin.Lock()
	defer jetbrainsLogin.Unlock()
	session, ok := jetbrainsLogin.sessions[state]
	if !ok || session.verifier != verifier || time.Since(session.created) > 10*time.Minute {
		return false
	}
	delete(jetbrainsLogin.sessions, state)
	return true
}

// HandleJetbrainsStartProxy starts a temporary loopback HTTP server on localhost:62345
// to capture the JetBrains OAuth redirect automatically.
func (h *OAuthHandler) HandleJetbrainsStartProxy(w http.ResponseWriter, r *http.Request) {
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	verifier := strings.TrimSpace(r.URL.Query().Get("codeVerifier"))

	jetbrainsProxy.Lock()
	if jetbrainsProxy.server != nil {
		_ = jetbrainsProxy.server.Close()
		jetbrainsProxy.server = nil
	}
	if jetbrainsProxy.listener != nil {
		_ = jetbrainsProxy.listener.Close()
		jetbrainsProxy.listener = nil
	}
	jetbrainsProxy.status = "waiting"
	jetbrainsProxy.errMsg = ""
	jetbrainsProxy.connID = ""
	jetbrainsProxy.state = state
	jetbrainsProxy.verifier = verifier

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", jetbrainsLoopbackPort))
	if err != nil {
		jetbrainsProxy.status = "error"
		jetbrainsProxy.errMsg = err.Error()
		jetbrainsProxy.Unlock()
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"started": false, "error": err.Error()})
		return
	}
	jetbrainsProxy.listener = ln

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(cw http.ResponseWriter, cr *http.Request) {
		q := cr.URL.Query()
		if errParam := q.Get("error"); errParam != "" {
			jetbrainsProxy.Lock()
			jetbrainsProxy.status = "error"
			jetbrainsProxy.errMsg = errParam
			jetbrainsProxy.Unlock()
			cw.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = cw.Write([]byte("<html><body><h3>JetBrains authorization failed: " + errParam + "</h3><p>You can close this window.</p></body></html>"))
			return
		}
		code := q.Get("code")
		cbState := q.Get("state")
		if code == "" {
			cw.WriteHeader(http.StatusBadRequest)
			return
		}
		jetbrainsProxy.Lock()
		st := jetbrainsProxy.state
		vf := jetbrainsProxy.verifier
		jetbrainsProxy.Unlock()
		if cbState != "" && st != "" && cbState != st {
			jetbrainsProxy.Lock()
			jetbrainsProxy.status = "error"
			jetbrainsProxy.errMsg = "state mismatch"
			jetbrainsProxy.Unlock()
			cw.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = cw.Write([]byte("<html><body><h3>State mismatch</h3></body></html>"))
			return
		}
		if st == "" {
			st = cbState
		}
		res, err := h.exchangeJetbrainsCode(cr.Context(), code, st, vf, "")
		if err != nil {
			jetbrainsProxy.Lock()
			jetbrainsProxy.status = "error"
			jetbrainsProxy.errMsg = err.Error()
			jetbrainsProxy.Unlock()
			cw.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = cw.Write([]byte("<html><body><h3>JetBrains token exchange failed</h3><p>" + err.Error() + "</p></body></html>"))
			return
		}
		jetbrainsProxy.Lock()
		jetbrainsProxy.status = "authorized"
		jetbrainsProxy.connID = res.ConnectionID
		jetbrainsProxy.Unlock()
		cw.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = cw.Write([]byte("<html><body><h3>JetBrains AI connected!</h3><p>You can close this tab and return to 9RouterX.</p><script>window.close();</script></body></html>"))
	})

	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	jetbrainsProxy.server = srv
	jetbrainsProxy.Unlock()

	go func() { _ = srv.Serve(ln) }()
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"started": true, "port": jetbrainsLoopbackPort})
}

// HandleJetbrainsPollStatus handles GET /api/oauth/jetbrains/poll-status.
func (h *OAuthHandler) HandleJetbrainsPollStatus(w http.ResponseWriter, r *http.Request) {
	jetbrainsProxy.Lock()
	st := jetbrainsProxy.status
	errMsg := jetbrainsProxy.errMsg
	connID := jetbrainsProxy.connID
	jetbrainsProxy.Unlock()
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"status":       st,
		"error":        errMsg,
		"connectionId": connID,
	})
}

// HandleJetbrainsStopProxy handles GET /api/oauth/jetbrains/stop-proxy.
func (h *OAuthHandler) HandleJetbrainsStopProxy(w http.ResponseWriter, r *http.Request) {
	jetbrainsProxy.Lock()
	if jetbrainsProxy.server != nil {
		_ = jetbrainsProxy.server.Close()
		jetbrainsProxy.server = nil
	}
	if jetbrainsProxy.listener != nil {
		_ = jetbrainsProxy.listener.Close()
		jetbrainsProxy.listener = nil
	}
	jetbrainsProxy.status = "idle"
	jetbrainsProxy.Unlock()
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"stopped": true})
}

// HandleJetbrainsExchange handles POST /api/oauth/jetbrains/exchange.
func (h *OAuthHandler) HandleJetbrainsExchange(w http.ResponseWriter, r *http.Request) {
	defer func() { _ = r.Body.Close() }()
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	var body struct {
		Code     string `json:"code"`
		State    string `json:"state"`
		Verifier string `json:"codeVerifier"`
		Name     string `json:"name"`
	}
	if json.Unmarshal(b, &body) != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid JetBrains authorization request")
		return
	}
	res, err := h.exchangeJetbrainsCode(r.Context(), body.Code, body.State, body.Verifier, body.Name)
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"status":       "authorized",
		"connectionId": res.ConnectionID,
		"name":         res.Name,
	})
}

func (h *OAuthHandler) exchangeJetbrainsCode(ctx context.Context, raw, state, verifier, name string) (pkceExchangeResult, error) {
	code := strings.TrimSpace(raw)
	if strings.Contains(code, "://") || strings.Contains(code, "code=") || strings.HasPrefix(code, "/") {
		parseTarget := code
		if !strings.HasPrefix(parseTarget, "http") {
			if !strings.HasPrefix(parseTarget, "/") {
				parseTarget = "/" + parseTarget
			}
			parseTarget = "http://localhost" + parseTarget
		}
		if u, err := url.Parse(parseTarget); err == nil {
			if c := u.Query().Get("code"); c != "" {
				code = c
			}
			if s := u.Query().Get("state"); s != "" && state != "" && s != state {
				return pkceExchangeResult{}, fmt.Errorf("jetbrains callback state mismatch")
			}
		}
	}
	if code == "" || !claimJetbrainsState(state, verifier) {
		return pkceExchangeResult{}, fmt.Errorf("invalid, expired or already used JetBrains authorization session")
	}

	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {jetbrainsClientID},
		"code":          {code},
		"redirect_uri":  {jetbrainsRedirectURI},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, jetbrainsTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return pkceExchangeResult{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := jetbrainsHTTPClient.Do(req)
	if err != nil {
		return pkceExchangeResult{}, fmt.Errorf("jetbrains token exchange unavailable: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return pkceExchangeResult{}, fmt.Errorf("jetbrains token exchange returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	var tokens struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(respBody, &tokens); err != nil || tokens.AccessToken == "" {
		return pkceExchangeResult{}, fmt.Errorf("jetbrains token exchange returned no access_token")
	}

	// Auto-provision Grazie-Lite JWT from id_token when available.
	licenseID := "GZL"
	var grazieJWT string
	if tokens.IDToken != "" {
		if lid, jwt := obtainGrazieLiteJWT(ctx, tokens.IDToken); lid != "" || jwt != "" {
			if lid != "" {
				licenseID = lid
			}
			grazieJWT = jwt
		}
	}

	email := "jetbrains-user"
	if claims, ok := decodeJWTClaims(tokens.IDToken); ok && claims != nil {
		if e, _ := claims["email"].(string); e != "" {
			email = e
		} else if jba, _ := claims["jbaLogin"].(string); jba != "" {
			email = jba
		}
	}
	if name == "" {
		name = email
	}

	id := "jb-" + shortHash(tokens.AccessToken)
	data := map[string]any{
		"accessToken":  tokens.AccessToken,
		"refreshToken": tokens.RefreshToken,
		"idToken":      tokens.IDToken,
		"expiresIn":    tokens.ExpiresIn,
		"email":        email,
		"displayName":  name + " (Grazie Lite)",
		"providerSpecificData": map[string]any{
			"licenseId": licenseID,
			"grazieJwt": grazieJWT,
		},
	}
	if grazieJWT != "" {
		data["apiKey"] = grazieJWT
	}
	if err := h.persistConnection(id, "jetbrains", name, data, email); err != nil {
		return pkceExchangeResult{}, fmt.Errorf("save JetBrains connection: %w", err)
	}
	return pkceExchangeResult{ConnectionID: id, Name: name}, nil
}

func obtainGrazieLiteJWT(ctx context.Context, idToken string) (string, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, jetbrainsAIBase+"/auth/jetbrains-jwt/license/obtain/grazie-lite", strings.NewReader("{}"))
	if err != nil {
		return "", ""
	}
	req.Header.Set("Authorization", "Bearer "+idToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := jetbrainsHTTPClient.Do(req)
	if err != nil {
		return "", ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", ""
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var lite struct {
		Token   string `json:"token"`
		License struct {
			LicenseID string `json:"licenseId"`
		} `json:"license"`
	}
	if json.Unmarshal(b, &lite) != nil {
		return "", ""
	}
	if lite.Token != "" || lite.License.LicenseID == "" {
		return lite.License.LicenseID, lite.Token
	}

	// Fallback: provide-access/license/v2
	pBody, _ := json.Marshal(map[string]string{"licenseId": lite.License.LicenseID})
	pReq, err := http.NewRequestWithContext(ctx, http.MethodPost, jetbrainsAIBase+"/auth/jetbrains-jwt/provide-access/license/v2", strings.NewReader(string(pBody)))
	if err != nil {
		return lite.License.LicenseID, ""
	}
	pReq.Header.Set("Authorization", "Bearer "+idToken)
	pReq.Header.Set("Content-Type", "application/json")
	pReq.Header.Set("Accept", "application/json")
	pResp, err := jetbrainsHTTPClient.Do(pReq)
	if err != nil {
		return lite.License.LicenseID, ""
	}
	defer func() { _ = pResp.Body.Close() }()
	if pResp.StatusCode == http.StatusOK {
		pb, _ := io.ReadAll(io.LimitReader(pResp.Body, 1<<20))
		var pData struct {
			Token string `json:"token"`
		}
		if json.Unmarshal(pb, &pData) == nil {
			return lite.License.LicenseID, pData.Token
		}
	}
	return lite.License.LicenseID, ""
}
