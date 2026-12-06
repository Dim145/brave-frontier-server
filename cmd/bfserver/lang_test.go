package main

import (
	"os"

	"bfserver/internal/webadmin"
)

// The tests of this package run with the default language of the admin, English.
// BF_TEST_ADMIN_LANG=fr renders the admin pages in French, so that the crawl (TestAdminCrawl)
// can dump the French pages to compare them with a reference (docs/web.md "Language of the admin").
func init() {
	if lang := os.Getenv("BF_TEST_ADMIN_LANG"); lang != "" {
		webadmin.DefaultLang = lang
	}
}
