package challenges

// Frontier Hunter rank rewards: the rows of challenge_rank_reward_mst of the current event,
// written as a row override (server/mst, read at startup: the table goes out in Initialize
// and the end-of-week claim reads it). Each row is validated by the forge before any write;
// the form only composes it.

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

type option struct {
	Value, Label string
}

// rankRowsPerPage is the number of reward rows per page (event 97 of the image has 46).
const rankRowsPerPage = 12

type rankRowView struct {
	ID       string
	Board    string // "Total ranking", "MVP of quest Heaven Sword (101)"
	Places   string
	Label    string // the reward in plain text
	Comment  string
	State    string // image, modified, added
	Served   string // what the game serves now, if it differs
	Unserved bool   // the game does not serve this row yet
}

// rankForm is a row as entered.
type rankForm struct {
	ID      string
	New     bool
	Board   string
	Min     string
	Max     string
	Type    string
	Target  string
	Count   string
	Param   string
	Comment string
	// InImage, Overridden: the row exists in the image; the override carries it.
	InImage    bool
	Overridden bool
}

type fileView struct {
	overlay.FileState
	Dir, Name string
}

// fileViews returns the state of the overlay file p for the banner of a page, and whether it
// waits for a restart; nothing if its state does not read.
func (m *module) fileViews(r *http.Request, s *overlay.Service, p string) (files []fileView, pending bool) {
	st, err := s.State(r.Context(), p)
	if err != nil {
		return nil, false
	}
	i := strings.LastIndex(p, "/") + 1
	return []fileView{{FileState: st, Dir: p[:i], Name: p[i:]}}, st.State == overlay.StatePending
}

type rankRewardsView struct {
	Tabs     []tab
	CanWrite bool
	Enabled  bool // the overlay is in service
	Event    admincore.HunterEvent
	Rows     []rankRowView // the page shown
	Total    int           // rows of the event
	Pager    pager
	Removed  []string // rows of the image that the override removes
	Form     *rankForm
	Boards   []option
	Lot      *lotForm // the reward of Form, with its picture (rank_lot.go)
	Base     string
	Files    []fileView
	Pending  bool
	Problem  string // the override does not read in rows mode
	Errors   errList
	Report   *overlay.Report
	Readable tiersView // what each place wins (rank_tiers.go)
}

func (m *module) rankBoards(c *webadmin.Ctx, ev admincore.HunterEvent) []option {
	out := []option{{"1", c.T("Total ranking")}}
	seen := map[int64]bool{1: true}
	for _, b := range ev.Boards {
		if seen[b.RankType] {
			continue
		}
		seen[b.RankType] = true
		out = append(out, option{itoa(b.RankType), m.boardTitle(c, b.Title, b.RankType, b.MissionID) + " (" + itoa(b.RankType) + ")"})
	}
	return out
}

func rankPlaces(c *webadmin.Ctx, min, max int64) string {
	switch {
	case min <= 0:
		return c.T("unranked (message)")
	case max == 0:
		return c.T("places %d and beyond", min)
	case min == max:
		return c.T("place %d", min)
	}
	return c.T("places %d to %d", min, max)
}

func rowNumber(r overlay.Row, col string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(r.Text(col)), 10, 64)
	return n
}

// rankPrize returns the reward of a row, in plain text in the language lang.
func (m *module) rankPrize(lang string, typ, target, count int64) string {
	if typ == admincore.HunterRewardRank {
		return tr.T(lang, "Hunter Rank +%s", itoa(count))
	}
	return presentLabel(lang, m.catalog(), typ, itoa(target), max(count, 1))
}

