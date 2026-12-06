// Package summon ports the game handlers of the "summons" domain (gme/handlers of the C++).
//
// Each handler registers itself from init() and so replaces its stub (see
// internal/gme/handlers/README.md):
//
//	func init() { handlers.Register("GachaAction", GachaAction) }
//
//	// GachaAction : HANDLEF(GachaAction).
//	func GachaAction(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error)
//
// Ported (batch L4), one Go file per C++ file; the shared modules are in
// internal/gme/summon:
//   - Gacha.cpp (gacha.go): GachaAction, GachaList
//   - UnitSelectorGachaTicket.cpp (unit_selector_gacha_ticket.go): UnitSelectorGachaTicket
//   - RewardsMenu.cpp (rewards_menu.go): SlotAction, MysteryBoxList, MysteryBoxClaim,
//     DailyLogin (served by BraveSlots, MysteryChest and DailySpin)
package summon
