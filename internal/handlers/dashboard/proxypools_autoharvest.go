// 9RouterX — automated proxy harvester ported from xrouter & serenhope/9router.
package dashboard

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"9routerx/proxy/internal/db"
	"9routerx/proxy/internal/handlerutil"
)

const (
	autoHarvestMaxFeedBytes    = 400_000
	autoHarvestFeedTimeout     = 5 * time.Second
	autoHarvestTCPTimeout      = 800 * time.Millisecond
	autoHarvestProbeTimeout    = 3000 * time.Millisecond
	autoHarvestMaxLatencyMs    = 1500
	autoHarvestTCPWorkers      = 80
	autoHarvestMaxProbeWorkers = 32
	autoHarvestDefaultPool     = "Auto-Harvested Pool"
)

type harvestFeed struct {
	URL    string
	Scheme string // "http" (default) or "socks5"
	IsJSON bool
	Tier   int // 1 = real-time/pre-checked, 2 = general, 3 = JSON API
}

// Curated proxy feeds combining xrouter, serenhope/9router, ProxyScrape v4, Proxifly, Yakumo, and GeoNode.
var autoHarvestFeeds = []harvestFeed{
	// Tier 1 — real-time APIs & pre-checked fresh feeds (HTTP & SOCKS5)
	{URL: "https://api.proxyscrape.com/v4/free-proxy-list/get?request=display_proxies&proxy_format=ipport&format=text&timeout=1500", Scheme: "http", Tier: 1},
	{URL: "https://api.proxyscrape.com/v4/free-proxy-list/get?request=display_proxies&proxy_format=ipport&format=text&protocol=socks5&timeout=1500", Scheme: "socks5", Tier: 1},
	{URL: "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/http/data.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/proxifly/free-proxy-list/main/proxies/protocols/socks5/data.txt", Scheme: "socks5", Tier: 1},
	{URL: "https://raw.githubusercontent.com/elliottophellia/yakumo/master/results/http/global/http_checked.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/stormsia/proxy-list/main/working_proxies.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/vakhov/fresh-proxy-list/master/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/vakhov/fresh-proxy-list/master/socks5.txt", Scheme: "socks5", Tier: 1},
	{URL: "https://raw.githubusercontent.com/monosans/proxy-list/main/proxies/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/monosans/proxy-list/main/proxies/socks5.txt", Scheme: "socks5", Tier: 1},
	{URL: "https://raw.githubusercontent.com/litportnet/free-proxy-list/live/proxies/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/databay-labs/free-proxy-list/master/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/tuanminpay/live-proxy/master/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/ErcinDedeoglu/proxies/main/proxies/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/ErcinDedeoglu/proxies/main/proxies/socks5.txt", Scheme: "socks5", Tier: 1},
	{URL: "https://raw.githubusercontent.com/SevenworksDev/proxy-list/main/proxies/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/Anonym0usWork1221/Free-Proxies/main/proxy_files/http_proxies.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/komutan234/Proxy-List-Free/main/proxies/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/TheSpeedX/SOCKS-List/master/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/TheSpeedX/SOCKS-List/master/socks5.txt", Scheme: "socks5", Tier: 1},
	{URL: "https://raw.githubusercontent.com/TheSpeedX/PROXY-List/master/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/jetkai/proxy-list/main/online-proxies/txt/proxies-http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/casals-ar/proxy-list/main/http", Scheme: "http", Tier: 1},
	// Tier 2 — general public dumps & additional curated repos
	{URL: "https://api.openproxylist.xyz/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://api.openproxylist.xyz/socks5.txt", Scheme: "socks5", Tier: 1},
	{URL: "https://raw.githubusercontent.com/mmpx12/proxy-list/master/http.txt", Scheme: "http", Tier: 1},
	{URL: "https://raw.githubusercontent.com/mmpx12/proxy-list/master/socks5.txt", Scheme: "socks5", Tier: 1},
	{URL: "https://raw.githubusercontent.com/hookzof/socks5_list/master/proxy.txt", Scheme: "socks5", Tier: 1},
	{URL: "https://raw.githubusercontent.com/manuGMG/proxy-365/main/SOCKS5.txt", Scheme: "socks5", Tier: 1},
	{URL: "https://raw.githubusercontent.com/HyperBeats/proxy-list/main/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/HyperBeats/proxy-list/main/socks5.txt", Scheme: "socks5", Tier: 2},
	{URL: "https://raw.githubusercontent.com/rdavydov/proxy-list/main/proxies/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/rdavydov/proxy-list/main/proxies/socks5.txt", Scheme: "socks5", Tier: 2},
	{URL: "https://raw.githubusercontent.com/proxy4parsing/proxy-list/main/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/caliphdev/Proxy-List/master/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/yemixzy/proxy-list/main/proxies/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/yemixzy/proxy-list/main/proxies/socks5.txt", Scheme: "socks5", Tier: 2},
	{URL: "https://raw.githubusercontent.com/almroot/proxylist/master/list.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/officialputuid/KangProxy/KangProxy/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/Moleway/Free-Proxy-List/main/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/VPSLabCloud/VPSLab-Free-Proxy-List/main/http_all.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/ShiftyTR/Proxy-List/master/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/stormsia/proxy-list/main/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/proxylist-to/proxy-list/main/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/clarketm/proxy-list/master/proxy-list-raw.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/proxmint/free-proxy-list/main/proxies/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/sunny9577/proxy-scraper/master/generated/http_proxies.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/roosterkid/openproxylist/main/HTTPS_RAW.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/Skillter/ProxyGather/master/proxies/working-proxies-http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/prxchk/proxy-list/main/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/Zaeem20/FREE_PROXIES_LIST/master/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/MuRongPIG/Proxy-Master/main/http.txt", Scheme: "http", Tier: 2},
	{URL: "https://raw.githubusercontent.com/zevtyardt/proxy-list/main/http.txt", Scheme: "http", Tier: 2},
	// Tier 3 — GeoNode JSON API (filtered by upTime >= 80 & responseTime <= 1500)
	{URL: "https://proxylist.geonode.com/api/proxy-list?limit=300&page=1&sort_by=lastChecked&sort_type=desc&protocols=http%2Chttps%2Csocks5", IsJSON: true, Tier: 3},
}

