package main

// Verdict of a regression run: the differences of the bfdiff JSON reports are checked
// against the list of expected differences (scenarios/bench-expected.json), which names
// each one by its intended deviation, scenario, step and fields, and by the time window
// where it shows. See README.md, "Regression bench".

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Time windows of an expected difference, in UTC. The C++ server's game day starts at
// 08:00 UTC; what it counts in UTC rolls over 8 hours earlier than in the Go server
// (intended deviation E44).
const (
	windowAny   = "any"
	windowDay   = "day"   // 08:00 to 24:00 UTC
	windowNight = "night" // 00:00 to 08:00 UTC
)

// expectedList is the file of expected differences.
type expectedList struct {
	Doc       string             `json:"doc,omitempty"`
	Scenarios []expectedScenario `json:"scenarios"`
	Expected  []*expectedDiff    `json:"expected"`
}

// expectedScenario is a scenario of a complete run, with its number of steps.
type expectedScenario struct {
	Name  string `json:"name"`
	Steps int    `json:"steps"`
}

// expectedDiff is an expected difference: the steps of a scenario where it shows, and
// the fields (generic paths of the report) it may change.
type expectedDiff struct {
	Deviation string   `json:"deviation"`          // E25, E26, E44…
	Scenario  string   `json:"scenario"`           // report name: report-<scenario>.json
	Steps     []int    `json:"steps"`              // indices in the report
	Request   string   `json:"request"`            // name or request id of these steps (check)
	Fields    []string `json:"fields"`             // generic paths; a path also covers what is below it
	Window    string   `json:"window,omitempty"`   // any (default), day, night
	Optional  string   `json:"optional,omitempty"` // why it may not show: then never "missing"
	Why       string   `json:"why"`
}

var deviationID = regexp.MustCompile(`^[A-Z][0-9]+$`)

// What -propose writes for the deviation and the reason, to replace by hand: the list
// refuses them.
const (
	proposedDeviation = "E0"
	proposedWhy       = "TODO"
)

// loadExpected reads and checks the list of expected differences.
func loadExpected(path string) (*expectedList, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l expectedList
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&l); err != nil {
		return nil, fmt.Errorf("expected differences %s: %w", path, err)
	}
	if err := l.check(); err != nil {
		return nil, fmt.Errorf("expected differences %s: %w", path, err)
	}
	return &l, nil
}

func (l *expectedList) check() error {
	steps := map[string]int{}
	for _, s := range l.Scenarios {
		if s.Name == "" || s.Steps <= 0 {
			return fmt.Errorf("scenario %q: a name and a positive number of steps", s.Name)
		}
		if _, dup := steps[s.Name]; dup {
			return fmt.Errorf("scenario %q listed twice", s.Name)
		}
		steps[s.Name] = s.Steps
	}
	for i, e := range l.Expected {
		where := fmt.Sprintf("entry %d (%s %s)", i+1, e.Deviation, e.Scenario)
		switch {
		case !deviationID.MatchString(e.Deviation):
			return fmt.Errorf("%s: deviation %q is not an id such as E25", where, e.Deviation)
		case e.Request == "" || e.Why == "":
			return fmt.Errorf("%s: request and why are required", where)
		case len(e.Steps) == 0 || len(e.Fields) == 0:
			return fmt.Errorf("%s: at least one step and one field", where)
		case e.Deviation == proposedDeviation || e.Why == proposedWhy:
			return fmt.Errorf("%s: proposal of -propose not completed (deviation and why)", where)
		}
		switch e.Window {
		case "", windowAny, windowDay, windowNight:
		default:
			return fmt.Errorf("%s: window %q (any, day, night)", where, e.Window)
		}
		n, known := steps[e.Scenario]
		if len(l.Scenarios) > 0 && !known {
			return fmt.Errorf("%s: scenario not in the list of scenarios", where)
		}
		for _, s := range e.Steps {
			if s <= 0 || (known && s > n) {
				return fmt.Errorf("%s: step %d outside 1..%d", where, s, n)
			}
		}
		for _, f := range e.Fields {
			if f == "" {
				return fmt.Errorf("%s: empty field", where)
			}
		}
	}
	return nil
}

// windowAt is the window of a step sent at this Unix time ("" when the time is unknown:
// report written before the steps carried it).
func windowAt(unix int64) string {
	if unix <= 0 {
		return ""
	}
	if time.Unix(unix, 0).UTC().Hour() < 8 {
		return windowNight
	}
	return windowDay
}

// activeIn says whether the entry applies in this window (all of them when it is unknown).
func (e *expectedDiff) activeIn(w string) bool {
	return w == "" || e.Window == "" || e.Window == windowAny || e.Window == w
}

