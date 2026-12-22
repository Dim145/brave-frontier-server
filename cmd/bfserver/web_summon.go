package main

// "Gates" module of the web admin (batch W7, docs/web/gates.md): week rail, gates (pool,
// rates, visuals, texts, prices), creation, tiles, rotation, tickets, import and export of a
// gate. It writes through the overlay of batch W3 (overlayService, set by web_overlay.go,
// whose factory runs before this one).

import (
	"path/filepath"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/storage"
	"bfserver/internal/tileband"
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
		mc := summon.Config{Engine: d.Engine, Service: s, Catalog: catalog.Current, Log: d.Log, Diag: newDiagnostics(d),
			Published: func(rel string) bool { return workshop.PublishedFile(s.Root(), rel) }}
		if s.Enabled() {
			// A new tile image goes where the workshop publishes its files: served at the next
			// startup, never in place of an existing one (the page checks the name).
			mc.SaveImage = func(name string, data []byte) error {
				path := filepath.Join(workshop.ContentRoot(s.Root()), "content", "gacha", name)
				if err := storage.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					return err
				}
				return storage.WriteFileAtomic(path, data, 0o644)
			}
		}
		if d.Content != nil {
			mc.HasContent = d.Content.Has
			// Intended deviation E60: the tiles page shows where each image's frame starts, and
			// whether GachaList pads it when it is the first tile (BF_TILE_PAD). Its own cache:
			// the page measures the fixed tiles only when it is opened.
			band := tileband.New(d.Content.ReadName, d.Content.Generation)
			pad := d.Cfg.TilePad
			mc.TileBand = func(img string) (int, int, bool) {
				info, err := band.Measure(img)
				if err != nil {
					return 0, 0, false
				}
				if !pad {
					info.Missing = 0
				}
				return info.Frame, info.Missing, true
			}
		}
		return summon.Module(mc)
	})
}