var hostPortRe = regexp.MustCompile(`^\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}:\d{2,5}$`)

type AutoHarvestHistoryEntry struct {
	At      string `json:"at"`
	Added   int    `json:"added"`
	Tested  int    `json:"tested"`
	PoolID  string `json:"poolId,omitempty"`
	Message string `json:"message"`
}

type autoHarvesterState struct {
	mu                  sync.Mutex
	Running             bool                      `json:"running"`
	InCycle             bool                      `json:"inCycle"`
	PoolID              string                    `json:"poolId,omitempty"`
	TargetCount         int                       `json:"targetCount"`
	LoopIntervalMinutes int                       `json:"loopIntervalMinutes"`
	LastRunAt           string                    `json:"lastRunAt,omitempty"`
	LastAdded           int                       `json:"lastAdded"`
	LastTested          int                       `json:"lastTested"`
	LastMessage         string                    `json:"lastMessage"`
	History             []AutoHarvestHistoryEntry `json:"history"`
	cancelFn            context.CancelFunc
}

var globalHarvester = &autoHarvesterState{
	TargetCount: 10,
	LastMessage: "Idle",
	History:     []AutoHarvestHistoryEntry{},
}

func (s *autoHarvesterState) snapshot() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	hist := make([]AutoHarvestHistoryEntry, len(s.History))
	copy(hist, s.History)
	return map[string]any{
		"running":             s.Running,
		"inCycle":             s.InCycle,
		"poolId":              s.PoolID,
		"targetCount":         s.TargetCount,
		"loopIntervalMinutes": s.LoopIntervalMinutes,
		"lastRunAt":           s.LastRunAt,
		"lastAdded":           s.LastAdded,
		"lastTested":          s.LastTested,
		"lastMessage":         s.LastMessage,
		"history":             hist,
	}
}

