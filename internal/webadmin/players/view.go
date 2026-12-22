package players

// Pages of the module: list, tabbed sheet, deletion page; the views prepared for the
// templates (catalog names, thumbnails present in the content).

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/playeraccount"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

const pageSize = 50

// tab is a page of the sheet, inside one of its groups.
type tab struct {
	Key   string               // URL segment ("": summary)
	Label i18n.Msg             // page title
	Short i18n.Msg             // label among the pages of its group
	Group string               // key of its group (tabGroups)
	Perm  adminauth.Permission // right on top of "view"
}

var tabs = []tab{
	{"", tr.N("Summary"), tr.N("Overview"), "", ""},
	{"currencies", tr.N("Currencies and counters"), tr.N("Currencies and counters"), "", ""},
	{"audit-log", tr.N("Log"), tr.N("Log"), "", adminauth.PermAudit},
	{"units", tr.N("Units"), tr.N("Units"), "units", ""},
	{"items", tr.N("Items and inventories"), tr.N("Items"), "items", ""},
	{"gifts", tr.N("Gifts"), tr.N("Gifts"), "gifts", ""},
	{"account", tr.N("Account and device"), tr.N("Account and device"), "gifts", ""},
	{"shop", tr.N("Shop purchases"), tr.N("Shop purchases"), "gifts", ""}, // only with Config.Shop (shop_tab.go)
	{"progression", tr.N("Adventure"), tr.N("Adventure"), "progression", ""},
}

// tabGroups are the tabs of the sheet; the key is that of the page they open. A group with
// several pages shows them on a second row.
var tabGroups = []struct {
	Key   string
	Label i18n.Msg
	Icon  string
}{
	{"", tr.N("Summary"), "layout-dashboard"}, {"units", tr.N("Units"), "swords"}, {"items", tr.N("Bag"), "layers"},
	{"gifts", tr.N("Gifts and login"), "gift"}, {"progression", tr.N("Adventure"), "map"},
}

func findTab(key string) (tab, bool) {
	for _, t := range tabs {
		if t.Key == key {
			return t, true
		}
	}
	return tab{}, false
}

// tabLink is a tab as the template displays it.
type tabLink struct {
	Href    string
	Label   string
	Icon    string
	Count   string
	Current bool
}

func (m *module) snapshot() *catalog.Snapshot {
	if m.cfg.Catalog == nil {
		return nil
	}
	return m.cfg.Catalog()
}

// thumb returns the address of a content thumbnail, "" if the file is missing.
func (m *module) thumb(rel string) string {
	if rel == "" || m.cfg.HasContent == nil || !m.cfg.HasContent(rel) {
		return ""
	}
	return "/content/" + rel
}

func displayName(p *admincore.PlayerSheet) string {
	if p.Username != "" {
		return p.Username
	}
	return p.ID
}

// page returns a page of the module, with the breadcrumb up to the player and the success
// message. title and last are in the language of the request.
func (m *module) page(r *http.Request, c *webadmin.Ctx, title string, sheet *admincore.PlayerSheet, last string) *web.Page {
	crumbs := []web.Crumb{{Label: c.T("Dashboard"), Href: "/"}, {Label: c.T("Players"), Href: "/players"}}
	if sheet != nil {
		crumbs = append(crumbs, web.Crumb{Label: displayName(sheet) + " (" + sheet.ID + ")", Href: "/players/" + url.PathEscape(sheet.ID)})
	}
	if last != "" {
		crumbs = append(crumbs, web.Crumb{Label: last})
	} else {
		crumbs[len(crumbs)-1].Href = ""
	}
	p := m.mux.NewPage(r, c, title, crumbs...)
	if msg, ok := notices[r.URL.Query().Get("ok")]; ok {
		p.Notice = c.Text(msg)
	}
	return p
}

// ---- List -----------------------------------------------------------------------------

type listRow struct {
	admincore.PlayerRow
	Href string
}

type pagination struct {
	Page, Pages, Total int
	Prev, Next         string
}

type listView struct {
	Rows        []listRow
	Total       int
	Q           string
	MinLevel    string
	MaxLevel    string
	Active      string
	Sandbox     string
	WithAccount bool
	Filtered    bool
	Online      int
	Pagination  pagination
}

var activeWindows = map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}

