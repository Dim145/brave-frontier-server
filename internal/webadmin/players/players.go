// Package players is the "Players" module of the web admin (batch W4,
// docs/web/players.md): list and search, tabbed player sheet, audited changes,
// bf-player/1 export and deletion.
//
//	GET  /players                         list: search (id, name, Friend ID, username, gumi) and filters
//	GET  /players/{id}[/{onglet}]         sheet: summary, currencies, units, items, gifts,
//	                                      progress, account, shop (batch B2, with
//	                                      Config.Shop), log
//	POST /players/{id}/{currencies,counters,level,exp,energy,name,items,inventory,gifts,
//	     gifts/{pid}/remove,account/password,account/username,account/delete,session}
//	                                      writes (players.write)
//	GET, POST /players/{id}/give          the composer "Give…" (give.go)
//	POST /players/{id}/undo               undo of the last write (receipt.go)
//	POST /players/{id}/export             export (players.export, re-authentication)
//	GET  /players/{id}/delete          deletion page (players.delete)
//	POST /players/{id}/delete          deletion (players.delete, re-authentication)
//	GET  /players/{id}/units/{uid}       one unit (batch W5, units.go)
//	POST /players/{id}/units/give      giving units: Presents box or direct (players.write)
//	POST /players/{id}/units/{uid}/{edit,delete}
//	                                      edit, deletion (players.write)
//
// All writes go through internal/admincore (short transaction, game lock, audit in the
// transaction). A rejection is shown under the sheet header, with no effect on the
// database; a success redirects (POST then GET) with a message.
package players

