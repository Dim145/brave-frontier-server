package cachetest

import "testing"

func TestNewLayerPath(t *testing.T) {
	for old, want := range map[string]string{
		"unites-2026-11-14d/lot-7-unites.json":          "units-2026-11-14d/batch-7-units.json",
		"unites-2026-11-13b/lot-2b-unites.json":         "units-2026-11-13b/batch-2b-units.json",
		"unites-2026-11-12/lot-1-unite-750257.json":     "units-2026-11-12/batch-1-unit-750257.json",
		"combats-origine-2026-11-12/lot-1-ia.json":      "fights-origin-2026-11-12/batch-1-ai.json",
		"raids-origine-2026-11-12/server/raids.json":    "raids-origin-2026-11-12/server/raids.json",
		"ia-origine-2026-11-13/table-2017/server":       "ai-origin-2026-11-13/table-2017/server",
		"obtention-2026-11-13/MANIFESTE.json":           "obtain-2026-11-13/MANIFEST.json",
		"raids-raredrops-2026-11-22/lot-raredrops.json": "raids-raredrops-2026-11-22/batch-raredrops.json",
		"langue-fr-2026-11-14b/client_texts.json":       "language-fr-2026-11-14b/client_texts.json",
		"external-2026-11-12/content/unit/img/a.png":    "external-2026-11-12/content/unit/img/a.png",
	} {
		if got := NewLayerPath(old); got != want {
			t.Errorf("NewLayerPath(%q) = %q, want %q", old, got, want)
		}
	}
}
