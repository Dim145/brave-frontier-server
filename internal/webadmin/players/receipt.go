package players

// After a write (docs/web/players.md § "Receipt and undo"): the redirect carries the id of its
// audit entry (?entry=), and the page says from that entry what changed, who did it and why,
// when the player will see it, and offers to undo it when the way back is safe.
//
//	POST /players/{id}/undo   the inverse of an audited write (entry=): currencies, and gifts
//	                          still unclaimed; written and audited as any other change

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/admincore"
	"bfserver/internal/audit"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// receiptWindow is how many of the player's latest log entries a receipt or an undo may name.
const receiptWindow = 100

// undoReason marks the entry that undoes another one (its reason in the audit log); it is
// also how an entry already undone is recognised.
func undoReason(entry int64) string { return "undo of log entry " + strconv.FormatInt(entry, 10) }

func isUndo(reason string) bool { return strings.HasPrefix(reason, "undo of log entry ") }

// receiptView is the last write, as a receipt.
type receiptView struct {
	Text, Note string
	Undo       string            // address of the undo form, "" when there is none
	Fields     map[string]string // its hidden fields
}

// effectView is "When will they see it?".
type effectView struct {
	Key, Note string
	EndButton bool   // ending the session makes them see it sooner
	EndCost   string // what it costs
}

// entryQuery returns "&entry=<id>" for the write the account has just made on the player, ""
// if it left no entry; ok is the code of the outcome (nothing is written for "unchanged").
func (m *module) entryQuery(r *http.Request, c *webadmin.Ctx, id, ok string) string {
	if ok == "unchanged" || ok == "session-none" {
		return ""
	}
	recs, err := m.svc.PlayerAuditLog(r.Context(), id, 5)
	if err != nil {
		m.log.Error("players: receipt", "player", id, "error", err)
		return ""
	}
	for _, rec := range recs {
		if m.own(c, &rec) && rec.Result == audit.ResultOK {
			return "&entry=" + strconv.FormatInt(rec.ID, 10)
		}
	}
	return ""
}

func (m *module) own(c *webadmin.Ctx, rec *audit.Record) bool {
	return rec.ActorKind == audit.ActorAdmin && rec.ActorID == strconv.FormatInt(c.Account.ID, 10)
}

// findEntry returns an entry of the player's log, nil if it is not among the latest ones; recs
// are those entries.
func (m *module) findEntry(r *http.Request, id, entry string) (rec *audit.Record, recs []audit.Record, err error) {
	n, err := strconv.ParseInt(entry, 10, 64)
	if err != nil || n <= 0 {
		return nil, nil, nil
	}
	recs, err = m.svc.PlayerAuditLog(r.Context(), id, receiptWindow)
	for i := range recs {
		if recs[i].ID == n {
			return &recs[i], recs, err
		}
	}
	return nil, recs, err
}

// fields reads the JSON of an entry.
func fields(s string) map[string]any {
	out := map[string]any{}
	if s != "" {
		d := json.NewDecoder(strings.NewReader(s))
		d.UseNumber()
		_ = d.Decode(&out)
	}
	return out
}

func intOf(v any) (int64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := n.Int64()
	return i, err == nil
}

func textOf(v any) string { s, _ := v.(string); return s }

// currencyMove is the change of one currency in an entry.
type currencyMove struct {
	Name          string
	Before, After int64
	Max           int64
}

// currencyMoves returns the currencies an entry changed.
func currencyMoves(rec *audit.Record) (out []currencyMove) {
	before, after := fields(rec.BeforeJSON), fields(rec.AfterJSON)
	for _, col := range admincore.Currencies {
		b, ok1 := intOf(before[col.Name])
		a, ok2 := intOf(after[col.Name])
		if ok1 && ok2 && a != b {
			out = append(out, currencyMove{col.Name, b, a, col.Max})
		}
	}
	return out
}

// presentIDs returns the presents an entry put in the box.
func presentIDs(rec *audit.Record) (out []int64) {
	after := fields(rec.AfterJSON)
	if id, ok := intOf(after["present_id"]); ok {
		out = append(out, id)
	}
	list, _ := after["gifts"].([]any)
	for _, x := range list {
		if id, ok := intOf(x); ok {
			out = append(out, id)
		}
	}
	return out
}

