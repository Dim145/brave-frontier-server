package summon

// What an import changes, in words: the gates added and changed, field by field, read by comparing
// the rows and records of the file with those of the next startup.

import (
	"bytes"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// gateChange is a gate of an import.
type gateChange struct {
	ID, Title string
	Art       picture
	New       bool
	Same      bool
	Points    []string // "its price goes from 5 gems to 3 gems"
}

type importWords struct {
	Summary string
	Gates   []gateChange
	Tiles   []string // sentences about the tiles and the tickets
	Nothing bool     // the server already has everything
}

func (m *module) importWords(r *http.Request, c *webadmin.Ctx, gates *overlay.Gates, rows map[string][]overlay.Row, records []overlay.GachaRecord) importWords {
	var out importWords
	arts := m.pictures(r.Context())
	find := func(id uint32) *gateChange {
		text := strconv.FormatUint(uint64(id), 10)
		for i := range out.Gates {
			if out.Gates[i].ID == text {
				return &out.Gates[i]
			}
		}
		cur, known := gates.Gate(id)
		x := gateChange{ID: text, New: !known, Art: pictureOf(arts[int32(id)])}
		if known {
			x.Title = gateTitle(cur)
		}
		out.Gates = append(out.Gates, x)
		return &out.Gates[len(out.Gates)-1]
	}
	for _, row := range rows["gacha_mst.json"] {
		id, _ := parseUint(row.Text(overlay.ColGachaID))
		x := find(id)
		cur, _ := gates.Gate(id)
		if x.New || cur.Row == nil {
			x.Title = row.Text(overlay.ColGachaName)
			x.Points = append(x.Points, c.T("price: %s", m.price(c, row).Text))
			continue
		}
		if a, b := cur.Row.Text(overlay.ColGachaName), row.Text(overlay.ColGachaName); a != b {
			x.Points = append(x.Points, c.T("its name goes from \"%s\" to \"%s\"", a, b))
		}
		if a, b := m.price(c, cur.Row).Text, m.price(c, row).Text; a != b {
			x.Points = append(x.Points, c.T("its price goes from %s to %s", a, b))
		}
		if len(x.Points) == 0 && !rowEqual(cur.Row, row) {
			x.Points = append(x.Points, c.T("its settings change"))
		}
	}
	for _, rec := range records {
		x := find(rec.ID)
		cur, _ := gates.Gate(rec.ID)
		if x.New {
			if t := gateTitle(overlay.SummonGate{ID: rec.ID, Record: rec}); !strings.HasPrefix(t, "#") {
				x.Title = t
			}
			x.Points = append(x.Points, tr.Plural(c.Lang, len(rec.Pool), "%d unit in its pool", "%d units in its pool", len(rec.Pool)))
			continue
		}
		old := cur.Record
		if a, b := len(old.Pool), len(rec.Pool); a != b {
			x.Points = append(x.Points, c.T("its pool goes from %d to %d units", a, b))
		} else if !slices.Equal(old.Pool, rec.Pool) {
			x.Points = append(x.Points, c.T("the chances of its units change"))
		}
		if deref(old.Button) != deref(rec.Button) || deref(old.Background) != deref(rec.Background) || deref(old.Door) != deref(rec.Door) || deref(old.Banner) != deref(rec.Banner) {
			x.Points = append(x.Points, c.T("its pictures change"))
		}
		if deref(old.CaptionMsg) != deref(rec.CaptionMsg) || deref(old.DetailMsg) != deref(rec.DetailMsg) {
			x.Points = append(x.Points, c.T("its texts change"))
		}
		old.Pool, rec.Pool = nil, nil // compared above
		a, _ := json.Marshal(old)
		b, _ := json.Marshal(rec)
		if len(x.Points) == 0 && !bytes.Equal(a, b) {
			x.Points = append(x.Points, c.T("its settings change"))
		}
	}
	added, changed, same := 0, 0, 0
	for i := range out.Gates {
		x := &out.Gates[i]
		if x.Title == "" {
			x.Title = "#" + x.ID
		}
		switch {
		case x.New:
			added++
		case len(x.Points) == 0:
			x.Same = true
			same++
		default:
			changed++
		}
	}
	parts := []string{tr.Plural(c.Lang, added, "%d gate added", "%d gates added", added), tr.Plural(c.Lang, changed, "%d changed##gate", "%d changed##gates", changed)}
	if same > 0 {
		parts = append(parts, tr.Plural(c.Lang, same, "%d already the same##gate", "%d already the same##gates", same))
	}
	out.Summary = c.T("%s, none removed.", strings.Join(parts, ", "))

	count := func(table, key string) (added, changed int) {
		cur, err := m.s.SummonTable(table)
		if err != nil {
			return 0, 0
		}
		for _, row := range rows[table] {
			if old, ok := cur.Row(row.Text(key)); !ok {
				added++
			} else if !rowEqual(old, row) {
				changed++
			}
		}
		return added, changed
	}
	say := func(n int, text string) {
		if n > 0 {
			out.Tiles = append(out.Tiles, text)
		}
	}
	a, b := count("gacha_category_mst.json", overlay.ColTileID)
	say(a, tr.Plural(c.Lang, a, "%d tile of the rail added.", "%d tiles of the rail added.", a))
	say(b, tr.Plural(c.Lang, b, "%d tile of the rail changed.", "%d tiles of the rail changed.", b))
	a, b = count("summon_ticket_v2_mst.json", overlay.ColTicketID)
	say(a, tr.Plural(c.Lang, a, "%d summon ticket added.", "%d summon tickets added.", a))
	say(b, tr.Plural(c.Lang, b, "%d summon ticket changed.", "%d summon tickets changed.", b))
	out.Nothing = added+changed == 0 && len(out.Tiles) == 0
	return out
}

// importedView is the page after an import: what was written, and the way back.
type importedView struct {
	Tabs  []tab
	Gates []modelCard
	Files []importedFile
	// Announce: the announce journey, filled in for the first gate; "": no gate.
	Announce string
}

type importedFile struct{ Name, Href, Link string }

func (m *module) imported(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v := importedView{Tabs: m.tabs(c, "/gates/import")}
	gates, err := m.s.SummonGates()
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	arts := m.pictures(r.Context())
	for _, id := range strings.Split(r.URL.Query().Get("gates"), ",") {
		if n, ok := parseUint(id); ok && len(v.Gates) < 50 {
			if g, ok := gates.Gate(n); ok {
				v.Gates = append(v.Gates, modelCard{ID: strconv.FormatUint(uint64(n), 10), Title: gateTitle(g), Art: pictureOf(arts[int32(n)]), Price: m.price(c, g.Row).Text, Units: len(g.Record.Pool)})
			}
		}
	}
	names := map[string]string{overlay.PathGachaMst: c.T("Names and prices"), overlay.PathGacha: c.T("Pools, pictures and texts"),
		overlay.PathGachaCategory: c.T("Tiles"), overlay.PathSummonTickets: c.T("Tickets")}
	for _, path := range strings.Split(r.URL.Query().Get("files"), ",") {
		if names[path] == "" {
			continue
		}
		f := importedFile{Name: names[path], Href: "/overlay/file/" + path, Link: c.T("see its versions")}
		if list, err := m.s.Versions(r.Context(), path, 2); err == nil && len(list) == 2 {
			f.Href, f.Link = "/overlay/versions/"+strconv.FormatInt(list[1].ID, 10), c.T("the version before the import")
		}
		v.Files = append(v.Files, f)
	}
	if len(v.Gates) > 0 {
		v.Announce = announceGate(c, v.Gates[0].Title, 0)
	}
	p := m.page(r, c, c.T("The import is written"), web.Crumb{Label: c.T("Import##tab"), Href: "/gates/import"}, web.Crumb{Label: c.T("Done")})
	p.Lead = c.T("Players will see it after a server restart.")
	webadmin.Guide(p, c.T("Every file keeps its previous version: bringing one back takes one click."), web.MoodHappy)
	p.Data = v
	m.render(w, r, http.StatusOK, "imported", p)
}
