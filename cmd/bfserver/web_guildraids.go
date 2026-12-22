package main

// "Guild raids" module of the web admin (batch R10 of the guild raids, docs/guild-raids.md
// § 13): seasons, opponent, data reload.

import (
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/guildraids"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := guildraids.Config{Engine: d.Engine, DB: d.DB, Log: d.Log, Diag: newDiagnostics(d)}
		if d.Content != nil {
			cfg.HasContent = d.Content.Has
		}
		return guildraids.Module(cfg)
	})
}
