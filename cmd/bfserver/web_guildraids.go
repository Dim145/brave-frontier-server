package main

// "Guild raids" module of the web admin (batch R10 of the guild raids, docs/guild-raids.md
// § 13): seasons, opponent, data reload.

import (
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/guildraids"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		return guildraids.Module(guildraids.Config{Engine: d.Engine, DB: d.DB, Log: d.Log})
	})
}