import (
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/catalog"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/shop"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

//go:embed templates/*.html
var templatesFS embed.FS

// Config is what the module reads from the server.
type Config struct {
	Engine  *web.Engine
	Service *admincore.Service
	// Catalog returns the catalog snapshot (names, rarities, thumbnails); nil: ids only.
	Catalog func() *catalog.Snapshot
	// HasContent reports whether the file content/<rel> exists; nil: no thumbnail.
	HasContent func(rel string) bool
	// Shop is the shop (docs/web/shop.md, batch B2): the "Shop" tab, the player's
	// purchases (shop_tab.go); nil: no tab.
	Shop *shop.Service
	// Diag answers "What is happening?" (diagnosis.go); nil: the page says it is unavailable.
	Diag *diag.Service
	Log  *slog.Logger
}

type module struct {
	cfg Config
	svc *admincore.Service
	log *slog.Logger
	mux *webadmin.Mux
	// undoing: one undo at a time (receipt.go).
	undoing sync.Mutex
}

// Module is the "Players" module, to be registered by cmd/bfserver/web_players.go; it
// replaces the "coming soon" page with the same id.
func Module(cfg Config) webadmin.Module {
	m := &module{cfg: cfg, svc: cfg.Service, log: cfg.Log}
	if m.log == nil {
		m.log = slog.Default()
	}
	if cfg.Engine != nil {
		sub, _ := fs.Sub(templatesFS, "templates")
		if err := cfg.Engine.AddPages(string(tr), sub, "internal/webadmin/players/templates"); err != nil {
			panic("players module: " + err.Error())
		}
	}
	return webadmin.Module{ID: "players", Group: webadmin.GroupTop, Label: tr.N("Players"), Icon: "users", Path: "/players",
		Order: 10, Perm: adminauth.PermView, Mount: m.mount, Domain: tr,
		Tasks: []webadmin.TaskEntry{{Group: webadmin.TaskPlayers, Order: 10}}}
}

func (m *module) mount(mux *webadmin.Mux) {
	m.mux = mux
	view, write := adminauth.PermView, adminauth.PermPlayersWrite
	mux.Page("/players", view, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) { m.list(w, r, c) })
	mux.Page("/players/{id}", view, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		m.sheet(w, r, c, r.PathValue("id"), "", http.StatusOK, nil)
	})
	mux.Page("/players/{id}/{tab}", view, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		m.sheet(w, r, c, r.PathValue("id"), r.PathValue("tab"), http.StatusOK, nil)
	})
	for _, a := range []struct {
		path   string
		tab    string
		action string // audit action of a badly filled form (rejection before admincore)
		fn     func(r *http.Request, c *webadmin.Ctx, id string) (string, *result)
	}{
		{"currencies", "currencies", "players.currencies.update", m.currencies}, {"counters", "currencies", "players.counters.update", m.counters},
		{"level", "currencies", "players.level.update", m.level}, {"exp", "currencies", "players.level.update", m.exp},
		{"energy", "currencies", "players.energy.refill", m.energy}, {"name", "account", "players.name.update", m.rename},
		{"items", "items", "players.items.update", m.item}, {"inventory", "items", "players.inventory.update", m.holding},
		{"gifts", "gifts", "players.gift.send", m.gift}, {"gifts/{pid}/remove", "gifts", "players.gift.withdraw", m.giftDelete},
		{"account/password", "account", "players.account.password.reset", m.accountPassword},
		{"account/username", "account", "players.account.rename", m.accountRename},
		{"account/delete", "account", "players.account.delete", m.accountDelete},
		{"session", "account", "players.session.end", m.endSession},
	} {
		a := a
		mux.Action("/players/{id}/"+a.path, write, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
			id := r.PathValue("id")
			ok, res := a.fn(r, c, id)
			if res != nil {
				if res.audit {
					// A rejection before admincore (invalid input) is logged too.
					mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: a.action, TargetKind: "player",
						TargetID: id, Result: audit.ResultRefused, Summary: i18n.Encode(tr.N("form rejected")), Error: res.auditErr})
				}
				if res.problem != "" {
					res.failed = a.path[strings.LastIndex(a.path, "/")+1:]
				}
				m.sheet(w, r, c, id, a.tab, res.status, res)
				return
			}
			back := "/players/" + url.PathEscape(id)
			if a.tab != "" {
				back += "/" + a.tab
			}
			http.Redirect(w, r, back+"?ok="+ok+m.entryQuery(r, c, id, ok), http.StatusSeeOther)
		})
	}
	mux.Sensitive("/players/{id}/export", adminauth.PermPlayersExport, m.export)
	mux.Page("/players/{id}/delete", adminauth.PermPlayersDelete, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		m.deletePage(w, r, c, http.StatusOK, "")
	})
	mux.Sensitive("/players/{id}/delete", adminauth.PermPlayersDelete, func(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
		m.delete(w, r, c)
	})
	m.mountUnits(mux) // batch W5: units.go
	m.mountGive(mux)  // give.go, receipt.go
}

// ---- Messages -------------------------------------------------------------------------

// notices holds the success messages (?ok=<code> after the redirect).
var notices = map[string]i18n.Msg{
	"currencies":      tr.N("Currencies changed. The change is written to the audit log."),
	"counters":        tr.N("Counters changed. The change is written to the audit log."),
	"level":           tr.N("Level and EXP changed. The change is written to the audit log."),
	"exp":             tr.N("EXP added by the game's rule. The change is written to the audit log."),
	"exp-level":       tr.N("EXP added: the player gained at least one level; energy and arena orbs refilled."),
	"energy":          tr.N("Energy refilled."),
	"name":            tr.N("Display name changed."),
	"item":            tr.N("Item changed; the item storage is reconciled (gme.SyncWarehouse)."),
	"item-gift":       tr.N("Item sent to the Presents box: the player claims it in the game."),
	"inventory":       tr.N("Inventory changed."),
	"gift":            tr.N("Gift sent to the player's box."),
	"gift-removed":    tr.N("Gift removed from the box."),
	"username":        tr.N("Username changed."),
	"account-deleted": tr.N("Username account deleted: the player keeps their game data."),
	"password":        tr.N("Password of the username account changed."),
	"session":         tr.N("Session ended: the game shows \"session expired\" and restarts for the player."),
	"session-none":    tr.N("No open session: nothing to end."),
	"unchanged":       tr.N("Nothing changed: the requested values are already the player's."),
	"deleted":         tr.N("Player deleted. The deletion is written to the audit log."),
}