// windowSpecific says whether the entry depends on the window.
func (e *expectedDiff) windowSpecific() bool {
	return e.Window == windowDay || e.Window == windowNight
}

// names says whether the entry's request designates this step.
func (e *expectedDiff) names(st *stepResult) bool {
	return st.Name == e.Request || st.Request == e.Request || strings.HasPrefix(st.Name, e.Request+" ")
}

// covers says whether a field of the entry covers this generic path (itself or what is
// below it).
func (e *expectedDiff) covers(generic string) (string, bool) {
	for _, f := range e.Fields {
		if generic == f || strings.HasPrefix(generic, f+".") || strings.HasPrefix(generic, f+"[") {
			return f, true
		}
	}
	return "", false
}

// namedReport is a bfdiff JSON report and its name in the run.
type namedReport struct {
	name string
	rep  *report
}

// reportName is the name of a report, from its file: report-<name>.json (the bench's
// names; scripts/bench/bfdiff.sh adds "<n>-" in front of the files it stages).
var stagedPrefix = regexp.MustCompile(`^[0-9]+-`)

func reportName(path string, rep *report) string {
	base := stagedPrefix.ReplaceAllString(filepath.Base(path), "")
	if strings.HasPrefix(base, "report-") && strings.HasSuffix(base, ".json") {
		return strings.TrimSuffix(strings.TrimPrefix(base, "report-"), ".json")
	}
	return rep.Scenario
}

// stepVerdict is a step that is not identical.
type stepVerdict struct {
	scenario string
	step     *stepResult
	window   string
	unknown  []Diff          // differences no entry explains
	entries  []*expectedDiff // entries that explain the others
}

// missingDiff is an expected difference that did not show.
type missingDiff struct {
	entry    *expectedDiff
	scenario string
	step     int
	name     string
	fields   []string // fields without any difference
}

// verdict is the result of the check.
type verdict struct {
	reports, steps int
	windows        map[string]bool
	problems       []string // run or list problems: each one fails the verdict
	unexpected     []*stepVerdict
	expected       []*stepVerdict
	missing        []missingDiff
	optional       []missingDiff // optional entries that did not show
}

func (v *verdict) failed() bool { return len(v.problems) > 0 || len(v.unexpected) > 0 }

// unexpectedCount is the number of unexpected differences: unexplained differences,
// steps in error, problems of the run.
func (v *verdict) unexpectedCount() int {
	n := len(v.problems)
	for _, s := range v.unexpected {
		if len(s.unknown) == 0 {
			n++ // step in error, or differences beyond the report's limit
		}
		n += len(s.unknown)
	}
	return n
}

// judge checks the reports against the list. complete: the run must hold every scenario
// of the list with its number of steps; window, if not empty, replaces the window of each
// step.
func judge(list *expectedList, reports []namedReport, complete bool, window string) *verdict {
	v := &verdict{windows: map[string]bool{}}
	byStep := map[string][]*expectedDiff{} // "<scenario>#<step>" -> entries
	key := func(sc string, step int) string { return fmt.Sprintf("%s#%d", sc, step) }
	for _, e := range list.Expected {
		for _, s := range e.Steps {
			byStep[key(e.Scenario, s)] = append(byStep[key(e.Scenario, s)], e)
		}
	}
	want := map[string]int{}
	for _, s := range list.Scenarios {
		want[s.Name] = s.Steps
	}
	seen := map[string]bool{}
	for _, nr := range reports {
		if seen[nr.name] {
			v.problems = append(v.problems, fmt.Sprintf("report %s given twice", nr.name))
			continue
		}
		seen[nr.name] = true
		v.reports++
		if n, ok := want[nr.name]; ok && n != len(nr.rep.Steps) {
			v.problems = append(v.problems, fmt.Sprintf("%s: %d steps played, %d in the list of scenarios", nr.name, len(nr.rep.Steps), n))
		} else if !ok && len(list.Scenarios) > 0 {
			v.problems = append(v.problems, fmt.Sprintf("%s: scenario not in the list of scenarios", nr.name))
		}
		for _, st := range nr.rep.Steps {
			v.steps++
			w := window
			if w == "" {
				w = windowAt(st.At)
			}
			v.windows[orDefault(w, "unknown")] = true
			var active []*expectedDiff
			for _, e := range byStep[key(nr.name, st.Index)] {
				if !e.activeIn(w) {
					continue
				}
				if !e.names(st) {
					v.problems = append(v.problems, fmt.Sprintf("%s #%03d is %s, the expected differences say %s (%s): list to update",
						nr.name, st.Index, st.Name, e.Request, e.Deviation))
					continue
				}
				active = append(active, e)
			}
			v.judgeStep(nr.name, st, w, active)
		}
	}
	if complete {
		for _, s := range list.Scenarios {
			if !seen[s.Name] {
				v.problems = append(v.problems, fmt.Sprintf("report of %s missing", s.Name))
			}
		}
	}
	return v
}