// HandleAutoHarvestStatus handles GET /api/proxy-pools/auto-harvest and GET /api/harvester.
func (h *DashboardHandler) HandleAutoHarvestStatus(w http.ResponseWriter, r *http.Request) {
	handlerutil.WriteJSON(w, http.StatusOK, globalHarvester.snapshot())
}

// HandleAutoHarvestAction handles POST /api/proxy-pools/auto-harvest and POST /api/harvester.
// Body: { action: "start"|"stop", poolId?: string, targetCount?: int, loopIntervalMinutes?: int }
func (h *DashboardHandler) HandleAutoHarvestAction(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "failed to read body")
		return
	}
	defer r.Body.Close()

	var req struct {
		Action              string `json:"action"`
		PoolID              string `json:"poolId"`
		TargetCount         int    `json:"targetCount"`
		LoopIntervalMinutes int    `json:"loopIntervalMinutes"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "invalid JSON")
		return
	}

	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "start"
	}

	switch action {
	case "stop":
		globalHarvester.mu.Lock()
		if globalHarvester.cancelFn != nil {
			globalHarvester.cancelFn()
			globalHarvester.cancelFn = nil
		}
		globalHarvester.Running = false
		globalHarvester.LoopIntervalMinutes = 0
		globalHarvester.LastMessage = "Stopped by user"
		globalHarvester.mu.Unlock()
		handlerutil.WriteJSON(w, http.StatusOK, globalHarvester.snapshot())
		return

	case "start":
		target := req.TargetCount
		if target <= 0 {
			target = 10
		}
		if target > 100 {
			target = 100
		}
		interval := req.LoopIntervalMinutes
		if interval < 0 {
			interval = 0
		}

		globalHarvester.mu.Lock()
		if globalHarvester.cancelFn != nil {
			globalHarvester.cancelFn()
		}
		ctx, cancel := context.WithCancel(context.Background())
		globalHarvester.cancelFn = cancel
		globalHarvester.Running = true
		globalHarvester.PoolID = strings.TrimSpace(req.PoolID)
		globalHarvester.TargetCount = target
		globalHarvester.LoopIntervalMinutes = interval
		globalHarvester.LastMessage = "Starting auto-harvest..."
		globalHarvester.mu.Unlock()

		go h.runAutoHarvestWorker(ctx, strings.TrimSpace(req.PoolID), target, interval)
		handlerutil.WriteJSON(w, http.StatusOK, globalHarvester.snapshot())
		return

	default:
		handlerutil.WriteJSONError(w, http.StatusBadRequest, "action must be 'start' or 'stop'")
	}
}

func (h *DashboardHandler) runAutoHarvestWorker(ctx context.Context, poolID string, target, intervalMinutes int) {
	h.executeAutoHarvestCycle(ctx, poolID, target)

	if intervalMinutes <= 0 {
		globalHarvester.mu.Lock()
		globalHarvester.Running = false
		globalHarvester.cancelFn = nil
		globalHarvester.mu.Unlock()
		return
	}

	ticker := time.NewTicker(time.Duration(intervalMinutes) * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Auto-prune dead unbound pools before each scheduled harvest cycle.
			h.pruneDeadUnboundPools()
			h.executeAutoHarvestCycle(ctx, poolID, target)
		}
	}
}

func (h *DashboardHandler) resolveOrCreateAutoHarvestPool(poolID string) (*db.ProxyPool, error) {
	if poolID != "" {
		return h.Repo.GetProxyPool(poolID)
	}
	pools, err := h.Repo.ListProxyPools()
	if err == nil {
		for _, p := range pools {
			if name, _ := p["name"].(string); name == autoHarvestDefaultPool {
				if id, _ := p["id"].(string); id != "" {
					return h.Repo.GetProxyPool(id)
				}
			}
		}
	}
	created, err := h.Repo.InsertProxyPool(db.ProxyPoolData{
		Name: autoHarvestDefaultPool,
		Type: "http",
	}, true)
	if err != nil {
		return nil, err
	}
	id, _ := created["id"].(string)
	return h.Repo.GetProxyPool(id)
}

func (h *DashboardHandler) executeAutoHarvestCycle(ctx context.Context, poolID string, target int) {
	globalHarvester.mu.Lock()
	if globalHarvester.InCycle {
		globalHarvester.mu.Unlock()
		return
	}
	globalHarvester.InCycle = true
	globalHarvester.LastRunAt = time.Now().UTC().Format(time.RFC3339)
	globalHarvester.LastMessage = "Fetching fresh proxy candidate feeds..."
	globalHarvester.mu.Unlock()

	defer func() {
		globalHarvester.mu.Lock()
		globalHarvester.InCycle = false
		globalHarvester.mu.Unlock()
	}()

	pool, err := h.resolveOrCreateAutoHarvestPool(poolID)
	if err != nil || pool == nil {
		globalHarvester.mu.Lock()
		globalHarvester.LastMessage = fmt.Sprintf("Failed to resolve target pool: %v", err)
		globalHarvester.mu.Unlock()
		return
	}

	existing := make(map[string]bool, len(pool.URLs))
	for _, u := range pool.URLs {
		existing[normalizeProxyCandidate(u)] = true
	}

	candidates := fetchAutoHarvestCandidates(ctx, target)
	var unadded []proxyCandidate
	for _, c := range candidates {
		u := c.URL()
		if !existing[u] && !existing["https://"+c.HostPort] {
			unadded = append(unadded, c)
		}
	}

	globalHarvester.mu.Lock()
	globalHarvester.PoolID = pool.ID
	globalHarvester.LastMessage = fmt.Sprintf("Scanning %d candidate proxies (from %d fetched)...", len(unadded), len(candidates))
	globalHarvester.mu.Unlock()

	var (
		mu          sync.Mutex
		addedItems  []harvestedProxy
		seenEgress  = make(map[string]bool)
		testedCount atomic.Int64
		foundCount  atomic.Int64
	)

	primaryURL := h.PrimaryProbeURL
	if primaryURL == "" {
		primaryURL = DefaultPrimaryProbeURL
	}
	secondaryURL := h.SecondaryProbeURL
	if secondaryURL == "" {
		secondaryURL = DefaultSecondaryProbeURL
	}

	// Deduplicate against all existing pools if creating individual pools,
	// or against the target pool if appending to a specific poolId.
	if poolID == "" {
		existing = make(map[string]bool)
		if allPools, lerr := h.Repo.ListProxyPools(); lerr == nil {
			for _, p := range allPools {
				if u, _ := p["proxyUrl"].(string); u != "" {
					existing[normalizeProxyCandidate(u)] = true
				}
				if urls, ok := p["urls"].([]string); ok {
					for _, u := range urls {
						existing[normalizeProxyCandidate(u)] = true
					}
				}
			}
		}
		var filtered []proxyCandidate
		for _, c := range unadded {
			if !existing[c.URL()] && !existing["https://"+c.HostPort] {
				filtered = append(filtered, c)
			}
		}
		unadded = filtered
	}

	jobs := make(chan proxyCandidate, len(unadded))
	for _, c := range unadded {
		jobs <- c
	}
	close(jobs)

	probeSem := make(chan struct{}, autoHarvestMaxProbeWorkers)
	var wg sync.WaitGroup
	workers := autoHarvestTCPWorkers
	if len(unadded) < workers {
		workers = len(unadded)
	}
	if workers < 1 {
		workers = 1
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for c := range jobs {
				if ctx.Err() != nil || int(foundCount.Load()) >= target {
					return
				}
				n := testedCount.Add(1)
				if n%30 == 0 {
					globalHarvester.mu.Lock()
					globalHarvester.LastTested = int(n)
					globalHarvester.LastMessage = fmt.Sprintf("Scanning %d/%d (%d/%d live found)...", n, len(unadded), foundCount.Load(), target)
					globalHarvester.mu.Unlock()
				}

				// Stage 1: fast TCP precheck
				if !tcpPrecheck(ctx, c.HostPort) {
					continue
				}
				if ctx.Err() != nil || int(foundCount.Load()) >= target {
					return
				}

				// Stage 2: dual-target HTTP/HTTPS verification (Cloudflare trace + Google 204) with <=1500ms latency gate
				probeSem <- struct{}{}
				egressIP, country, latencyMs, ok := probeProxyDual(ctx, c.URL(), primaryURL, secondaryURL)
				<-probeSem
				if !ok || latencyMs > autoHarvestMaxLatencyMs {
					continue
				}

				mu.Lock()
				if len(addedItems) < target {
					if egressIP != "" && seenEgress[egressIP] {
						mu.Unlock()
						continue
					}
					if egressIP != "" {
						seenEgress[egressIP] = true
					}
					recordFeedYield(c.FeedURL)
					aiReady := checkProxyAIReady(ctx, c.URL())
					addedItems = append(addedItems, harvestedProxy{
						HostPort:  c.HostPort,
						Scheme:    c.Scheme,
						URL:       c.URL(),
						EgressIP:  egressIP,
						Country:   country,
						AIReady:   aiReady,
						LatencyMs: latencyMs,
					})
					foundCount.Store(int64(len(addedItems)))
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	added := 0
	if len(addedItems) > 0 {
		if poolID != "" && pool != nil {
			var urls []string
			for _, it := range addedItems {
				urls = append(urls, it.URL)
			}
			updated := append(append([]string{}, pool.URLs...), urls...)
			if err := h.Repo.UpdateProxyPool(pool.ID, map[string]any{"urls": updated}); err != nil {
				globalHarvester.mu.Lock()
				globalHarvester.LastMessage = fmt.Sprintf("Found %d proxies but save failed: %v", len(addedItems), err)
				globalHarvester.mu.Unlock()
				return
			}
			added = len(addedItems)
		} else {
			added = h.saveHarvestedIndividualPools(addedItems)
		}
	}

	tested := int(testedCount.Load())
	targetName := "individual pools"
	targetID := ""
	if poolID != "" && pool != nil {
		targetName = pool.Name
		targetID = pool.ID
	}
	msg := fmt.Sprintf("Harvested %d live unique-egress proxies into %s (tested %d)", added, targetName, tested)

	globalHarvester.mu.Lock()
	globalHarvester.LastAdded = added
	globalHarvester.LastTested = tested
	globalHarvester.LastMessage = msg
	entry := AutoHarvestHistoryEntry{
		At:      time.Now().UTC().Format(time.RFC3339),
		Added:   added,
		Tested:  tested,
		PoolID:  targetID,
		Message: msg,
	}
	globalHarvester.History = append([]AutoHarvestHistoryEntry{entry}, globalHarvester.History...)
	if len(globalHarvester.History) > 20 {
		globalHarvester.History = globalHarvester.History[:20]
	}
	globalHarvester.mu.Unlock()
}

type proxyCandidate struct {
	HostPort string
	Scheme   string
	FeedURL  string
}

func (c proxyCandidate) URL() string {
	s := c.Scheme
	if s == "" {
		s = "http"
	}
	return s + "://" + c.HostPort
}

var (
	feedYieldMu sync.Mutex
	feedYield   = make(map[string]int)
)

func recordFeedYield(feedURL string) {
	if feedURL == "" {
		return
	}
	feedYieldMu.Lock()
	feedYield[feedURL]++
	feedYieldMu.Unlock()
}

func feedYieldScore(feedURL string) int {
	feedYieldMu.Lock()
	defer feedYieldMu.Unlock()
	return feedYield[feedURL]
}

func fetchAutoHarvestCandidates(ctx context.Context, target int) []proxyCandidate {
	limit := target * 80
	if limit < 2500 {
		limit = 2500
	}

	var (
		mu       sync.Mutex
		byURL    = make(map[string]proxyCandidate)
		perFeed  = make(map[string][]proxyCandidate)
		wg       sync.WaitGroup
	)
	client := &http.Client{Timeout: autoHarvestFeedTimeout}

	for _, feed := range autoHarvestFeeds {
		wg.Add(1)
		go func(f harvestFeed) {
			defer wg.Done()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, f.URL, nil)
			if err != nil {
				return
			}
			req.Header.Set("User-Agent", "Mozilla/5.0")
			resp, err := client.Do(req)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				return
			}
			raw, err := io.ReadAll(io.LimitReader(resp.Body, autoHarvestMaxFeedBytes))
			if err != nil {
				return
			}

			defaultScheme := f.Scheme
			if defaultScheme == "" {
				defaultScheme = "http"
			}

			var parsed []proxyCandidate
			if f.IsJSON {
				var doc struct {
					Data []struct {
						IP           string   `json:"ip"`
						Port         any      `json:"port"`
						Protocols    []string `json:"protocols"`
						UpTime       float64  `json:"upTime"`
						ResponseTime float64  `json:"responseTime"`
					} `json:"data"`
				}
				if err := json.Unmarshal(raw, &doc); err == nil {
					for _, row := range doc.Data {
						// GeoNode quality pre-filter: skip chronically flaky or slow proxies.
						if row.UpTime > 0 && row.UpTime < 80 {
							continue
						}
						if row.ResponseTime > 0 && row.ResponseTime > autoHarvestMaxLatencyMs {
							continue
						}
						hp := fmt.Sprintf("%s:%v", strings.TrimSpace(row.IP), row.Port)
						if !hostPortRe.MatchString(hp) {
							continue
						}
						scheme := "http"
						for _, p := range row.Protocols {
							if strings.EqualFold(p, "socks5") {
								scheme = "socks5"
								break
							}
						}
						parsed = append(parsed, proxyCandidate{HostPort: hp, Scheme: scheme, FeedURL: f.URL})
					}
				}
			} else {
				for _, line := range strings.Split(string(raw), "\n") {
					c := strings.TrimSpace(line)
					if c == "" || strings.HasPrefix(c, "#") {
						continue
					}
					scheme := defaultScheme
					lower := strings.ToLower(c)
					if strings.HasPrefix(lower, "socks5://") {
						scheme = "socks5"
						c = c[len("socks5://"):]
					} else if strings.HasPrefix(lower, "socks4://") {
						continue // Go http.Transport natively dials socks5, not socks4
					} else if strings.HasPrefix(lower, "https://") {
						c = c[len("https://"):]
					} else if strings.HasPrefix(lower, "http://") {
						c = c[len("http://"):]
					}
					c = strings.TrimSpace(c)
					if hostPortRe.MatchString(c) {
						parsed = append(parsed, proxyCandidate{HostPort: c, Scheme: scheme, FeedURL: f.URL})
					}
				}
			}

			mu.Lock()
			perFeed[f.URL] = parsed
			mu.Unlock()
		}(feed)
	}
	wg.Wait()

	// Sort feeds by (historical yield DESC, Tier ASC), shuffling within each feed for freshness.
	rng := rand.New(rand.NewSource(time.Now().UnixNano()))
	orderedFeeds := append([]harvestFeed(nil), autoHarvestFeeds...)
	for i := range orderedFeeds {
		for j := i + 1; j < len(orderedFeeds); j++ {
			yi, yj := feedYieldScore(orderedFeeds[i].URL), feedYieldScore(orderedFeeds[j].URL)
			if yj > yi || (yj == yi && orderedFeeds[j].Tier < orderedFeeds[i].Tier) {
				orderedFeeds[i], orderedFeeds[j] = orderedFeeds[j], orderedFeeds[i]
			}
		}
	}

	var combined []proxyCandidate
	for _, f := range orderedFeeds {
		items := perFeed[f.URL]
		rng.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })
		for _, c := range items {
			key := c.URL()
			if _, seen := byURL[key]; seen {
				continue
			}
			byURL[key] = c
			combined = append(combined, c)
			if len(combined) >= limit {
				return combined
			}
		}
	}
	return combined
}

func tcpPrecheck(ctx context.Context, hostPort string) bool {
	dialer := net.Dialer{Timeout: autoHarvestTCPTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", hostPort)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

type harvestedProxy struct {
	HostPort  string
	Scheme    string
	URL       string
	EgressIP  string
	Country   string
	AIReady   bool
	LatencyMs int64
}

func (h *DashboardHandler) saveHarvestedIndividualPools(items []harvestedProxy) int {
	saved := 0
	now := time.Now().UTC().Format(time.RFC3339)
	for _, it := range items {
		poolType := it.Scheme
		if poolType == "" {
			poolType = "http"
		}
		tag := it.Country
		if it.AIReady {
			if tag != "" {
				tag += " ★"
			} else {
				tag = "★"
			}
		}
		label := "Harvested " + it.HostPort
		if tag != "" {
			label = fmt.Sprintf("Harvested %s [%s]", it.HostPort, tag)
		}
		created, err := h.Repo.InsertProxyPool(db.ProxyPoolData{
			Name:         label,
			ProxyURL:     it.URL,
			Type:         poolType,
			LastTestedAt: &now,
		}, true)
		if err != nil {
			continue
		}
		if id, _ := created["id"].(string); id != "" {
			_ = h.Repo.SetProxyPoolStatus(id, "ok", it.LatencyMs)
		}
		saved++
	}
	return saved
}

func checkProxyAIReady(ctx context.Context, proxyURLStr string) bool {
	u, err := url.Parse(proxyURLStr)
	if err != nil {
		return false
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyURL(u),
		TLSHandshakeTimeout:   2500 * time.Millisecond,
		ResponseHeaderTimeout: 2500 * time.Millisecond,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: 2500 * time.Millisecond}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://openrouter.ai/api/v1/models", nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "9RouterX/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func probeProxyDual(ctx context.Context, proxyURLStr, primaryURL, secondaryURL string) (string, string, int64, bool) {
	started := time.Now()
	egressIP, country, ok := probeProxyTrace(ctx, proxyURLStr, secondaryURL)
	if !ok {
		return "", "", 0, false
	}
	if primaryURL != "" && primaryURL != secondaryURL {
		if _, _, ok2 := probeProxyTrace(ctx, proxyURLStr, primaryURL); !ok2 {
			return "", "", 0, false
		}
	}
	return egressIP, country, time.Since(started).Milliseconds(), true
}

func probeProxyTrace(ctx context.Context, proxyURLStr, targetURL string) (string, string, bool) {
	u, err := url.Parse(proxyURLStr)
	if err != nil {
		return "", "", false
	}
	tr := &http.Transport{
		Proxy:                 http.ProxyURL(u),
		TLSHandshakeTimeout:   autoHarvestProbeTimeout,
		ResponseHeaderTimeout: autoHarvestProbeTimeout,
	}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, Timeout: autoHarvestProbeTimeout}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", "", false
	}
	req.Header.Set("User-Agent", "9RouterX/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return "", "", false
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var egressIP, country string
	for _, line := range strings.Split(string(body), "\n") {
		if strings.HasPrefix(line, "ip=") {
			egressIP = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(line, "ip=")))
		} else if strings.HasPrefix(line, "loc=") {
			country = strings.ToUpper(strings.TrimSpace(strings.TrimPrefix(line, "loc=")))
		}
	}
	return egressIP, country, true
}

func (h *DashboardHandler) pruneDeadUnboundPools() int {
	pools, err := h.Repo.ListProxyPools()
	if err != nil {
		return 0
	}
	boundCounts := h.countProxyPoolBindings()
	deleted := 0
	for _, p := range pools {
		id, _ := p["id"].(string)
		if id == "" || boundCounts[id] > 0 {
			continue
		}
		isActive, _ := p["isActive"].(bool)
		testStatus, _ := p["testStatus"].(string)
		if !isActive || testStatus == "error" {
			if err := h.Repo.DeleteProxyPool(id); err == nil {
				deleted++
			}
		}
	}
	return deleted
}

// HandlePruneDeadProxyPools handles DELETE /api/proxy-pools/prune-dead.
// Removes unbound proxy pools whose last test failed or that are inactive.
func (h *DashboardHandler) HandlePruneDeadProxyPools(w http.ResponseWriter, r *http.Request) {
	deleted := h.pruneDeadUnboundPools()
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"success":      true,
		"deletedCount": deleted,
		"message":      fmt.Sprintf("Pruned %d dead proxy pool(s)", deleted),
	})
}
