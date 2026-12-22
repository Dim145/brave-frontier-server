package main

// "Shop" module of the web admin (batch B2, docs/web/shop.md § 11): the offers, their
// categories, the statistics, the purchase log (CSV export, refund) and the prices of native
// expansions (define_mst, through the overlay of batch W3: overlayService, set by
// web_overlay.go and read on each request). The shop service comes from shop.go
// (shopService): the same one as for the player's page (batch B3).

import (
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/webadmin"
	shopadmin "bfserver/internal/webadmin/shop"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := shopadmin.Config{Engine: d.Engine, Shop: shopService(d.DB, d.Log),
			Core: admincore.New(admincore.Options{DB: d.DB, Log: d.Log}), Overlay: overlayService.Load,
			Catalog: catalog.Current, Diag: newDiagnostics(d), Log: d.Log}
		if d.Content != nil {
			cfg.HasContent = d.Content.Has
		}
		return shopadmin.Module(cfg)
	})
}
