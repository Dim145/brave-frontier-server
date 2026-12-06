package main

// "Themes" module of the web admin (batches T2 and T3, docs/web/themes.md): the seasonal themes
// of extension X19. The service (internal/themes) is set at startup by startThemes
// (themes.go); the module reads it on each request (themes.Current): without it, its pages say
// it is absent.

import (
	"bfserver/internal/webadmin"
	webthemes "bfserver/internal/webadmin/themes"
)

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := webthemes.Config{Engine: d.Engine, Wallpaper: d.Cfg.Dls.Wallpaper, Log: d.Log}
		if d.DB != nil {
			cfg.DB = d.DB
		}
		if d.Content != nil {
			cfg.GameHas = d.Content.Has
		}
		return webthemes.Module(cfg)
	})
}
