package main

// "Players" module of the web admin (batch W4, docs/web/players.md): list and search, tabbed
// player sheet, audited changes (currencies, counters, level and EXP, energy, name, items and
// inventories, gifts, username account, end of session), bf-player/1 export and deletion
// (owner). It replaces the "coming soon" page of batch W1.

import (
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/players"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := players.Config{Engine: d.Engine, Service: admincore.New(admincore.Options{DB: d.DB, Log: d.Log}),
			Catalog: catalog.Current, Log: d.Log}
		cfg.Shop = shopService(d.DB, d.Log) // "Shop" tab (batch B2, shop.go)
		cfg.Diag = newDiagnostics(d)        // "What is happening?" (web_diag.go)
		if d.Content != nil {
			cfg.HasContent = d.Content.Has
		}
		return players.Module(cfg)
	})
}