// amount returns a quantity of a currency in words.
func amount(kind string, n int64) i18n.Msg {
	switch kind {
	case "gems":
		if n == 1 {
			return tr.N("1 gem")
		}
		return tr.M("%s gems", i18n.Num(n))
	case "zel":
		return tr.M("%s zel", i18n.Num(n))
	}
	return tr.M("%s karma", i18n.Num(n))
}

// giftWords returns the content of a gift in words: "5 gems", "2 × Cure".
func (m *module) giftWords(kind, id string, n int64) i18n.Msg {
	snap := m.snapshot()
	num, _ := strconv.ParseInt(id, 10, 32)
	name := ""
	switch kind {
	case "gems", "zel", "karma":
		return amount(kind, n)
	case "unit":
		if snap != nil {
			name = snap.UnitName(int32(num))
		}
	case "item", "material", "sphere":
		if snap != nil {
			name = snap.ItemName(int32(num))
		}
	default:
		name, _ = admincore.GiftName(kind, id)
	}
	if name == "" {
		k, ok := admincore.FindGiftKind(kind)
		if !ok {
			return tr.M("%s × %s", i18n.Num(n), "#"+id)
		}
		if id == "" {
			return tr.M("%s × %s", i18n.Num(n), k.Label)
		}
		return tr.M("%s × %s %s", i18n.Num(n), k.Label, "#"+id)
	}
	return tr.M("%s × %s", i18n.Num(n), name)
}

// loadReceipt fills the receipt and the effect of ?entry=, for the account that wrote it.
func (m *module) loadReceipt(r *http.Request, c *webadmin.Ctx, v *sheetView, notice string) {
	rec, recs, err := m.findEntry(r, v.P.ID, r.URL.Query().Get("entry"))
	if err != nil {
		m.log.Error("players: receipt", "player", v.P.ID, "error", err)
	}
	if rec == nil || !m.own(c, rec) || rec.Result != audit.ResultOK {
		return
	}
	before, after := fields(rec.BeforeJSON), fields(rec.AfterJSON)
	reason := textOf(after["reason"])
	var texts []string
	var why i18n.Msg // why there is no undo
	undo := false
	switch moves, presents := currencyMoves(rec), presentIDs(rec); {
	case len(moves) > 0:
		for _, x := range moves {
			if x.After > x.Before {
				texts = append(texts, c.T("More: %s (%s → %s).", amount(x.Name, x.After-x.Before), i18n.Num(x.Before), i18n.Num(x.After)))
			} else {
				texts = append(texts, c.T("Less: %s (%s → %s).", amount(x.Name, x.Before-x.After), i18n.Num(x.Before), i18n.Num(x.After)))
			}
		}
		why = m.currencyUndoRefusal(rec, recs, v.P)
		undo = why.IsZero()
	case len(presents) > 0:
		what := m.giftWords("unit", strconv.FormatInt(first(after["unit"]), 10), first(after["count"]))
		if rec.Action == "players.gift.send" {
			what = m.giftWords(textOf(after["type"]), textOf(after["id"]), first(after["quantity"]))
			reason = textOf(after["description"])
		} else if reason == "" {
			reason = textOf(after["text"])
		}
		texts = append(texts, c.T("In the Presents box of %s: %s. Gifts waiting there: %s.", v.Name, what, i18n.Num(v.P.GiftsUnclaimed)))
		why = m.giftUndoRefusal(r, v.P.ID, presents)
		undo = why.IsZero()
	case rec.Action == "players.gift.withdraw":
		k, _ := intOf(before["present_type"])
		texts = append(texts, c.T("Taken back from the Presents box: %s.", m.giftWords(admincore.GiftKindName(int32(k)), textOf(before["id"]), first(before["quantity"]))))
		why = tr.N("To give it again, use \"Give…\".")
	default:
		texts = append(texts, notice)
		if s := c.Decode(rec.Summary); s != "" {
			texts = append(texts, s+".")
		}
		why = noUndo(rec.Action)
	}
	rv := &receiptView{Text: strings.TrimSpace(strings.Join(texts, " "))}
	notes := []string{c.T("By %s, %s.", rec.ActorName, i18n.DateTime(time.Unix(rec.CreatedAt, 0)))}
	switch {
	case reason == "" || isUndo(reason):
	case len(presentIDs(rec)) > 0:
		notes = append(notes, c.T("Message: %s", reason))
	default:
		notes = append(notes, c.T("Reason: %s", reason))
	}
	if undo && v.CanWrite {
		rv.Undo = v.Base + "/undo"
		rv.Fields = map[string]string{"entry": strconv.FormatInt(rec.ID, 10)}
	} else if !why.IsZero() {
		notes = append(notes, c.Text(why))
	}
	rv.Note = strings.Join(notes, " ")
	v.Receipt = rv
	v.Effect = m.effectOf(c, v, rec)
}

