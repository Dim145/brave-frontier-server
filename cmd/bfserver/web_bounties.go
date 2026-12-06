package main

// "Bounties" module of the web admin (docs/web/public-site.md): the list of what the server
// is missing, which the public site shows under /bounty when the page is active (switch on
// "Public site"). The bounties are in the database (internal/bounty); the module writes,
// imports and exports them, and notifies the site in service (webpublic.Current: nil when
// BF_WEB_PUBLIC disables it) after each write. It also declares their section of the full
// import and export, with the overlay.

import (
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/bounties"
	"bfserver/internal/webpublic"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := d.Cfg
		return bounties.Module(bounties.Config{Engine: d.Engine, DB: d.DB, Log: d.Log, Enabled: cfg.Web.Public, Lang: cfg.Web.Lang,
			BaseURL: cfg.WebBaseURL, Site: webpublic.Current, Overlay: overlayService.Load})
	})
}
