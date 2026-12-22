package main

// Admin MCP server (batch 131, docs/web/mcp.md; extension X16): the "MCP keys" module of the
// admin (always there: keys are prepared before opening the server), and, with BF_MCP=true,
// the server itself at the path /mcp of the admin listener (internal/mcpadmin), wired by
// startWebAdmin (web.go).

import (
	"context"
	"net/http"
	"sync/atomic"

	"bfserver/internal/admincore"
	"bfserver/internal/bounty"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/mcpadmin"
	"bfserver/internal/mcpkeys"
	"bfserver/internal/themes"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/mcpui"
	"bfserver/internal/webadmin/news"
	"bfserver/internal/webpublic"
	"bfserver/internal/workshop"
)

// giftsKick is the wake-up of the gift campaign scheduler (web_gifts.go).
var giftsKick atomic.Pointer[func()]

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		return mcpui.Module(mcpui.Config{Engine: d.Engine, Keys: mcpkeys.NewStore(d.DB, nil), Enabled: d.Cfg.Web.MCP,
			Path: d.Cfg.Web.AdminPrefix + "/mcp", Log: d.Log})
	})
}

// newMCPHandler returns the MCP server, or nil (nil interface) when BF_MCP disables it. find is the
// search by task of the admin (tool admin_search).
func newMCPHandler(d WebModuleDeps, dashboard func(ctx context.Context) webadmin.Dashboard, find func(q string) []webadmin.Found) http.Handler {
	if !d.Cfg.Web.MCP {
		return nil
	}
	cfg := mcpadmin.Config{DB: d.DB, Keys: mcpkeys.NewStore(d.DB, nil),
		Core:      admincore.New(admincore.Options{DB: d.DB, Log: d.Log}),
		Overlay:   overlayService.Load,
		Shop:      shopService(d.DB, d.Log),
		Texts:     news.NewTexts(d.DB, nil),
		Bounties:  bounty.NewStore(d.DB, nil),
		Dashboard: dashboard,
		Catalog:   catalog.Current,
		Diag:      newDiagnostics(d),
		Find:      find,
		Version:   forge.ServerCommit(),
		Log:       d.Log,
	}
	if d.Cfg.Web.Public {
		cfg.Site = webpublic.Current
	}
	// The content creation workshop (batch AT4b): the same service as the "Workshop" module (a
	// single write lock), built on its first use.
	cfg.Workshop = func() *workshop.Service {
		if get := workshopShared.Load(); get != nil {
			return (*get)()
		}
		return nil
	}
	// The seasonal themes (X19): the service set at startup (themes.go), read on each call.
	cfg.Themes = themes.Current
	// The reload of the game files (X23, reload.go).
	cfg.ReloadFiles = reloadFilesFor
	if k := giftsKick.Load(); k != nil && *k != nil {
		cfg.Kick = *k
	}
	d.Log.Info("admin MCP server open", "path", d.Cfg.Web.AdminPrefix+"/mcp")
	return mcpadmin.New(cfg)
}
