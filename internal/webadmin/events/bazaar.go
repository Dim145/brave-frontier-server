package events

// The permanent Bazaar (event_exchange.json, saves and deletions): the offers as the next
// startup will read them, by token; an offer added or replaced, removed, restored to the
// image. The Bazaars of featured events are edited with their event (event_rotation.json).

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/gme"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// offerForm holds the fields of an offer, as entered.
type offerForm struct {
	ID, Token, Name, Price, Limit, Type, Target, Qty, Skill, Source string
}

func formOf(o overlay.EventOffer) offerForm {
	f := offerForm{ID: o.ID, Token: strconv.Itoa(int(o.TokenID)), Name: o.Name, Price: strconv.Itoa(int(o.Price)),
		Limit: strconv.Itoa(int(o.Limit)), Type: strconv.Itoa(int(o.RewardType)), Target: strconv.Itoa(int(o.TargetID)),
		Qty: strconv.Itoa(int(o.Quantity)), Source: o.Source}
	if o.ExtraSkill != 0 {
		f.Skill = strconv.Itoa(int(o.ExtraSkill))
	}
	return f
}

// readOfferForm reads the offer from the <prefix>_… fields; the target comes from the unit
// picker (type 6) or the item picker (types 4, 5 and 7), or from the id typed in its field.
func readOfferForm(r *http.Request, prefix string) (overlay.EventOffer, offerForm) {
	get := func(name string) string { return strings.TrimSpace(r.PostFormValue(prefix + "_" + name)) }
	f := offerForm{ID: get("id"), Token: get("token"), Name: get("name"), Price: get("price"), Limit: get("limit"),
		Type: get("type"), Qty: get("qty"), Skill: get("skill"), Source: get("source")}
	f.Target = firstNonEmpty(get("item"), get("item_text"))
	if f.Type == "6" {
		f.Target = firstNonEmpty(get("unit"), get("unit_text"))
	}
	num := func(s string) int32 { n, _ := atoi32(s); return n }
	return overlay.EventOffer{ID: f.ID, TokenID: num(f.Token), Name: f.Name, Price: num(f.Price), Limit: num(f.Limit),
		RewardType: num(f.Type), TargetID: num(f.Target), Quantity: num(f.Qty), ExtraSkill: num(f.Skill), Source: f.Source}, f
}

// suggestOfferID returns "<token>-<type>-<target>[-<skill>]", the form of the image's ids.
func suggestOfferID(o overlay.EventOffer) string {
	id := fmt.Sprintf("%d-%d-%d", o.TokenID, o.RewardType, o.TargetID)
	if o.ExtraSkill != 0 {
		id += "-" + strconv.Itoa(int(o.ExtraSkill))
	}
	return id
}

