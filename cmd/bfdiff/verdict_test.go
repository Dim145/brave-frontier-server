package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// at is the Unix time of an hour (UTC) on 2026-12-12.
func at(hour int) int64 {
	return time.Date(2026, 12, 12, hour, 30, 0, 0, time.UTC).Unix()
}

func testList() *expectedList {
	return &expectedList{
		Scenarios: []expectedScenario{{Name: "guilds", Steps: 3}, {Name: "events", Steps: 2}},
		Expected: []*expectedDiff{
			{Deviation: "E26", Scenario: "guilds", Steps: []int{2}, Request: "GuildRaidInfo",
				Fields: []string{"a3vSYuq2", "b5PH6mZa"}, Why: "rejection"},
			{Deviation: "E44", Scenario: "guilds", Steps: []int{3}, Request: "GuildInfo",
				Fields: []string{"a3vSYuq2.o94cnA8P"}, Window: windowNight, Why: "UTC date"},
			{Deviation: "E25", Scenario: "events", Steps: []int{1, 2}, Request: "EventTokenExchangeInfo",
				Fields: []string{"a3vSYuq2.c2Sls4DD[*].qBAb07rh"}, Optional: "Elgif weeks", Why: "skill"},
		},
	}
}

func okStep(i int, name string, t int64) *stepResult {
	return &stepResult{Index: i, Name: name, Kind: StepGame, Status: statusOK, At: t}
}

func diffStep(i int, name string, t int64, generics ...string) *stepResult {
	st := &stepResult{Index: i, Name: name, Kind: StepGame, Status: statusDiff, At: t}
	for _, g := range generics {
		st.Diffs = append(st.Diffs, Diff{Kind: DiffValue, Path: strings.ReplaceAll(g, "[*]", "[0]"), Generic: g, A: "a", B: "b"})
	}
	st.Count = len(st.Diffs)
	return st
}

func reportOf(steps ...*stepResult) *report { return &report{Steps: steps} }

func TestVerdictDay(t *testing.T) {
	day := at(15)
	reports := []namedReport{
		{"guilds", reportOf(okStep(1, "GuildCreate", day), diffStep(2, "GuildRaidInfo", day, "a3vSYuq2", "b5PH6mZa"),
			okStep(3, "GuildInfo", day))},
		{"events", reportOf(okStep(1, "EventTokenExchangeInfo", day), okStep(2, "EventTokenExchangeInfo", day))},
	}
	v := judge(testList(), reports, true, "")
	if v.failed() || len(v.expected) != 1 || len(v.missing) != 0 || len(v.optional) != 2 {
		t.Fatalf("day: failed=%v expected=%d missing=%d optional=%d problems=%v",
			v.failed(), len(v.expected), len(v.missing), len(v.optional), v.problems)
	}
	var out bytes.Buffer
	v.print(&out, 80)
	last := strings.TrimSpace(out.String()[strings.LastIndex(strings.TrimSpace(out.String()), "\n"):])
	if !strings.HasPrefix(last, "VERDICT: 0 unexpected difference") {
		t.Fatalf("last line: %q\n%s", last, out.String())
	}
	if !strings.Contains(out.String(), "E25 events #001 #002: Elgif weeks") {
		t.Fatalf("optional entries not reported:\n%s", out.String())
	}
}