func (m *module) list(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	q := r.URL.Query()
	v := &listView{Q: strings.TrimSpace(q.Get("q")), MinLevel: strings.TrimSpace(q.Get("level_min")),
		MaxLevel: strings.TrimSpace(q.Get("level_max")), Active: q.Get("active"), Sandbox: q.Get("sandbox"), WithAccount: q.Get("username") == "1"}
	if len(v.Q) > 64 {
		v.Q = v.Q[:64]
	}
	v.Q = strings.ToValidUTF8(v.Q, "") // a character cut in two, or bytes that are no text: PostgreSQL refuses them
	f := admincore.PlayerFilter{Query: v.Q, WithAccount: v.WithAccount, Limit: pageSize}
	if n, err := strconv.ParseInt(v.MinLevel, 10, 64); err == nil && n > 0 {
		f.MinLevel = n
	} else {
		v.MinLevel = ""
	}
	if n, err := strconv.ParseInt(v.MaxLevel, 10, 64); err == nil && n > 0 {
		f.MaxLevel = n
	} else {
		v.MaxLevel = ""
	}
	if d, ok := activeWindows[v.Active]; ok {
		f.ActiveSince = m.svc.Now().Add(-d).Unix()
	} else {
		v.Active = ""
	}
	if v.Sandbox == "exclude" || v.Sandbox == "only" {
		f.Sandbox = v.Sandbox
	} else {
		v.Sandbox = ""
	}
	v.Filtered = v.Q != "" || f.MinLevel > 0 || f.MaxLevel > 0 || f.ActiveSince > 0 || f.WithAccount || f.Sandbox != ""
	page := 1
	if n, err := strconv.Atoi(q.Get("page")); err == nil && n > 1 {
		page = min(n, 1<<31/pageSize) // beyond: the offset would overflow
	}
	f.Offset = (page - 1) * pageSize
	p := m.page(r, c, c.T("Players"), nil, "")
	total, rows, err := m.svc.FilterPlayers(r.Context(), f)
	if err != nil {
		m.log.Error("players: list", "error", err)
		p.Problem = c.T("The player list is unavailable (see the server log).")
	}
	v.Total = total
	for _, row := range rows {
		v.Rows = append(v.Rows, listRow{PlayerRow: row, Href: "/players/" + url.PathEscape(row.ID)})
	}
	v.Online = len(m.svc.OnlinePlayers(0))
	pages := max((total+pageSize-1)/pageSize, 1)
	v.Pagination = pagination{Page: min(page, pages), Pages: pages, Total: total}
	link := func(n int) string {
		qs := url.Values{}
		for _, k := range []string{"q", "level_min", "level_max", "active", "username", "sandbox"} {
			if val := q.Get(k); val != "" {
				qs.Set(k, val)
			}
		}
		if n > 1 {
			qs.Set("page", strconv.Itoa(n))
		}
		if len(qs) == 0 {
			return "/players"
		}
		return "/players?" + qs.Encode()
	}
	if page > 1 {
		v.Pagination.Prev = link(min(page-1, pages))
	}
	if page < pages {
		v.Pagination.Next = link(page + 1)
	}
	p.Data = v
	m.mux.Render(w, r, http.StatusOK, "players/list", p)
}

// ---- Sheet ----------------------------------------------------------------------------

type stockRow struct {
	ID    string
	Name  string
	Thumb string
	Kind  string
	Count int64
	Extra int64
	Total int64
}

type invView struct {
	Items, Equipped, Bar, BonusBar, RaidBar []stockRow
	Keys, Medals, Tokens, TicketsV2         []stockRow
	Selectors, Arms                         []stockRow
	Stacks                                  int64
	Campaign                                string
	SummonerSP                              int64
}

type giftRow struct {
	admincore.Gift
	Kind   string
	Target string
}

type sheetView struct {
	// text puts a text of a package in the language of the request (Ctx.Text), for the tab
	// loaders; lang is the language of the request.
	text      func(i18n.Msg) string
	lang      string
	P         *admincore.PlayerSheet
	Name      string
	Tab       string
	TabLabel  string
	Tabs      []tabLink // the groups
	Pages     []tabLink // the pages of the current group, when it has several
	CanWrite  bool
	CanExport bool
	CanDelete bool
	CanAudit  bool
	Limits    admincore.Limits
	Form      url.Values
	Password  string
	Base      string // /players/<id>
	Failed    string // the rejected form, whose message is repeated next to it
	Problem   string

	// What guides the operator (identity.go, diagnosis.go, give.go, receipt.go).
	Card               *cardView
	ShopTab            bool   // the shop exists
	State              string // what the player is doing, in words
	Fight              string // name of the fight left open, "" without one
	EndSessionQuestion string
	Complaints         []complaintCard
	Diagnosis          *diagnosisView
	Give               *giveView
	Receipt            *receiptView
	Effect             *effectView

	Units         *unitsTab // Units tab (batch W5, units.go)
	Inv           *invView
	Gifts         []giftRow
	GiftKinds     []admincore.GiftKind
	Holdings      []admincore.Holding
	Progress      *admincore.Progress
	LastMission   string
	Account       *playeraccount.Account
	AccountLocked bool
	Device        *admincore.Device
	Transfers     []admincore.Transfer
	AuditLog      []audit.Record
	LastExport    int64
	ShopRows      []shopRow // Shop tab (batch B2, shop_tab.go)
}