// checkOffer runs the checks of an offer, the loader's ones stated in the language of the
// request: id, price,
// limit and quantity of at least 1, prize type 4, 5, 6 or 7, target in the unit archive
// (type 6) or in item_mst, and known to the client (E41 fix), Elgif only on a unit. add
// receives the field
// (id, name, price, limit, type, target, qty, skill) and the message.
func (m *module) checkOffer(c *webadmin.Ctx, o overlay.EventOffer, add func(field, msg string)) {
	if o.ID == "" || len(o.ID) > 64 {
		add("id", c.T("The id of an offer is 1 to 64 characters long."))
	}
	if strings.TrimSpace(o.Name) == "" {
		add("name", c.T("Offer \"%s\": the name is required (the Bazaar shows it).", o.ID))
	}
	if o.Price < 1 {
		add("price", c.T("Offer \"%s\": the price is at least 1 token.", o.ID))
	}
	if o.Limit < 1 {
		add("limit", c.T("Offer \"%s\": the purchase limit is at least 1.", o.ID))
	}
	if o.Quantity < 1 {
		add("qty", c.T("Offer \"%s\": the quantity is at least 1.", o.ID))
	}
	label := catalog.RewardTypeLabel(o.RewardType)
	if label.IsZero() {
		add("type", c.T("Offer \"%s\": the prize type is 4 (item), 5 (material), 6 (unit) or 7 (sphere).", o.ID))
	} else if t := m.catalog().OfferTarget(o.RewardType, o.TargetID); !t.Known {
		if o.RewardType == 6 {
			add("target", c.T("Offer \"%s\": unit %d is not in the unit archive, the server cannot give it.", o.ID, o.TargetID))
		} else {
			add("target", c.T("Offer \"%s\": item %d is not in item_mst.", o.ID, o.TargetID))
		}
	} else if o.RewardType != 6 {
		// E41 fix: an item the client does not know crashes their game.
		if err := admincore.CheckItemKnownToClient(int64(o.TargetID)); err != nil {
			add("target", c.T("Offer \"%s\": %s.", o.ID, c.Text(admincore.AsError(err).Msg)))
		}
	}
	if o.ExtraSkill != 0 {
		if o.RewardType != 6 {
			add("skill", c.T("Offer \"%s\": only a unit offer (type 6) can carry an Elgif skill.", o.ID))
		} else if m.cfg.Elgifs != nil && !m.cfg.Elgifs()[o.ExtraSkill] {
			add("skill", c.T("Offer \"%s\": Elgif skill %d is not in extra_passive_skill_mst.", o.ID, o.ExtraSkill))
		}
	}
}

type bazaarRow struct {
	O         overlay.BazaarOffer
	Target    catalog.Target
	Src       string // its picture; "" without one
	State     string // of the design system (web.StateLive…)
	TypeLabel i18n.Msg
	Rejected  string // the server's reason if it discards the save
}

// StateLabel tells where the offer comes from.
func (r bazaarRow) StateLabel() i18n.Msg {
	switch r.O.State {
	case overlay.OfferReplaced:
		return tr.N("replaced##offer")
	case overlay.OfferAdded:
		return tr.N("added##offer")
	case overlay.OfferRemoved:
		return tr.N("removed##offer")
	}
	return tr.N("image##offer")
}

type tokenGroup struct {
	Token int32
	Name  string
	Src   string // the picture of the token
	Event string // the featured event that holds this token (Bazaar open during its week)
	Rows  []bazaarRow
	Open  bool // the fold of its offers is open
}

type eventLink struct {
	N      int
	Name   string
	Token  int32
	Offers int
}

type bazaarView struct {
	Tabs     []tab
	CanWrite bool
	Files    []fileView
	Pending  bool
	Problem  string
	Unread   []string
	Groups   []tokenGroup
	Total    int
	// A token's offers are in a fold beyond foldAbove offers: OpenToken is the open token
	// (?token=, the form's offer, the offer just touched), Unfold says everything is unfolded
	// (?expand=1), Folded that at least one fold is closed.
	OpenToken      int32
	Unfold, Folded bool
	Events         []eventLink
	Base           string
	Form           offerForm
	Editing        string // the id of the offer open in the form
	Tokens         []tokenOption
	Report         *overlay.Report
	Errors         errList
}

