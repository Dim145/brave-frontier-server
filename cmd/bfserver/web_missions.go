package main

// "Missions and Vortex" module of the web admin (batch W6, docs/web/missions.md): the editor of
// server/rules.json (windows, conditions, squad rules; hot-reloaded by the game), the mission
// tree with the current state, the Vortex matrix. It writes through the overlay of batch W3
// (overlayService, set by web_overlay.go).

import (
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/missions"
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
		// Batch AT7b: the wave editor composes the battle of a workshop mission in its draft (the
		// shared workshop, set by web_workshop.go; read on first use).
		shared := func() *workshop.Service {
			if get := workshopShared.Load(); get != nil {
				return (*get)()
			}
			return nil
		}
		mc := missions.Config{Engine: d.Engine, Service: s, Catalog: catalog.Current, Log: d.Log, Workshop: shared, Diag: newDiagnostics(d)}
		if d.Content != nil {
			mc.HasContent = d.Content.Has
		}
		return missions.Module(mc)
	})
}
