package diag

// "Going live": the changes that wait for a restart of the server, in words, what the restart
// does to the players, and the requests of those who may not restart it.

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"bfserver/internal/catalog"
	"bfserver/internal/i18n"
	"bfserver/internal/overlay"
)

// GoingLive is what a restart would do now.
type GoingLive struct {
	At Time `json:"at"`
	// Changes are the files that wait, the latest first.
	Changes []LiveChange `json:"changes"`
	// PlayersOnline is the number of open game sessions: they are cut for a few seconds, and a
	// battle in progress may not be counted.
	PlayersOnline int `json:"players_online"`
	// CanRestart: the admin may restart this server (BF_WEB_RESTART).
	CanRestart bool             `json:"admin_can_restart"`
	Requests   []RestartRequest `json:"requests"`
	Findings   []Finding        `json:"findings"`
}

// LiveChange is a file that waits for a restart.
type LiveChange struct {
	Path   string `json:"path"`
	Name   string `json:"name"`
	Domain string `json:"domain"`
	By     string `json:"by,omitempty"` // "": written outside the admin
	When   Time   `json:"when"`
	Why    string `json:"why,omitempty"`
	// Effect is when the players see it once the server has restarted.
	Effect ChangeEffect `json:"effect"`
	// Added, Changed, Removed count the records touched; Records shows the first ones. Unknown:
	// what the server read at startup is no longer kept, the difference cannot be told.
	Added   int      `json:"added"`
	Changed int      `json:"changed"`
	Removed int      `json:"removed"`
	Unknown bool     `json:"difference_unknown,omitempty"`
	Records []string `json:"records,omitempty"`

	Pending overlay.PendingChange `json:"-"`
}

// RestartRequest is a request that waits for an owner. Note is text written by an administrator.
type RestartRequest struct {
	ID   int64  `json:"id"`
	By   string `json:"by"`
	When Time   `json:"when"`
	Note string `json:"note,omitempty"`
}

const recordsShown = 8

// GoingLive returns what waits for a restart at instant at.
func (s *Service) GoingLive(ctx context.Context, at time.Time) (GoingLive, error) {
	out := GoingLive{At: Time(at.Unix()), Changes: []LiveChange{}, Requests: []RestartRequest{}, Findings: []Finding{}}
	o := s.overlay()
	if o == nil {
		return out, nil
	}
	out.CanRestart, out.PlayersOnline = o.RestartEnabled(), o.GameSessions()
	list, err := o.PendingChanges(ctx)
	if err != nil {
		return out, err
	}
	for _, p := range list {
		s.NameRecords(p.State.Spec, &p.Changes)
		c := LiveChange{Path: p.State.Spec.Path, Name: p.State.Spec.Label.String(), Domain: overlay.DomainLabel(p.State.Spec.Domain).String(),
			By: p.By, When: Time(p.At), Why: i18n.Decode(i18n.Source, p.Why), Added: p.Changes.Added, Changed: p.Changes.Changed,
			Removed: p.Changes.Removed, Unknown: !p.BeforeKnown || p.Changes.Opaque, Pending: p}
		if c.Effect, err = EffectOf(c.Path); err != nil {
			return out, err
		}
		for _, r := range p.Changes.Records {
			if len(c.Records) == recordsShown {
				break
			}
			c.Records = append(c.Records, recordText(r))
		}
		out.Changes = append(out.Changes, c)
		open := &Action{"open_overlay_file", "Fix the file", "/overlay/file/" + c.Path}
		switch v := p.State.Verdict; {
		case v.BootError != "":
			out.Findings = append(out.Findings, Finding{Code: "golive.startup_would_fail", Severity: Urgent, Module: "overlay", Facts: Facts{ID: c.Path, Name: c.Name, Paths: []string{c.Path}, Message: v.BootError},
				Text: "Do not restart: the server would not start with " + c.Path + ": " + v.BootError, Action: open})
		case v.Refused():
			out.Findings = append(out.Findings, Finding{Code: "golive.file_rejected", Severity: Urgent, Module: "overlay", Facts: Facts{ID: c.Path, Name: c.Name, Paths: []string{c.Path}, Message: v.Error},
				Text: "The server would reject " + c.Path + " at the restart: players would get the original content of the game.", Action: open})
		}
	}
	restart := &Action{"restart_server", "Put into service", "/restart"}
	switch n := int64(len(out.Changes)); {
	case n == 0:
		out.Findings = append(out.Findings, Finding{Code: "golive.nothing", Severity: Info, Module: "overlay", Text: "Nothing waits for a restart: players already have everything."})
	case !out.CanRestart:
		out.Findings = append(out.Findings, Finding{Code: "golive.by_hand", Severity: Soon, Module: "overlay", Facts: Facts{Count: n},
			Text: "The admin may not restart this server: restart it from its host to put " + count(n, "change") + " live."})
	}
	if n := int64(out.PlayersOnline); n > 0 {
		out.Findings = append(out.Findings, Finding{Code: "golive.players_online", Severity: Info, Module: "overlay", Facts: Facts{Count: n},
			Text: count(n, "player") + " in the game now: the game is cut for a few seconds, and a battle in progress may not be counted."})
	} else {
		out.Findings = append(out.Findings, Finding{Code: "golive.nobody_online", Severity: Info, Module: "overlay", Text: "Nobody is in the game: a restart disturbs no one."})
	}
	asks, err := o.RestartRequests(ctx)
	if err != nil {
		return out, err
	}
	for _, r := range asks {
		out.Requests = append(out.Requests, RestartRequest{r.ID, r.By, Time(r.CreatedAt), r.Note})
		out.Findings = append(out.Findings, requestFinding(r, restart))
	}
	sortFindings(out.Findings)
	return out, nil
}

