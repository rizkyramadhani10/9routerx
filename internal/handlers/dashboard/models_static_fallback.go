// 9RouterX — static model-list fallback for the dashboard's Import button.
//
// Every provider that answers no OpenAI-style GET /models used to dead-end the
// dashboard's "Import from /models" action: the handler answered 502/404 and
// the operator had no way to seed the picker with models the provider actually
// serves. CodeBuddy already had a hand-written escape hatch; this generalises
// it so a keyless or non-standard provider (Koma Free, NoTrack AI, OVH Kepler,
// DeepAI Free, a custom node behind a gateway that hides /models) is usable.
//
// The fallback never invents a model: it reads the same registry catalogue the
// chat router serves (providers.GetProviderModels) plus any customModels rows
// the operator already created for the connection. When both are empty the
// caller keeps its original error, so an unknown provider still reports the
// real failure instead of an empty success.
package dashboard

import (
	"net/http"
	"net/url"
	"strings"

	"9routerx/proxy/internal/handlerutil"
	"9routerx/proxy/internal/models"
	"9routerx/proxy/internal/providers"
)

// writeStaticModelFallback answers an Import request from the registry
// catalogue when the live fetch could not, carrying the reason it fell back.
//
// The status stays 200 on purpose: the caller asked "what can I import?", and
// answering 200 with the catalogue plus a warning is what lets the dashboard's
// picker populate. A provider with nothing to offer still gets the original
// error so the operator learns why.
func (h *DashboardHandler) writeStaticModelFallback(w http.ResponseWriter, conn *models.ProviderConnection, reason string) {
	if conn == nil {
		handlerutil.WriteJSONError(w, http.StatusBadGateway, reason)
		return
	}
	items := h.staticCatalogItems(conn)
	if len(items) == 0 {
		handlerutil.WriteJSONError(w, http.StatusBadGateway, reason)
		return
	}
	handlerutil.WriteJSON(w, http.StatusOK, map[string]any{
		"provider":     conn.Provider,
		"connectionId": conn.ID,
		"models":       items,
		"warning": "Live /models fetch failed (" + reason + ") — listing the built-in catalogue instead. " +
			"Import from here and the chat lane will use these ids.",
	})
}

// staticCatalogItems assembles the fallback list for one connection: the
// registry catalogue for its canonical provider, the custom models already
// registered under the connection's node id, and any enabledModels the
// operator pinned on the connection itself.
//
// Order is registry first, then pinned, then custom, and duplicates keep the
// first occurrence — the same precedence buildModelsList applies on the chat
// side, so Import offers exactly what a request can reach.
func (h *DashboardHandler) staticCatalogItems(conn *models.ProviderConnection) []map[string]any {
	seen := map[string]bool{}
	out := make([]map[string]any, 0, 32)

	add := func(id string) {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return
		}
		seen[id] = true
		out = append(out, map[string]any{"id": id, "name": id})
	}

	canonical := providers.ResolveAlias(conn.Provider)
	if canonical == "" {
		canonical = conn.Provider
	}
	for _, id := range providers.GetProviderModels(canonical) {
		add(id)
	}
	// The connection's own node id, so a custom node's registered models are
	// offered even when the node's provider id has no registry entry.
	if canonical != conn.Provider {
		for _, id := range providers.GetProviderModels(conn.Provider) {
			add(id)
		}
	}
	// A custom node is named after whatever the operator called it (mstrlfarm,
	// hnsec, …) while it points at a well-known upstream host. Neither the node
	// id nor the alias resolves to a catalogue, so the picker would stay empty
	// even though the registry knows that host's models. Resolve the host from
	// the connection's baseUrl and use that catalogue.
	if hostAlias := registryAliasForBaseURL(conn.Data); hostAlias != "" && hostAlias != canonical && hostAlias != conn.Provider {
		for _, id := range providers.GetProviderModels(hostAlias) {
			add(id)
		}
	}

	if conn.Data != "" {
		if pinned, ok := pinnedEnabledModelsFromData(conn.Data); ok {
			for _, id := range pinned {
				add(id)
			}
		}
	}

	if h.Repo != nil {
		if all, err := h.Repo.GetCustomModels(); err == nil {
			for _, cm := range all {
				if cm == nil {
					continue
				}
				// A customModels row is keyed by provider alias; accept either
				// spelling so a node registered under its own id still finds
				// the models the operator added for it.
				if cm.ProviderAlias != conn.Provider && cm.ProviderAlias != canonical {
					continue
				}
				add(cm.ID)
			}
		}
	}
	return out
}

// pinnedEnabledModelsFromData reads providerSpecificData.enabledModels (or the
// legacy top-level field) out of a stored connection payload.
//
// The payload is the opaque JSON string the DB keeps, so it is decoded with the
// same helper the update handler uses — one decoder means the two paths cannot
// disagree about what a connection contains.
func pinnedEnabledModelsFromData(data string) ([]string, bool) {
	fields, _ := decodeConnectionData(data)
	if fields == nil {
		return nil, false
	}
	if list, ok := toStringSlice(fields["enabledModels"]); ok {
		return list, true
	}
	if psd, ok := fields["providerSpecificData"].(map[string]any); ok {
		if list, ok := toStringSlice(psd["enabledModels"]); ok {
			return list, true
		}
	}
	return nil, false
}

// registryAliasForBaseURL maps a connection's stored baseUrl host onto the
// registry alias whose catalogue describes that upstream. Custom nodes are
// created with an operator-chosen name and a baseUrl, so nothing else ties
// "mstrlfarm" to "mistral" — the host does.
//
// The match is host-suffix based on purpose: an upstream is often reached
// through a regional or gateway subdomain (api.mistral.ai vs
// mistral.ai), and a bare equality test would miss every one of those.
// Longest suffix wins so "api.mistral.ai" cannot be claimed by a shorter,
// unrelated entry.
func registryAliasForBaseURL(data string) string {
	if data == "" {
		return ""
	}
	fields, _ := decodeConnectionData(data)
	if fields == nil {
		return ""
	}
	raw := ""
	if psd, ok := fields["providerSpecificData"].(map[string]any); ok {
		if s, ok := psd["baseUrl"].(string); ok {
			raw = s
		}
	}
	if raw == "" {
		if s, ok := fields["baseUrl"].(string); ok {
			raw = s
		}
	}
	host := baseURLHost(raw)
	if host == "" {
		return ""
	}
	best := ""
	bestLen := 0
	for alias, cfg := range providers.KnownProviders {
		if cfg.BaseURL == "" {
			continue
		}
		h := baseURLHost(cfg.BaseURL)
		if h == "" {
			continue
		}
		if host != h && !strings.HasSuffix(host, "."+h) {
			continue
		}
		if len(h) > bestLen {
			best, bestLen = alias, len(h)
		}
	}
	return best
}

// baseURLHost returns the lower-cased host of a URL, tolerating a value with
// no scheme (an operator typing "api.mistral.ai/v1" into the node form).
func baseURLHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// toStringSlice accepts the two shapes an enabledModels field arrives in:
// []any (from encoding/json into map[string]any) and []string (from a caller
// that decoded into a typed struct first).
func toStringSlice(v any) ([]string, bool) {
	switch list := v.(type) {
	case []string:
		return list, true
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out, len(out) > 0
	}
	return nil, false
}
