// 9RouterX Custom Features Suite
package dashboard

import (
	"bufio"
	stdjson "encoding/json"
	json "encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"9routerx/proxy/internal/handlerutil"
)

type customHarvesterState struct {
	sync.Mutex
	Running   bool      `json:"running"`
	Target    int       `json:"target"`
	LoopMins  int       `json:"loopMins"`
	LastRunAt string    `json:"lastRunAt"`
	Status    string    `json:"status"`
	Logs      []string  `json:"logs"`
	cmd       *exec.Cmd `json:"-"`
}

var harvesterState = &customHarvesterState{
	Target: 5,
	Status: "Idle",
	Logs:   []string{"Ready to harvest proxies."},
}

func (s *customHarvesterState) appendLog(msg string) {
	s.Lock()
	defer s.Unlock()
	s.Logs = append(s.Logs, msg)
	if len(s.Logs) > 100 {
		s.Logs = s.Logs[len(s.Logs)-100:]
	}
}

// HandleCustomFeaturesStatus handles GET /api/custom-features/status
func (h *DashboardHandler) HandleCustomFeaturesStatus(w http.ResponseWriter, r *http.Request) {
	db := h.Repo.RawDB()

	var activeProxies int
	_ = db.QueryRow("SELECT COUNT(*) FROM proxyPools WHERE isActive = 1").Scan(&activeProxies)

	var totalProxies int
	_ = db.QueryRow("SELECT COUNT(*) FROM proxyPools").Scan(&totalProxies)

	ocBridge := os.Getenv("OC_REMOTE_BRIDGE")
	if ocBridge == "" {
		ocBridge = "http://100.94.152.29:20129"
	}

	harvesterState.Lock()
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
			"logs":      harvesterState.Logs,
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

	bodyBytes, err := io.ReadAll(r.Body)
	if err == nil && len(bodyBytes) > 0 {
		_ = json.Unmarshal(bodyBytes, &payload)
	}

	harvesterState.Lock()
	if payload.Action == "stop" {
		if harvesterState.Running && harvesterState.cmd != nil && harvesterState.cmd.Process != nil {
			_ = harvesterState.cmd.Process.Kill()
		}
		harvesterState.Running = false
		harvesterState.Status = "Stopped by user"
		harvesterState.appendLog("[HARVESTER] Stopped by user.")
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
	if target > 50 {
		target = 50
	}

	harvesterState.Running = true
	harvesterState.Target = target
	harvesterState.LoopMins = payload.Loop
	harvesterState.Status = fmt.Sprintf("Harvesting (Target: %d)...", target)
	harvesterState.LastRunAt = time.Now().UTC().Format(time.RFC3339)
	harvesterState.appendLog(fmt.Sprintf("[HARVESTER] Starting harvest (Target: %d live proxies)...", target))
	harvesterState.Unlock()

	// Locate auto_proxy_harvester.py in D:/9routerx or current dir
	scriptPath := `D:\9routerx\auto_proxy_harvester.py`
	if _, err := os.Stat(scriptPath); err != nil {
		scriptPath = filepath.Join(".", "auto_proxy_harvester.py")
	}

	args := []string{scriptPath, fmt.Sprintf("--target=%d", target)}
	if payload.Loop > 0 {
		args = append(args, fmt.Sprintf("--loop=%d", payload.Loop))
	}

	cmd := exec.Command("python", args...)
	harvesterState.Lock()
	harvesterState.cmd = cmd
	harvesterState.Unlock()

	go func() {
		defer func() {
			harvesterState.Lock()
			harvesterState.Running = false
			harvesterState.Status = "Finished"
			harvesterState.cmd = nil
			harvesterState.Unlock()
		}()

		stdout, err := cmd.StdoutPipe()
		if err != nil {
			harvesterState.appendLog(fmt.Sprintf("[ERROR] Stdout pipe failed: %v", err))
			return
		}
		cmd.Stderr = cmd.Stdout

		if err := cmd.Start(); err != nil {
			harvesterState.appendLog(fmt.Sprintf("[ERROR] Failed to start python harvester: %v", err))
			return
		}

		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line != "" {
				harvesterState.appendLog(line)
			}
		}
		_ = cmd.Wait()
		harvesterState.appendLog("[HARVESTER] Cycle finished successfully.")
	}()

	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"message": fmt.Sprintf("Harvester started with target %d", target),
	})
}

// HandleCustomFeaturesPrune handles POST /api/custom-features/prune
func (h *DashboardHandler) HandleCustomFeaturesPrune(w http.ResponseWriter, r *http.Request) {
	scriptPath := `D:\9routerx\auto_proxy_harvester.py`
	harvesterState.appendLog("[PRUNER] Running dead proxy pruning...")

	go func() {
		cmd := exec.Command("python", scriptPath, "--prune")
		out, err := cmd.CombinedOutput()
		if err != nil {
			harvesterState.appendLog(fmt.Sprintf("[PRUNER ERROR] %v", err))
		} else {
			lines := strings.Split(string(out), "\n")
			for _, l := range lines {
				if t := strings.TrimSpace(l); t != "" {
					harvesterState.appendLog(t)
				}
			}
		}
	}()

	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Pruning started"})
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

// Unused import suppress for stdjson
var _ = stdjson.Marshal
