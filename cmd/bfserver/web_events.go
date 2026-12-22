package main

// "Events" and "Sign in" modules of the web admin (batch W8, docs/web/events.md):
// rotation of the featured events, Bazaar, login calendar (days, displayed window, icons),
// a player's slot, their tokens and their purchases. The content is written through the
// batch W3 overlay (overlayService, set by web_overlay.go, whose factory runs before these
// ones); a player's slot through admincore. Two menu entries, a single set of templates:
// the two factories share the modules built for the same engine.

import (
	"sync"

	"bfserver/internal/admincore"
	"bfserver/internal/cache"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/events"
)

// eventModules holds the two modules of the batch, built once per engine.
var eventModules struct {
	sync.Mutex
	engine     *web.Engine
	ev, login  webadmin.Module
	registered bool
}

func buildEventModules(d WebModuleDeps) (webadmin.Module, webadmin.Module) {
	eventModules.Lock()
	defer eventModules.Unlock()
	if eventModules.registered && eventModules.engine == d.Engine {
		return eventModules.ev, eventModules.login
	}
	s := overlayService.Load()
	if s == nil {
		cfg := d.Cfg
		s = overlay.New(overlay.Config{Root: forge.BalanceRoot(), MstRoot: resolveDir(cfg.BaseDir, cfg.MstRoot),
			ArchiveRoot: resolveDir(cfg.BaseDir, cfg.ArchiveRoot), DB: d.DB, Log: d.Log, Sessions: d.Sessions,
			Commit: forge.ServerCommit()})
	}
	mc := events.Config{Engine: d.Engine, Service: s, Core: admincore.New(admincore.Options{DB: d.DB, Log: d.Log}),
		Catalog: catalog.Current, Elgifs: elgifSkills, Log: d.Log,
		Diag: newDiagnostics(d), Banners: func() map[int32]string { return catalog.ServerVortexSources().Banners }}
	if d.Content != nil {
		mc.HasContent = d.Content.Has
	}
	eventModules.ev, eventModules.login = events.Modules(mc)
	eventModules.engine, eventModules.registered = d.Engine, true
	return eventModules.ev, eventModules.login
}

// elgifSkills returns the Elgif skills the game knows (extra_passive_skill_mst).
func elgifSkills() map[int32]bool {
	out := map[int32]bool{}
	if c := cache.Instance(); c != nil {
		for _, s := range c.InitializeResp().ExtraPassiveSkills {
			out[int32(s.ID)] = true
		}
	}
	return out
}

func init() {
	webModules = append(webModules,
		func(d WebModuleDeps) webadmin.Module { ev, _ := buildEventModules(d); return ev },
		func(d WebModuleDeps) webadmin.Module { _, login := buildEventModules(d); return login })
}
