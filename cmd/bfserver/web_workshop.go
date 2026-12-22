package main

// "Workshop" module of the web admin (batches AT1 and AT2, docs/web/workshop.md): the
// content the game does not have (items, event tokens, summon tickets), as drafts, their
// uploaded files, and publication in one go through the batch W3 overlay (overlayService,
// set by the web_overlay.go factory: read when the routes are mounted, once all the
// factories have run). The root of the published files is added to the content roots at
// startup (withWorkshopRoot).

import (
	"context"
	"log/slog"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"

	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/overlay"
	"bfserver/internal/webadmin"
	"bfserver/internal/webadmin/search"
	webworkshop "bfserver/internal/webadmin/workshop"
	"bfserver/internal/workshop"
)

// workshopShared is the workshop of the current web stack, built once on first use
// (Workshop module, or image picker of the Search module, batch 135): a single service,
// hence a single write lock.
var workshopShared atomic.Pointer[func() *workshop.Service]

func init() {
	webModules = append(webModules, func(d WebModuleDeps) webadmin.Module {
		cfg := d.Cfg
		build := func() *workshop.Service {
			s := overlayService.Load()
			if s == nil {
				s = overlay.New(overlay.Config{Root: forge.BalanceRoot(), MstRoot: resolveDir(cfg.BaseDir, cfg.MstRoot),
					ArchiveRoot: resolveDir(cfg.BaseDir, cfg.ArchiveRoot), DB: d.DB, Log: d.Log, Sessions: d.Sessions,
					Commit: forge.ServerCommit()})
			}
			ac := workshop.Config{DB: d.DB, Overlay: s, GameRoots: slices.Clone(cfg.AssetRoots), Log: d.Log}
			if d.Content != nil {
				ac.GameHasName = d.Content.HasName
			}
			return workshop.New(ac)
		}
		get := sync.OnceValue(build)
		workshopShared.Store(&get)
		return webworkshop.Module(webworkshop.Config{Engine: d.Engine, Service: get, Log: d.Log, Generation: workshopGeneration(d.Cfg),
			Diag: newDiagnostics(d), Catalog: catalog.Current, HasFile: func(rel string) bool { return d.Content != nil && d.Content.Has(rel) }})
	})
}

// workshopService returns the workshop of the current web stack (nil before the module
// factory).
func workshopService() *workshop.Service {
	get := workshopShared.Load()
	if get == nil {
		return nil
	}
	return (*get)()
}

// workshopPlaceName returns the name of a game place in service (workshop kind, id; "":
// unknown), for what the workshop pickers say about a dungeon, a mission, a raid quest
// (webatelier.SearchEntries).
func workshopPlaceName(kind, id string) string {
	n, err := strconv.ParseInt(id, 10, 32)
	if err != nil {
		return ""
	}
	switch kind {
	case "zone", "dungeon":
		s := catalog.Current()
		if s == nil {
			return ""
		}
		if kind == "zone" {
			a, _ := s.Area(int32(n))
			return a.Name
		}
		d, _ := s.Dungeon(int32(n))
		return d.Name
	case "raid_map":
		for _, m := range searchRefs().RaidMaps {
			if m.ID == id {
				return m.Name
			}
		}
	}
	return ""
}

// workshopImages returns the workshop files under content/<dir> for the image picker (batch
// 135): published, and pending for draft content draft; previewed through the workshop
// file route. Nothing when the workshop is disabled.
func workshopImages(ctx context.Context, dir string, draft int64) ([]search.WorkshopImage, error) {
	get := workshopShared.Load()
	if get == nil {
		return nil, nil
	}
	s := (*get)()
	if !s.Enabled() {
		return nil, nil
	}
	imgs, err := s.Images(ctx, dir, draft)
	if err != nil {
		return nil, err
	}
	out := make([]search.WorkshopImage, 0, len(imgs))
	for _, im := range imgs {
		out = append(out, search.WorkshopImage{Name: im.Name, Note: webworkshop.ImageNote(im.Published),
			Thumb: "/workshop/" + strconv.FormatInt(im.DraftID, 10) + "/file/" + url.PathEscape(im.Slot)})
	}
	return out, nil
}

// withWorkshopRoot returns the content roots, plus that of the files published by the
// workshop (<balance_root>/workshop/content, then atelier/contenu of the code before 2026-12-06) last if they exist at startup: a game file is
// never hidden. Without a workshop publication, the BF_ASSETS_DIRS roots as is.
func withWorkshopRoot(roots []string, balanceRoot string, log *slog.Logger) []string {
	out, added := workshop.ContentRoots(roots, balanceRoot)
	if added {
		for _, r := range out[len(roots):] {
			log.Info("atelier: root of the published files added to the content", "root", r)
		}
	}
	return out
}
