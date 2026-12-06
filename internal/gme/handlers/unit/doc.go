// Package unit holds the game handlers of the "units, squad, summoner" domain (gme/handlers
// of the C++).
//
// Each handler registers itself from init() and thereby replaces its stub (see
// internal/gme/handlers/README.md):
//
//	func init() { handlers.Register("DeckEdit", DeckEdit) }
//
//	// DeckEdit : HANDLEF(DeckEdit).
//	func DeckEdit(ctx context.Context, session *handlers.Session, json string) (handlers.HandleResult, error)
//
// Ported (batch L2, modules in internal/gme/inventory), one Go file per C++ file:
//   - DeckEdit.cpp (deck_edit.go): DeckEdit
//   - UnitFavorite.cpp (unit_favorite.go): UnitFavorite
//   - UnitEvo.cpp (unit_evo.go): UnitEvo
//   - FeSkillGet.cpp (fe_skill_get.go): FeSkillGet
//   - UnitOmniEvo.cpp (unit_omni_evo.go): UnitOmniEvo
//   - UnitMix.cpp (unit_mix.go): UnitMix
//   - UnitSell.cpp (unit_sell.go): UnitSell
//   - DbbBond.cpp (dbb_bond.go): DbbBond
//   - UnitBondBoost.cpp (unit_bond_boost.go): UnitBondBoost
//   - SummonerAvatar.cpp (summoner_avatar.go): UserSummonerInfoEdit, SummonerMix, SummonerSkillGet
//
// Ported here by batch L2 although they touch other domains (do not register them a
// second time: panic at startup):
//   - TrialDeck.cpp (trial_deck.go): TrialDeckGet, TrialDeckEdit (trial squads,
//     with DeckEdit)
//   - SummonerJournal.cpp (summoner_journal.go): SummonerJournalInfo,
//     SummonerJournalTaskRewards, SummonerJournalMilestoneRewards (module of batch L2)
package unit
