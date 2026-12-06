package workshop

// Workshop contents in the selectors of its forms (docs/web/workshop.md § "Selectors"): a field
// that designates a workshop area, dungeon, mission, unit, item, token, ticket, raid quest, boss
// or map finds that content as long as it is not in service (draft never published, or published
// before the restart that puts it in service), marked as such. The Search module mixes them with
// the game's contents (internal/webadmin/search, Config.AtelierEntries); it leaves out those the
// game already serves.

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"bfserver/internal/db"
	"bfserver/internal/i18n"
)

// PickEntry is a workshop content as a selector offers it.
type PickEntry struct {
	DraftID int64
	Kind    string // the workshop kind ("zone")
	Ident   string // its id
	Name    string // its "name" field ("": none)
	// State: StatePending, StatePublished or StateModified; PublishedAt: its last publication
	// (Unix seconds; 0: never).
	State       string
	PublishedAt int64
	// Detail is what the row says under the name ("Vortex › Enhancement", "sphere · rarity 5").
	Detail i18n.Msg
	// The selector filters: Type (the kind of an item; the land of an area, a dungeon or a
	// mission), Element ("fire"…) and Rarity of a unit.
	Type    int
	Element string
	Rarity  int
	// Icon: its thumbnail, relative to content/ ("": none); IconSlot: the slot of this content
	// that provides it (a workshop file, pending or published); "": a game file, or none.
	Icon, IconSlot string
}

// What a field's selector offers from the workshop (PickWorkshop).
const (
	PickWorkshopAll       = "all"       // the workshop contents, drafts included
	PickWorkshopPublished = "published" // published contents only (the template field)
)

// PickWorkshop returns what the selector of field f of a form of kind info offers from the
// workshop: PickWorkshopAll (a selector: the area of a dungeon, a recipe material…),
// PickWorkshopPublished (the template of a kind whose template can be a published content,
// KindInfo.ModelFromWorkshop: its never-published draft is not in the tables the template is read
// from), "" (a field that is not a selector, the template of another kind). The template field:
// KindInfo.ModelField, "template" in every kind.
func PickWorkshop(info KindInfo, f Field) string {
	switch {
	case f.Type != FieldPick:
		return ""
	case f.Name == info.ModelField || f.Name == "template":
		if info.ModelFromWorkshop {
			return PickWorkshopPublished
		}
		return ""
	}
	return PickWorkshopAll
}

// pickParents holds the place a content names (the area of a dungeon, the dungeon of a mission,
// the map of a raid quest): its kind and the field that names it.
var pickParents = map[string]struct{ kind, field string }{
	dungeonKindID:   {zoneKindID, "zone"},
	missionKindID:   {dungeonKindID, "dungeon"},
	raidQuestKindID: {raidMapKindID, "map"},
}

// unitElementKeys maps a unit's element ("element" field) to the catalogue's vocabulary.
var unitElementKeys = map[string]string{"1": "fire", "2": "water", "3": "earth", "4": "thunder", "5": "light", "6": "dark"}