// judgeStep sorts one step: identical, expected differences only, or unexpected; and
// notes the expected differences it did not show.
func (v *verdict) judgeStep(scenario string, st *stepResult, w string, active []*expectedDiff) {
	seenField := map[*expectedDiff]map[string]bool{}
	sv := &stepVerdict{scenario: scenario, step: st, window: w}
	switch st.Status {
	case statusOK:
	case statusDiff:
		for _, d := range st.Diffs {
			explained := false
			for _, e := range active {
				if f, ok := e.covers(d.Generic); ok {
					if seenField[e] == nil {
						seenField[e] = map[string]bool{}
					}
					seenField[e][f] = true
					explained = true
				}
			}
			if !explained {
				sv.unknown = append(sv.unknown, d)
			}
		}
		for _, e := range active {
			if seenField[e] != nil {
				sv.entries = append(sv.entries, e)
			}
		}
		if len(sv.unknown) > 0 || st.Count > len(st.Diffs) {
			v.unexpected = append(v.unexpected, sv)
		} else {
			v.expected = append(v.expected, sv)
		}
	default: // error: the request did not complete on one side
		v.unexpected = append(v.unexpected, sv)
	}
	for _, e := range active {
		if w == "" && e.windowSpecific() {
			continue // time of the step unknown: cannot say it should have shown
		}
		var absent []string
		for _, f := range e.Fields {
			if !seenField[e][f] {
				absent = append(absent, f)
			}
		}
		if len(absent) == 0 {
			continue
		}
		m := missingDiff{entry: e, scenario: scenario, step: st.Index, name: st.Name, fields: absent}
		if e.Optional != "" {
			if seenField[e] == nil { // optional: noted only when the whole entry is absent
				v.optional = append(v.optional, m)
			}
			continue
		}
		v.missing = append(v.missing, m)
	}
}

// print writes the verdict; its last line starts with "VERDICT:".
func (v *verdict) print(w io.Writer, preview int) {
	var windows []string
	for k := range v.windows {
		windows = append(windows, k)
	}
	sort.Strings(windows)
	fmt.Fprintf(w, "bfdiff verdict: %d reports, %d steps, window(s) %s (day: 08:00-24:00 UTC, night: 00:00-08:00 UTC)\n",
		v.reports, v.steps, strings.Join(windows, ", "))
	if len(v.expected) > 0 {
		fmt.Fprintf(w, "\nexpected differences (%d step(s)):\n", len(v.expected))
		for _, s := range v.expected {
			fmt.Fprintf(w, "  %s %s #%03d %s\n", deviations(s.entries), s.scenario, s.step.Index, s.step.Name)
		}
	}
	if len(v.optional) > 0 {
		fmt.Fprintf(w, "\noptional, not seen in this run (%d step(s)):\n", len(v.optional))
		for _, g := range groupMissing(v.optional) {
			fmt.Fprintf(w, "  %s %s %s: %s\n", g.entry.Deviation, g.scenario, g.steps, g.entry.Optional)
		}
	}
	if len(v.missing) > 0 {
		fmt.Fprintf(w, "\nMISSING: expected differences that did not show (%d step(s)):\n", len(v.missing))
		for _, m := range v.missing {
			fmt.Fprintf(w, "  %s %s #%03d %s: %s\n", m.entry.Deviation, m.scenario, m.step, m.name, strings.Join(m.fields, ", "))
		}
	}
	if len(v.problems) > 0 {
		fmt.Fprintf(w, "\nPROBLEMS (%d):\n", len(v.problems))
		for _, p := range v.problems {
			fmt.Fprintln(w, "  "+p)
		}
	}
	if len(v.unexpected) > 0 {
		fmt.Fprintf(w, "\nUNEXPECTED (%d step(s)):\n", len(v.unexpected))
		for _, s := range v.unexpected {
			st := s.step
			fmt.Fprintf(w, "  %s #%03d %s: %s, window %s\n", s.scenario, st.Index, st.Name, st.Status, orDefault(s.window, "unknown"))
			for _, e := range st.Errors {
				fmt.Fprintln(w, "      ! "+e)
			}
			if st.GameA != st.GameB {
				fmt.Fprintf(w, "      A: %s\n      B: %s\n", orDefault(st.GameA, "no error"), orDefault(st.GameB, "no error"))
			}
			for _, g := range groupDiffs(s.unknown) {
				d := g.first
				fmt.Fprintf(w, "      %s %s ×%d, e.g. %s: A=%s  B=%s\n", kindLabel(d.Kind), d.Generic, g.count, d.Path,
					clip(orDefault(d.A, "∅"), preview), clip(orDefault(d.B, "∅"), preview))
			}
			if st.Count > len(st.Diffs) {
				fmt.Fprintf(w, "      %d differences beyond the report's limit, not checked\n", st.Count-len(st.Diffs))
			}
		}
	}
	tail := fmt.Sprintf("(%d steps, %d with expected differences, %d expected differences missing)",
		v.steps, len(v.expected), len(v.missing))
	if v.failed() {
		fmt.Fprintf(w, "\nVERDICT: FAIL, %d unexpected difference(s) %s\n", v.unexpectedCount(), tail)
		return
	}
	fmt.Fprintf(w, "\nVERDICT: 0 unexpected difference %s\n", tail)
}