// Value returns the value of a field sent back after a rejection ("" otherwise).
func (v *sheetView) Value(name string) string {
	if v.Form == nil {
		return ""
	}
	return v.Form.Get(name)
}

// Selected reports whether the field sent back after a rejection equals value.
func (v *sheetView) Selected(name, value string) bool { return v.Value(name) == value }

func (m *module) notFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, msg string) {
	p := m.page(r, c, c.T("Player not found"), nil, c.T("Not found"))
	p.Lead = c.T("Search for the player by name, id, Friend ID or username.")
	p.Problem = msg
	m.mux.Render(w, r, http.StatusNotFound, "players/not-found", p)
}

func (m *module) sheet(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, id, tabKey string, status int, res *result) {
	ctx := r.Context()
	t, ok := findTab(tabKey)
	if !ok || (t.Key == "shop" && m.cfg.Shop == nil) {
		m.notFound(w, r, c, c.T("This tab does not exist: summary, currencies, units, items, gifts, progression, account, shop or audit-log."))
		return
	}
	if !admincore.ValidPlayerID(id) {
		m.notFound(w, r, c, c.T("Invalid player id."))
		return
	}
	sheet, err := m.svc.GetPlayerSheet(ctx, id)
	if err != nil {
		if e := admincore.AsError(err); e != nil && e.Status == admincore.StatusNotFound {
			m.notFound(w, r, c, c.T("No player has the id \"%s\".", id))
			return
		}
		m.log.Error("players: sheet", "player", id, "error", err)
		p := m.page(r, c, c.T("Player"), nil, id)
		p.Lead = c.T("Search for the player by name, id, Friend ID or username.")
		p.Problem = c.T("The sheet is unavailable (see the server log).")
		m.mux.Render(w, r, http.StatusInternalServerError, "players/not-found", p)
		return
	}
	if t.Perm != "" && !c.Account.Can(t.Perm) {
		t, _ = findTab("")
		status = http.StatusForbidden
		res = &result{problem: c.T("The audit log is reserved for managers and owners.")}
	}
	v := m.newSheet(c, sheet, t)
	if err := m.load(r, v); err != nil {
		m.log.Error("players: tab", "player", id, "tab", t.Key, "error", err)
		if res == nil {
			res = &result{}
		}
		status = http.StatusInternalServerError
		res.problem = c.T("Part of the sheet is unavailable (see the server log).")
	}
	title := v.Name
	if t.Key != "" {
		title += " · " + c.Text(t.Label)
	}
	last := ""
	if t.Key != "" {
		last = c.Text(t.Label)
	}
	p := m.page(r, c, title, sheet, last)
	if res != nil {
		p.Problem = res.problem
		if res.notice != "" {
			p.Notice = res.notice
		}
		v.Password, v.Form, v.Failed, v.Problem = res.password, res.form, res.failed, res.problem
	}
	if t.Key == "" {
		// Loaded once the state is known: some repairs depend on it.
		m.state(r, c, v)
		m.loadDiagnosis(r, c, v)
	}
	m.dress(r, c, v, p)
	p.Data = v
	m.mux.Render(w, r, status, "players/sheet", p)
}

