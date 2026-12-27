package challenges

// "Server health" (/operations): the verdict of internal/diag/health.go in one sentence, the
// problems first with what to do about each, then the figures with what is normal. The tables by
// handler and by route follow, folded (ops.go).

import (
	"strconv"
	"time"

	"bfserver/internal/diag"
	"bfserver/internal/i18n"
	"bfserver/internal/web"
	"bfserver/internal/webadmin"
)

type healthView struct {
	Severity string // urgent, soon, info: the look of the verdict
	Text     string
	Problems []web.Todo
	Groups   []figureGroup
	// Unchecked names the checks that could not run.
	Unchecked []string
}

type figureGroup struct {
	Title string
	Rows  []figureRow
}

type figureRow struct {
	Name, What, Value, Normal, State string
	Started                          int64 // an instant instead of Value
}

var figureGroups = []struct {
	key   string
	title i18n.Msg
}{{"game", tr.N("The game")}, {"web", tr.N("The pages and the files")}, {"machine", tr.N("The machine")}}

// figureTexts name the figures, and say in a line what each one counts.
var figureTexts = map[string]struct{ name, what i18n.Msg }{
	"game.sessions":      {tr.N("Players in the game"), tr.N("Sessions still open")},
	"game.requests":      {tr.N("Game requests"), tr.N("Since the server started")},
	"game.errors":        {tr.N("Requests that fail"), tr.N("What a player sees as an error message")},
	"game.speed":         {tr.N("Answer time of the game"), tr.N("Nineteen requests out of twenty are faster")},
	"files.missing":      {tr.N("Missing files"), tr.N("Asked for by phones and not found")},
	"files.stand_ins":    {tr.N("Stand-ins"), tr.N("Files served in place of an original still wanted")},
	"web.requests":       {tr.N("Web requests"), tr.N("Pages, pictures and sounds, since the start")},
	"web.errors":         {tr.N("Failures of the server"), tr.N("Requests it could not answer (codes 5xx)")},
	"machine.memory":     {tr.N("Memory"), tr.N("Taken from the machine by the server")},
	"machine.goroutines": {tr.N("Tasks in progress"), tr.N("What the server does at the same time")},
	"machine.started":    {tr.N("Started"), tr.N("The figures count from there")},
	"database.speed":     {tr.N("Answer time of the database"), tr.N("A round trip, measured just now")},
}

// problemTexts say a problem and what to do about it.
var problemTexts = map[string]struct {
	icon              string
	what, why, action i18n.Msg
}{
	"health.database_down":  {"server", tr.N("The database does not answer"), tr.N("Nobody can play. Check that it runs and that its disk is not full; the server log gives the error."), tr.N("See its settings")},
	"health.database_slow":  {"server", tr.N("The database answers slowly"), tr.N("Every action of the players waits for it. Look at the disk and at what else runs on the machine."), i18n.Msg{}},
	"health.game_errors":    {"circle-alert", tr.N("Too many game requests fail"), tr.N("Look for the handler named here in the server log: the line gives the cause."), tr.N("See the requests")},
	"health.game_slow":      {"timer", tr.N("The game answers slowly"), tr.N("Players wait at each action. Look at the slowest requests, then at the load of the machine."), tr.N("See the requests")},
	"health.web_errors":     {"globe", tr.N("The server fails on web requests"), tr.N("Pages or files are not delivered. The server log gives the cause."), tr.N("See the requests")},
	"health.memory":         {"activity", tr.N("The server uses a lot of memory"), tr.N("The machine may stop it. Restart it at a quiet hour."), tr.N("Open Going live")},
	"health.goroutines":     {"activity", tr.N("Tasks pile up in the server"), tr.N("Some never end. Keep the log, then restart at a quiet hour."), tr.N("Open Going live")},
	"health.missing_files":  {"image", tr.N("Game files are missing"), tr.N("Players see a blank or a replacement picture there."), tr.N("See the missing files")},
	"health.just_started":   {"clock", tr.N("The server has just started"), tr.N("The figures cover only the last minutes."), i18n.Msg{}},
	"push.unreachable":      {"smartphone", tr.N("The notification relay does not answer"), tr.N("Phones get no notification until it is back."), tr.N("See the notifications")},
	"backup.no_destination": {"history", tr.N("Nothing is backed up"), tr.N("Without a copy, a broken disk loses every player's progress. Choose where the copies go."), tr.N("Set the backups")},
	"backup.disabled":       {"history", tr.N("The backups are switched off"), tr.N("Without a copy, a broken disk loses every player's progress."), tr.N("Set the backups")},
	"backup.agent_missing":  {"history", tr.N("The backups have no agent"), tr.N("They are on, but nothing makes them: start the bfbackup service."), i18n.Msg{}},
	"backup.agent_silent":   {"history", tr.N("The backup agent is silent"), tr.N("No copy will be made until the bfbackup service runs again."), i18n.Msg{}},
	"backup.failed":         {"history", tr.N("The last backup failed"), tr.N("Its page gives the error."), tr.N("Open the backups")},
	"backup.late":           {"history", tr.N("The backups are late"), tr.N("The last good copy is older than planned."), tr.N("Open the backups")},
	"backup.none_yet":       {"history", tr.N("The first backup has not finished"), tr.N("Nothing can be restored before it has."), tr.N("Open the backups")},
}

