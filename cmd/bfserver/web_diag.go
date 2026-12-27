package main

// The diagnostics (internal/diag, docs/web/diagnostics.md), as the MCP server and the modules
// of the web admin call them.

import (
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/diag"
)

// processStarted is when this server started: what is written later waits for a restart.
var processStarted = time.Now().Unix()

// newDiagnostics returns the diagnostics of the server in service. Cheap: a module may build
// its own from its WebModuleDeps.
func newDiagnostics(d WebModuleDeps) *diag.Service {
	cfg := diag.Config{DB: d.DB, Core: admincore.New(admincore.Options{DB: d.DB, Log: d.Log}), Overlay: overlayService.Load, Log: d.Log,
		Workshop: workshopService, Started: processStarted,
		Address: func() diag.Address {
			return diag.Address{Host: d.Cfg.Dls.PublicHost, Web: d.Cfg.WebBaseURL, WebSite: d.Cfg.Web.Public}
		}}
	if d.Content != nil {
		cfg.HasFile = d.Content.Has
		cfg.MissingFiles = func() int {
			n, _ := d.Content.MissStats()
			return n
		}
		cfg.StandIns = d.Content.StandInCount
	}
	return diag.New(cfg)
}
