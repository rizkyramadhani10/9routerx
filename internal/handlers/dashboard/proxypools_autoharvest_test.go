package dashboard

import (
	"context"
	json "encoding/json/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"9routerx/proxy/internal/db"
)

func TestAutoHarvestStatusAndStop(t *testing.T) {
	h := NewDashboardHandler(nil)

	req := httptest.NewRequest(http.MethodGet, "/api/proxy-pools/auto-harvest", nil)
	rec := httptest.NewRecorder()
	h.HandleAutoHarvestStatus(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET auto-harvest status = %d, want 200", rec.Code)
	}
	var status map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("unmarshal status: %v", err)
	}
	if _, ok := status["running"]; !ok {
		t.Fatalf("missing running field in status: %v", status)
	}

	stopReq := httptest.NewRequest(http.MethodPost, "/api/proxy-pools/auto-harvest", strings.NewReader(`{"action":"stop"}`))
	stopRec := httptest.NewRecorder()
	h.HandleAutoHarvestAction(stopRec, stopReq)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("POST auto-harvest stop = %d, want 200", stopRec.Code)
	}
	if err := json.Unmarshal(stopRec.Body.Bytes(), &status); err != nil {
		t.Fatalf("unmarshal stop status: %v", err)
	}
	if running, _ := status["running"].(bool); running {
		t.Fatalf("expected running=false after stop")
	}
}

func TestTCPPrecheckAndPruneDead(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if !tcpPrecheck(ctx, ln.Addr().String()) {
		t.Fatalf("tcpPrecheck failed on live local listener %s", ln.Addr().String())
	}

	repo, cleanup := setupTestDB(t)
	defer cleanup()
	if _, err := repo.RawDB().Exec(`CREATE TABLE IF NOT EXISTS proxyPools (
		id TEXT PRIMARY KEY,
		isActive INTEGER DEFAULT 1,
		testStatus TEXT,
		data TEXT NOT NULL,
		createdAt TEXT NOT NULL,
		updatedAt TEXT NOT NULL
	);`); err != nil {
		t.Fatalf("create proxyPools: %v", err)
	}

	if _, err := repo.InsertProxyPool(db.ProxyPoolData{Name: "active-pool", Type: "http"}, true); err != nil {
		t.Fatalf("InsertProxyPool active: %v", err)
	}
	if _, err := repo.InsertProxyPool(db.ProxyPoolData{Name: "dead-pool", Type: "http"}, false); err != nil {
		t.Fatalf("InsertProxyPool dead: %v", err)
	}

	h := NewDashboardHandler(repo)
	req := httptest.NewRequest(http.MethodDelete, "/api/proxy-pools/prune-dead", nil)
	rec := httptest.NewRecorder()
	h.HandlePruneDeadProxyPools(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("prune-dead status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var res map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal prune-dead: %v", err)
	}
	if cnt, _ := res["deletedCount"].(float64); cnt != 1 {
		t.Fatalf("deletedCount = %v, want 1", res["deletedCount"])
	}
}

func TestCustomFeaturesHarvestStartStopNoDeadlock(t *testing.T) {
	h := NewDashboardHandler(nil)

	startReq := httptest.NewRequest(http.MethodPost, "/api/custom-features/harvest", strings.NewReader(`{"action":"start","target":3,"loop":0}`))
	startRec := httptest.NewRecorder()
	h.HandleCustomFeaturesHarvest(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start status = %d, want 200: %s", startRec.Code, startRec.Body.String())
	}

	stopReq := httptest.NewRequest(http.MethodPost, "/api/custom-features/harvest", strings.NewReader(`{"action":"stop"}`))
	stopRec := httptest.NewRecorder()
	h.HandleCustomFeaturesHarvest(stopRec, stopReq)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("stop status = %d, want 200: %s", stopRec.Code, stopRec.Body.String())
	}

	stReq := httptest.NewRequest(http.MethodGet, "/api/custom-features/status", nil)
	stRec := httptest.NewRecorder()
	h.HandleCustomFeaturesStatus(stRec, stReq)
	if stRec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", stRec.Code)
	}
}

func TestProviderCatalogHasModelsEndpoint(t *testing.T) {
	h := NewDashboardHandler(nil)
	req := httptest.NewRequest(http.MethodGet, "/api/providers/catalog", nil)
	rec := httptest.NewRecorder()
	h.HandleGetProviderCatalog(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("catalog status = %d, want 200", rec.Code)
	}
	var body struct {
		Sections []struct {
			Providers []struct {
				ID                string `json:"id"`
				HasModelsEndpoint bool   `json:"hasModelsEndpoint"`
			} `json:"providers"`
		} `json:"sections"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal catalog: %v", err)
	}
	want := map[string]bool{
		"kilo-free":      true,
		"dothoosh":       true,
		"ccode":          true,
		"sensenova-intl": true,
	}
	seen := map[string]bool{}
	for _, s := range body.Sections {
		for _, p := range s.Providers {
			if want[p.ID] {
				seen[p.ID] = p.HasModelsEndpoint
			}
		}
	}
	for id := range want {
		if !seen[id] {
			t.Errorf("provider %q expected hasModelsEndpoint=true in catalog", id)
		}
	}
}