func requestFinding(r overlay.RestartRequest, a *Action) Finding {
	text := r.By + " asks for a restart of the server since " + stamp(r.CreatedAt) + "."
	if r.Note != "" {
		text += " Their note: " + strconv.Quote(r.Note)
	}
	return Finding{Code: "overlay.restart_requested", Severity: Soon, Module: "overlay", Text: text,
		Facts: Facts{ID: itoa(r.ID), Name: r.By, Since: Time(r.CreatedAt), Message: r.Note}, Action: a}
}

// todoRestartRequests lists the restart requests that wait for an owner.
func (s *Service) todoRestartRequests(ctx context.Context, _ int64) ([]Finding, error) {
	o := s.overlay()
	if o == nil {
		return nil, errOff
	}
	list, err := o.RestartRequests(ctx)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, r := range list {
		out = append(out, requestFinding(r, &Action{"answer_restart_request", "Answer the request", "/restart"}))
	}
	return out, nil
}

// recordText writes a record in one line: `changed "Fire" (3000): Price in gems 5 -> 4`.
func recordText(r overlay.RecordChange) string {
	word := map[string]string{overlay.OpAdd: "added ", overlay.OpDel: "removed "}[r.Op]
	if word == "" {
		word = "changed "
	}
	if r.ID == "" {
		word = "changed the settings of the file"
	} else {
		word += quoted(r.Name, r.ID)
	}
	var fields []string
	for i, f := range r.Fields {
		if i == 4 {
			fields = append(fields, "…")
			break
		}
		fields = append(fields, f.Name.String()+" "+short(f.Old)+" -> "+short(f.New))
	}
	if len(fields) == 0 {
		return word
	}
	return word + ": " + strings.Join(fields, "; ")
}

func short(v string) string {
	if v == "" {
		return "(nothing)"
	}
	if r := []rune(v); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return v
}

// NameRecords gives the records of a difference that carry no name the one of the catalog: gates,
// units, missions, dungeons and items.
func (s *Service) NameRecords(spec overlay.Spec, ch *overlay.Changes) {
	cat := s.cfg.Catalog()
	if cat == nil {
		return
	}
	name := recordNamer(cat, spec)
	if name == nil {
		return
	}
	for i := range ch.Records {
		r := &ch.Records[i]
		if id, err := strconv.ParseInt(r.ID, 10, 32); err == nil && r.Name == "" {
			if n := name(int32(id)); !strings.HasPrefix(n, "#") {
				r.Name = n
			}
		}
	}
}

func recordNamer(cat *catalog.Snapshot, spec overlay.Spec) func(int32) string {
	file := spec.Table + spec.Archive
	switch {
	case slices.Contains([]string{"gacha.json", "gacha_mst.json", "summon_rotation.json"}, file):
		return cat.GateTitle
	case spec.Kind.ID == overlay.KindUnitMst || slices.Contains([]string{"unit.json", "unit_mst.json", "unit_evo_mst.json"}, file):
		return cat.UnitName
	case slices.Contains([]string{"mission.json", "mission_mst.json"}, file):
		return cat.MissionName
	case file == "dungeon_mst.json":
		return cat.DungeonName
	case file == "item_mst.json":
		return cat.ItemName
	}
	return nil
}
