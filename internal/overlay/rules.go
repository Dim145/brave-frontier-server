package overlay

// server/rules.json as seen by the admin forms (batch W6, docs/web/missions.md): the file as
// it is written (windows, conditions, squad rules), reloaded strictly, modified rule by rule,
// then rewritten whole. The verdict stays that of the forge (forge.ValidateRules); nothing here
// replaces its check. The server reloads the file every 2 s: no game response changes as long
// as nobody writes.

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"bfserver/internal/forge"
	"bfserver/internal/i18n"
)

// PathRules is the rules file.
const PathRules = "server/rules.json"

// RuleWeekly is a weekly slot, "mon 08:00" to "fri 20:00" (UTC).
type RuleWeekly struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// RuleMonthly is a monthly span as written (extension X33, server time): days from/to of
// the month, or the nth weekday of the month for days days.
type RuleMonthly struct {
	From    *int32 `json:"from,omitempty"`
	To      *int32 `json:"to,omitempty"`
	Nth     *int32 `json:"nth,omitempty"`
	Weekday string `json:"weekday,omitempty"`
	Days    *int32 `json:"days,omitempty"`
}

// SquadRule is a squad rule as written.
type SquadRule struct {
	ID             string  `json:"id"`
	Missions       []int32 `json:"missions,omitempty"`
	Dungeons       []int32 `json:"dungeons,omitempty"`
	Areas          []int32 `json:"areas,omitempty"`
	Elements       []int32 `json:"elements,omitempty"`
	OneElement     bool    `json:"one_element,omitempty"`
	MaxCost        *int32  `json:"max_cost,omitempty"`
	MaxUnits       *int32  `json:"max_units,omitempty"`
	BannedUnits    []int32 `json:"banned_units,omitempty"`
	RequiredUnits  []int32 `json:"required_units,omitempty"`
	Helper         string  `json:"helper"`
	HelperElements []int32 `json:"helper_elements,omitempty"`
	Message        string  `json:"message,omitempty"`
}

// UnlockRule is a condition (missions to finish) as written.
type UnlockRule struct {
	ID        string  `json:"id"`
	Missions  []int32 `json:"missions,omitempty"`
	Dungeons  []int32 `json:"dungeons,omitempty"`
	Areas     []int32 `json:"areas,omitempty"`
	Gates     []int32 `json:"gates,omitempty"`
	Needs     []int32 `json:"needs"`
	NeedsMode string  `json:"needs_mode"`
	Message   string  `json:"message,omitempty"`
}

// ScheduleRule is a window (UTC dates "YYYY-MM-DD HH:MM:SS", slots) as written.
type ScheduleRule struct {
	ID       string       `json:"id"`
	Missions []int32      `json:"missions,omitempty"`
	Dungeons []int32      `json:"dungeons,omitempty"`
	Areas    []int32      `json:"areas,omitempty"`
	Gates    []int32      `json:"gates,omitempty"`
	Open     *string      `json:"open,omitempty"`
	Close    *string      `json:"close,omitempty"`
	Weekly   []RuleWeekly `json:"weekly,omitempty"`
	// Calendar spans, server time (extension X33): daily "HH:MM", yearly "MM-DD HH:MM".
	Daily   []RuleWeekly  `json:"daily,omitempty"`
	Monthly []RuleMonthly `json:"monthly,omitempty"`
	Yearly  []RuleWeekly  `json:"yearly,omitempty"`
	Message string        `json:"message,omitempty"`
}

// RuleRotationItem is an item of a rotation's pool as written (extension X34).
type RuleRotationItem struct {
	Label    string  `json:"label,omitempty"`
	Missions []int32 `json:"missions,omitempty"`
	Dungeons []int32 `json:"dungeons,omitempty"`
	Areas    []int32 `json:"areas,omitempty"`
	Gates    []int32 `json:"gates,omitempty"`
}

