// 9RouterX — ported & modified by https://github.com/yanstd888/ — https://t.me/aiclub_id
package providers

import "testing"

// TestFreeRegimeForUnknownModelDoesNotBorrowProviderRegime pins the rule that a
// model id the catalogue does not list for a provider must NOT inherit that
// provider's tier regime.
//
// Live case this came from: a request for kiro/auto — "auto" is a router mode
// some vendors understand, not a catalogued kiro model — answered 403, and
// because kiro's catalogued regime is recurring-monthly the resolver handed the
// tracker "recurring-monthly" anyway. The tracker then parked all four kiro
// connections until the 1st of the next month over a single mistyped model id.
func TestFreeRegimeForUnknownModelDoesNotBorrowProviderRegime(t *testing.T) {
	unknown := []string{"auto", "free", "efficient", "no-such-model-xyz"}
	for _, model := range unknown {
		regime, ok := FreeRegimeFor("kiro", model)
		if ok {
			t.Errorf("FreeRegimeFor(kiro, %q) = (%q, true); want no regime for an unlisted model", model, regime)
		}
		if regime != "" {
			t.Errorf("FreeRegimeFor(kiro, %q) returned regime %q with ok=false; want empty", model, regime)
		}
	}
}

// TestFreeRegimeForListedModelStillResolves is the control: a catalogued model
// must keep reporting its documented regime.
func TestFreeRegimeForListedModelStillResolves(t *testing.T) {
	regime, ok := FreeRegimeFor("kiro", "claude-sonnet-4.5")
	if !ok {
		t.Fatal("FreeRegimeFor(kiro, claude-sonnet-4.5) = not found; want the catalogued regime")
	}
	if regime == "" {
		t.Fatal("catalogued model resolved to an empty regime")
	}
}

// TestFreeRegimeForProviderOnlyStillResolves keeps the provider-level lookup
// (modelID == "") working — the health endpoint and the fallback ordering pass
// no model and rely on the provider's regime.
func TestFreeRegimeForProviderOnlyStillResolves(t *testing.T) {
	regime, ok := FreeRegimeFor("kiro", "")
	if !ok {
		t.Fatal("FreeRegimeFor(kiro, \"\") = not found; want the provider regime")
	}
	if regime == "" {
		t.Fatal("provider-only lookup resolved to an empty regime")
	}
}