// result is the outcome of a write that is rejected or to be shown without a redirect.
type result struct {
	status   int
	problem  string // in the language of the request
	auditErr string // the problem stored in the audit log (i18n.Encode), module rejections only
	notice   string
	password string // generated password, shown once
	form     url.Values
	audit    bool   // module rejection (input), to be logged; those of admincore already are
	failed   string // the rejected form ("currencies", "remove"…): its message is repeated next to it
}

// fail returns an admin rejection (plain message) or an error (500, without detail).
func (m *module) fail(r *http.Request, c *webadmin.Ctx, err error) *result {
	res := &result{status: http.StatusInternalServerError, form: r.PostForm}
	if e := admincore.AsError(err); e != nil {
		res.problem = c.Localize(e)
		switch e.Status {
		case admincore.StatusNotFound:
			res.status = http.StatusNotFound
		case admincore.StatusConflict:
			res.status = http.StatusConflict
		case admincore.StatusUnavailable:
			res.status = http.StatusServiceUnavailable
		default:
			res.status = http.StatusUnprocessableEntity
		}
		return res
	}
	m.log.Error("players: write failed", "path", r.URL.Path, "error", err)
	res.problem = c.T("Internal error: nothing was changed (see the server log).")
	return res
}

// invalidForm returns a module rejection (input): shown in the language of the request,
// logged language-neutral.
func invalidForm(r *http.Request, c *webadmin.Ctx, msg i18n.Msg) *result {
	return &result{status: http.StatusUnprocessableEntity, problem: c.Text(msg), auditErr: i18n.Encode(msg), form: r.PostForm, audit: true}
}

// ---- Forms ----------------------------------------------------------------------------

// parseChange returns an operation (add, remove, set) and its value; nil if the operation
// is empty. The message (non-zero) is that of a badly filled field; label is an i18n.Msg or a
// name shown as it is.
func parseChange(r *http.Request, name string, label any) (*admincore.Change, i18n.Msg) {
	op := r.PostFormValue(name + "_op")
	raw := strings.TrimSpace(strings.NewReplacer(" ", "", " ", "", " ", "").Replace(r.PostFormValue(name + "_val")))
	if op == "" {
		return nil, i18n.Msg{}
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return nil, tr.M("%s: a positive whole number is expected.", label)
	}
	switch op {
	case "add":
		return &admincore.Change{Delta: &v}, i18n.Msg{}
	case "remove":
		d := -v
		return &admincore.Change{Delta: &d}, i18n.Msg{}
	case "set":
		return &admincore.Change{Set: &v}, i18n.Msg{}
	}
	return nil, tr.M("%s: unknown operation.", label)
}

func formInt(r *http.Request, name string) (int64, bool) {
	v, err := strconv.ParseInt(strings.TrimSpace(r.PostFormValue(name)), 10, 64)
	return v, err == nil
}

func reason(r *http.Request) string { return strings.TrimSpace(r.PostFormValue("reason")) }

func actor(c *webadmin.Ctx) admincore.Actor {
	return admincore.AdminActor(c.Account.ID, c.Account.Login, c.IP)
}

// ---- Writes ---------------------------------------------------------------------------

