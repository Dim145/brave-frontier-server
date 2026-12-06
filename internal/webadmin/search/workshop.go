package search

// The workshop's entries in the pickers of its forms (docs/web/workshop.md § "Pickers"): a
// request that carries ?workshop= (req.Workshop) also finds, for the kinds that have their
// equivalent in the workshop, its entries not yet in service: drafts, and those published
// before the restart that puts them in service (Config.WorkshopEntries). An entry that the
// tables in service already carry is the game's, rendered as is. Those of the workshop are
// marked (Item.Workshop, and the "workshop" badge of the page); when browsing, they come first.
// Same permissions as the rest of the search ("view"), those of the workshop page.

import (
	"context"
	"strconv"
)

// pick returns the requested page among the game's candidates (cands; item renders the
// entity at a position) and, in a workshop form, its entries not yet in service (inService:
// is the id in the tables in service?). Without them, exactly choose.
func (m *module) pick(ctx context.Context, k kind, rq req, cands []cand, item func(int) Item, inService func(int32) bool) ([]Item, bool) {
	extra := m.workshopEntries(ctx, k, rq, inService)
	if len(extra) > 0 {
		// Workshop positions are negative: -1 for the first.
		all := make([]cand, 0, len(extra)+len(cands))
		for j, e := range extra {
			all = append(all, cand{id: entryID(e.ID), name: e.Name, index: -1 - j})
		}
		cands = append(all, cands...)
	}
	places, more := choose(rq, cands)
	out := make([]Item, 0, len(places))
	for _, i := range places {
		if i < 0 {
			out = append(out, m.workshopItem(rq.lang, k, extra[-1-i]))
			continue
		}
		out = append(out, item(i))
	}
	return out, more
}

// entryID returns the numeric id of an entry (-1: not a number; only its name finds it).
func entryID(id string) int64 {
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n < 0 || n > 1<<31-1 {
		return -1
	}
	return n
}

// workshopEntries returns the workshop entries of kind k that the request keeps: not in
// service, published only for the template field, and passing the filters of the kind
// (element and rarity of a unit, type of an item, land of an area or a dungeon).
func (m *module) workshopEntries(ctx context.Context, k kind, rq req, inService func(int32) bool) []WorkshopEntry {
	if !rq.Workshop || m.cfg.WorkshopEntries == nil {
		return nil
	}
	all, err := m.cfg.WorkshopEntries(ctx, k.Key, rq.WorkshopExcept)
	if err != nil {
		m.log.Warn("search: workshop entries unreadable", "kind", k.Key, "error", err)
		return nil
	}
	var out []WorkshopEntry
	for _, e := range all {
		if n := entryID(e.ID); n >= 0 && inService != nil && inService(int32(n)) {
			continue // the game serves it: it is the game's content
		}
		if rq.WorkshopPublished && !e.Published {
			continue
		}
		switch k.Key {
		case "units":
			if (rq.Element != "" && e.Element != rq.Element) || (rq.Rarity != 0 && e.Rarity != rq.Rarity) {
				continue
			}
		case "items", "dungeons", "zones":
			if rq.Type != 0 && e.Type != rq.Type {
				continue
			}
		}
		out = append(out, e)
	}
	return out
}

// workshopItem returns a workshop entry, as the picker shows it.
func (m *module) workshopItem(lang string, k kind, e WorkshopEntry) Item {
	label := e.Name
	if label == "" {
		label = k.One.In(lang) + " " + e.ID
	}
	sub := e.Detail
	if sub != "" {
		sub += " · "
	}
	thumb := e.Thumb
	if thumb == "" {
		thumb = m.thumb(e.GameThumb)
	}
	return Item{ID: e.ID, Label: label, Sub: sub + e.ID, Info: e.Detail, Thumb: thumb, Href: e.Href, Workshop: e.State,
		Tags: []Tag{{Kind: "info", Text: tr.T(lang, "workshop"), Icon: "image"}}}
}