// rankView builds the page, the rows of the current event as the next startup will read
// them.
func (m *module) rankView(r *http.Request, c *webadmin.Ctx, s *overlay.Service) (rankRewardsView, *overlay.MstTable, error) {
	ev := admincore.HunterEventNow()
	v := rankRewardsView{Tabs: tabs(sectionChallenges, "/challenges/frontier-hunter"), Event: ev, Enabled: s != nil,
		CanWrite: s != nil && c.Account.Can(adminauth.PermContentWrite), Boards: m.rankBoards(c, ev)}
	served := map[int64]admincore.HunterRankReward{}
	for _, rw := range admincore.HunterRankRewards() {
		served[rw.ID] = rw
	}
	boards := map[string]string{}
	for _, b := range v.Boards {
		boards[b.Value] = b.Label
	}
	row := func(id string, min, max, typ, target, count int64, board, comment string) rankRowView {
		label := boards[board]
		if label == "" {
			label = c.T("Board %s", board)
		}
		return rankRowView{ID: id, Board: label, Places: rankPlaces(c, min, max), Label: m.rankPrize(c.Lang, typ, target, count), Comment: comment}
	}
	if s == nil {
		// Overlay disabled: the rows in service, read-only.
		for _, rw := range admincore.HunterRankRewards() {
			rv := row(itoa(rw.ID), rw.Min, rw.Max, rw.Type, rw.TargetID, rw.Count, itoa(rw.RankType), rw.Comment)
			rv.State = "image"
			v.Rows = append(v.Rows, rv)
		}
		return v, nil, nil
	}
	tab, err := s.RankRewardTable()
	if err != nil {
		return v, nil, err
	}
	v.Base, v.Problem = tab.SHA, c.Text(tab.Problem)
	v.Files, v.Pending = m.fileViews(r, s, overlay.PathRankRewardMst)
	event := itoa(ev.ID)
	for _, r := range tab.Rows {
		if r.Text(overlay.ColRankEvent) != event {
			continue
		}
		id := r.Text(overlay.ColRankRewardID)
		rv := row(id, rowNumber(r, overlay.ColRankMin), rowNumber(r, overlay.ColRankMax), rowNumber(r, overlay.ColRankRewardType),
			rowNumber(r, overlay.ColRankTarget), rowNumber(r, overlay.ColRankCount), r.Text(overlay.ColRankType), r.Text(overlay.ColRankComment))
		switch {
		case !tab.Base[id]:
			rv.State = "added"
		case tab.Overlay[id]:
			rv.State = "modified"
		default:
			rv.State = "image"
		}
		n, _ := strconv.ParseInt(id, 10, 64)
		if live, ok := served[n]; !ok {
			rv.Unserved = true
		} else if now := row(id, live.Min, live.Max, live.Type, live.TargetID, live.Count, itoa(live.RankType), live.Comment); now.Label != rv.Label ||
			now.Places != rv.Places || now.Board != rv.Board || now.Comment != rv.Comment {
			rv.Served = c.T("%s, %s: %s", now.Board, now.Places, now.Label)
		}
		v.Rows = append(v.Rows, rv)
	}
	v.Removed = tab.Deleted
	return v, tab, nil
}

// rankFormOf returns the form of row id (or of a new row), filled from the table.
func rankFormOf(tab *overlay.MstTable, event, id string) (*rankForm, bool) {
	if id == "new" {
		return &rankForm{New: true, Board: "1", Min: "1", Max: "0", Type: "10", Target: "0", Count: "1", Param: "0"}, true
	}
	r, ok := tab.Row(id)
	if !ok || r.Text(overlay.ColRankEvent) != event {
		return nil, false
	}
	return &rankForm{ID: id, Board: r.Text(overlay.ColRankType), Min: r.Text(overlay.ColRankMin), Max: r.Text(overlay.ColRankMax),
		Type: r.Text(overlay.ColRankRewardType), Target: r.Text(overlay.ColRankTarget), Count: r.Text(overlay.ColRankCount),
		Param: r.Text(overlay.ColRankParam), Comment: r.Text(overlay.ColRankComment), InImage: tab.Base[id], Overridden: tab.Overlay[id]}, true
}

