package missions

// Rewards of a mission: the override as mission_mst rows (SiYs27Cj on the first clear,
// S2ChOKo6 on repeated clears), validated by the forge (types that the Presents box pays)
// before any write. The table is read at startup: a change is shown "waiting for restart"
// until the server has restarted.

import (
	"net/http"
	"strconv"
	"strings"

	"bfserver/internal/adminauth"
	"bfserver/internal/admincore"
	"bfserver/internal/catalog"
	"bfserver/internal/forge"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// rewardKind is a reward type that the Presents box pays (forge.RewardListError).
type rewardKind struct {
	Code    int32
	Label   i18n.Msg
	NeedsID bool
}

// rewardKinds are the payable types, in code order.
var rewardKinds = []rewardKind{
	{3, tr.N("zel"), false}, {4, tr.N("item"), true}, {5, tr.N("material"), true}, {6, tr.N("unit"), true}, {7, tr.N("sphere"), true},
	{8, tr.N("gems"), false}, {9, tr.N("dungeon key"), true}, {11, tr.N("karma"), false}, {12, tr.N("medal"), true},
	{17, tr.N("Summoner SP"), false}, {18, tr.N("Summoner weapon"), true}, {8000, tr.N("summon ticket"), false},
	{8001, tr.N("summon ticket (v2)"), true}, {8002, tr.N("guild tokens"), false}, {8004, tr.N("event token"), true},
	{8005, tr.N("selector ticket"), true},
}

// rewardEntry is a reward of a list, named.
type rewardEntry struct {
	Raw    string
	Label  i18n.Msg // type (zero: type unknown to the Presents box)
	ID     string
	Name   string
	Amount string
	Skill  string // Elgif skill of a unit (sixth field)
}

// rewardList reads a "type:id:amount:0:0[:skill]" list for display; the daily cap
// (daily:N) of a repeat list is taken out of it.
func rewardList(cat *catalog.Snapshot, text string) (entries []rewardEntry, daily string) {
	if text == "" {
		return nil, ""
	}
	for _, raw := range strings.Split(text, ",") {
		if rest, ok := strings.CutPrefix(raw, "daily:"); ok {
			daily = rest
			continue
		}
		e := rewardEntry{Raw: raw}
		parts := strings.Split(raw, ":")
		if len(parts) >= 3 {
			e.ID, e.Amount = parts[1], parts[2]
			if len(parts) == 6 {
				e.Skill = parts[5]
			}
			if code, ok := parseInt32(parts[0]); ok {
				for _, k := range rewardKinds {
					if k.Code != code {
						continue
					}
					e.Label = k.Label
					if !k.NeedsID {
						e.ID = ""
					} else if id, ok := parseInt32(parts[1]); ok && code >= 4 && code <= 7 {
						if t := cat.OfferTarget(code, id); !t.Name.IsZero() && !strings.HasPrefix(t.Name.String(), "#") {
							e.Name = t.Name.String()
						}
					}
				}
			}
		}
		entries = append(entries, e)
	}
	return entries, daily
}

// unknownItemInRewards (fix E41) returns the rejection of the first item (types 4, 5 and 7)
// of a "type:id:amount:…" list that the client does not know; "" otherwise.
func unknownItemInRewards(c *webadmin.Ctx, text string) string {
	for _, raw := range strings.Split(text, ",") {
		parts := strings.Split(raw, ":")
		if len(parts) < 3 || (parts[0] != "4" && parts[0] != "5" && parts[0] != "7") {
			continue
		}
		id, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			continue // the forge says so
		}
		if err := admincore.CheckItemKnownToClient(id); err != nil {
			return c.T("Reward \"%s\": %s.", raw, c.Localize(err))
		}
	}
	return ""
}

type rewardsView struct {
	Tabs     []tab
	CanWrite bool
	M        catalog.Mission
	// R is the rewards at the next startup (image and override as written);
	// LiveFirst, LiveRepeat: those the game serves.
	R                     overlay.MissionRewards
	LiveFirst, LiveRepeat string
	Waiting               bool // the next startup will change the rewards served
	// The form.
	First, Repeat                 string
	FirstList, RepeatList         []rewardEntry
	Daily                         string
	LiveFirstList, LiveRepeatList []rewardEntry
	Base                          string
	Files                         []overlay.FileState
	Pending                       bool
	Kinds                         []rewardKind
	Errors                        []fieldErr
	Report                        *overlay.Report
}

func (v rewardsView) ErrFor(field string) string { return errFor(v.Errors, field) }

// rewardsView returns the rewards page of the mission ms, with the form filled from first
// and repeat.
func (m *module) rewardsView(r *http.Request, c *webadmin.Ctx, ms catalog.Mission, info overlay.MissionRewards, first, repeat string) rewardsView {
	cat := m.catalog()
	v := rewardsView{Tabs: m.tabs("/missions"), CanWrite: c.Account.Can(adminauth.PermContentWrite) && m.s.Enabled(),
		M: ms, R: info, First: first, Repeat: repeat, Base: info.SHA, Kinds: rewardKinds,
		Files: m.fileStates(r, overlay.PathMissionMst)}
	if row := missionRow(ms.ID); row != nil {
		v.LiveFirst, v.LiveRepeat = row.ClearRewards, row.RepeatClearBonus
		v.Waiting = v.LiveFirst != info.First || v.LiveRepeat != info.Repeat
	}
	for _, f := range v.Files {
		v.Pending = v.Pending || f.Pending
	}
	v.FirstList, _ = rewardList(cat, first)
	v.RepeatList, v.Daily = rewardList(cat, repeat)
	v.LiveFirstList, _ = rewardList(cat, v.LiveFirst)
	v.LiveRepeatList, _ = rewardList(cat, v.LiveRepeat)
	return v
}