func (m *module) currencies(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	var req admincore.CurrencyChange
	var bad i18n.Msg
	for _, f := range []struct {
		name  string
		label any
		dst   **admincore.Change
	}{{"gems", tr.N("Gems"), &req.Gems}, {"zel", "Zel", &req.Zel}, {"karma", "Karma", &req.Karma}} {
		ch, msg := parseChange(r, f.name, f.label)
		if !msg.IsZero() && bad.IsZero() {
			bad = msg
		}
		*f.dst = ch
	}
	if !bad.IsZero() {
		return "", invalidForm(r, c, bad)
	}
	req.Reason = reason(r)
	before, after, err := m.svc.ChangeCurrency(r.Context(), actor(c), id, req)
	if err != nil {
		return "", m.fail(r, c, err)
	}
	return changedCode("currencies", before, after), nil
}

func changedCode(code string, before, after admincore.Balances) string {
	for k, v := range before {
		if after[k] != v {
			return code
		}
	}
	return "unchanged"
}

func (m *module) counters(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	var req admincore.CounterChange
	var bad i18n.Msg
	for _, f := range []struct {
		name  string
		label i18n.Msg
		dst   **admincore.Change
	}{{"honor", tr.N("Honor"), &req.Honor}, {"tickets", tr.N("Summon tickets"), &req.SummonTickets},
		{"colosseum", tr.N("Colosseum tickets"), &req.ColosseumTickets}, {"unit_slots", tr.N("Unit slots"), &req.UnitSlots},
		{"warehouse", tr.N("Item storage slots"), &req.WarehouseSlots}} {
		ch, msg := parseChange(r, f.name, f.label)
		if !msg.IsZero() && bad.IsZero() {
			bad = msg
		}
		*f.dst = ch
	}
	if !bad.IsZero() {
		return "", invalidForm(r, c, bad)
	}
	req.Reason = reason(r)
	before, after, err := m.svc.ChangeCounters(r.Context(), actor(c), id, req)
	if err != nil {
		return "", m.fail(r, c, err)
	}
	return changedCode("counters", before, after), nil
}

func (m *module) level(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	level, ok1 := formInt(r, "level")
	exp, ok2 := formInt(r, "level_exp")
	if strings.TrimSpace(r.PostFormValue("level_exp")) == "" {
		exp, ok2 = 0, true
	}
	if !ok1 || !ok2 {
		return "", invalidForm(r, c, tr.N("Level and EXP: whole numbers are expected."))
	}
	res, err := m.svc.SetLevel(r.Context(), actor(c), id, level, exp, reason(r))
	if err != nil {
		return "", m.fail(r, c, err)
	}
	if res.BeforeLevel == res.AfterLevel && res.BeforeExp == res.AfterExp {
		return "unchanged", nil
	}
	return "level", nil
}

func (m *module) exp(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	exp, ok := formInt(r, "exp")
	if !ok {
		return "", invalidForm(r, c, tr.N("EXP to add: a whole number is expected."))
	}
	res, err := m.svc.AddExp(r.Context(), actor(c), id, exp, reason(r))
	if err != nil {
		return "", m.fail(r, c, err)
	}
	if res.Leveled {
		return "exp-level", nil
	}
	return "exp", nil
}

func (m *module) energy(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	if err := m.svc.RefillEnergy(r.Context(), actor(c), id, reason(r)); err != nil {
		return "", m.fail(r, c, err)
	}
	return "energy", nil
}

func (m *module) rename(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	old, err := m.svc.RenamePlayer(r.Context(), actor(c), id, r.PostFormValue("name"), reason(r))
	if err != nil {
		return "", m.fail(r, c, err)
	}
	if old == strings.TrimSpace(r.PostFormValue("name")) {
		return "unchanged", nil
	}
	return "name", nil
}

// giftKindOfItem returns the gift type of an item according to item_type (3 and 6: sphere;
// 2: material; otherwise item).
func giftKindOfItem(t int32) string {
	switch t {
	case 3, 6:
		return "sphere"
	case 2:
		return "material"
	}
	return "item"
}

