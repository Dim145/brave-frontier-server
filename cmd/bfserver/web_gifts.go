package main

// "Gifts and bonuses" module of the web admin (batch W10, docs/web/gifts.md): bulk gift
// campaigns (admincore), their templates, and the server settings (tuning.json, capture.json,
// starter.json, boss_drops.json) written through the overlay of batch W3 (overlayService, set
// by web_overlay.go and read on each request).
//
// The campaign scheduler starts here, with the web admin: it runs in the game server process,
// resumes at startup the campaigns a shutdown interrupted, launches the scheduled campaigns
// whose time has come (every 30 seconds) and stops with the server. With no campaign, it does
// only one read.

import (
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/gifts"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		core := admincore.New(admincore.Options{DB: d.DB, Log: d.Log})
		cfg := gifts.Config{Engine: d.Engine, Core: core, Overlay: overlayService.Load, Catalog: catalog.Current, Log: d.Log, Diag: newDiagnostics(d)}
		if d.Content != nil {
			cfg.HasContent = d.Content.Has
		}
		if d.Ctx != nil {
			sched := admincore.NewScheduler(core, admincore.SchedulerInterval)
			go sched.Run(d.Ctx)
			cfg.Kick = sched.Kick
			giftsKick.Store(&cfg.Kick) // the MCP server (web_mcp.go) wakes the same scheduler
		}
		return gifts.Module(cfg)
	})
}
