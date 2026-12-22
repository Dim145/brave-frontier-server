package challenges

// Home of the challenges: where each mode stands (diag.ChallengesCheck), in words, with what
// comes next and one thing to do. The modes an operator schedules come first; those that run by
// themselves say why nothing is asked of him.

import (
	"net/http"

	"bfserver/internal/adminauth"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

// modeCard is a mode on the home page.
type modeCard struct {
	Href, Title, Src, Icon string
	State                  string // c-state, or "" with Off
	Off                    i18n.Msg
	// Now says where it stands, Next what comes, Why what the server does alone.
	Now, Next, Why i18n.Msg
	Action, Label  string
	Gold           bool
	Problems       []web.Todo
}

type overviewView struct {
	Tabs            []tab
	Planned, Always []modeCard
	Failed          bool
}

// modeArt is the picture of a mode (relative to content/), the icon without it, and its page.
var modeArt = map[string]struct{ rel, icon, href string }{
	diag.ModeHunter:    {"challeng/frontier_hunter_banner.png", "crown", "/challenges/frontier-hunter"},
	diag.ModeGuildRaid: {"raid/raid_map/grand_map801_01.jpg", "swords", "/guild-raids"},
	diag.ModeArena:     {"challenge_arena/dungeon/standard_arena_banner.png", "star", arenaPath},
	diag.ModeColosseum: {"colosseum/colosseum_banner.png", "shield-check", "/challenges/colosseum"},
	diag.ModeRaids:     {"raid/raid_map/raid_map801_02.jpg", "swords", "/challenges/raids"},
	diag.ModeGate:      {"challeng/frontier_gate_banner.png", "flag", "/challenges/frontier-gate"},
	diag.ModeDaily:     {"", "list-ordered", "/challenges/tasks"},
}

// picture returns the address of a content file, "" when it is missing.
func (m *module) picture(rel string) string {
	if rel == "" || m.cfg.HasContent == nil || !m.cfg.HasContent(rel) {
		return ""
	}
	return "/content/" + rel
}

func (m *module) overview(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	st := m.diag.ChallengesCheck(r.Context(), m.now())
	v := overviewView{Tabs: tabs(sectionChallenges, sectionChallenges), Failed: len(st.Unchecked) > 0}
	problems, gold := 0, -1
	for _, mode := range st.Modes {
		card := m.modeCard(c, mode)
		problems += len(card.Problems)
		if mode.Mode == diag.ModeHunter || mode.Mode == diag.ModeGuildRaid {
			v.Planned = append(v.Planned, card)
			if card.Label != "" && (gold < 0 || (mode.State == diag.ModeNone && st.Modes[0].State != diag.ModeNone)) {
				gold = len(v.Planned) - 1
			}
		} else {
			v.Always = append(v.Always, card)
		}
	}
	if gold >= 0 {
		v.Planned[gold].Gold = true
	}
	p := m.page(r, c, sectionChallenges, c.T("Challenges"))
	p.Lead = c.T("Where each mode stands, what comes next, and what you can do about it.")
	if problems > 0 {
		webadmin.Guide(p, tr.Plural(c.Lang, problems, "%d thing needs you: it is written on its card.", "%d things need you: they are written on their cards.", problems), web.MoodWorried)
	} else {
		webadmin.Guide(p, c.T("Everything is running. Two modes wait for your ideas, the others go on by themselves."), web.MoodHappy)
	}
	p.Data = v
	m.render(w, r, http.StatusOK, "preview", p)
}

// modeCard writes a mode in words.
func (m *module) modeCard(c *webadmin.Ctx, st diag.ModeState) modeCard {
	art := modeArt[st.Mode]
	v := modeCard{Href: art.href, Src: m.picture(art.rel), Icon: art.icon, Title: modeName(c, st.Mode), State: web.StateLive}
	for _, p := range st.Points {
		if p.Action != nil {
			v.Problems = append(v.Problems, webadmin.FindingRow(c, p, m.now().Unix()))
		}
	}
	switch st.State {
	case diag.ModeEnding:
		v.State = web.StateEnding
	case diag.ModeScheduled:
		v.State = web.StateScheduled
	case diag.ModeFix:
		v.State = web.StateFix
	case diag.ModeNone:
		v.State, v.Off = "", tr.N("Nothing running##mode")
	case diag.ModeOff:
		v.State, v.Off = "", tr.N("Switched off##mode")
	}
	can := c.Account.Can(adminauth.PermContentWrite) && st.Settable != ""
	n, until := int(st.Players), c.Moment(int64(st.Until))
	switch st.Mode {
	case diag.ModeHunter:
		if can {
			v.Action, v.Label = hunterPlanPath, c.T("Choose the next event")
		}
		switch st.State {
		case diag.ModeOff:
			v.Now = tr.N("Whoever hosts the server has switched it off (BF_FEATURES).")
		case diag.ModeNone:
			v.Now = tr.N("No event is in service: players find the mode closed.")
		default:
			v.Now = tr.M("<strong>%s</strong> is open. This week ends on <strong>%s</strong>, with %s.", eventName(c, st.Now), until,
				pl(n, tr.M("%d hunter ranked", n), tr.M("%d hunters ranked", n)))
			v.Next = tr.N("The same event comes back every week until you choose another one.")
			if x := st.Next; x != nil {
				switch x.Reason {
				case "schedule":
					v.Next = tr.M("Planned for %s: %s.", c.Moment(int64(x.At)), x.Name)
				case "restart":
					v.Next = tr.M("%s takes over at the next restart of the server.", eventName(c, x.Ref))
				default:
					v.Next = tr.M("Then %s, on %s.", eventName(c, x.Ref), c.Moment(int64(x.At)))
				}
			}
		}
	case diag.ModeGuildRaid:
		if can {
			v.Action, v.Label = "/guild-raids/season/new", c.T("Schedule a season")
		}
		switch st.State {
		case diag.ModeOff:
			v.Now = tr.N("Whoever hosts the server has switched them off (BF_GUILD_RAID).")
		case diag.ModeFix:
			v.Now = tr.N("Their data is not loaded: nobody can play.")
		case diag.ModeNone:
			v.Now = tr.N("No season is planned. Guilds have nothing to fight for until you schedule one.")
		case diag.ModeScheduled:
			v.Now = tr.M("Season %s opens on <strong>%s</strong>.", st.Next.ID, c.Moment(int64(st.Next.At)))
		default:
			v.Now = tr.M("Season %s is open until <strong>%s</strong>, with %s.", st.Now.ID, until, pl(int(st.Runs), tr.M("%d room", st.Runs), tr.M("%d rooms", st.Runs)))
			v.Next = tr.N("No other season is planned after it.")
			if st.Next != nil {
				v.Next = tr.M("Then season %s, on %s.", st.Next.ID, c.Moment(int64(st.Next.At)))
			}
		}
	case diag.ModeArena:
		v.Action, v.Label = arenaPath+"#title-bots", c.T("Set the bots")
		if !can {
			v.Action, v.Label = arenaPath, c.T("See the ranking")
		}
		v.Now = pl(n, tr.M("Always open. <strong>%d player</strong> is ranked.", n), tr.M("Always open. <strong>%d players</strong> are ranked.", n))
		v.Why = tr.N("No season and no reward by rank: the rank follows the points.")
	case diag.ModeColosseum:
		v.Action, v.Label = art.href, c.T("See the ranking")
		v.Now = pl(n, tr.M("The season of the month ends on <strong>%s</strong>. %d player is ranked.", until, n), tr.M("The season of the month ends on <strong>%s</strong>. %d players are ranked.", until, n))
		v.Why = tr.N("One season per month: the server starts it and pays its gems by itself.")
	case diag.ModeRaids:
		v.Action, v.Label = raidsContentPath, c.T("Set the battles")
		if !can {
			v.Action, v.Label = art.href, c.T("See the rooms")
		}
		if st.State == diag.ModeOff {
			v.Now = tr.N("Whoever hosts the server has switched them off (BF_FEATURES).")
			break
		}
		v.Now = tr.M("Always open. %s, %s in a room.", pl(int(st.Runs), tr.M("<strong>%d battle</strong> in progress", st.Runs), tr.M("<strong>%d battles</strong> in progress", st.Runs)),
			pl(n, tr.M("%d player", n), tr.M("%d players", n)))
		v.Why = tr.N("No calendar: a raid opens when players open a room. You can change its bosses and its drops.")
	case diag.ModeGate:
		v.Action, v.Label = art.href, c.T("See the gates")
		v.Now = tr.M("Always open. <strong>%s</strong> for %s.", pl(st.Offered, tr.M("%d gate", st.Offered), tr.M("%d gates", st.Offered)), pl(n, tr.M("%d player", n), tr.M("%d players", n)))
		v.Why = tr.N("Its floors and rewards are also written in the game on the phones: they cannot be changed here.")
	case diag.ModeDaily:
		v.Action, v.Label = art.href, c.T("See today's tasks")
		v.Now = tr.M("%s and %s today. New ones on <strong>%s</strong>.", pl(st.Offered, tr.M("%d task", st.Offered), tr.M("%d tasks", st.Offered)),
			pl(st.Total, tr.M("%d challenge", st.Total), tr.M("%d challenges", st.Total)), until)
		v.Why = tr.N("The server draws them from the date: there is nothing to set.")
	}
	return v
}

func modeName(c *webadmin.Ctx, mode string) string {
	switch mode {
	case diag.ModeGuildRaid:
		return c.T("Guild raids")
	case diag.ModeArena:
		return c.T("Arena")
	case diag.ModeColosseum:
		return c.T("Colosseum")
	case diag.ModeRaids:
		return "Raids"
	case diag.ModeGate:
		return "Frontier Gate"
	case diag.ModeDaily:
		return c.T("Daily tasks")
	}
	return "Frontier Hunter"
}

// eventName names a Frontier Hunter event: its quests' name, else its number.
func eventName(c *webadmin.Ctx, ref diag.Ref) string {
	if ref.Name != "" {
		return ref.Name
	}
	return c.T("Event %s", ref.ID)
}

// pl picks one for a count of one, many otherwise.
func pl(n int, one, many i18n.Msg) i18n.Msg {
	if n == 1 {
		return one
	}
	return many
}
