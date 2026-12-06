package cachetest

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Layer returns the absolute path of a file or directory of a content layer or batch written by the
// data scripts (scripts/*.py), given by its path under data/game/couches/, as the layers built before
// 2026-12-06 name it ("unites-2026-11-14d/lot-7-unites.json"). The layers built since then are under
// data/game/layers/ with English names ("units-2026-11-14d/batch-7-units.json", see NewLayerPath).
// The new path is returned when it exists, the old one otherwise: existing layers are never renamed.
func Layer(oldRel string) string {
	root := Root()
	if p := filepath.Join(root, "data/game/layers", NewLayerPath(oldRel)); exists(p) {
		return p
	}
	return filepath.Join(root, "data/game/couches", oldRel)
}

// layerDirs maps the French prefix of a dated layer directory to its English one.
var layerDirs = []struct{ old, new string }{
	{"combats-origine-", "fights-origin-"}, {"raids-origine-", "raids-origin-"}, {"ia-origine-", "ai-origin-"},
	{"unites-", "units-"}, {"obtention-", "obtain-"}, {"langue-fr-", "language-fr-"}, {"tuiles-", "tiles-"},
}

// layerFiles maps the old names of the files and directories written by the scripts to the new ones.
var layerFiles = map[string]string{
	"lot-1-ia.json": "batch-1-ai.json", "lot-2-combats.json": "batch-2-fights.json",
	"lot-3-combats-a-verifier.json": "batch-3-fights-to-check.json", "lot-2-raids.json": "batch-2-raids.json",
	"retour-lot-1-ia.json": "rollback-batch-1-ai.json", "lot-1-portail.json": "batch-1-gate.json",
	"lot-2-bazar.json": "batch-2-bazaar.json", "lot-raredrops.json": "batch-raredrops.json",
	"IA-RAPPROCHEMENT.tsv": "AI-MATCHES.tsv", "IA-INCERTAINES.tsv": "AI-UNCERTAIN.tsv", "BUTINS.tsv": "DROPS.tsv",
	"MANIFESTE.json": "MANIFEST.json", "MANIFESTE.tsv": "MANIFEST.tsv", "RAPPORT.md": "REPORT.md",
	"attendu": "expected", "hors-lot": "outside-batch", "colonne_fr.tsv": "column_fr.tsv",
}

// lot-<n>-unites.json, lot-1-unite-<ids>.json (scripts/units_archive.py, units_sp.py).
var unitsBatch = regexp.MustCompile(`^lot-(\w+)-(unites|unite)(-[\d-]+)?\.json$`)

// NewLayerPath gives the path under data/game/layers/ that the scripts write since 2026-12-06 for a
// path under data/game/couches/ written before.
func NewLayerPath(oldRel string) string {
	parts := strings.Split(filepath.ToSlash(oldRel), "/")
	for _, d := range layerDirs {
		if strings.HasPrefix(parts[0], d.old) {
			parts[0] = d.new + strings.TrimPrefix(parts[0], d.old)
			break
		}
	}
	for i := 1; i < len(parts); i++ {
		if n, ok := layerFiles[parts[i]]; ok {
			parts[i] = n
		} else if m := unitsBatch.FindStringSubmatch(parts[i]); m != nil {
			kind := map[string]string{"unites": "units", "unite": "unit"}[m[2]]
			parts[i] = "batch-" + m[1] + "-" + kind + m[3] + ".json"
		}
	}
	return filepath.Join(parts...)
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