// deviations lists the deviations of the entries, without repeats.
func deviations(entries []*expectedDiff) string {
	var ids []string
	seen := map[string]bool{}
	for _, e := range entries {
		if !seen[e.Deviation] {
			seen[e.Deviation] = true
			ids = append(ids, e.Deviation)
		}
	}
	return strings.Join(ids, "+")
}

type missingGroup struct {
	entry    *expectedDiff
	scenario string
	steps    string
}

// groupMissing groups the absent optional entries by entry and scenario.
func groupMissing(ms []missingDiff) []missingGroup {
	var out []missingGroup
	idx := map[string]int{}
	for _, m := range ms {
		k := fmt.Sprintf("%p %s", m.entry, m.scenario)
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, missingGroup{entry: m.entry, scenario: m.scenario})
		}
		if out[i].steps != "" {
			out[i].steps += " "
		}
		out[i].steps += fmt.Sprintf("#%03d", m.step)
	}
	return out
}

func clip(s string, n int) string {
	r := []rune(s)
	if n > 0 && len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// proposals are entries to add for the unexpected differences (option -propose), to
// check and complete by hand: deviation, why.
func (v *verdict) proposals() []*expectedDiff {
	var out []*expectedDiff
	for _, s := range v.unexpected {
		if len(s.unknown) == 0 {
			continue
		}
		e := &expectedDiff{Deviation: proposedDeviation, Scenario: s.scenario, Steps: []int{s.step.Index},
			Request: s.step.Name, Window: orDefault(s.window, windowAny), Why: proposedWhy}
		seen := map[string]bool{}
		for _, d := range s.unknown {
			if !seen[d.Generic] {
				seen[d.Generic] = true
				e.Fields = append(e.Fields, d.Generic)
			}
		}
		out = append(out, e)
	}
	return out
}

func cmdVerdict(args []string) int {
	fs := flag.NewFlagSet("verdict", flag.ContinueOnError)
	expected := fs.String("expected", "cmd/bfdiff/scenarios/bench-expected.json", "list of expected differences")
	complete := fs.Bool("complete", false, "the run must hold every scenario of the list, with its number of steps")
	window := fs.String("window", "", "day or night: replaces the window of each step (default: from the time of each step)")
	propose := fs.Bool("propose", false, "also prints, as JSON, entries for the unexpected differences (to complete by hand)")
	preview := fs.Int("preview", 80, "maximum length of a displayed value")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: bfdiff verdict [-expected f] [-complete] [-window day|night] [-propose] report.json…")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	switch *window {
	case "", windowDay, windowNight:
	default:
		fmt.Fprintf(os.Stderr, "bfdiff verdict: window %q (day or night)\n", *window)
		return 2
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return 2
	}
	list, err := loadExpected(*expected)
	if err != nil {
		fmt.Fprintln(os.Stderr, "bfdiff verdict:", err)
		return 2
	}
	var reports []namedReport
	for _, p := range fs.Args() {
		data, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, "bfdiff verdict:", err)
			return 2
		}
		var rep report
		if err := json.Unmarshal(data, &rep); err != nil {
			fmt.Fprintf(os.Stderr, "bfdiff verdict: report %s: %v\n", p, err)
			return 2
		}
		reports = append(reports, namedReport{name: reportName(p, &rep), rep: &rep})
	}
	v := judge(list, reports, *complete, *window)
	if *propose {
		if ps := v.proposals(); len(ps) > 0 {
			fmt.Println("entries proposed for the unexpected differences (deviation and why to write):")
			if err := writeJSON(os.Stdout, ps); err != nil {
				fmt.Fprintln(os.Stderr, "bfdiff verdict:", err)
			}
			fmt.Println()
		}
	}
	v.print(os.Stdout, *preview)
	if v.failed() {
		return 1
	}
	return 0
}