func TestVerdictNightAndMissing(t *testing.T) {
	night := at(3)
	// At night the E44 entry applies; E26 did not show: missing, not a failure.
	reports := []namedReport{
		{"guilds", reportOf(okStep(1, "GuildCreate", night), okStep(2, "GuildRaidInfo", night),
			diffStep(3, "GuildInfo", night, "a3vSYuq2.o94cnA8P"))},
		{"events", reportOf(diffStep(1, "EventTokenExchangeInfo", night, "a3vSYuq2.c2Sls4DD[*].qBAb07rh"),
			okStep(2, "EventTokenExchangeInfo", night))},
	}
	v := judge(testList(), reports, true, "")
	if v.failed() || len(v.expected) != 2 || len(v.missing) != 1 || v.missing[0].entry.Deviation != "E26" {
		t.Fatalf("night: failed=%v expected=%d missing=%+v problems=%v", v.failed(), len(v.expected), v.missing, v.problems)
	}
	// The same E44 difference by day is unexpected.
	reports[0].rep.Steps[2].At = at(9)
	if v := judge(testList(), reports, true, ""); !v.failed() || len(v.unexpected) != 1 || v.unexpectedCount() != 1 {
		t.Fatalf("E44 by day: failed=%v unexpected=%d", v.failed(), len(v.unexpected))
	}
	// -window night replaces the time of the steps.
	if v := judge(testList(), reports, true, windowNight); v.failed() {
		t.Fatalf("-window night: unexpected %d, problems %v", len(v.unexpected), v.problems)
	}
	// Time unknown (older report): every window accepted, no window-specific "missing".
	reports[0].rep.Steps[2].At = 0
	reports[0].rep.Steps[2].Status, reports[0].rep.Steps[2].Diffs, reports[0].rep.Steps[2].Count = statusOK, nil, 0
	if v := judge(testList(), reports, true, ""); v.failed() || len(v.missing) != 1 {
		t.Fatalf("unknown time: failed=%v missing=%d", v.failed(), len(v.missing))
	}
}

func TestVerdictUnexpected(t *testing.T) {
	day := at(12)
	reports := []namedReport{
		// E26 plus a field no entry names; a step in error; a difference beyond the limit.
		{"guilds", reportOf(diffStep(1, "GuildCreate", day, "a3vSYuq2.x"),
			diffStep(2, "GuildRaidInfo", day, "a3vSYuq2", "b5PH6mZa", "IKqx1Cn9.h7eY3sAK"),
			&stepResult{Index: 3, Name: "GuildInfo", Status: statusError, Errors: []string{"B : timeout"}, At: day})},
	}
	v := judge(testList(), reports, true, "")
	if !v.failed() || len(v.unexpected) != 3 {
		t.Fatalf("failed=%v unexpected=%d", v.failed(), len(v.unexpected))
	}
	if n := len(v.unexpected[1].unknown); n != 1 || v.unexpected[1].unknown[0].Generic != "IKqx1Cn9.h7eY3sAK" {
		t.Fatalf("GuildRaidInfo: unknown %+v", v.unexpected[1].unknown)
	}
	// Report of "events" missing in a complete run.
	if len(v.problems) != 1 || !strings.Contains(v.problems[0], "report of events missing") {
		t.Fatalf("problems: %v", v.problems)
	}
	var out bytes.Buffer
	v.print(&out, 80)
	if !strings.Contains(out.String(), "VERDICT: FAIL, 4 unexpected difference(s)") {
		t.Fatalf("output:\n%s", out.String())
	}
	if ps := v.proposals(); len(ps) != 2 || ps[1].Fields[0] != "IKqx1Cn9.h7eY3sAK" || ps[1].Window != windowDay {
		t.Fatalf("proposals: %+v", ps)
	}
	// Not complete: the missing report is no longer a problem.
	if v := judge(testList(), reports, false, ""); len(v.problems) != 0 {
		t.Fatalf("partial run: %v", v.problems)
	}
}

func TestVerdictListDrift(t *testing.T) {
	day := at(12)
	reports := []namedReport{
		{"guilds", reportOf(okStep(1, "GuildCreate", day), diffStep(2, "GuildBoard", day, "a3vSYuq2"), okStep(3, "GuildInfo", day),
			okStep(4, "GuildInfo", day))},
	}
	v := judge(testList(), reports, false, "")
	// Step 2 is no longer GuildRaidInfo, and the scenario has one step more.
	if !v.failed() || len(v.problems) != 2 || len(v.unexpected) != 1 {
		t.Fatalf("problems %v, unexpected %d", v.problems, len(v.unexpected))
	}
}

