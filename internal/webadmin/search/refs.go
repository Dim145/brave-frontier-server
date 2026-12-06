package search

// Reference tables and browsing (batch 133, docs/web/catalog.md): the small game tables
// that a gift or an inventory designates by their id (dungeon keys, medals, V2 summon
// tickets, selector tickets, Summoner arms, Elgif skills), and the sorting shared by all
// catalog kinds: ranked search, browsing in table order, or exact id (preview of a field).

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
)

// Ref is a row of a reference table.
type Ref struct {
	ID   string
	Name string
	Info string // details shown under the name (data: a description…)
	// Notes come before Info in the details, each in the language of the reader (the
	// Note* functions make them).
	Notes  []i18n.Msg
	Thumb  string // thumbnail relative to content/ ("": none)
	Rarity int
}

// Refs holds the reference tables, read from the data loaded at startup.
type Refs struct {
	Keys      []Ref // DungeonKeyMst
	Medals    []Ref // MedalMst
	TicketsV2 []Ref // SummonTicketV2Mst
	Selectors []Ref // UnitSelectorGachaMst
	Arms      []Ref // SummonerArmMst
	Skills    []Ref // ExtraPassiveSkillMst (skills an Elgif carries)
	// Batch AT5: the units' Brave Bursts (SkillMst kept by the client, ToZj4zyn 1) and the
	// leader skills (LeaderSkillMst).
	Bursts  []Ref
	Leaders []Ref
	// Batch AT8b: raid quests, bosses and maps (workshop templates).
	RaidQuests, RaidBosses, RaidMaps []Ref
}

// list returns the table of a reference kind.
func (r *Refs) list(key string) []Ref {
	if r == nil {
		return nil
	}
	switch key {
	case "keys":
		return r.Keys
	case "medals":
		return r.Medals
	case "tickets":
		return r.TicketsV2
	case "selectors":
		return r.Selectors
	case "arms":
		return r.Arms
	case "skills":
		return r.Skills
	case "bb":
		return r.Bursts
	case "leaders":
		return r.Leaders
	case "raid_quests":
		return r.RaidQuests
	case "raid_bosses":
		return r.RaidBosses
	case "raid_maps":
		return r.RaidMaps
	}
	return nil
}

// req is a search request (script or page).
type req struct {
	Q      catalog.Query
	ID     string // ?id=: the exact entity (preview of a field); takes precedence over q
	Offset int
	Limit  int
	// Filters: element and rarity of units, type (item_type) of items.
	Element string
	Rarity  int
	Type    int
	// Workshop: the request comes from a workshop form (?workshop=<id of the open entry, 0 for a
	// new one>): its entries not yet in service are added to the game's (workshop.go), except
	// the open entry (WorkshopExcept); WorkshopPublished (?published=1): published ones only (the
	// template field).
	Workshop          bool
	WorkshopExcept    int64
	WorkshopPublished bool
	// lang is the language of the request ("": English).
	lang string
}

// Browsing bounds.
const (
	maxLimit = 60
	maxPage  = 1000
)

// parseReq parses the search request of an HTTP request; limit is the default page size, lang
// the language of the request.
func parseReq(r *http.Request, limit int, lang string) req {
	v := r.URL.Query()
	rq := req{Q: catalog.ParseQuery(v.Get("q")), Limit: limit, lang: lang}
	// 128: the name of an image (batch 135); table ids fit in less.
	if id := strings.TrimSpace(v.Get("id")); id != "" && len(id) <= 128 {
		rq.ID = id
	}
	if n, err := strconv.Atoi(v.Get("limit")); err == nil && n > 0 {
		rq.Limit = min(n, maxLimit)
	}
	if n, err := strconv.Atoi(v.Get("page")); err == nil && n > 1 {
		rq.Offset = (min(n, maxPage) - 1) * rq.Limit
	}
	if e := v.Get("element"); !elementName(e).IsZero() {
		rq.Element = e
	}
	if n, err := strconv.Atoi(v.Get("rarity")); err == nil && n >= 1 && n <= 8 {
		rq.Rarity = n
	}
	if n, err := strconv.Atoi(v.Get("type")); err == nil && n > 0 && n < 100 {
		rq.Type = n
	}
	if n, err := strconv.ParseInt(v.Get("workshop"), 10, 64); err == nil && n >= 0 {
		rq.Workshop, rq.WorkshopExcept = true, n
		rq.WorkshopPublished = v.Get("published") == "1"
	}
	return rq
}

// cand is a candidate row of a table: its id, its name, a second name one notch lower
// (dungeon and area of a mission), its position in the table.
type cand struct {
	id    int64
	name  string
	alt   string
	index int
}