func first(v any) int64 { n, _ := intOf(v); return n }

// noUndo says why a write has no undo.
func noUndo(action string) i18n.Msg {
	switch action {
	case "players.level.update":
		return tr.N("No undo: a level gained also refills energy and arena orbs. Set the former level under Currencies and counters.")
	case "players.energy.refill":
		return tr.N("No undo: energy moves on with time, the former state cannot be given back exactly.")
	case "players.unit.delete":
		return tr.N("No undo: the server keeps the name and level of a deleted unit, not all its settings. Give it back with \"Give…\".")
	case "players.unit.give":
		return tr.N("No undo: the unit is already in their box. Delete it on its own page if needed.")
	case "players.session.end":
		return tr.N("Nothing to undo: the player only has to start the game again.")
	case "players.account.password.reset", "players.account.delete":
		return tr.N("No undo: the former password is not kept in a readable form.")
	}
	return tr.N("No undo for this change: write the former value back in the same form.")
}

// currencyUndoRefusal says why the currencies of an entry cannot be given back, zero if they
// can. recs are the player's latest entries.
func (m *module) currencyUndoRefusal(rec *audit.Record, recs []audit.Record, p *admincore.PlayerSheet) i18n.Msg {
	if isUndo(textOf(fields(rec.AfterJSON)["reason"])) {
		return tr.N("This was itself an undo.")
	}
	mark := undoReason(rec.ID)
	for i := range recs {
		if recs[i].Action == rec.Action && recs[i].Result == audit.ResultOK && textOf(fields(recs[i].AfterJSON)["reason"]) == mark {
			return tr.N("Already undone.")
		}
	}
	now := map[string]int64{"gems": p.Gems, "zel": p.Zel, "karma": p.Karma}
	for _, x := range currencyMoves(rec) {
		back := x.Before - x.After
		left := now[x.Name]
		if left+back < 0 {
			return tr.M("No undo: they have already spent part of it, only %s left.", amount(x.Name, left))
		}
		if back > 0 && (left+back > x.Max || back > x.Max) || -back > x.Max {
			return tr.M("No undo: their balance would pass the limit of %s.", amount(x.Name, x.Max))
		}
	}
	return i18n.Msg{}
}

// giftUndoRefusal says why presents cannot be taken back, zero if they all wait in the box.
func (m *module) giftUndoRefusal(r *http.Request, id string, presents []int64) i18n.Msg {
	gifts, err := m.svc.ListGifts(r.Context(), id, 1000)
	if err != nil {
		m.log.Error("players: undo of a gift", "player", id, "error", err)
		return tr.N("No undo: the Presents box could not be read.")
	}
	state := map[int64]bool{}
	for _, g := range gifts {
		state[g.PresentID] = g.Claimed
	}
	for _, pid := range presents {
		claimed, ok := state[pid]
		if !ok {
			return tr.N("Already taken back.")
		}
		if claimed {
			return tr.N("No undo: the player has already claimed it.")
		}
	}
	return i18n.Msg{}
}