// RuleRotation is a rotation of rules.json as written (extension X34): every "2w", anchor "2026-12-14 00:00"
// (server time), slots items of the pool open at a time.
type RuleRotation struct {
	ID      string             `json:"id"`
	Every   string             `json:"every"`
	Anchor  string             `json:"anchor"`
	Slots   *int32             `json:"slots,omitempty"`
	Pool    []RuleRotationItem `json:"pool"`
	Message string             `json:"message,omitempty"`
}

// RulesFile is rules.json.
type RulesFile struct {
	Format    int32          `json:"format"`
	Squads    []SquadRule    `json:"squads,omitempty"`
	Unlocks   []UnlockRule   `json:"unlocks,omitempty"`
	Schedules []ScheduleRule `json:"schedules,omitempty"`
	Rotations []RuleRotation `json:"rotations,omitempty"`
}

func strictInto(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// UnmarshalJSON applies the forge's default values (helper "any") and rejects unknown keys.
func (r *SquadRule) UnmarshalJSON(b []byte) error {
	type plain SquadRule
	p := plain{Helper: "any"}
	if err := strictInto(b, &p); err != nil {
		return err
	}
	*r = SquadRule(p)
	return nil
}

// UnmarshalJSON: needs_mode defaults to "all", as in the forge.
func (r *UnlockRule) UnmarshalJSON(b []byte) error {
	type plain UnlockRule
	p := plain{NeedsMode: "all"}
	if err := strictInto(b, &p); err != nil {
		return err
	}
	*r = UnlockRule(p)
	return nil
}

// ParseRulesFile reloads rules.json for the forms. An *ErrForm error: the file cannot be read
// this way (broken JSON, unknown key) and is fixed in expert mode.
func ParseRulesFile(b []byte) (*RulesFile, error) {
	var f RulesFile
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return nil, &ErrForm{PathRules, tr.M("the file cannot be read (%s)", err.Error())}
	}
	if dec.More() {
		return nil, &ErrForm{PathRules, tr.N("text follows the JSON object")}
	}
	return &f, nil
}

// Empty reports whether there is no rule.
func (f *RulesFile) Empty() bool {
	return len(f.Squads) == 0 && len(f.Unlocks) == 0 && len(f.Schedules) == 0 && len(f.Rotations) == 0
}

// Marshal returns the written file (two spaces, final LF).
func (f *RulesFile) Marshal() ([]byte, error) {
	out := *f
	out.Format = 1
	return encodeJSON(out)
}

// Rules returns rules.json as it is written and its hash ("": absent, empty file).
func (s *Service) Rules() (*RulesFile, string, error) {
	data, present, err := s.readFile(PathRules)
	if err != nil {
		return nil, "", err
	}
	if !present {
		return &RulesFile{Format: 1}, "", nil
	}
	f, err := ParseRulesFile(data)
	if err != nil {
		return nil, sha(data), err
	}
	return f, sha(data), nil
}

// RulesChange returns the change that writes f; without any rule, the file is deleted (empty
// overlay: the game responds as before).
func (s *Service) RulesChange(f *RulesFile, baseSHA string) (Change, error) {
	if f.Empty() {
		return Change{Path: PathRules, Delete: true, BaseSHA: baseSHA}, nil
	}
	b, err := f.Marshal()
	if err != nil {
		return Change{}, err
	}
	return Change{Path: PathRules, Content: b, BaseSHA: baseSHA}, nil
}

// RuleLabel returns the name of a rule in the forge's report (its id, or "schedules #2" when
// the id is not usable). list: squads, unlocks, schedules or rotations.
func RuleLabel(id, list string, index int) string {
	ok := id != "" && len(id) <= 64
	for i := 0; ok && i < len(id); i++ {
		c := id[i]
		ok = c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '.' || c == '-'
	}
	if ok {
		return id
	}
	return list + " #" + strconv.Itoa(index+1)
}

// ---- Effects in the preview --------------------------------------------------------------

func init() { domainEffects = append(domainEffects, rulesDomainEffects) }

func rulesDomainEffects(s *Service, spec Spec, cur, next *env) []i18n.Msg {
	if spec.Path != PathRules {
		return nil
	}
	return capEffects(rulesEffects(s.now().Unix(), cur.readOpt(PathRules), next.readOpt(PathRules)))
}