// checkTexts name the checks that could not run.
var checkTexts = map[string]i18n.Msg{"metrics": tr.N("the figures of the server"), "missing_files": tr.N("the missing files"), "backups": tr.N("the backups##check"), "database": tr.N("the database")}

func (m *module) health(c *webadmin.Ctx, h diag.Health) *healthView {
	v := &healthView{Severity: string(h.Severity)}
	urgent, soon := 0, 0
	for _, f := range h.Problems {
		switch f.Severity {
		case diag.Urgent:
			urgent++
		case diag.Soon:
			soon++
		}
		v.Problems = append(v.Problems, problemRow(c, f))
	}
	switch {
	case urgent > 0:
		v.Text = c.T("Players feel a problem: %s", v.Problems[0].What)
	case soon == 1:
		v.Text = c.T("The game runs. One thing to look at: %s", v.Problems[0].What)
	case soon > 1:
		v.Text = c.T("The game runs. %d things to look at", soon)
	case len(h.Unchecked) > 0:
		v.Text = c.T("Nothing wrong was found, but some checks could not run")
	default:
		v.Text = c.T("The server is well")
	}
	for _, g := range figureGroups {
		out := figureGroup{Title: c.Text(g.title)}
		for _, f := range h.Figures {
			if f.Group == g.key {
				out.Rows = append(out.Rows, figure(c, f))
			}
		}
		if len(out.Rows) > 0 {
			v.Groups = append(v.Groups, out)
		}
	}
	for _, u := range h.Unchecked {
		if t, ok := checkTexts[u.Check]; ok {
			v.Unchecked = append(v.Unchecked, c.Text(t))
		} else {
			v.Unchecked = append(v.Unchecked, u.Check)
		}
	}
	return v
}

func problemRow(c *webadmin.Ctx, f diag.Finding) web.Todo {
	t, ok := problemTexts[f.Code]
	if !ok { // TestHealthTexts
		return web.Todo{Severity: string(f.Severity), What: f.Text}
	}
	r := web.Todo{Severity: string(f.Severity), Icon: t.icon, What: c.Text(t.what), Why: c.Text(t.why)}
	switch f.Code {
	case "health.game_errors":
		r.What = c.T("%s of the game requests fail, most of them in %s", web.Percent(c.Lang, f.Facts.Factor), f.Facts.Name)
	case "health.missing_files":
		r.What = c.T("%d game file(s) missing", f.Facts.Count)
	case "health.web_errors":
		r.What = c.T("The server fails on %s of the web requests", web.Percent(c.Lang, f.Facts.Factor))
	}
	if f.Action != nil && !t.action.IsZero() {
		if c.Opens(f.Action.Path) { // otherwise the sentence alone
			r.Href, r.Action = f.Action.Path, c.Text(t.action)
		}
	}
	return r
}

func figure(c *webadmin.Ctx, f diag.Figure) figureRow {
	t := figureTexts[f.Code]
	r := figureRow{Name: c.Text(t.name), What: c.Text(t.what), State: f.State}
	if t.name.IsZero() {
		r.Name = f.Code
	}
	write := func(v float64) string {
		switch f.Unit {
		case "percent":
			return web.Percent(c.Lang, v)
		case "seconds":
			return secondsText(c.Lang, v)
		case "bytes":
			if v >= 1<<30 {
				return c.T("%s GiB", decimal(c.Lang, v/(1<<30), 1))
			}
			return megabytesText(c.Lang, v)
		}
		return web.Number(c.Lang, int64(v))
	}
	if f.Unit == "time" {
		r.Started = int64(f.Value)
	} else {
		r.Value = write(f.Value)
	}
	switch {
	case f.State == diag.FigureFew:
		r.Normal = c.T("too few requests to judge")
	case f.Code == "files.missing":
		r.Normal = c.T("normal: none")
	case f.Normal > 0:
		r.Normal = c.T("normal: up to %s", write(f.Normal))
	}
	return r
}

// uptime is the lead of the page: since when the figures count.
func uptime(c *webadmin.Ctx, h diag.Health) string {
	if h.Started == 0 {
		return c.T("One sentence, then the figures and what is normal for each.")
	}
	d := time.Duration(int64(h.At)-int64(h.Started)) * time.Second
	switch {
	case d >= 48*time.Hour:
		return c.T("Running for %s days without a stop.", strconv.Itoa(int(d.Hours()/24)))
	case d >= 2*time.Hour:
		return c.T("Running for %s hours without a stop.", strconv.Itoa(int(d.Hours())))
	}
	return c.T("Started less than two hours ago.")
}