func (m *module) bazaarPage(r *http.Request, c *webadmin.Ctx, bz *overlay.Bazaar, v bazaarView) bazaarView {
	v.Tabs, v.CanWrite = tabs(sectionEvents, "/events/bazaar"), c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled()
	v.Files, v.Pending = m.fileStates(r, overlay.PathEventExchange)
	v.Problem, v.Unread, v.Base = c.Text(bz.Problem), bz.Unread, bz.SHA
	cat := m.catalog()
	owner := map[int32]string{}
	if st, err := m.s.EventRotation(); err == nil {
		for i, e := range st.Rotation.Pool {
			owner[e.Token] = e.Name
			v.Events = append(v.Events, eventLink{N: i, Name: e.Name, Token: e.Token, Offers: len(e.Offers)})
		}
	}
	current := m.tokenNow()
	rejected := map[string]string{}
	for _, rej := range m.s.VerdictNow(overlay.PathEventExchange).Rejected {
		rejected[rej.ID] = rej.Reason
	}
	groups := map[int32]*tokenGroup{}
	for _, o := range bz.Offers {
		g := groups[o.TokenID]
		if g == nil {
			g = &tokenGroup{Token: o.TokenID, Name: cat.TokenName(o.TokenID), Src: m.tokenArt(o.TokenID), Event: owner[o.TokenID]}
			groups[o.TokenID] = g
		}
		t := cat.OfferTarget(o.RewardType, o.TargetID)
		row := bazaarRow{O: o, Target: t, Src: m.contentURL(t.Thumb), State: web.StateLive, TypeLabel: catalog.RewardTypeLabel(o.RewardType)}
		if o.State == overlay.OfferReplaced || o.State == overlay.OfferAdded {
			row.Rejected = rejected[o.ID]
		}
		switch {
		case row.Rejected != "" || !t.Known:
			row.State = web.StateFix
		case o.State == overlay.OfferRemoved:
			row.State = web.StateEnded
		case g.Event != "" && o.TokenID != current, v.Pending && o.State != overlay.OfferImage:
			row.State = web.StateScheduled
		}
		g.Rows = append(g.Rows, row)
		if o.State != overlay.OfferRemoved {
			v.Total++
		}
	}
	for _, g := range groups {
		v.Groups = append(v.Groups, *g)
	}
	sort.Slice(v.Groups, func(i, j int) bool { return v.Groups[i].Token < v.Groups[j].Token })
	v.Unfold = r.FormValue("expand") != ""
	if t, ok := atoi32(v.Form.Token); ok && t != 0 {
		v.OpenToken = t
	}
	for i := range v.Groups {
		g := &v.Groups[i]
		g.Open = v.Unfold || len(bz.Offers) <= foldAbove || g.Token == v.OpenToken
		v.Folded = v.Folded || !g.Open
	}
	for _, t := range cat.Tokens() {
		v.Tokens = append(v.Tokens, tokenOption{ID: t.ID, Name: t.Name, Used: owner[t.ID]})
	}
	if v.Form.Type == "" {
		v.Form.Type, v.Form.Qty = "4", "1"
	}
	return v
}

// tokenNow returns the token of the event of this week; 0 without one.
func (m *module) tokenNow() int32 {
	st, err := m.s.EventRotation()
	if err != nil {
		return 0
	}
	rows, _ := overlay.EventWeeks(st.Rotation, gme.GameWeekAt(m.now().Unix()), 1)
	if len(rows) == 0 {
		return 0
	}
	return rows[0].Token
}

func (m *module) bazaar(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	bz, err := m.s.Bazaar()
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	var v bazaarView
	v.OpenToken, _ = atoi32(r.URL.Query().Get("token"))
	if id := r.URL.Query().Get("offer"); id != "" {
		if o, ok := bz.Offer(id); ok {
			v.Form, v.Editing = formOf(o.EventOffer), o.ID
		}
	}
	m.renderBazaar(w, r, c, http.StatusOK, m.bazaarPage(r, c, bz, v), "")
}

func (m *module) renderBazaar(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v bazaarView, problem string) {
	p := m.page(r, c, sectionEvents, c.T("Event Bazaar"), webCrumb(c.T("Bazaar")))
	p.Lead = c.T("What the event tokens buy, all year round. The Bazaar of an event is edited with the event.")
	p.Problem = problem
	if len(v.Errors) > 0 || problem != "" {
		webadmin.Guide(p, c.T("This offer is not right yet: see what is written under its fields."), web.MoodWorried)
	} else {
		webadmin.Guide(p, c.T("A good Bazaar gives a reason to come back: one big prize, and small ones for everybody."), web.MoodNeutral)
	}
	p.Data = v
	m.render(w, r, status, "bazaar", p)
}