func (m *module) renderRewards(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx, status int, v rewardsView, problem string) {
	title := c.T("Rewards of \"%s\"", v.M.Name)
	p := m.page(r, c, title, web.Crumb{Label: v.M.Name, Href: "/missions/" + strconv.Itoa(int(v.M.ID))}, web.Crumb{Label: c.T("Rewards")})
	p.Lead = c.T("What a player finds in the Presents box after this mission.")
	webadmin.Guide(p, c.T("The first clear is paid once per player: that is the place for the fine prizes."), web.MoodNeutral)
	if problem != "" {
		p.Problem = problem
	} else if v.Report != nil && v.Report.Conflict {
		p.Problem = writeError(c, &overlay.ConflictError{Paths: conflictPaths(v.Report)})
	}
	p.Data = v
	m.render(w, r, status, "rewards", p)
}

// rewardsTarget returns the mission of the address and its rewards at the next startup.
func (m *module) rewardsTarget(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) (catalog.Mission, overlay.MissionRewards, bool) {
	id, ok := parseInt32(r.PathValue("id"))
	ms, found := m.catalog().Mission(id)
	if !ok || !found {
		m.notFound(w, r, c, c.T("This mission does not exist."))
		return ms, overlay.MissionRewards{}, false
	}
	info, err := m.s.MissionRewards(id)
	if err != nil {
		m.fail(w, r, c, err)
		return ms, info, false
	}
	return ms, info, true
}

func (m *module) rewards(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	ms, info, ok := m.rewardsTarget(w, r, c)
	if !ok {
		return
	}
	m.renderRewards(w, r, c, http.StatusOK, m.rewardsView(r, c, ms, info, info.First, info.Repeat), "")
}

func (m *module) saveRewards(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	if m.disabled(w, r, c) {
		return
	}
	ms, info, ok := m.rewardsTarget(w, r, c)
	if !ok {
		return
	}
	op := r.PostFormValue("op")
	clean := func(name string) string {
		return strings.Join(strings.Fields(r.PostFormValue(name)), "")
	}
	first, repeat := clean("first"), clean("repeated")
	if op == "image" {
		first, repeat = info.ImageFirst, info.ImageRepeat
	}
	v := m.rewardsView(r, c, ms, info, first, repeat)
	v.Base = r.PostFormValue("base")
	// The forge's check, list by list, to say which field to fix; the verdict on the whole
	// file (dry-run validation) follows in the preview.
	if why, bad := forge.RewardListError(first, false); first != "" && bad {
		v.Errors = append(v.Errors, fieldErr{Field: "reward-first", Msg: "The first-clear rewards " + why + ".", Forge: true})
	}
	if why, bad := forge.RewardListError(repeat, true); repeat != "" && bad {
		v.Errors = append(v.Errors, fieldErr{Field: "reward-repeated", Msg: "The repeat-clear rewards " + why + ".", Forge: true})
	}
	// Fix E41: an item the client does not know crashes its game (restoring the image is still
	// allowed: those are the game's rewards).
	if op != "image" {
		for _, l := range []struct{ field, text string }{{"reward-first", first}, {"reward-repeated", repeat}} {
			if msg := unknownItemInRewards(c, l.text); msg != "" {
				v.Errors = append(v.Errors, fieldErr{Field: l.field, Msg: msg})
			}
		}
	}
	change, err := m.s.MissionRewardsChange(ms.ID, first, repeat, v.Base)
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	rep, err := m.s.Validate(r.Context(), []overlay.Change{change})
	if err != nil {
		m.fail(w, r, c, err)
		return
	}
	v.Report = rep
	if len(v.Errors) == 0 && rep.Blocked {
		for _, f := range rep.Files {
			if f.Blocking {
				v.Errors = append(v.Errors, fieldErr{Field: "reward-first", Msg: f.After.Error, Forge: true})
			}
		}
	}
	if len(v.Errors) > 0 {
		m.renderRewards(w, r, c, http.StatusUnprocessableEntity, v, "")
		return
	}
	if op != "save" && op != "image" {
		m.renderRewards(w, r, c, http.StatusOK, v, "")
		return
	}
	id := strconv.Itoa(int(ms.ID))
	results, rep, err := m.s.Write(r.Context(), actorOf(c), overlay.OriginAdmin, i18n.Encode(tr.M("rewards of mission %d", ms.ID)), []overlay.Change{change})
	if err != nil {
		if rep != nil {
			v.Report = rep
		}
		if msg := writeError(c, err); msg != "" {
			m.renderRewards(w, r, c, http.StatusConflict, v, msg)
			return
		}
		m.fail(w, r, c, err)
		return
	}
	code := "rewards"
	if len(results) == 0 {
		code = "unchanged"
	}
	http.Redirect(w, r, "/missions/rewards/"+id+"?done="+code, http.StatusSeeOther)
}
