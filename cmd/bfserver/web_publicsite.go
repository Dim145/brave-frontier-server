package main

// "Public site" page of the web admin (batch W12, docs/web/public-site.md): the site's state,
// what it shows, its caches, its settings gathered together, its free pages and a preview. It
// reads the site in service (webpublic.Current: nil when BF_WEB_PUBLIC disables it) and writes
// the settings through the "Page texts" service (internal/webadmin/news).

import (
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/publicsite"
	"bfserver/internal/webpublic"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := d.Cfg
		return publicsite.Module(publicsite.Config{Engine: d.Engine, DB: d.DB, Log: d.Log, Enabled: cfg.Web.Public, Lang: cfg.Web.Lang,
			BaseURL: cfg.WebBaseURL, TrustedProxies: cfg.Web.TrustedProxies, Site: webpublic.Current})
	})
}