// pickedID returns the id chosen by an entity picker (hidden field filled by the script),
// or typed in the visible field (without script).
func pickedID(r *http.Request, name string) string {
	if v := strings.TrimSpace(r.PostFormValue(name)); v != "" {
		return v
	}
	return strings.TrimSpace(r.PostFormValue(name + "_q"))
}

func (m *module) item(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	itemID, err := strconv.ParseInt(pickedID(r, "item_id"), 10, 64)
	if err != nil || itemID <= 0 {
		return "", invalidForm(r, c, tr.N("Item: pick an item (or type its id)."))
	}
	ch, msg := parseChange(r, "item", tr.N("Quantity"))
	if !msg.IsZero() {
		return "", invalidForm(r, c, msg)
	}
	if ch == nil {
		return "", invalidForm(r, c, tr.N("Quantity: pick an operation."))
	}
	if r.PostFormValue("mode") != "direct" {
		// The Presents box, by default (Q11): the game applies its rules on withdrawal.
		if ch.Delta == nil || *ch.Delta <= 0 {
			return "", invalidForm(r, c, tr.N("The Presents box only adds: to remove or set a quantity, choose \"directly\"."))
		}
		kind := "item"
		if snap := m.snapshot(); snap != nil {
			if it, ok := snap.Item(int32(itemID)); ok {
				kind = giftKindOfItem(it.Type)
			}
		}
		count := *ch.Delta
		if _, err := m.svc.SendGift(r.Context(), actor(c), id, admincore.GiftRequest{Type: kind,
			ID: strconv.FormatInt(itemID, 10), Count: &count, Description: r.PostFormValue("text")}); err != nil {
			return "", m.fail(r, c, err)
		}
		return "item-gift", nil
	}
	before, after, err := m.svc.ChangeItem(r.Context(), actor(c), id, itemID, *ch, reason(r))
	if err != nil {
		return "", m.fail(r, c, err)
	}
	if before == after {
		return "unchanged", nil
	}
	return "item", nil
}

func (m *module) holding(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	ch, msg := parseChange(r, "holding", tr.N("Value"))
	if !msg.IsZero() {
		return "", invalidForm(r, c, msg)
	}
	if ch == nil {
		return "", invalidForm(r, c, tr.N("Value: pick an operation."))
	}
	before, after, err := m.svc.ChangeHolding(r.Context(), actor(c), id, r.PostFormValue("kind"), r.PostFormValue("target_id"), *ch, reason(r))
	if err != nil {
		return "", m.fail(r, c, err)
	}
	if before == after {
		return "unchanged", nil
	}
	return "inventory", nil
}

func (m *module) gift(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	req := admincore.GiftRequest{Type: r.PostFormValue("type"), ID: strings.TrimSpace(r.PostFormValue("target_id")),
		Description: strings.TrimSpace(r.PostFormValue("text"))}
	if raw := strings.TrimSpace(r.PostFormValue("count")); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return "", invalidForm(r, c, tr.N("Count: an integer is expected."))
		}
		req.Count = &n
	}
	if _, err := m.svc.SendGift(r.Context(), actor(c), id, req); err != nil {
		return "", m.fail(r, c, err)
	}
	return "gift", nil
}

func (m *module) giftDelete(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	pid, err := strconv.ParseInt(r.PathValue("pid"), 10, 64)
	if err != nil {
		return "", &result{status: http.StatusNotFound, problem: c.T("Unknown gift.")}
	}
	if err := m.svc.DeleteGift(r.Context(), actor(c), id, pid); err != nil {
		return "", m.fail(r, c, err)
	}
	return "gift-removed", nil
}

func (m *module) accountPassword(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	generate := r.PostFormValue("roll") == "1"
	_, pw, err := m.svc.SetAccountPassword(r.Context(), actor(c), id, r.PostFormValue("password"), generate, reason(r))
	if err != nil {
		return "", m.fail(r, c, err)
	}
	if generate && pw != "" {
		// Shown once, without a redirect (it never goes into an address).
		return "", &result{status: http.StatusOK, notice: c.T("Password generated for the username account: write it down now, it will not be shown again."), password: pw}
	}
	return "password", nil
}