// newSheet returns a player's sheet (header, rights, tabs), with tab t current.
func (m *module) newSheet(c *webadmin.Ctx, sheet *admincore.PlayerSheet, t tab) *sheetView {
	lang := c.Lang
	if lang == "" {
		lang = webadmin.DefaultLang
	}
	v := &sheetView{text: c.Text, lang: lang, P: sheet, Name: displayName(sheet), Tab: t.Key, TabLabel: c.Text(t.Label),
		CanWrite: c.Account.Can(adminauth.PermPlayersWrite), CanExport: c.Account.Can(adminauth.PermPlayersExport),
		CanDelete: c.Account.Can(adminauth.PermPlayersDelete), CanAudit: c.Account.Can(adminauth.PermAudit),
		Limits: m.svc.Limits(), ShopTab: m.cfg.Shop != nil, Base: "/players/" + url.PathEscape(sheet.ID)}
	href := func(key string) string {
		if key == "" {
			return v.Base
		}
		return v.Base + "/" + key
	}
	for _, tb := range tabs {
		if tb.Group != t.Group || tb.Perm != "" && !c.Account.Can(tb.Perm) || tb.Key == "shop" && m.cfg.Shop == nil {
			continue
		}
		v.Pages = append(v.Pages, tabLink{Href: href(tb.Key), Label: c.Text(tb.Short), Current: tb.Key == t.Key})
	}
	if len(v.Pages) < 2 {
		v.Pages = nil
	}
	for _, g := range tabGroups {
		l := tabLink{Href: href(g.Key), Label: c.Text(g.Label), Icon: g.Icon, Current: g.Key == t.Group}
		switch g.Key {
		case "units":
			l.Count = web.Number(lang, sheet.UnitsOwned)
		case "items":
			l.Count = web.Number(lang, sheet.WarehouseStacks)
		case "gifts":
			if sheet.GiftsUnclaimed > 0 {
				l.Count = web.Number(lang, sheet.GiftsUnclaimed)
			}
		}
		v.Tabs = append(v.Tabs, l)
	}
	return v
}

// load loads the data of the tab.
func (m *module) load(r *http.Request, v *sheetView) error {
	ctx, id, snap := r.Context(), v.P.ID, m.snapshot()
	switch v.Tab {
	case "units":
		return m.loadUnits(r, v)
	case "items":
		inv, err := m.svc.PlayerInventory(ctx, id)
		if err != nil {
			return err
		}
		v.Inv = m.inventoryView(v.text, inv, snap)
		v.Holdings = admincore.Holdings
	case "gifts":
		gifts, err := m.svc.ListGifts(ctx, id, 200)
		if err != nil {
			return err
		}
		for _, g := range gifts {
			v.Gifts = append(v.Gifts, giftRow{Gift: g, Kind: giftKindLabel(v.text, g), Target: m.giftTarget(g, snap)})
		}
		v.GiftKinds = admincore.GiftKinds
	case "progression":
		pr, err := m.svc.PlayerProgress(ctx, id)
		if err != nil {
			return err
		}
		v.Progress = &pr
		if pr.LastMissionID > 0 {
			v.LastMission = "#" + strconv.FormatInt(pr.LastMissionID, 10)
			if snap != nil {
				if ms, ok := snap.Mission(int32(pr.LastMissionID)); ok && ms.Name != "" {
					v.LastMission = ms.Name + " (" + strconv.FormatInt(pr.LastMissionID, 10) + ")"
				}
			}
		}
	case "account":
		acc, err := m.svc.PlayerAccount(ctx, id)
		if e := admincore.AsError(err); err != nil && (e == nil || e.Code != "no_account") {
			return err
		}
		v.Account = acc
		if acc != nil {
			v.AccountLocked = acc.LockedUntil > m.svc.Now().Unix()
		}
		if v.Device, v.Transfers, err = m.svc.PlayerDevices(ctx, id); err != nil {
			return err
		}
		if v.LastExport, err = m.svc.LastExport(ctx, id); err != nil {
			return err
		}
	case "shop":
		return m.loadShop(r, v) // batch B2: shop_tab.go
	case "audit-log":
		recs, err := m.svc.PlayerAuditLog(ctx, id, 100)
		if err != nil {
			return err
		}
		v.AuditLog = recs
	}
	return nil
}

var itemKinds = map[int32]i18n.Msg{1: tr.N("item"), 2: tr.N("material"), 3: tr.N("sphere"), 4: tr.N("evolution"),
	5: tr.N("booster"), 6: tr.N("forged sphere")}

func (m *module) itemRows(text func(i18n.Msg) string, list []admincore.Stock, snap *catalog.Snapshot) []stockRow {
	out := []stockRow{}
	for _, st := range list {
		row := stockRow{ID: st.ID, Name: "#" + st.ID, Count: st.Count, Extra: st.Extra, Total: st.Total}
		if n, err := strconv.ParseInt(st.ID, 10, 32); err == nil && snap != nil {
			if it, ok := snap.Item(int32(n)); ok {
				if it.Name != "" {
					row.Name = it.Name
				}
				if k, ok := itemKinds[it.Type]; ok {
					row.Kind = text(k)
				}
				row.Thumb = m.thumb(it.Thumb())
			}
		}
		out = append(out, row)
	}
	return out
}

