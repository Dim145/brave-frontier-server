package main

import (
	"bfserver/internal/content"
	"bfserver/internal/metrics"
)

// registerContentMetrics exports the missing game files (inventory of content.Store, record
// X24), watched by the rule BFMissingFilesRising (docker/monitoring/prometheus/alerts.yml,
// docs/operations.md § 3).
func registerContentMetrics(cs *content.Store) {
	metrics.RegisterGauge("bf_content_missing_paths",
		"Game files: paths requested and not found, still missing (the admin's list of missing files).",
		func() float64 { n, _ := cs.MissStats(); return float64(n) })
	metrics.RegisterGauge("bf_content_missing_requests_total",
		"Game files: requests for a missing file since startup.",
		func() float64 { _, n := cs.MissStats(); return float64(n) })
}