func (m *module) renderRank(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v rankRewardsView, problem string) {
	p := m.page(r, c, sectionChallenges, c.T("Frontier Hunter rank rewards"),
		web.Crumb{Label: "Frontier Hunter", Href: "/challenges/frontier-hunter"}, web.Crumb{Label: c.T("Rank rewards")})
	if problem != "" {
		p.Problem = problem
	} else if v.Report != nil && v.Report.Conflict {
		p.Problem = hunterEventConflict(c)
	}
	// The list in pages; without a requested page, the one that holds the open row.
	v.Total = len(v.Rows)
	page := pageParam(r)
	if _, asked := r.URL.Query()["page"]; !asked && v.Form != nil && v.Form.ID != "" {
		for i, row := range v.Rows {
			if row.ID == v.Form.ID {
				page = i/rankRowsPerPage + 1
			}
		}
	}
	var from, to int
	v.Pager, from, to = paginate(len(v.Rows), rankRowsPerPage, page, func(page int) string {
		return "/challenges/frontier-hunter/rewards?page=" + strconv.Itoa(page) + "#title-lines"
	})
	v.Rows = v.Rows[from:to]
	name := m.diag.HunterEventName(questIDs(v.Event))
	if name == "" {
		name = c.T("Event %d", v.Event.ID)
	}
	p.Lead = c.T("For the event in service, %s. A player wins every reward their place is part of, once the week is over.", name)
	if v.Form != nil {
		v.Lot = m.lotForm(c, v.Form)
	} else {
		v.Readable = m.tiersView(r, c, v.Event)
	}
	if slices.ContainsFunc(v.Readable.Notes, func(n planNote) bool { return n.Kind == "err" }) {
		webadmin.Guide(p, c.T("One of these rewards does not exist in the game. Let us replace it."), web.MoodWorried)
	} else {
		webadmin.Guide(p, c.T("Good rewards all the way down keep everybody hunting, not only the best."), web.MoodNeutral)
	}
	p.Data = v
	m.render(w, r, status, "rank-rewards", p)
}

func (m *module) rankRewards(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	v, tab, err := m.rankView(r, c, m.overlay())
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	status := http.StatusOK
	if id := r.URL.Query().Get("line"); id != "" && tab != nil && v.CanWrite && v.Problem == "" {
		form, ok := rankFormOf(tab, itoa(v.Event.ID), id)
		if !ok {
			m.rowNotFound(w, r, c)
			return
		}
		v.Form = form
	}
	m.renderRank(w, r, c, status, v, "")
}

// rowNotFound is the page of a rank reward row that the current event does not have.
func (m *module) rowNotFound(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	m.message(w, r, c, sectionChallenges, http.StatusNotFound, messageView{Icon: "crown", Title: c.T("Row not found"),
		Text: c.T("The current event has no rank reward with this id."), Href: "/challenges/frontier-hunter/rewards",
		Link: c.T("The rank rewards")})
}

// wholeNumber parses an entered positive or zero integer; thin thousands spaces tolerated.
func wholeNumber(text string) (int64, bool) {
	text = strings.NewReplacer(" ", "", " ", "", " ", "").Replace(strings.TrimSpace(text))
	if text == "" {
		return 0, false
	}
	n, err := strconv.ParseInt(text, 10, 32)
	return n, err == nil && n >= 0
}