// rulesEffects returns the rules added, removed or modified, and for each window touched its
// state now ("missions that close now").
func rulesEffects(now int64, before, after []byte) []i18n.Msg {
	type entry struct {
		kind  string
		id    string
		label i18n.Msg
		raw   string
	}
	index := func(b []byte) (map[string]entry, []string, *forge.RulesSnapshot) {
		out := map[string]entry{}
		var order []string
		if len(b) == 0 {
			return out, order, nil
		}
		f, err := ParseRulesFile(b)
		if err != nil {
			return out, order, nil
		}
		add := func(kind, id string, label i18n.Msg, v any) {
			raw, _ := json.Marshal(v)
			key := kind + "\x00" + id
			if _, dup := out[key]; !dup {
				order = append(order, key)
			}
			out[key] = entry{kind, id, label, string(raw)}
		}
		for _, r := range f.Schedules {
			add("schedule", r.ID, tr.M("Window \"%s\"", r.ID), r)
		}
		for _, r := range f.Unlocks {
			add("unlock", r.ID, tr.M("Condition \"%s\"", r.ID), r)
		}
		for _, r := range f.Squads {
			add("squad", r.ID, tr.M("Squad rule \"%s\"", r.ID), r)
		}
		for _, r := range f.Rotations {
			add("rotation", r.ID, tr.M("Rotation \"%s\"", r.ID), r)
		}
		return out, order, forge.ValidateRules(b).Snapshot
	}
	old, oldOrder, _ := index(before)
	nw, nwOrder, snap := index(after)
	// state returns the state of a window now, as a continuation of the sentence (zero Msg:
	// not a window).
	state := func(e entry) i18n.Msg {
		if snap != nil && e.kind == "rotation" {
			return rotationState(snap, e.id, now)
		}
		if snap == nil || e.kind != "schedule" {
			return i18n.Msg{}
		}
		i := slices.IndexFunc(snap.Schedules, func(r forge.ScheduleRule) bool { return r.ID == e.id })
		if i < 0 {
			return tr.N(" (set aside by the server)")
		}
		r := &snap.Schedules[i]
		if forge.IsOpen(r, now) {
			return tr.N(": open now")
		}
		if next, ok := forge.NextOpening(r, now); ok {
			return tr.M(": closed now, its targets close within 2 s; next opening %s", forge.OpeningText(next))
		}
		return tr.N(": ended, its targets close within 2 s")
	}
	var out []i18n.Msg
	for _, key := range nwOrder {
		e := nw[key]
		switch o, ok := old[key]; {
		case !ok:
			out = append(out, tr.M("%s added%s.", e.label, state(e)))
		case o.raw != e.raw:
			out = append(out, tr.M("%s changed%s.", e.label, state(e)))
		}
	}
	for _, key := range oldOrder {
		if _, ok := nw[key]; !ok {
			out = append(out, tr.M("%s removed: its targets are no longer restricted by it.", old[key].label))
		}
	}
	if len(out) == 0 && !bytes.Equal(before, after) {
		out = append(out, tr.N("The rules do not change (formatting only)."))
	}
	if snap != nil {
		if n := len(forge.ValidateRules(after).RuleErrors); n > 0 {
			out = append(out, tr.M("%d rule(s) would be set aside by the server (details in the verdict).", n))
		}
	}
	return out
}

// rotationState says which items of a rotation are open now, as a continuation of the
// sentence (extension X34).
func rotationState(snap *forge.RulesSnapshot, id string, now int64) i18n.Msg {
	rot := snap.RotationOf(id)
	if rot == nil {
		return tr.N(" (set aside by the server)")
	}
	var open []string
	for i := range snap.Schedules {
		r := &snap.Schedules[i]
		if r.Rotation == nil || r.Rotation.Rotation != id || !forge.IsOpen(r, now) {
			continue
		}
		label := r.Rotation.Label
		if label == "" {
			label = "#" + strconv.Itoa(int(r.Rotation.Index)+1)
		}
		open = append(open, label)
	}
	return tr.M(": open now: %s", strings.Join(open, ", "))
}