// PickEntries returns the contents of kind kind ("zone"…) that the selectors of the workshop
// forms offer, except the content except (the open content; 0: none), in id order. name returns
// the name of a game place (workshop kind, id; "": unknown; nil: none): the area of a dungeon,
// the dungeon of a mission, the map of a raid quest. Nothing when the workshop is disabled or
// the kind does not exist.
func (s *Service) PickEntries(ctx context.Context, kind string, except int64, name func(kind, id string) string) ([]PickEntry, error) {
	k, ok := s.Kind(kind)
	if !s.Enabled() || !ok || s.cfg.DB == nil {
		return nil, nil
	}
	parent, hasParent := pickParents[kind]
	other := kind
	if hasParent {
		other = parent.kind
	}
	drafts, err := s.listKinds(ctx, s.cfg.DB, kind, other)
	if err != nil {
		return nil, err
	}
	parents := map[string]*Draft{}
	for _, d := range drafts {
		if hasParent && d.Kind == parent.kind {
			parents[d.Ident] = d
		}
	}
	// place returns the name of place id (from the workshop, otherwise the game), otherwise its id.
	place := func(id string) string {
		if id == "" {
			return ""
		}
		if d := parents[id]; d != nil {
			if n := d.Form.Get("name"); n != "" {
				return n
			}
		} else if name != nil {
			if n := name(parent.kind, id); n != "" {
				return n
			}
		}
		return id
	}
	info := k.Info()
	var out []PickEntry
	for _, d := range drafts {
		if d.Kind != kind || d.ID == except || d.Ident == "" {
			continue
		}
		f := d.Form
		e := PickEntry{DraftID: d.ID, Kind: d.Kind, Ident: d.Ident, Name: f.Get("name"), State: d.State(), PublishedAt: d.PublishedAt}
		switch kind {
		case zoneKindID:
			e.Type, e.Detail = 99, plain("Vortex")
		case dungeonKindID:
			e.Type, e.Detail = 99, tr.M("Vortex › %s", place(f.Get("zone")))
		case missionKindID:
			e.Type, e.Detail = 99, joinDetail(place(f.Get("dungeon")), detailIf(f.Get("energy"), tr.M("%s energy", strings.TrimSpace(f.Get("energy")))))
		case "item":
			e.Type, _ = strconv.Atoi(f.Get("kind"))
			e.Detail = joinDetail(itemSorts[f.Get("kind")], detailIf(f.Get("rarity"), tr.M("rarity %s", strings.TrimSpace(f.Get("rarity")))))
			e.Icon = prefixIf(itemDir, f.Get("icon"))
		case "ticket":
			e.Detail = joinDetail(detailIf(f.Get("gate"), tr.M("gate %s", strings.TrimSpace(f.Get("gate")))))
			e.Icon = prefixIf(ticketDir, f.Get("icon"))
		case "token":
			if n, err := strconv.Atoi(d.Ident); err == nil {
				e.Icon = fmt.Sprintf("mytown_top/event_token_%04d_item_icon.png", n)
			}
		case unitKindID:
			e.Element, e.Rarity = unitElementKeys[f.Get("element")], atoiOr0(f.Get("rarity"))
			e.Detail = joinDetail(optionLabel(info, "rarity", f.Get("rarity")), unitElementNouns[f.Get("element")],
				detailIf(f.Get("cost"), tr.M("cost %s", strings.TrimSpace(f.Get("cost")))))
			e.Icon = "unit/img/unit_ills_thum_" + d.Ident + ".png"
		case raidQuestKindID:
			e.Detail = joinDetail(detailIf(f.Get("class"), tr.M("class %s", strings.TrimSpace(f.Get("class")))), place(f.Get("map")))
		case bossRaidKindID:
			e.Detail = joinDetail(detailIf(f.Get("hp"), tr.M("HP %s", strings.TrimSpace(f.Get("hp")))))
		case raidMapKindID:
			if p := strings.TrimSpace(f.Get("points")); p != "" {
				e.Detail = tr.M("%d point(s)", len(strings.Split(p, "|")))
			}
		}
		if e.Icon != "" {
			for _, fl := range d.Files {
				if fl.Path == e.Icon {
					e.IconSlot = fl.Slot
				}
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// listKinds returns the contents of kinds kind and other (kind, then id), with the files of those
// of kind kind (a thumbnail).
func (s *Service) listKinds(ctx context.Context, q db.Database, kind, other string) ([]*Draft, error) {
	res, err := q.Exec(ctx, "SELECT "+draftColumns+" FROM admin_workshop_drafts WHERE kind = $1 OR kind = $2 ORDER BY kind, id;", kind, other)
	if err != nil {
		return nil, err
	}
	drafts, err := readDrafts(res)
	if err != nil {
		return nil, err
	}
	fres, err := q.Exec(ctx, "SELECT "+fileColumns+" FROM admin_workshop_files WHERE draft_id IN (SELECT id FROM admin_workshop_drafts WHERE kind = $1) ORDER BY draft_id, slot;",
		kind)
	if err != nil {
		return nil, err
	}
	files, err := readFiles(fres)
	if err != nil {
		return nil, err
	}
	byID := map[int64]*Draft{}
	for _, d := range drafts {
		byID[d.ID] = d
	}
	for _, f := range files {
		if d := byID[f.DraftID]; d != nil {
			d.Files = append(d.Files, f)
		}
	}
	sortDrafts(drafts)
	return drafts, nil
}

// optionLabel returns the label of choice value of field field (zero Msg: none).
func optionLabel(info KindInfo, field, value string) i18n.Msg {
	for _, f := range info.Fields {
		if f.Name != field {
			continue
		}
		for _, o := range f.Options {
			if o.Value == value {
				return o.Label
			}
		}
	}
	return i18n.Msg{}
}

// unitElementNouns are the elements of a unit inside a detail, lowercase ("fire").
var unitElementNouns = map[string]i18n.Msg{"1": tr.N("fire"), "2": tr.N("water"), "3": tr.N("earth"), "4": tr.N("thunder"),
	"5": tr.N("light"), "6": tr.N("dark")}

// joinDetail returns the non-empty parts (strings or Msgs), separated by "·".
func joinDetail(parts ...any) i18n.Msg {
	var out i18n.Msg
	for _, p := range parts {
		var m i18n.Msg
		switch v := p.(type) {
		case i18n.Msg:
			m = v
		case string:
			if v = strings.TrimSpace(v); v != "" {
				m = plain(v)
			}
		}
		if m.IsZero() {
			continue
		}
		if out.IsZero() {
			out = m
		} else {
			out = tr.M("%s · %s", out, m)
		}
	}
	return out
}

// detailIf returns m when v is not empty, the zero Msg otherwise.
func detailIf(v string, m i18n.Msg) i18n.Msg {
	if strings.TrimSpace(v) == "" {
		return i18n.Msg{}
	}
	return m
}

// prefixIf returns prefix+v, "" when v is empty.
func prefixIf(prefix, v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	return prefix + strings.TrimSpace(v)
}

func atoiOr0(s string) int {
	n, _ := strconv.Atoi(strings.TrimSpace(s))
	return n
}
