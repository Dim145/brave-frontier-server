package challenges

// Daily tasks and challenges, read-only: the rotation of the day and the Brave Points bundles,
// the challenge window, and a player's state.

import (
	"net/http"

	"bfserver/internal/admincore"
	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

type prizeView struct {
	admincore.DailyPrize
	Label string
	Lot   lotView // the reward, with its picture
}

type dailyView struct {
	Tabs   []tab
	Day    admincore.DailyOverview
	Prizes []prizeView
	Read   i18n.Msg // the day, in one sentence
}

// clientTitleKeys holds the bundle titles of daily_task_prize_mst that are keys of the
// client's built-in texts (in libgame.so, not in the downloaded dictionaries): 10 rows of plain
// summon tickets (present type 8000). The client shows its text in their place; the admin shows
// the same words, not the key.
var clientTitleKeys = map[string]i18n.Msg{
	"SUMMON_TICKET_SINGULAR": tr.N("Summon Ticket"),
	"SUMMON_TICKET_PLURAL":   tr.N("Summon Tickets"),
}

func (m *module) prizeViews(lang string, prizes []admincore.DailyPrize) []prizeView {
	cat := m.catalog()
	out := make([]prizeView, 0, len(prizes))
	for _, p := range prizes {
		if t, ok := clientTitleKeys[p.Title]; ok {
			p.Title = t.In(lang)
		}
		out = append(out, prizeView{DailyPrize: p, Label: presentLabel(lang, cat, p.PresentType, itoa(p.TargetID), max(p.Count, 1))})
	}
	return out
}

func (m *module) daily(w http.ResponseWriter, r *http.Request, c *webadmin.Ctx) {
	day, err := m.core.DailyOverview(r.Context())
	if err != nil {
		m.fail(w, r, c, sectionChallenges, err)
		return
	}
	v := dailyView{Tabs: tabs(sectionChallenges, "/challenges/tasks"), Day: day, Prizes: m.prizeViews(c.Lang, day.Prizes)}
	var points int64
	for _, t := range day.Tasks {
		points += t.Points
	}
	v.Read = tr.M("Finishing the %d tasks of today brings <strong>%s Brave Points</strong>. New tasks on <strong>%s</strong>.", len(day.Tasks), i18n.Num(points+day.Bonus), c.Moment(day.NextReset))
	for i := range v.Prizes {
		p := &v.Prizes[i]
		p.Lot = m.lotView(c, diag.HunterPrize{Type: p.PresentType, ID: p.TargetID, Count: max(p.Count, 1)})
	}
	p := m.page(r, c, sectionChallenges, c.T("Daily tasks and challenges"), web.Crumb{Label: c.T("Daily tasks")})
	p.Data = v
	m.render(w, r, http.StatusOK, "tasks", p)
}

func (m *module) loadPlayerDaily(r *http.Request, v *playerView) error {
	d, err := m.core.PlayerDaily(r.Context(), v.ID)
	if err != nil {
		return err
	}
	v.Daily, v.DailyPrizes = d, m.prizeViews(v.c.Lang, d.Prizes)
	return nil
}