// undo writes the inverse of an entry.
func (m *module) undo(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	id := r.PathValue("id")
	// One at a time: a double click must not take the same amount back twice.
	m.undoing.Lock()
	defer m.undoing.Unlock()
	refuse := func(action string, msg i18n.Msg) {
		res := invalidForm(r, c, msg)
		res.status = http.StatusConflict
		m.auditForm(r, c, id, action, res)
		m.sheet(w, r, c, id, "", res.status, res)
	}
	sheet, err := m.svc.GetPlayerSheet(r.Context(), id)
	if err != nil {
		res := m.fail(r, c, err)
		m.sheet(w, r, c, id, "", res.status, res)
		return
	}
	rec, recs, err := m.findEntry(r, id, r.PostFormValue("entry"))
	if err != nil {
		res := m.fail(r, c, err)
		m.sheet(w, r, c, id, "", res.status, res)
		return
	}
	if rec == nil || rec.Result != audit.ResultOK {
		refuse("players.undo", tr.N("Undo: this change is not among the player's latest ones."))
		return
	}
	moves, presents := currencyMoves(rec), presentIDs(rec)
	ok := ""
	switch {
	case rec.Action == "players.currencies.update" && len(moves) > 0:
		if why := m.currencyUndoRefusal(rec, recs, sheet); !why.IsZero() {
			refuse(rec.Action, why)
			return
		}
		req := admincore.CurrencyChange{Reason: undoReason(rec.ID)}
		for _, x := range moves {
			back := x.Before - x.After
			ch := &admincore.Change{Delta: &back}
			switch x.Name {
			case "gems":
				req.Gems = ch
			case "zel":
				req.Zel = ch
			case "karma":
				req.Karma = ch
			}
		}
		_, _, err = m.svc.ChangeCurrency(r.Context(), actor(c), id, req)
		ok = "currencies"
	case len(presents) > 0 && (rec.Action == "players.gift.send" || rec.Action == "players.unit.give"):
		if why := m.giftUndoRefusal(r, id, presents); !why.IsZero() {
			refuse("players.gift.withdraw", why)
			return
		}
		for _, pid := range presents {
			if err = m.svc.DeleteGift(r.Context(), actor(c), id, pid); err != nil {
				break
			}
		}
		ok = "gift-removed"
	default:
		refuse(rec.Action, noUndo(rec.Action))
		return
	}
	if err != nil {
		res := m.fail(r, c, err)
		m.sheet(w, r, c, id, "", res.status, res)
		return
	}
	http.Redirect(w, r, "/players/"+url.PathEscape(id)+"?ok="+ok+m.entryQuery(r, c, id, ok), http.StatusSeeOther)
}

// effectOf returns when the player will see the change of an entry, from what they are doing.
func (m *module) effectOf(c *webadmin.Ctx, v *sheetView, rec *audit.Record) *effectView {
	a := v.P.Activity
	fighting := a.Online && v.Fight != ""
	gift := strings.HasPrefix(rec.Action, "players.gift.") || len(presentIDs(rec)) > 0
	var e effectView
	var note i18n.Msg
	switch {
	case rec.Action == "players.session.end":
		e.Key, note = web.EffectLogin, tr.M("The game tells %s that the session has expired, then restarts.", v.Name)
	case strings.HasPrefix(rec.Action, "players.account."), rec.Action == "players.export":
		return nil // the game shows nothing of it
	case a.Last() == 0:
		e.Key, note = web.EffectLogin, tr.M("%s has not come yet: it will be there at their first login.", v.Name)
	case !a.Online:
		e.Key, note = web.EffectLogin, tr.M("%s is not in the game: it will be there when they come back.", v.Name)
	case fighting:
		e.Key, note = web.EffectLogin, tr.M("%s is in a fight: they see it once back on the home screen, at their next login at the latest.", v.Name)
	case gift:
		e.Key, note = web.EffectNow, tr.M("%s is in the game: they see it as soon as they open their Presents box.", v.Name)
	case rec.Action == "players.currencies.update", rec.Action == "players.counters.update", rec.Action == "players.level.update", rec.Action == "players.energy.refill":
		e.Key, note = web.EffectNow, tr.M("%s is in the game: the new figures come with the next screen they open.", v.Name)
	case rec.Action == "players.altart.give", rec.Action == "players.altart.remove":
		e.Key, note = web.EffectLogin, tr.M("%s is in the game: a mission or a summon is enough, otherwise at their next login.", v.Name)
	case rec.Action == "players.unit.give":
		e.Key, note = web.EffectNow, tr.M("%s is in the game: they see it when they come back to the home screen.", v.Name)
	default:
		e.Key, note = web.EffectLaunch, tr.M("%s is in the game, which read this at its start: they see it the next time they launch it.", v.Name)
	}
	e.Note = c.Text(note)
	if a.Online && v.P.SessionOpen && v.CanWrite && e.Key != web.EffectNow && rec.Action != "players.session.end" {
		e.EndButton = true
		e.EndCost = c.T("The game restarts and makes them log in again.")
		if v.Fight != "" {
			e.EndCost = c.T("Their fight in progress will be lost.")
		}
	}
	return &e
}
