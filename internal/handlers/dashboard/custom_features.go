// 9RouterX Custom Features Suite
package dashboard

import (
	"context"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"9routerx/proxy/internal/handlerutil"
)

type customHarvesterState struct {
	sync.Mutex
	Running   bool               `json:"running"`
	Target    int                `json:"target"`
	LoopMins  int                `json:"loopMins"`
	LastRunAt string             `json:"lastRunAt"`
	Status    string             `json:"status"`
	Logs      []string           `json:"logs"`
	cancelFn  context.CancelFunc `json:"-"`
}

var harvesterState = &customHarvesterState{
	Target: 5,
	Status: "Idle",
	Logs:   []string{"Ready to harvest proxies."},
}

func (s *customHarvesterState) appendLogLocked(msg string) {
	s.Logs = append(s.Logs, msg)
	if len(s.Logs) > 100 {
		s.Logs = s.Logs[len(s.Logs)-100:]
	}
}

func (s *customHarvesterState) appendLog(msg string) {
	s.Lock()
	defer s.Unlock()
	s.appendLogLocked(msg)
}

// HandleCustomFeaturesStatus handles GET /api/custom-features/status
func (h *DashboardHandler) HandleCustomFeaturesStatus(w http.ResponseWriter, r *http.Request) {
	var activeProxies, totalProxies int
	if h.Repo != nil && h.Repo.RawDB() != nil {
		db := h.Repo.RawDB()
		_ = db.QueryRow("SELECT COUNT(*) FROM proxyPools WHERE isActive = 1").Scan(&activeProxies)
		_ = db.QueryRow("SELECT COUNT(*) FROM proxyPools").Scan(&totalProxies)
	}

	ocBridge := os.Getenv("OC_REMOTE_BRIDGE")
	if ocBridge == "" {
		ocBridge = "http://100.94.152.29:20129"
	}

	harvesterState.Lock()
	logsCopy := make([]string, len(harvesterState.Logs))
	copy(logsCopy, harvesterState.Logs)
	resp := map[string]any{
		"activeProxies": activeProxies,
		"totalProxies":  totalProxies,
		"ocBridgeUrl":   ocBridge,
		"harvester": map[string]any{
			"running":   harvesterState.Running,
			"target":    harvesterState.Target,
			"loopMins":  harvesterState.LoopMins,
			"lastRunAt": harvesterState.LastRunAt,
			"status":    harvesterState.Status,
			"logs":      logsCopy,
		},
	}
	harvesterState.Unlock()

	handlerutil.WriteJSON(w, http.StatusOK, resp)
}

// HandleCustomFeaturesHarvest handles POST /api/custom-features/harvest
func (h *DashboardHandler) HandleCustomFeaturesHarvest(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Action string `json:"action"`
		Target int    `json:"target"`
		Loop   int    `json:"loop"`
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 64*1024))
	if err == nil && len(bodyBytes) > 0 {
		_ = json.Unmarshal(bodyBytes, &payload)
	}

	harvesterState.Lock()
	if strings.EqualFold(strings.TrimSpace(payload.Action), "stop") {
		if harvesterState.cancelFn != nil {
			harvesterState.cancelFn()
			harvesterState.cancelFn = nil
		}
		harvesterState.Running = false
		harvesterState.LoopMins = 0
		harvesterState.Status = "Stopped by user"
		harvesterState.appendLogLocked("[HARVESTER] Stopped by user.")
		harvesterState.Unlock()
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Harvester stopped"})
		return
	}

	if harvesterState.Running {
		harvesterState.Unlock()
		handlerutil.WriteJSONError(w, http.StatusConflict, "Harvester is already running")
		return
	}

	target := payload.Target
	if target <= 0 {
		target = 5
	}
	if target > 100 {
		target = 100
	}
	loopMins := payload.Loop
	if loopMins < 0 {
		loopMins = 0
	}

	ctx, cancel := context.WithCancel(context.Background())
	harvesterState.cancelFn = cancel
	harvesterState.Running = true
	harvesterState.Target = target
	harvesterState.LoopMins = loopMins
	harvesterState.Status = fmt.Sprintf("Harvesting (Target: %d)...", target)
	harvesterState.LastRunAt = time.Now().UTC().Format(time.RFC3339)
	harvesterState.appendLogLocked(fmt.Sprintf("[HARVESTER] Starting native Go harvest (Target: %d live proxies)...", target))
	harvesterState.Unlock()

	go h.runCustomHarvesterWorker(ctx, target, loopMins)

	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("Harvester started with target %d", target),
	})
}

func (h *DashboardHandler) runCustomHarvesterWorker(ctx context.Context, target, loopMins int) {
	defer func() {
		harvesterState.Lock()
		harvesterState.Running = false
		if harvesterState.cancelFn != nil {
			harvesterState.cancelFn = nil
		}
		if ctx.Err() == nil && !strings.HasPrefix(harvesterState.Status, "Stopped") {
			harvesterState.Status = "Idle"
		}
		harvesterState.Unlock()
	}()

	h.runCustomHarvestCycle(ctx, target)
	if loopMins <= 0 || ctx.Err() != nil {
		return
	}

	ticker := time.NewTicker(time.Duration(loopMins) * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if pruned := h.pruneDeadUnboundPools(); pruned > 0 {
				harvesterState.appendLog(fmt.Sprintf("[PRUNER] Auto-pruned %d dead proxy pool(s).", pruned))
			}
			h.runCustomHarvestCycle(ctx, target)
		}
	}
}

