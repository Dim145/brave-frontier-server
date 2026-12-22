package main

// Catalog (batch W2, docs/web/catalog.md): "This week" and the players active over 24 h,
// for the admin dashboard and the public site.

import (
	"context"
	"log/slog"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/content"
	"bfserver/internal/db"
)

// prepareCatalog builds the catalog in the background at web interface startup (the game
// data is loaded), to log its size and so that no page pays for its construction (batch
// 129). A page that asks for it before the end waits, as before, on the catalog.Current
// lock. done closes when it is in service.
func prepareCatalog(log *slog.Logger) (done <-chan struct{}) {
	ch := make(chan struct{})
	go func() {
		defer close(ch)
		catalog.Refresh(log)
	}()
	return ch
}

// catalogWeek returns "This week" at instant now. The image of a gate is the first of its
// images (featured tile, banner, background, button) that exists in the content; none
// without content (cs nil): internal/content would otherwise render a generated image.
func catalogWeek(now time.Time, cs *content.Store) *catalog.Week {
	w := catalog.Current().Week(now)
	gateArts(cs, w.Featured)
	gateArts(cs, w.Next)
	return &w
}

// gateArts keeps, for each gate, the first of its images that exists in the content.
func gateArts(cs *content.Store, list []catalog.GateRef) {
	for i := range list {
		art := ""
		if cs != nil {
			for _, a := range append([]string{list[i].Art}, list[i].Alt...) {
				if a != "" && cs.Has(a) {
					art = a
					break
				}
			}
		}
		list[i].Art, list[i].Alt = art, nil
	}
}

// activePlayers24h returns the players active over 24 h (recorded guest login or game
// request seen since startup); -1 if the database does not respond.
func activePlayers24h(ctx context.Context, d *db.DB) int64 {
	if d == nil {
		return -1
	}
	n, err := admincore.New(admincore.Options{DB: d}).ActivePlayers(ctx, time.Now().Add(-24*time.Hour).Unix())
	if err != nil {
		return -1
	}
	return n
}
