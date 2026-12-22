package players

// The composer opened by "Give…" (docs/web/players.md § "Give…"): what, how many, a word for
// the player, one sentence to read back, then the Presents box through the existing gift
// functions (SendGift, GiveUnit). It opens on the card of the sheet; without script its button
// leads to its own page, which reads the sentence back before sending.
//
//	GET  /players/{id}/give   the composer as a page, filled in by ?kind=&count=&unit_id=…
//	POST /players/{id}/give   op=check: the sentence; op=send: the gift
//	GET  /players/sheet.js    script of the sheet: live sentence, instant unit filters

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed sheet.js
var sheetJS []byte

var sheetJSURL = func() string {
	sum := sha256.Sum256(sheetJS)
	return "/players/sheet.js?v=" + hex.EncodeToString(sum[:4])
}()

// ScriptURL is the address of the script of the sheet.
func (v *sheetView) ScriptURL() string { return sheetJSURL }

func (m *module) script(w http.ResponseWriter, _ *http.Request, _ *webadmin.Ctx) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	_, _ = w.Write(sheetJS)
}

// giveKinds are the choices of the composer, in order.
var giveKinds = []struct {
	Name  string
	Label i18n.Msg
}{{"gems", tr.N("Gems")}, {"zel", tr.N("Zel##currency")}, {"karma", tr.N("Karma##currency")}, {"unit", tr.N("A unit")}, {"item", tr.N("An item")}}

// composerKind returns the choice of the composer for a gift kind.
func composerKind(gift string) (string, bool) {
	switch gift {
	case "gems", "zel", "karma", "unit", "item":
		return gift, true
	case "material", "sphere":
		return "item", true
	}
	return "", false
}

// giveChoice is a choice as the page shows it.
type giveChoice struct {
	Name, Label, Thumb, Icon string
	Checked                  bool
}

// giveView is the composer: what was typed, and the sentence once it holds.
type giveView struct {
	Base              string
	Kinds             []giveChoice
	Kind              string
	Count             string
	UnitID, UnitQ     string
	ItemID, ItemQ     string
	Text              string
	Name              string // the player's
	What              string // "5 gems"; "": not ready to send
	Thumb             string // picture of what is given
	Icon              string
	Page              bool // on its own page (otherwise on the card)
	Problem           string
	unitID, itemID, n int64
	other             bool // asked for a kind the composer does not have
}

// newGive returns an empty composer, or one filled in from form.
func (m *module) newGive(c *webadmin.Ctx, v *sheetView, form url.Values) *giveView {
	g := &giveView{Base: v.Base, Name: v.Name, Kind: form.Get("kind"), Count: strings.TrimSpace(form.Get("count")),
		UnitID: strings.TrimSpace(form.Get("unit_id")), UnitQ: strings.TrimSpace(form.Get("unit_id_q")),
		ItemID: strings.TrimSpace(form.Get("item_id")), ItemQ: strings.TrimSpace(form.Get("item_id_q")), Text: strings.TrimSpace(form.Get("text"))}
	if kind, ok := composerKind(g.Kind); ok {
		g.Kind = kind
	} else {
		// A count of something else must not become as many gems.
		if g.other = g.Kind != ""; g.other {
			g.Count = ""
		}
		g.Kind = "gems"
	}
	for _, k := range giveKinds {
		a := kindArt[k.Name]
		g.Kinds = append(g.Kinds, giveChoice{Name: k.Name, Label: c.Text(k.Label), Thumb: m.thumb(a.rel), Icon: a.icon, Checked: k.Name == g.Kind})
	}
	if g.UnitQ == "" && g.UnitID != "" {
		g.UnitQ = g.UnitID
		if id, ok := m.resolveUnit(g.UnitID, ""); ok {
			g.UnitQ = m.snapshot().UnitName(int32(id))
		}
	}
	if g.ItemQ == "" && g.ItemID != "" {
		g.ItemQ = g.ItemID
		if id, ok := m.resolveItem(g.ItemID, ""); ok {
			g.ItemQ = m.snapshot().ItemName(int32(id))
		}
	}
	return g
}

// resolve returns the entity named by an id (or, without script, an id typed as the text), or
// by its exact name when only one bears it.
func resolve(id, text string, known func(int32) bool, named func(string) []int32) (int64, bool) {
	for _, s := range []string{id, text} {
		if n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32); err == nil && n > 0 {
			return n, known(int32(n))
		}
	}
	if found := named(strings.TrimSpace(text)); len(found) == 1 {
		return int64(found[0]), true
	}
	return 0, false
}

func (m *module) resolveUnit(id, text string) (int64, bool) {
	snap := m.snapshot()
	if snap == nil {
		return 0, false
	}
	return resolve(id, text, func(n int32) bool { _, ok := snap.Unit(n); return ok }, func(s string) (out []int32) {
		for _, u := range snap.Units() {
			if s != "" && strings.EqualFold(u.Name, s) {
				out = append(out, u.ID)
			}
		}
		return out
	})
}

func (m *module) resolveItem(id, text string) (int64, bool) {
	snap := m.snapshot()
	if snap == nil {
		return 0, false
	}
	return resolve(id, text, func(n int32) bool { _, ok := snap.Item(n); return ok }, func(s string) (out []int32) {
		for _, it := range snap.Items() {
			if s != "" && strings.EqualFold(it.Name, s) {
				out = append(out, it.ID)
			}
		}
		return out
	})
}

