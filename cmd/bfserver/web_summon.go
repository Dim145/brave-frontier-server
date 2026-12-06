package main

// "Gates" module of the web admin (batch W7, docs/web/gates.md): week rail, gates (pool,
// rates, visuals, texts, prices), creation, tiles, rotation, tickets, import and export of a
// gate. It writes through the overlay of batch W3 (overlayService, set by web_overlay.go,
// whose factory runs before this one).

import (
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/summon"
	"bfserver/internal/workshop"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		s := overlayService.Load()
		if s == nil {
			cfg := d.Cfg
			s = overlay.New(overlay.Config{Root: forge.BalanceRoot(), MstRoot: resolveDir(cfg.BaseDir, cfg.MstRoot),
				ArchiveRoot: resolveDir(cfg.BaseDir, cfg.ArchiveRoot), DB: d.DB, Log: d.Log, Sessions: d.Sessions,
				Commit: forge.ServerCommit()})
		}
		mc := summon.Config{Engine: d.Engine, Service: s, Catalog: catalog.Current, Log: d.Log,
			Published: func(rel string) bool { return workshop.PublishedFile(s.Root(), rel) }}
		if d.Content != nil {
			mc.HasContent = d.Content.Has
		}
		return summon.Module(mc)
	})
}