func TestExpectedListCheck(t *testing.T) {
	bad := []*expectedDiff{
		{Deviation: "25", Scenario: "guilds", Steps: []int{1}, Request: "x", Fields: []string{"a"}, Why: "w"},
		{Deviation: "E25", Scenario: "nope", Steps: []int{1}, Request: "x", Fields: []string{"a"}, Why: "w"},
		{Deviation: "E25", Scenario: "guilds", Steps: []int{4}, Request: "x", Fields: []string{"a"}, Why: "w"},
		{Deviation: "E25", Scenario: "guilds", Steps: []int{1}, Request: "x", Fields: []string{"a"}, Window: "dusk", Why: "w"},
		{Deviation: "E25", Scenario: "guilds", Steps: []int{1}, Request: "x", Why: "w"},
		{Deviation: "E0", Scenario: "guilds", Steps: []int{1}, Request: "x", Fields: []string{"a"}, Why: "w"},
		{Deviation: "E25", Scenario: "guilds", Steps: []int{1}, Request: "x", Fields: []string{"a"}, Why: "TODO"},
	}
	for i, e := range bad {
		l := testList()
		l.Expected = []*expectedDiff{e}
		if err := l.check(); err == nil {
			t.Errorf("entry %d accepted: %+v", i, e)
		}
	}
	if err := testList().check(); err != nil {
		t.Fatal(err)
	}
}

// The list of the repository: valid, 21 scenarios and 999 steps, and its fields are written
// the way compare names them.
func TestBenchExpectedFile(t *testing.T) {
	l, err := loadExpected(filepath.Join("scenarios", "bench-expected.json"))
	if err != nil {
		t.Fatal(err)
	}
	steps := 0
	for _, s := range l.Scenarios {
		steps += s.Steps
	}
	if len(l.Scenarios) != 21 || steps != 999 {
		t.Fatalf("%d scenarios, %d steps", len(l.Scenarios), steps)
	}
	diffs, _ := compare(mustParse(t, `{"a3vSYuq2":{"c2Sls4DD":[{"qBAb07rh":"6:50792:1:0:0"}]}}`),
		mustParse(t, `{"a3vSYuq2":{"c2Sls4DD":[{"qBAb07rh":"6:50792:1:0:0:8850008"}]}}`), 80)
	if len(diffs) != 1 {
		t.Fatalf("diffs %+v", diffs)
	}
	for _, e := range l.Expected {
		if e.Deviation != "E25" {
			continue
		}
		if _, ok := e.covers(diffs[0].Generic); !ok {
			t.Fatalf("E25 %s does not cover %q", e.Scenario, diffs[0].Generic)
		}
	}
}

func TestReportName(t *testing.T) {
	for in, want := range map[string]string{
		"data/x/l7/report-l7-raids.json":    "l7-raids",
		"/bench/c1/in/3-report-corpus.json": "corpus",
		"report.json":                       "scenario name",
	} {
		if got := reportName(in, &report{Scenario: "scenario name"}); got != want {
			t.Errorf("reportName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestScenarioWait(t *testing.T) {
	dir := t.TempDir()
	write := func(wait string) string {
		p := filepath.Join(dir, "s.json")
		if err := os.WriteFile(p, []byte(`{"name":"w","steps":[{"kind":"login","wait":"`+wait+`"}]}`), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	sc, err := loadScenario(write("1.1s"), "")
	if err != nil || sc.Steps[0].wait != 1100*time.Millisecond {
		t.Fatalf("1.1s: %v %v", err, sc)
	}
	for _, w := range []string{"0s", "-1s", "2m", "soon"} {
		if _, err := loadScenario(write(w), ""); err == nil {
			t.Errorf("wait %q accepted", w)
		}
	}
}

func TestWindowAt(t *testing.T) {
	for h, want := range map[int]string{0: windowNight, 7: windowNight, 8: windowDay, 23: windowDay} {
		if got := windowAt(at(h)); got != want {
			t.Errorf("%02d:30 UTC: %s, want %s", h, got, want)
		}
	}
	if windowAt(0) != "" {
		t.Error("time 0: window should be unknown")
	}
}