func (h *DashboardHandler) runCustomHarvestCycle(ctx context.Context, target int) {
	if h.Repo == nil {
		harvesterState.appendLog("[ERROR] Repository not initialized")
		return
	}
	harvesterState.appendLog("[HARVESTER] Fetching fresh proxy candidate feeds...")
	existing := make(map[string]bool)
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

	candidates := fetchAutoHarvestCandidates(ctx, target)
	if ctx.Err() != nil {
		return
	}

	var unadded []proxyCandidate
	for _, c := range candidates {
		if !existing[c.URL()] && !existing["https://"+c.HostPort] {
			unadded = append(unadded, c)
		}
	}
	harvesterState.appendLog(fmt.Sprintf("[HARVESTER] Scanning %d candidates (%d fetched across %d feeds)...", len(unadded), len(candidates), len(autoHarvestFeeds)))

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
				if n%50 == 0 {
					harvesterState.Lock()
					harvesterState.Status = fmt.Sprintf("Scanning %d/%d (%d/%d live)...", n, len(unadded), foundCount.Load(), target)
					harvesterState.Unlock()
				}
				if !tcpPrecheck(ctx, c.HostPort) {
					continue
				}
				if ctx.Err() != nil || int(foundCount.Load()) >= target {
					return
				}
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
					aiTag := ""
					if aiReady {
						aiTag = " ★AI-OK"
					}
					harvesterState.appendLog(fmt.Sprintf("[LIVE %d/%d] %s [%s%s] (%dms, egress=%s)", len(addedItems), target, c.URL(), country, aiTag, latencyMs, egressIP))
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()

	saved := 0
	if len(addedItems) > 0 {
		saved = h.saveHarvestedIndividualPools(addedItems)
	}

	msg := fmt.Sprintf("[HARVESTER] Cycle finished: added %d individual live proxy pool(s) (tested %d).", saved, testedCount.Load())
	harvesterState.Lock()
	harvesterState.Status = fmt.Sprintf("Done (%d added)", saved)
	harvesterState.appendLogLocked(msg)
	harvesterState.Unlock()
}

// HandleCustomFeaturesPrune handles POST /api/custom-features/prune
func (h *DashboardHandler) HandleCustomFeaturesPrune(w http.ResponseWriter, r *http.Request) {
	if h.Repo == nil {
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, "repository not initialized")
		return
	}
	harvesterState.appendLog("[PRUNER] Re-testing harvested pools & pruning dead proxies...")

	pools, err := h.Repo.ListProxyPools()
	if err != nil {
		harvesterState.appendLog(fmt.Sprintf("[PRUNER ERROR] %v", err))
		handlerutil.WriteJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	boundCounts := h.countProxyPoolBindings()

	primaryURL := h.PrimaryProbeURL
	if primaryURL == "" {
		primaryURL = DefaultPrimaryProbeURL
	}
	secondaryURL := h.SecondaryProbeURL
	if secondaryURL == "" {
		secondaryURL = DefaultSecondaryProbeURL
	}

	var deleted atomic.Int64
	var wg sync.WaitGroup
	sem := make(chan struct{}, 24)

	for _, p := range pools {
		id, _ := p["id"].(string)
		if id == "" || boundCounts[id] > 0 {
			continue
		}
		name, _ := p["name"].(string)
		isActive, _ := p["isActive"].(bool)
		testStatus, _ := p["testStatus"].(string)
		proxyURL, _ := p["proxyUrl"].(string)

		if !isActive || testStatus == "error" || testStatus == "failed" {
			if err := h.Repo.DeleteProxyPool(id); err == nil {
				deleted.Add(1)
			}
			continue
		}
		if strings.HasPrefix(name, "Harvested ") && proxyURL != "" {
			wg.Add(1)
			go func(poolID, pURL string) {
				defer wg.Done()
				sem <- struct{}{}
				_, _, latencyMs, ok := probeProxyDual(r.Context(), pURL, primaryURL, secondaryURL)
				<-sem
				if !ok || latencyMs > autoHarvestMaxLatencyMs {
					if err := h.Repo.DeleteProxyPool(poolID); err == nil {
						deleted.Add(1)
					}
				} else {
					_ = h.Repo.SetProxyPoolStatus(poolID, "ok", latencyMs)
				}
			}(id, proxyURL)
		}
	}
	wg.Wait()

	cnt := int(deleted.Load())
	msg := fmt.Sprintf("[PRUNER] Pruned %d dead/slow proxy pool(s).", cnt)
	harvesterState.appendLog(msg)
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "deletedCount": cnt, "message": msg})
}

// HandleCustomFeaturesOpenCodePing handles GET /api/custom-features/opencode-ping
func (h *DashboardHandler) HandleCustomFeaturesOpenCodePing(w http.ResponseWriter, r *http.Request) {
	ocBridge := os.Getenv("OC_REMOTE_BRIDGE")
	if ocBridge == "" {
		ocBridge = "http://100.94.152.29:20129"
	}

	start := time.Now()
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(ocBridge + "/v1/models")
	latency := time.Since(start).Milliseconds()

	if err != nil {
		handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
			"online":  false,
			"url":     ocBridge,
			"error":   err.Error(),
			"latency": latency,
		})
		return
	}
	defer resp.Body.Close()

	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"online":  resp.StatusCode < 500,
		"url":     ocBridge,
		"status":  resp.StatusCode,
		"latency": latency,
	})
}
