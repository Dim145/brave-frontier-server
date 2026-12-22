package challenges

import (
	"bfserver/internal/metrics"
	"bfserver/internal/webadmin"
)

// The format functions in the default language of the tests (lang_test.go), under the names
// the assertions of ops_test.go use.

func summarize(samples []metrics.Series) metricsView {
	return summarizeIn(webadmin.DefaultLang, samples)
}

func seconds(v float64) string { return secondsText(webadmin.DefaultLang, v) }

func megabytes(v float64) string { return megabytesText(webadmin.DefaultLang, v) }

func missServed(p string) string { return missServedLabel(missServedCode(p)).In(webadmin.DefaultLang) }
