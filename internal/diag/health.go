package diag

// Whether the server is well, in one sentence, then the figures with what is normal for each
// (docs/web/diagnostics.md § "Server health"). The figures are those of /metrics, counted since the
// server started.

import (
	"bytes"
	"context"
	"math"
	"slices"
	"strconv"
	"time"

	"bfserver/internal/metrics"
)

// State of a figure.
const (
	FigureOK     = "ok"
	FigureWatch  = "watch"  // outside what is normal
	FigureBroken = "broken" // players feel it
	FigureFew    = "few"    // too few requests to judge
	FigurePlain  = "plain"  // nothing to judge
)

// Figure is a figure of the server with what is normal.
type Figure struct {
	Code  string  `json:"code"`
	Group string  `json:"group"` // game, web, machine
	Value float64 `json:"value"`
	Unit  string  `json:"unit"` // count, percent, seconds, bytes, time
	// Normal is the most this figure should be; 0: no limit.
	Normal float64 `json:"normal_up_to,omitempty"`
	State  string  `json:"state"`
	// Of: the number of requests a share is counted on; Name: the handler it comes from most.
	Of   int64  `json:"of,omitempty"`
	Name string `json:"name,omitempty"`
}

// Health is the state of the server.
type Health struct {
	At       Time      `json:"at"`
	Severity Severity  `json:"severity"` // info: well
	Healthy  bool      `json:"healthy"`
	Text     string    `json:"text"` // the verdict
	Started  Time      `json:"started"`
	Problems []Finding `json:"problems"`
	Figures  []Figure  `json:"figures"`
	// Unchecked are the checks that could not run.
	Unchecked []Unchecked `json:"unchecked,omitempty"`
}

// What is normal. The game answers in a few milliseconds: half a second is already felt on a
// phone, and a share of errors above one percent means that something specific fails.
const (
	healthFew        = 50 // requests: below, a share says nothing
	normalErrors     = 1.0
	brokenErrors     = 10.0
	normalWebErrors  = 1.0
	normalSpeed      = 0.5
	brokenSpeed      = 3.0
	normalDatabase   = 0.1
	normalGoroutines = 5000
	normalMemory     = 4 << 30
	healthDBTimeout  = 3 * time.Second
	justStarted      = 600 // seconds
)

// latency adds up the buckets of a histogram.
type latency map[float64]float64

// under returns the bound under which the share q of the requests stay (the last bound when some
// go beyond it).
func (l latency) under(q float64) float64 {
	bounds := make([]float64, 0, len(l))
	for b := range l {
		bounds = append(bounds, b)
	}
	slices.Sort(bounds)
	if len(bounds) == 0 || l[bounds[len(bounds)-1]] == 0 {
		return 0
	}
	total, last := l[bounds[len(bounds)-1]], 0.0
	for _, b := range bounds {
		if math.IsInf(b, 1) {
			break
		}
		if last = b; l[b] >= q*total {
			return b
		}
	}
	return last
}