func (m *module) accountRename(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	if _, _, err := m.svc.RenameAccount(r.Context(), actor(c), id, r.PostFormValue("username"), reason(r)); err != nil {
		return "", m.fail(r, c, err)
	}
	return "username", nil
}

func (m *module) accountDelete(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	if _, err := m.svc.DeleteAccount(r.Context(), actor(c), id, reason(r)); err != nil {
		return "", m.fail(r, c, err)
	}
	return "account-deleted", nil
}

func (m *module) endSession(r *http.Request, c *webadmin.Ctx, id string) (string, *result) {
	ended, err := m.svc.EndSession(r.Context(), actor(c), id, reason(r))
	if err != nil {
		return "", m.fail(r, c, err)
	}
	if !ended {
		return "session-none", nil
	}
	return "session", nil
}

// ---- Export and deletion --------------------------------------------------------------

func (m *module) export(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id := r.PathValue("id")
	data, name, err := m.svc.ExportPlayer(r.Context(), actor(c), id)
	if err != nil {
		res := m.fail(r, c, err)
		m.sheet(w, r, c, id, "account", res.status, res)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

type deleteView struct {
	P          *admincore.PlayerSheet
	Counts     []admincore.TableCount
	LastExport int64
	ExportOK   bool
	CanExport  bool
	Freshness  int64 // minutes
}

func (m *module) deletePage(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, problem string) {
	id := r.PathValue("id")
	sheet, err := m.svc.GetPlayerSheet(r.Context(), id)
	if err != nil {
		m.sheet(w, r, c, id, "", http.StatusNotFound, m.fail(r, c, err))
		return
	}
	counts, err := m.svc.PlayerRowCounts(r.Context(), id)
	if err == nil {
		var last int64
		last, err = m.svc.LastExport(r.Context(), id)
		v := &deleteView{P: sheet, Counts: counts, LastExport: last, CanExport: c.Account.Can(adminauth.PermPlayersExport),
			Freshness: int64(admincore.ExportFreshness / time.Minute)}
		v.ExportOK = last > 0 && m.svc.Now().Unix()-last <= int64(admincore.ExportFreshness/time.Second)
		if err == nil {
			p := m.page(r, c, c.T("Delete %s", displayName(sheet)), sheet, c.T("Delete"))
			p.Lead = c.T("For good, and only after an export of their data.")
			p.Problem = problem
			p.Data = v
			m.mux.Render(w, r, status, "players/delete", p)
			return
		}
	}
	m.log.Error("players: deletion page", "player", id, "error", err)
	m.sheet(w, r, c, id, "account", http.StatusInternalServerError, &result{problem: c.T("Internal error (see the server log).")})
}

func (m *module) delete(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id := r.PathValue("id")
	if strings.TrimSpace(r.PostFormValue("confirm")) != id {
		msg := tr.M("Confirmation: type the player's id exactly (%s).", id)
		m.mux.Auth().WriteAudit(r.Context(), c.Account, c.IP, audit.Entry{Action: "players.delete", TargetKind: "player",
			TargetID: id, Result: audit.ResultRefused, Summary: i18n.Encode(tr.N("wrong typed confirmation")), Error: i18n.Encode(msg)})
		m.deletePage(w, r, c, http.StatusUnprocessableEntity, c.Text(msg))
		return
	}
	_, err := m.svc.DeletePlayer(r.Context(), actor(c), id, admincore.DeleteOptions{DropDevice: r.PostFormValue("device") == "delete",
		Reason: reason(r)})
	if err != nil {
		res := m.fail(r, c, err)
		m.deletePage(w, r, c, res.status, res.problem)
		return
	}
	http.Redirect(w, r, "/players?ok=deleted", http.StatusSeeOther)
}