func (m *module) saveRankRewards(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	s := m.overlay()
	if s == nil {
		m.message(w, r, c, sectionChallenges, http.StatusConflict, messageView{Icon: "layers", Title: c.T("Overlay disabled"),
			Text: c.T("BF_BALANCE_ROOT is empty: the balance overlay is disabled, the admin writes no override."),
			Href: "/challenges/frontier-hunter/rewards", Link: c.T("The rank rewards")})
		return
	}
	v, tab, err := m.rankView(r, c, s)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	if v.Problem != "" {
		m.fail(w, r, c, sectionChallenges, &overlay.ErrForm{Path: overlay.PathRankRewardMst, Why: tab.Problem})
		return
	}
	op := r.PostFormValue("op")
	form := &rankForm{ID: strings.TrimSpace(r.PostFormValue("id")), Board: strings.TrimSpace(r.PostFormValue("ranking")),
		Min: strings.TrimSpace(r.PostFormValue("place_min")), Max: strings.TrimSpace(r.PostFormValue("place_max")),
		Type: strings.TrimSpace(r.PostFormValue("type")), Target: strings.TrimSpace(r.PostFormValue("target_id")),
		Count: strings.TrimSpace(r.PostFormValue("quantity")), Param: strings.TrimSpace(r.PostFormValue("param")),
		Comment: strings.TrimSpace(strings.ReplaceAll(r.PostFormValue("quote"), "\r", ""))}
	form.New = form.ID == ""
	v.Form = form
	v.Base = r.PostFormValue("base")
	event := itoa(v.Event.ID)
	var existing overlay.Row
	restoring := op == "restore" && slices.Contains(tab.Deleted, form.ID)
	if !form.New && !restoring {
		row, ok := tab.Row(form.ID)
		if !ok || row.Text(overlay.ColRankEvent) != event {
			m.rowNotFound(w, r, c)
			return
		}
		existing = row
		form.InImage, form.Overridden = tab.Base[form.ID], tab.Overlay[form.ID]
	}

	// Another kind of reward: the form comes back with it, nothing is checked yet.
	if kind, ok := strings.CutPrefix(op, "kind:"); ok {
		if n, err := strconv.ParseInt(kind, 10, 64); err == nil && slices.Contains(slices.Concat(rankKinds, rankMoreKinds), n) && kind != form.Type {
			form.Type, form.Target = kind, "0"
			if q, ok := wholeNumber(form.Count); !ok || q == 0 {
				form.Count = "1"
			}
		}
		m.renderRank(w, r, c, http.StatusOK, v, "")
		return
	}

	var edit overlay.MstEdit
	summary := tr.M("rank reward %s", form.ID)
	switch op {
	case "restore":
		if !restoring {
			v.Errors.add("ranking", c.T("This row is not removed by the override."))
		}
		edit.Revert = []string{form.ID}
		summary = tr.M("rank reward %s restored", form.ID)
		v.Form = nil
	case "image":
		if form.New || !form.InImage {
			v.Errors.add("ranking", c.T("This row is not in the image: it can be removed, not given back."))
		}
		edit.Revert = []string{form.ID}
	case "remove":
		if form.New {
			v.Errors.add("ranking", c.T("This row is not written yet."))
		}
		edit.Remove = []string{form.ID}
		summary = tr.M("removal of rank reward %s", form.ID)
	default:
		row := m.rankRow(c, &v, form, existing, tab, event)
		if row != nil {
			edit.Upsert = []overlay.Row{row}
			summary = tr.M("rank reward %s", row.Text(overlay.ColRankRewardID))
		}
	}
	if len(v.Errors) > 0 {
		problem := ""
		if v.Form == nil {
			problem = v.Errors[0].Msg
		}
		m.renderRank(w, r, c, http.StatusUnprocessableEntity, v, problem)
		return
	}
	change, err := s.RankRewardChange(edit, v.Base)
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	rep, err := s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	v.Report = rep
	if rep.Blocked {
		for _, f := range rep.Files {
			if f.Blocking {
				v.Errors = append(v.Errors, fieldErr{Field: "ranking", Msg: f.After.Error})
			}
		}
		m.renderRank(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	if op == "check" || op == "" {
		m.renderRank(w, r, c, http.StatusOK, v, "")
		return
	}
	results, rep, err := s.Write(r.Context(), overlay.Actor{ID: c.Account.ID, Login: c.Account.Login, IP: c.IP}, overlay.OriginAdmin,
		i18n.Encode(summary), []overlay.Change{change})
	if err != nil {
		if rep != nil {
			v.Report = rep
		}
		var conflict *overlay.ConflictError
		var refused *overlay.RefusedError
		switch {
		case errors.As(err, &conflict):
			m.renderRank(w, r, c, http.StatusConflict, v, hunterEventConflict(c))
		case errors.As(err, &refused):
			m.renderRank(w, r, c, http.StatusUnprocessableEntity, v, dryRunRefused(c))
		default:
			m.fail(w, r, c, sectionChallenges, err)
		}
		return
	}
	code := "saved"
	switch {
	case len(results) == 0:
		code = "unchanged"
	case op == "image" || op == "restore":
		code = "image"
	}
	seeOther(w, r, "/challenges/frontier-hunter/rewards?"+url.Values{"done": {code}}.Encode())
}

// rankRow returns the row to write, composed from the form; nil with errors. An existing
// row keeps its other columns; a new row takes the next id of the table.
func (m *module) rankRow(c *webadmin.Ctx, v *rankRewardsView, form *rankForm, existing overlay.Row, tab *overlay.MstTable, event string) overlay.Row {
	known := false
	for _, b := range v.Boards {
		known = known || b.Value == form.Board
	}
	if !known {
		v.Errors.add("ranking", c.T("Choose the ranking of the current event that this row rewards."))
	}
	lo, okMin := wholeNumber(form.Min)
	hi, okMax := wholeNumber(form.Max)
	if !okMin {
		v.Errors.add("place_min", c.T("The first place is a whole number: 0 for the message of the unranked, otherwise 1 or more."))
	}
	if !okMax {
		v.Errors.add("place_max", c.T("The last place is a whole number: 0 for \"and beyond\"."))
	}
	if okMin && okMax && hi != 0 && hi < lo {
		v.Errors.add("place_max", c.T("The last place cannot come before the first (%s).", form.Min))
	}
	if okMin && okMax && lo == 0 && hi != 0 {
		v.Errors.add("place_min", c.T("A row of places starts at 1; 0 and 0 make the message of the unranked."))
	}
	typ, okType := wholeNumber(form.Type)
	target, okTarget := wholeNumber(form.Target)
	count, okCount := wholeNumber(form.Count)
	if !okType {
		v.Errors.add("type", c.T("Choose the type of the reward."))
	}
	if !okTarget {
		v.Errors.add("target_id", c.T("The target is an id (a whole number); 0 when the type has none."))
	}
	if !okCount {
		v.Errors.add("quantity", c.T("The quantity is a whole number."))
	}
	if okType && okTarget && okCount && typ != admincore.HunterRewardRank {
		// The forge's check on a present: a type the Presents box pays, a quantity of at
		// least 1.
		if why, bad := forge.RewardListError(itoa(typ)+":"+itoa(target)+":"+itoa(count)+":0:0", false); bad {
			v.Errors = append(v.Errors, fieldErr{Field: "type", Msg: "The reward " + why + "."})
		} else if typ == 4 || typ == 5 || typ == 7 {
			// Fix E41: an item the client does not know crashes its game.
			if err := admincore.CheckItemKnownToClient(target); err != nil {
				v.Errors.add("target_id", c.T("The reward: %s.", c.Localize(err)))
			}
		}
	}
	if len([]rune(form.Comment)) > 400 {
		v.Errors.add("quote", c.T("The message is 400 characters at most."))
	}
	if len(v.Errors) > 0 {
		return nil
	}
	row := overlay.Row{}
	if existing != nil {
		row = existing.Clone()
	} else {
		next := int64(0)
		for _, r := range tab.Rows {
			next = max(next, rowNumber(r, overlay.ColRankRewardID))
		}
		for id := range tab.Base {
			n, _ := strconv.ParseInt(id, 10, 64)
			next = max(next, n)
		}
		row[overlay.ColRankRewardID], row[overlay.ColRankEvent] = itoa(next+1), event
		form.ID = itoa(next + 1)
	}
	// An unchanged text keeps its bytes (spaces of the image included): a row set back to
	// its original values becomes the image's row again and leaves the override.
	keep := func(col, text, empty string) string {
		if existing != nil && strings.TrimSpace(strings.ReplaceAll(existing.Text(col), "\r", "")) == text {
			return existing.Text(col)
		}
		if text == "" {
			return empty
		}
		return text
	}
	// All the columns as text, like the rows of the image.
	row[overlay.ColRankType], row[overlay.ColRankMin], row[overlay.ColRankMax] = form.Board, itoa(lo), itoa(hi)
	row[overlay.ColRankRewardType], row[overlay.ColRankTarget], row[overlay.ColRankCount] = itoa(typ), itoa(target), itoa(count)
	row[overlay.ColRankParam], row[overlay.ColRankComment] = keep(overlay.ColRankParam, form.Param, "0"), keep(overlay.ColRankComment, form.Comment, "")
	return row
}