// Health returns the state of the server at instant at.
func (s *Service) Health(ctx context.Context, at time.Time) Health {
	out := Health{At: Time(at.Unix()), Severity: Info, Problems: []Finding{}, Figures: []Figure{}}
	problem := func(f Finding) { out.Problems = append(out.Problems, f) }
	skip := func(check, why string) { out.Unchecked = append(out.Unchecked, Unchecked{check, why}) }

	db, measured := s.databaseSpeed(ctx, problem)
	var b bytes.Buffer
	s.cfg.Metrics(&b)
	s.healthMetrics(&out, metrics.Parse(b.Bytes()), at, problem)
	if measured {
		out.Figures = append(out.Figures, db)
	} else {
		skip("database", "the database is not read here")
	}

	if s.cfg.MissingFiles == nil {
		skip("missing_files", "the game files are not read by this server")
	} else {
		n := s.cfg.MissingFiles()
		f := Figure{Code: "files.missing", Group: "game", Value: float64(n), Unit: "count", State: FigureOK}
		if n > 0 {
			f.State = FigureWatch
			problem(Finding{Code: "health.missing_files", Severity: Info, Module: "operations", Facts: Facts{Count: int64(n)},
				Text: count(int64(n), "game file") + " asked for by phones and not found: players see a blank there.", Action: &Action{"open_missing_files", "See the missing files", "/operations/missing-files"}})
		}
		out.Figures = append(out.Figures, f)
	}
	if s.cfg.StandIns != nil {
		// Not a problem: the game is served. The figure says how many originals are wanted.
		if n := s.cfg.StandIns(); n > 0 {
			out.Figures = append(out.Figures, Figure{Code: "files.stand_ins", Group: "game", Value: float64(n), Unit: "count", State: FigureOK})
		}
	}
	if v := s.BackupState(at); !v.Healthy {
		if v.Verdict.Code == "backup.unknown" {
			skip("backups", v.Verdict.Text)
		} else {
			problem(v.Verdict)
		}
	}
	if on, err := s.pushHealth(ctx, at); on && err != nil {
		problem(Finding{Code: "push.unreachable", Severity: Soon, Module: "notifications", Text: "The notification relay does not answer: phones get no notification.",
			Action: &Action{"open_notifications", "See the notifications", "/notifications"}})
	}

	sortFindings(out.Problems)
	urgent, soon := 0, 0
	for _, f := range out.Problems {
		switch f.Severity {
		case Urgent:
			urgent++
		case Soon:
			soon++
		}
	}
	switch out.Healthy = urgent+soon == 0; {
	case urgent > 0:
		out.Severity, out.Text = Urgent, "The server has a problem that players feel: "+out.Problems[0].Text
	case soon > 0:
		out.Severity, out.Text = Soon, "The game runs, but "+count(int64(soon), "point")+" to look at: "+out.Problems[0].Text
	case len(out.Unchecked) > 0:
		out.Text = "Nothing wrong was found, but some checks could not run."
	default:
		out.Text = "The server is well."
	}
	return out
}