// choose returns the positions kept for the requested page. With an id: the row of that id;
// without a query: the table in its order (browsing); otherwise the best first
// (catalog.Query.Score), on a tie the smallest id. more: the next page exists.
func choose(rq req, cands []cand) (places []int, more bool) {
	type hit struct {
		score int
		id    int64
		index int
	}
	var hits []hit
	searching := rq.ID == "" && !rq.Q.Empty()
	for _, c := range cands {
		switch {
		case rq.ID != "":
			if strconv.FormatInt(c.id, 10) == rq.ID {
				hits = append(hits, hit{0, c.id, c.index})
			}
		case !searching:
			hits = append(hits, hit{0, c.id, c.index})
		default:
			sc, ok := rq.Q.Score(c.id, c.name)
			if !ok && c.alt != "" {
				if sc, ok = rq.Q.Score(-1, c.alt); ok {
					sc += 2
				}
			}
			if ok {
				hits = append(hits, hit{sc, c.id, c.index})
			}
		}
	}
	if searching {
		sort.SliceStable(hits, func(i, j int) bool {
			if hits[i].score != hits[j].score {
				return hits[i].score < hits[j].score
			}
			return hits[i].id < hits[j].id
		})
	}
	start := min(rq.Offset, len(hits))
	end := min(start+max(rq.Limit, 1), len(hits))
	for _, h := range hits[start:end] {
		places = append(places, h.index)
	}
	return places, end < len(hits)
}

// refCands returns the candidates of a reference table (numeric id, or -1: a medal whose id
// is a word, which only the exact id or the name finds).
func refCands(rows []Ref) []cand {
	out := make([]cand, 0, len(rows))
	for i, r := range rows {
		id, err := strconv.ParseInt(r.ID, 10, 64)
		if err != nil {
			id = -1
		}
		out = append(out, cand{id: id, name: r.Name, index: i})
	}
	return out
}

// searchRefs returns the requested page of a reference table (and, in the workshop, its
// entries of the same kind: tickets, raid quests, bosses and maps).
func (m *module) searchRefs(ctx context.Context, k kind, rq req) ([]Item, bool) {
	var rows []Ref
	if m.cfg.Refs != nil {
		rows = m.cfg.Refs().list(k.Key)
	}
	var ids map[string]bool
	inService := func(id int32) bool {
		if ids == nil {
			ids = make(map[string]bool, len(rows))
			for _, r := range rows {
				ids[r.ID] = true
			}
		}
		return ids[strconv.Itoa(int(id))]
	}
	if rq.ID != "" {
		// Compared as is: a medal's id can be a word.
		for _, r := range rows {
			if r.ID == rq.ID {
				return []Item{m.refItem(rq.lang, k, r)}, false
			}
		}
		for _, e := range m.workshopEntries(ctx, k, rq, inService) {
			if e.ID == rq.ID {
				return []Item{m.workshopItem(rq.lang, k, e)}, false
			}
		}
		return []Item{}, false
	}
	return m.pick(ctx, k, rq, refCands(rows), func(i int) Item { return m.refItem(rq.lang, k, rows[i]) }, inService)
}

func (m *module) refItem(lang string, k kind, r Ref) Item {
	label := r.Name
	if label == "" {
		label = k.One.In(lang) + " " + r.ID
	}
	parts := make([]string, 0, len(r.Notes)+1)
	for _, n := range r.Notes {
		parts = append(parts, n.In(lang))
	}
	if r.Info != "" {
		parts = append(parts, r.Info)
	}
	info := strings.Join(parts, " · ")
	sub := info
	if sub != "" {
		sub += " · "
	}
	return Item{ID: r.ID, Label: label, Sub: sub + r.ID, Info: info, Thumb: m.thumb(r.Thumb), Rarity: r.Rarity}
}

// The notes of the reference rows (Ref.Notes), made by cmd/bfserver when it reads the tables.

// NoteCap is the possession cap of a key or a medal.
func NoteCap(n int) i18n.Msg { return tr.M("cap %d", n) }

// NoteDungeon is the dungeon a key opens.
func NoteDungeon(id int) i18n.Msg { return tr.M("dungeon %d", id) }

// NoteGate is the gate of a ticket or a selector.
func NoteGate(id string) i18n.Msg { return tr.M("gate %s", id) }

// NoteUnits is the size of a selector's pool.
func NoteUnits(n int) i18n.Msg { return tr.M("%d units", n) }

// NoteRarity is the rarity of a Summoner arm.
func NoteRarity(n int) i18n.Msg { return tr.M("rarity %d", n) }

// NoteBurstOf is the unit that carries a Brave Burst ("SBB of Vargas").
func NoteBurstOf(burst, unit string) i18n.Msg { return tr.M("%s of %s", burst, unit) }

// NotePoints is the number of points of a raid map.
func NotePoints(n int) i18n.Msg { return tr.M("%d point(s)", n) }

// NoteParts is the number of parts of a raid boss.
func NoteParts(n int) i18n.Msg { return tr.M("%d part(s)", n) }

// NoteRaidClass is the class and the map of a raid quest.
func NoteRaidClass(class int, mapName string) i18n.Msg { return tr.M("class %d · %s", class, mapName) }