// check reads what was typed and fills the sentence; the message (non-zero) says what is
// wrong.
func (m *module) check(c *webadmin.Ctx, g *giveView) i18n.Msg {
	if g.other {
		return tr.N("This form gives gems, zel, karma, units and items. For anything else, use the player's Gifts tab.")
	}
	raw := strings.NewReplacer(" ", "", "\u00a0", "", "\u202f", "").Replace(g.Count)
	if raw == "" {
		raw = "1"
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 1 {
		return tr.N("How many: type a whole number, 1 or more.")
	}
	g.n = n
	kind, id := g.Kind, ""
	most := int64(0)
	switch g.Kind {
	case "unit":
		uid, ok := m.resolveUnit(g.UnitID, g.UnitQ)
		if !ok {
			return tr.N("Which unit: pick it in the list, or type its id. A name that several units share is not enough.")
		}
		g.unitID, id, most = uid, strconv.FormatInt(uid, 10), admincore.MaxUnitGift
		u, _ := m.snapshot().Unit(int32(uid))
		g.UnitID, g.Thumb = id, m.thumb(u.Thumb())
	case "item":
		iid, ok := m.resolveItem(g.ItemID, g.ItemQ)
		if !ok {
			return tr.N("Which item: pick it in the list, or type its id. A name that several items share is not enough.")
		}
		it, _ := m.snapshot().Item(int32(iid))
		g.itemID, id, kind = iid, strconv.FormatInt(iid, 10), giftKindOfItem(it.Type)
		g.ItemID, g.Thumb = id, m.thumb(it.Thumb())
	}
	if k, ok := admincore.FindGiftKind(kind); ok && most == 0 {
		most = k.Max
	}
	if n > most {
		return tr.M("How many: %s at most in one gift.", i18n.Num(most))
	}
	if g.Thumb == "" {
		g.Thumb = m.thumb(kindArt[g.Kind].rel)
	}
	g.Icon = kindArt[g.Kind].icon
	g.What = c.Text(m.giftWords(kind, id, n))
	return i18n.Msg{}
}

func (m *module) givePage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	m.renderGive(w, r, c, q, http.StatusOK, nil, q.Has("kind") && (q.Has("count") || q.Has("unit_id") || q.Has("item_id")))
}

// renderGive shows the composer as a page, with the sentence when read is true and it holds.
func (m *module) renderGive(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, form url.Values, status int, res *result, read bool) {
	id := r.PathValue("id")
	sheet, err := m.svc.GetPlayerSheet(r.Context(), id)
	if err != nil {
		m.sheet(w, r, c, id, "", http.StatusNotFound, m.fail(r, c, err))
		return
	}
	t, _ := findTab("")
	v := m.newSheet(c, sheet, t)
	m.identity(r, c, v)
	g := m.newGive(c, v, form)
	g.Page, v.Give = true, g
	p := m.page(r, c, c.T("Give to %s", v.Name), sheet, c.T("Give"))
	p.Lead = v.State
	if read {
		if msg := m.check(c, g); !msg.IsZero() {
			g.Problem = c.Text(msg)
		}
	}
	if res != nil {
		g.Problem = res.problem
	}
	line := tr.N("Nothing goes out before you press \"Send\". The gift waits in their Presents box until they claim it.")
	webadmin.Guide(p, c.Text(line), web.MoodNeutral)
	p.Data = v
	m.mux.Render(w, r, status, "players/give", p)
}

func (m *module) give(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id := r.PathValue("id")
	_ = r.ParseForm()
	name, err := m.svc.GetPlayerSheet(r.Context(), id)
	if err != nil {
		res := m.fail(r, c, err)
		m.sheet(w, r, c, id, "", res.status, res)
		return
	}
	g := m.newGive(c, &sheetView{Base: "/players/" + url.PathEscape(id), Name: displayName(name)}, r.PostForm)
	action := "players.gift.send"
	if g.Kind == "unit" {
		action = "players.unit.give"
	}
	if msg := m.check(c, g); !msg.IsZero() {
		res := invalidForm(r, c, msg)
		if r.PostFormValue("op") == "send" {
			m.auditForm(r, c, id, action, res)
		}
		m.renderGive(w, r, c, r.PostForm, res.status, res, false)
		return
	}
	// Something typed after the sentence was read: it is read again before anything goes out.
	read := r.PostFormValue("read")
	if r.PostFormValue("op") != "send" || read != "" && read != g.What {
		m.renderGive(w, r, c, r.PostForm, http.StatusOK, nil, true)
		return
	}
	if g.Kind == "unit" {
		_, err = m.svc.GiveUnit(r.Context(), actor(c), id, admincore.UnitGift{UnitID: g.unitID, Count: g.n, Text: g.Text})
	} else {
		req := admincore.GiftRequest{Type: g.Kind, Count: &g.n, Description: g.Text}
		if g.Kind == "item" {
			it, _ := m.snapshot().Item(int32(g.itemID))
			req.Type, req.ID = giftKindOfItem(it.Type), strconv.FormatInt(g.itemID, 10)
		}
		_, err = m.svc.SendGift(r.Context(), actor(c), id, req)
	}
	if err != nil {
		res := m.fail(r, c, err)
		m.renderGive(w, r, c, r.PostForm, res.status, res, false)
		return
	}
	http.Redirect(w, r, g.Base+"?ok=gift"+m.entryQuery(r, c, id, "gift"), http.StatusSeeOther)
}

func (m *module) mountGive(mux *webadmin.Mux) {
	write := adminauth.PermPlayersWrite
	mux.Page("/players/sheet.js", adminauth.PermView, m.script)
	mux.Page("/players/{id}/give", write, m.givePage)
	mux.Action("/players/{id}/give", write, m.give)
	mux.Action("/players/{id}/undo", write, m.undo)
}