// databaseSpeed asks the database for nothing: a round trip.
func (s *Service) databaseSpeed(ctx context.Context, problem func(Finding)) (Figure, bool) {
	if s.cfg.DB == nil {
		return Figure{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, healthDBTimeout)
	defer cancel()
	begin := time.Now()
	_, err := s.cfg.DB.Exec(ctx, "SELECT 1;")
	took := time.Since(begin).Seconds()
	f := Figure{Code: "database.speed", Group: "machine", Value: took, Unit: "seconds", Normal: normalDatabase, State: FigureOK}
	switch {
	case err != nil:
		s.cfg.Log.Warn("diagnostics: check failed", "check", "database", "error", err)
		f.State = FigureBroken
		problem(Finding{Code: "health.database_down", Severity: Urgent, Module: "operations",
			Text: "The database does not answer: nobody can play. Check that it runs, and the server log.", Action: &Action{"open_settings", "See the settings", "/system#BF_DB_DRIVER"}})
	case took > normalDatabase:
		f.State = FigureWatch
		problem(Finding{Code: "health.database_slow", Severity: Soon, Module: "operations", Facts: Facts{Factor: took},
			Text: "The database answers slowly: every action of the players waits for it. Look at the disk and at what else runs on the machine."})
	}
	return f, true
}

func (s *Service) healthMetrics(out *Health, samples []metrics.Series, at time.Time, problem func(Finding)) {
	if len(samples) == 0 {
		out.Unchecked = append(out.Unchecked, Unchecked{"metrics", "the server gave no figure"})
		return
	}
	var ok, failed, web, webFailed float64
	speed, failures := latency{}, map[string]float64{}
	plain := map[string]float64{}
	for _, m := range samples {
		switch m.Name {
		case "bf_game_requests_total":
			if m.Labels["result"] == "error" {
				failed += m.Value
				failures[m.Labels["handler"]] += m.Value
			} else {
				ok += m.Value
			}
		case "bf_game_request_duration_seconds_bucket":
			if le, err := strconv.ParseFloat(m.Labels["le"], 64); err == nil {
				speed[le] += m.Value
			}
		case "bf_http_requests_total":
			web += m.Value
			if m.Labels["code"] >= "500" {
				webFailed += m.Value
			}
		case "bf_sessions_active", "go_goroutines", "go_memory_total_bytes", "process_start_time_seconds":
			plain[m.Name] = m.Value
		}
	}
	add := func(f Figure) { out.Figures = append(out.Figures, f) }
	total := ok + failed
	worst := ""
	for name, n := range failures {
		if n > 0 && (worst == "" || n > failures[worst] || (n == failures[worst] && name < worst)) {
			worst = name
		}
	}
	add(Figure{Code: "game.sessions", Group: "game", Value: plain["bf_sessions_active"], Unit: "count", State: FigurePlain})
	add(Figure{Code: "game.requests", Group: "game", Value: total, Unit: "count", State: FigurePlain})

	share := Figure{Code: "game.errors", Group: "game", Unit: "percent", Normal: normalErrors, Of: int64(total), Name: worst, State: FigureFew}
	quick := Figure{Code: "game.speed", Group: "game", Value: speed.under(0.95), Unit: "seconds", Normal: normalSpeed, Of: int64(total), State: FigureFew}
	if total > 0 {
		share.Value = failed * 100 / total
	}
	if total >= healthFew {
		share.State, quick.State = level(share.Value, normalErrors, brokenErrors), level(quick.Value, normalSpeed, brokenSpeed)
	}
	if share.State == FigureWatch || share.State == FigureBroken {
		f := Finding{Code: "health.game_errors", Severity: Soon, Module: "operations", Facts: Facts{Name: worst, Factor: share.Value, Count: int64(failed), Total: int64(total)},
			Text:   strconv.FormatFloat(share.Value, 'f', 1, 64) + "% of the game requests fail since the start, most of them in " + worst + ". The server log says why.",
			Action: &Action{"open_requests", "See the requests", "/operations#title-handlers"}}
		if share.State == FigureBroken {
			f.Severity = Urgent
		}
		problem(f)
	}
	if quick.State == FigureWatch || quick.State == FigureBroken {
		f := Finding{Code: "health.game_slow", Severity: Soon, Module: "operations", Facts: Facts{Factor: quick.Value},
			Text:   "The game answers slowly: one request in twenty takes more than half a second. Look at the slowest requests, the database and the load of the machine.",
			Action: &Action{"open_requests", "See the requests", "/operations#title-handlers"}}
		if quick.State == FigureBroken {
			f.Severity = Urgent
		}
		problem(f)
	}
	add(share)
	add(quick)

	add(Figure{Code: "web.requests", Group: "web", Value: web, Unit: "count", State: FigurePlain})
	fails := Figure{Code: "web.errors", Group: "web", Unit: "percent", Normal: normalWebErrors, Of: int64(web), State: FigureFew}
	if web > 0 {
		fails.Value = webFailed * 100 / web
	}
	if web >= healthFew {
		if fails.State = level(fails.Value, normalWebErrors, math.Inf(1)); fails.State == FigureWatch {
			problem(Finding{Code: "health.web_errors", Severity: Soon, Module: "operations", Facts: Facts{Factor: fails.Value, Count: int64(webFailed), Total: int64(web)},
				Text:   "The server fails on " + strconv.FormatFloat(fails.Value, 'f', 1, 64) + "% of the web requests (codes 5xx). The server log says why.",
				Action: &Action{"open_requests", "See the requests", "/operations#title-handlers"}})
		}
	}
	add(fails)

	memory := Figure{Code: "machine.memory", Group: "machine", Value: plain["go_memory_total_bytes"], Unit: "bytes", Normal: normalMemory}
	if memory.State = level(memory.Value, normalMemory, math.Inf(1)); memory.State == FigureWatch {
		problem(Finding{Code: "health.memory", Severity: Soon, Module: "operations", Text: "The server uses more memory than usual: it may be stopped by the machine. Restart it at a quiet hour.",
			Action: &Action{"open_going_live", "Open Going live", "/restart"}})
	}
	add(memory)
	tasks := Figure{Code: "machine.goroutines", Group: "machine", Value: plain["go_goroutines"], Unit: "count", Normal: normalGoroutines}
	if tasks.State = level(tasks.Value, normalGoroutines, math.Inf(1)); tasks.State == FigureWatch {
		problem(Finding{Code: "health.goroutines", Severity: Soon, Module: "operations", Text: "The server does too many things at once: some never end. Restart it at a quiet hour, and keep the log.",
			Action: &Action{"open_going_live", "Open Going live", "/restart"}})
	}
	add(tasks)
	if started := int64(plain["process_start_time_seconds"]); started > 0 {
		out.Started = Time(started)
		add(Figure{Code: "machine.started", Group: "machine", Value: float64(started), Unit: "time", State: FigurePlain})
		if age := at.Unix() - started; age >= 0 && age < justStarted {
			problem(Finding{Code: "health.just_started", Severity: Info, Module: "operations", Facts: Facts{Since: Time(started)},
				Text: "The server started " + span(age) + " ago: the figures cover only that time."})
		}
	}
}

func level(v, normal, broken float64) string {
	switch {
	case v > broken:
		return FigureBroken
	case v > normal:
		return FigureWatch
	}
	return FigureOK
}