func (m *module) saveBazaar(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c, sectionEvents) {
		return
	}
	bz, err := m.s.Bazaar()
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	if r.PostFormValue("base") != bz.SHA {
		m.renderBazaar(w, r, c, http.StatusConflict, m.bazaarPage(r, c, bz, bazaarView{}), staleMsg(c))
		return
	}
	op := r.PostFormValue("op")
	verb, id, _ := strings.Cut(op, ":")
	var v bazaarView
	var edit overlay.BazaarEdit
	var summary i18n.Msg
	write := true
	if o, ok := bz.Offer(id); ok {
		v.OpenToken = o.TokenID // the fold of the touched offer stays open
	}
	switch verb {
	case "remove":
		edit.Remove, summary = []string{id}, tr.M("Bazaar: offer \"%s\" removed", id)
	case "restore":
		edit.Revert, summary = []string{id}, tr.M("Bazaar: offer \"%s\" restored to the image", id)
	default:
		o, form := readOfferForm(r, "o")
		v.OpenToken = o.TokenID
		if o.ID == "" && o.TargetID != 0 {
			o.ID = suggestOfferID(o)
			form.ID = o.ID
		}
		v.Form, v.Editing = form, r.PostFormValue("editing")
		m.checkOffer(c, o, func(field, msg string) {
			if field == "target" && o.RewardType != 6 {
				field = "item_text"
			} else if field == "target" {
				field = "unit_text"
			}
			v.Errors.add("o_"+field, msg)
		})
		if !m.catalog().KnownToken(o.TokenID) {
			v.Errors.add("o_token", c.T("Choose the token that pays for the offer among those of event_token_mst."))
		}
		if st, err := m.s.EventRotation(); err == nil {
			for _, e := range st.Rotation.Pool {
				for _, x := range e.Offers {
					if x.ID == o.ID {
						v.Errors.add("o_id", c.T("The id \"%s\" already belongs to an offer of the event \"%s\" (event_rotation.json).", o.ID, e.Name))
					}
				}
			}
		}
		if len(v.Errors) > 0 {
			m.renderBazaar(w, r, c, http.StatusUnprocessableEntity, m.bazaarPage(r, c, bz, v), "")
			return
		}
		edit.Upsert, summary = []overlay.EventOffer{o}, tr.M("Bazaar: offer \"%s\" (token %d)", o.ID, o.TokenID)
		write = op == "save"
	}
	change, err := m.s.BazaarChange(edit, bz.SHA)
	if err != nil {
		m.fail(w, r, c, sectionEvents, err)
		return
	}
	changes := []overlay.Change{change}
	problem := ""
	if write && len(edit.Upsert) > 0 {
		// An offer the server would discard is not written: the file would only be
		// "partly applied".
		rep, err := m.s.Validate(r.Context(), changes)
		if err != nil {
			m.fail(w, r, c, sectionEvents, err)
			return
		}
		for _, fr := range rep.Files {
			for _, rej := range fr.After.Rejected {
				if fr.Spec.Path == overlay.PathEventExchange && rej.ID == edit.Upsert[0].ID {
					v.Report, problem = rep, c.T("The server would set this offer aside: nothing was written. Its reason is in the preview below.")
				}
			}
		}
	}
	if problem == "" {
		var code string
		if v.Report, problem, code, err = m.commit(r, c, write, summary, changes); err != nil {
			m.fail(w, r, c, sectionEvents, err)
			return
		}
		if code != "" {
			back := "/events/bazaar?done=" + code
			if r.PostFormValue("expand") != "" {
				back += "&expand=1"
			} else if v.OpenToken != 0 {
				back += "&token=" + strconv.Itoa(int(v.OpenToken))
			}
			http.Redirect(w, r, back, http.StatusSeeOther)
			return
		}
	}
	status := http.StatusOK
	if problem != "" {
		status = http.StatusConflict
	}
	m.renderBazaar(w, r, c, status, m.bazaarPage(r, c, bz, v), problem)
}
