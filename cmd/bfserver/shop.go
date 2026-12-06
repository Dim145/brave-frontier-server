package main

// Shop managed by the admin (docs/web/shop.md): the internal/shop service, created here
// once per database and shared by everyone who uses it:
//   - the admin (batch B2): the "Shop" module (web_shop.go) and the "Shop" tab of a
//     player's page (web_players.go);
//   - the player page (batch B3): server.Deps.Shop, through shopPageService (BF_SHOP);
//   - the native channel (batch B4): enableNativeShop (BF_SHOP too).
//
// To use it: shopService(base, journal). The same *shop.Service comes back for the same
// database (*db.DB), whatever the caller and the order of the calls; another database (a
// test) has its own. The service keeps no state outside the database: having it twice would
// break nothing, but a single one avoids any doubt. It opens no route and reads no
// environment variable: the BF_SHOP switch of the player page (§ 6, batch B3) remains the
// business of those who serve the game.

import (
	"log/slog"
	"sync"

	"bfserver/internal/db"
	shophandlers "bfserver/internal/gme/handlers/shop"
	"bfserver/internal/shop"
)

var shops struct {
	sync.Mutex
	byDB map[*db.DB]*shop.Service
}

// shopPageService returns the service for the player page (batch B3, server.Deps.Shop): nil
// when BF_SHOP disables it (no route and no link on the Account page).
func shopPageService(cfg settings, d *db.DB, log *slog.Logger) *shop.Service {
	if !cfg.Shop || d == nil {
		return nil
	}
	return shopService(d, log)
}

// enableNativeShop opens the native channel (batch B4, extension X15): BundlePurchase,
// BundleCategoryRefresh and the bundle blocks in UserInfo and HomeInfo, open on the shared
// service when BF_SHOP is active; closed otherwise, and the game responses are then those
// of the C++ byte for byte (docs/web/shop.md § 7). When open, a player without an open
// native offer also receives the previous responses.
func enableNativeShop(cfg settings, d *db.DB, log *slog.Logger) {
	s := shopPageService(cfg, d, log)
	shophandlers.Enable(s)
	if s != nil {
		log.Info("shop: native channel open (BundlePurchase, BundleCategoryRefresh, bundles in UserInfo and HomeInfo)")
	}
}

// shopService returns the shop service on database d, created on the first call (clock
// time.Now; nil log: slog.Default()).
func shopService(d *db.DB, log *slog.Logger) *shop.Service {
	shops.Lock()
	defer shops.Unlock()
	if s, ok := shops.byDB[d]; ok {
		return s
	}
	if shops.byDB == nil {
		shops.byDB = map[*db.DB]*shop.Service{}
	}
	s := shop.New(shop.Options{DB: d, Log: log})
	shops.byDB[d] = s
	return s
}
