package webgame

// Help of Brave Slots: the rules (text page.slots) and the prize table, by tier, with the
// chance of each one per pull (its weight over the total, like the server's pull).

import "bfserver/internal/web"

// SlotPrize is a row of the prize table (archive brave_slots.json).
type SlotPrize struct {
	Name   string
	Count  int64
	Weight uint32
	Tier   int32 // prize_rank: 4 the highest, then 3, 2; the rest is ordinary
	Stars  int32 // rarity of a unit, 0 otherwise
}

// Slots is the machine.
type Slots struct {
	Cost   int32 // medals per pull
	Daily  int32 // medals given every day
	Seed   int32 // medals of the first visit
	Prizes []SlotPrize
}

// SlotsFunc returns the prize table in service; false if it is not loaded.
type SlotsFunc func() (Slots, bool)

type slotRow struct {
	Name   string
	Qty    string
	Stars  int
	Chance float64 // in percent
}

type slotTier struct {
	Label  string
	Chance float64
	Rows   []slotRow
}

type slotsView struct {
	Cost, Daily, Seed int32
	Tiers             []slotTier
}

// slotsView returns the prize table by tier, in the language lang; nil without a prize
// table.
func (p *Pages) slotsView(lang string) *slotsView {
	if p.cfg.Slots == nil {
		return nil
	}
	s, ok := p.cfg.Slots()
	if !ok {
		return nil
	}
	v := &slotsView{Cost: s.Cost, Daily: s.Daily, Seed: s.Seed}
	var total uint64
	for _, prize := range s.Prizes {
		total += uint64(prize.Weight)
	}
	if total == 0 {
		return v
	}
	var tiers []slotTier
	for _, k := range []string{"jackpot", "super_rare", "rare", "common"} {
		tiers = append(tiers, slotTier{Label: web.T(lang, "game.slots.tier."+k)})
	}
	for _, prize := range s.Prizes {
		if prize.Weight == 0 {
			continue
		}
		i := 3
		if prize.Tier >= 2 && prize.Tier <= 4 {
			i = int(4 - prize.Tier)
		}
		chance := 100 * float64(prize.Weight) / float64(total)
		r := rewardOf(lang, Reward{Type: 4, Name: prize.Name, Count: prize.Count, Stars: prize.Stars})
		tiers[i].Rows = append(tiers[i].Rows, slotRow{Name: r.Name, Qty: r.Qty, Stars: r.Stars, Chance: chance})
		tiers[i].Chance += chance
	}
	for _, t := range tiers {
		if len(t.Rows) > 0 {
			v.Tiers = append(v.Tiers, t)
		}
	}
	return v
}
