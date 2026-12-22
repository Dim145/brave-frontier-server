package admincore

import (
	"strconv"
	"strings"

	"bfserver/internal/cache"
)

// GiftName returns the name of a gift target the catalog does not hold (summon and selector
// tickets, Summoner weapons, dungeon keys, medals) and its picture under content/, from the
// tables loaded at startup; "" for what is missing, or for another kind of gift.
func GiftName(kind, id string) (name, picture string) {
	c := cache.Instance()
	n, err := strconv.ParseInt(id, 10, 32)
	if c == nil || err != nil {
		return "", ""
	}
	under := func(dir, file string) string {
		file, _, _ = strings.Cut(file, ",") // a list: its first picture
		if file = strings.TrimSpace(file); file == "" || strings.ContainsAny(file, `/\`) {
			return ""
		}
		return dir + file
	}
	switch kind {
	case "summon_ticket_v2":
		for _, t := range c.UserInfoResp().SummonTicketV2 {
			if t.ID == nil || int64(int32(*t.ID)) != n {
				continue
			}
			if t.Name != nil {
				name = strings.TrimSpace(*t.Name)
			}
			if t.Image != nil {
				picture = under("summon_ticket_v2/", *t.Image)
			}
			return name, picture
		}
	case "selector_ticket":
		for _, t := range c.UnitSelectorGacha() {
			if int64(int32(t.SelectorID)) == n {
				return t.Name, under("summon_ticket_v2/", t.Image)
			}
		}
	case "summoner_arm":
		for _, a := range c.SummonerArmMst() {
			if int64(int32(a.ID)) == n {
				return a.Name, under("item/", a.ThumbnailImg)
			}
		}
	case "dungeon_key":
		if k, ok := DungeonKey(id); ok {
			return k.Name, under("dungeon_key/", k.ThumbnailImg)
		}
	case "medal":
		if m, ok := Medal(id); ok {
			return m.Name, under("medal/", m.ThumbnailImg)
		}
	}
	return "", ""
}