func plainRows(list []admincore.Stock, name func(id string) string) []stockRow {
	out := []stockRow{}
	for _, st := range list {
		row := stockRow{ID: st.ID, Name: st.ID, Count: st.Count, Extra: st.Extra}
		if name != nil {
			if n := name(st.ID); n != "" {
				row.Name = n
			}
		}
		out = append(out, row)
	}
	return out
}

// giftRows names the stocks the catalog does not hold, with their picture (admincore.GiftName).
func (m *module) giftRows(list []admincore.Stock, kind string) []stockRow {
	out := plainRows(list, func(id string) string {
		name, _ := admincore.GiftName(kind, id)
		return name
	})
	for i := range out {
		if _, rel := admincore.GiftName(kind, out[i].ID); rel != "" {
			out[i].Thumb = m.thumb(rel)
		}
	}
	return out
}

func (m *module) inventoryView(text func(i18n.Msg) string, inv admincore.Inventory, snap *catalog.Snapshot) *invView {
	v := &invView{Items: m.itemRows(text, inv.Items, snap), Equipped: m.itemRows(text, inv.Equipped, snap), Bar: m.itemRows(text, inv.Bar, snap),
		BonusBar: m.itemRows(text, inv.BonusBar, snap), RaidBar: m.itemRows(text, inv.RaidBar, snap), Stacks: inv.Stacks,
		Campaign: inv.Campaign, SummonerSP: inv.SummonerSP}
	v.Keys, v.Medals = m.giftRows(inv.Keys, "dungeon_key"), m.giftRows(inv.Medals, "medal")
	v.Tokens = plainRows(inv.Tokens, func(id string) string {
		if n, err := strconv.ParseInt(id, 10, 32); err == nil && snap != nil {
			if name := snap.TokenName(int32(n)); !strings.HasPrefix(name, "#") {
				return name
			}
		}
		return ""
	})
	for i := range v.Tokens {
		if n, err := strconv.ParseInt(v.Tokens[i].ID, 10, 32); err == nil {
			v.Tokens[i].Thumb = m.thumb(catalog.TokenThumb(int32(n)))
		}
	}
	v.TicketsV2 = m.giftRows(inv.TicketsV2, "summon_ticket_v2")
	v.Selectors = m.giftRows(inv.Selectors, "selector_ticket")
	v.Arms = m.giftRows(inv.Arms, "summoner_arm")
	return v
}

func giftKindLabel(text func(i18n.Msg) string, g admincore.Gift) string {
	if k, ok := admincore.FindGiftKind(g.Type); ok {
		return text(k.Label)
	}
	return text(tr.M("type %d (unknown)", g.PresentType))
}

func (m *module) giftTarget(g admincore.Gift, snap *catalog.Snapshot) string {
	if g.ID == "" || snap == nil {
		return g.ID
	}
	n, err := strconv.ParseInt(g.ID, 10, 32)
	if err != nil {
		return g.ID
	}
	switch g.Type {
	case "unit":
		return snap.UnitName(int32(n)) + " (" + g.ID + ")"
	case "item", "material", "sphere":
		return snap.ItemName(int32(n)) + " (" + g.ID + ")"
	case "event_token":
		return snap.TokenName(int32(n)) + " (" + g.ID + ")"
	}
	if name, _ := admincore.GiftName(g.Type, g.ID); name != "" {
		return name + " (" + g.ID + ")"
	}
	return g.ID
}

// EnergyFullIn returns the time until energy is full ("12 min"), "" if it is full or
// unknown.
func (v *sheetView) EnergyFullIn() string {
	s := v.P.EnergySecondsUntilFull
	if !v.P.EnergyKnown || s <= 0 {
		return ""
	}
	if s < 3600 {
		return strconv.FormatInt((s+59)/60, 10) + " min"
	}
	return strconv.FormatInt(s/3600, 10) + " h " + strconv.FormatInt((s%3600)/60, 10) + " min"
}

// ExpPct returns the share of the tier already done, from 0 to 100.
func (v *sheetView) ExpPct() float64 {
	if v.P.LevelInfo.Next <= 0 {
		return 0
	}
	return min(max(float64(v.P.Exp)*100/float64(v.P.LevelInfo.Next), 0), 100)
}

// EnergyPct returns the share of the energy left, from 0 to 100.
func (v *sheetView) EnergyPct() float64 {
	if v.P.LevelInfo.EnergyMax <= 0 {
		return 0
	}
	return min(max(float64(v.P.Energy)*100/float64(v.P.LevelInfo.EnergyMax), 0), 100)
}
