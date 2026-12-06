package main

// "Challenges" and "Operations" modules of the web admin (batch W13, docs/web/challenges.md).
// "Challenges": the raids (open rooms, raid state of a player, worlds and missions by
// class; close an abandoned room, fix the class or the dawn), the Frontier Gate (progress,
// reset), the Frontier Hunter (cycle, rankings, claims; rank rewards through the overlay),
// the Colosseum, the Arena and the daily tasks, read-only. "Operations": the summary of the
// process metrics and the game files requested and missing (content.Store.Misses).
//
// They read the game and fix rows through admincore (game write lock, audit in the
// transaction); no game response changes. "Challenges" replaces the "coming soon" page of
// batch W1; "Operations" is one more entry of the "System" menu.
//
// The two modules share one set of templates: they are built once per engine.

import (
	"sync"

	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/metrics"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/challenges"
	"bfserver/internal/workshop"
)

// challengeModules holds the modules of the batch, built once per engine.
var challengeModules struct {
	sync.Mutex
	engine     *web.Engine
	ch, ops    webadmin.Module
	registered bool
}

func buildChallengeModules(d WebModuleDeps) (webadmin.Module, webadmin.Module) {
	challengeModules.Lock()
	defer challengeModules.Unlock()
	if challengeModules.registered && challengeModules.engine == d.Engine {
		return challengeModules.ch, challengeModules.ops
	}
	cfg := challenges.Config{Engine: d.Engine, Core: admincore.New(admincore.Options{DB: d.DB, Log: d.Log}),
		Overlay: overlayService.Load, Catalog: catalog.Current, Metrics: metrics.Default.Write, Log: d.Log}
	// Batch AT8b: the "Raids: content" page rejects workshop quests (the shared workshop, set
	// by web_workshop.go; read on first use).
	cfg.Workshop = func() *workshop.Service {
		if get := workshopShared.Load(); get != nil {
			return (*get)()
		}
		return nil
	}
	if d.Content != nil {
		cfg.Misses = d.Content.Misses
	}
	challengeModules.ch, challengeModules.ops = challenges.Modules(cfg)
	challengeModules.engine, challengeModules.registered = d.Engine, true
	return challengeModules.ch, challengeModules.ops
}

func init() {
	webModules = append(webModules,
		func(d WebModuleDeps) webadmin.Module { ch, _ := buildChallengeModules(d); return ch },
		func(d WebModuleDeps) webadmin.Module { _, ops := buildChallengeModules(d); return ops })
}
