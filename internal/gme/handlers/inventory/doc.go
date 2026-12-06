// Package inventory ports the game handlers of the "items, spheres, shop, town" domain
// (gme/handlers of the C++ server).
//
// Each handler registers from init() and thus replaces its stub (see
// internal/gme/handlers/README.md):
//
//	func init() { handlers.Register("ItemEdit", ItemEdit) }
//
//	// ItemEdit : HANDLEF(ItemEdit).
//	func ItemEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error)
//
// Ported (batch L2, modules in internal/gme/inventory), one Go file per C++ file:
//   - ItemEdit.cpp (item_edit.go): ItemEdit
//   - ItemSphereEqp.cpp (item_sphere_eqp.go): ItemSphereEqp
//   - ItemFavorite.cpp (item_favorite.go): ItemFavorite
//   - ItemSell.cpp (item_sell.go): ItemSell
//   - ItemMix.cpp (item_mix.go): ItemMix
//   - ShopUse.cpp (shop_use.go): ShopUse
//   - TownUpdate.cpp (town_update.go): TownUpdate
//   - TownFacilityUpdate.cpp (town_facility_update.go): TownFacilityUpdate
//
// Elsewhere: Present.cpp (PresentList, PresentReceipt) is ported by batch L5 in
// internal/gme/handlers/social; do not register them here (double registration: panic at
// startup).
package inventory
