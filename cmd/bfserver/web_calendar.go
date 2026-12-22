package main

// "Calendar" module of the web admin (batch W6, docs/web/missions.md): the unified
// calendar of the game and the "view the game at …" tool. Read-only.

import (
	"bfserver/internal/catalog"
	"bfserver/internal/themes"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/calendar"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := calendar.Config{Engine: d.Engine, Catalog: catalog.Current, Themes: themes.Current, Log: d.Log, Diag: newDiagnostics(d),
			Banners: func() map[int32]string { return catalog.ServerVortexSources().Banners }}
		if d.Content != nil {
			cfg.HasContent = d.Content.Has
		}
		return calendar.Module(cfg)
	})
}
