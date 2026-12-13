package main

// bfdiff run: plays a scenario against A and B, each with a new guest account, then compares.

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type runOptions struct {
	a, b      string
	rulesFile string
	noRules   bool
	jsonOut   string
	outDir    string
	verbose   bool
	maxGroups int
	preview   int
	seq       bool
	stagger   time.Duration
	until     int
	timeout   time.Duration
	keys      string
	quiet     bool

	addFiles   listFlag
	rulesLabel string // description of the rules, for reports
}

// listFlag is a repeatable option.
type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

// stepResult is the result of a step, as written in the JSON report.
type stepResult struct {
	Index    int      `json:"index"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	Request  string   `json:"request,omitempty"`
	Status   string   `json:"status"` // ok, diff, error
	Count    int      `json:"count"`
	Diffs    []Diff   `json:"differences,omitempty"`
	Errors   []string `json:"errors,omitempty"`
	Warnings []string `json:"warnings,omitempty"`
	GameA    string   `json:"game_error_a,omitempty"`
	GameB    string   `json:"game_error_b,omitempty"`
	MsA      int64    `json:"ms_a"`
	MsB      int64    `json:"ms_b"`
	At       int64    `json:"at,omitempty"` // Unix time (seconds) when the step was sent
}

const (
	statusOK    = "ok"
	statusDiff  = "diff"
	statusError = "error"
)

// report is the complete JSON report.
type report struct {
	Scenario string        `json:"scenario"`
	A        string        `json:"a"`
	B        string        `json:"b"`
	Started  time.Time     `json:"started"`
	Duration string        `json:"duration"`
	Rules    string        `json:"rules"`
	AccountA string        `json:"account_a,omitempty"`
	AccountB string        `json:"account_b,omitempty"`
	Summary  summary       `json:"summary"`
	ByPath   []pathSummary `json:"by_path"`
	Steps    []*stepResult `json:"steps"`
}

type summary struct {
	Steps       int `json:"steps"`
	OK          int `json:"ok"`
	Diff        int `json:"diff"`
	Error       int `json:"error"`
	Differences int `json:"differences"`
}

// pathSummary groups the differences of a same field (generic path) over the run.
type pathSummary struct {
	Kind    string `json:"kind"`
	Generic string `json:"generic"`
	Count   int    `json:"count"`
	Steps   []int  `json:"steps"`
	Names   string `json:"requests"`
	Example string `json:"example"`
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var o runOptions
	fs.StringVar(&o.a, "a", "", "URL of server A (reference, e.g. http://oracle:9960)")
	fs.StringVar(&o.b, "b", "", "URL of server B (e.g. http://bfserver:8080)")
	fs.StringVar(&o.rulesFile, "rules", "", "normalization rules file (default: embedded rules)")
	fs.Var(&o.addFiles, "add", "extra rules, added to the base rules (repeatable option)")
	fs.BoolVar(&o.noRules, "no-rules", false, "no normalization (calibration)")
	fs.StringVar(&o.jsonOut, "json", "", "also writes the full report as JSON to this file")
	fs.StringVar(&o.outDir, "out", "", "saves the decrypted requests and responses of each side to this directory")
	fs.BoolVar(&o.verbose, "v", false, "lists each difference (otherwise grouped by field)")
	fs.IntVar(&o.maxGroups, "max", 30, "maximum number of difference lines per step")
	fs.IntVar(&o.preview, "preview", 80, "maximum length of a displayed value")
	fs.BoolVar(&o.seq, "seq", false, "plays A then B (default: in parallel)")
	fs.DurationVar(&o.stagger, "stagger", 0, "waits this long between A and B at each step (implies -seq): brings out the dates")
	fs.IntVar(&o.until, "until", 0, "stops after this step")
	fs.DurationVar(&o.timeout, "timeout", 2*time.Minute, "maximum duration of a request")
	fs.StringVar(&o.keys, "keys", "analysis/global_requests.tsv", "request table, to name a request by its class")
	fs.BoolVar(&o.quiet, "q", false, "shows only the differing steps and the summary")
	fs.Usage = func() {
		fmt.Fprintln(fs.Output(), "usage: bfdiff run -a URL -b URL [options] scenario.json")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if o.a == "" || o.b == "" || fs.NArg() != 1 {
		fs.Usage()
		return 2
	}
	if o.stagger > 0 {
		o.seq = true
	}
	sc, err := loadScenario(fs.Arg(0), o.keys)
	if err != nil {
		fmt.Fprintln(os.Stderr, "bfdiff:", err)
		return 2
	}
	var base []*Rule
	o.rulesLabel = "none (-no-rules)"
	if !o.noRules {
		if base, err = loadRules(o.rulesFile); err != nil {
			fmt.Fprintln(os.Stderr, "bfdiff:", err)
			return 2
		}
		o.rulesLabel = orDefault(o.rulesFile, "embedded") + fmt.Sprintf(" (%d rules", len(base))
		for _, f := range o.addFiles {
			extra, err := loadRules(f)
			if err != nil {
				fmt.Fprintln(os.Stderr, "bfdiff:", err)
				return 2
			}
			base = append(base, extra...)
			o.rulesLabel += fmt.Sprintf(", +%d from %s", len(extra), f)
		}
		if len(sc.Normalize) > 0 {
			o.rulesLabel += fmt.Sprintf(", +%d from the scenario", len(sc.Normalize))
		}
		o.rulesLabel += ")"
		base = append(base, sc.Normalize...)
	}
	if o.outDir != "" {
		if err := os.MkdirAll(o.outDir, 0o755); err != nil {
			fmt.Fprintln(os.Stderr, "bfdiff:", err)
			return 2
		}
	}
	rep := run(sc, base, &o, os.Stdout)
	if o.jsonOut != "" {
		if err := writeJSONFile(o.jsonOut, rep); err != nil {
			fmt.Fprintln(os.Stderr, "bfdiff: JSON report:", err)
			return 2
		}
	}
	switch {
	case rep.Summary.Error > 0:
		return 2
	case rep.Summary.Diff > 0:
		return 1
	}
	return 0
}

// run plays the scenario and writes the text report as it goes.
func run(sc *Scenario, base []*Rule, o *runOptions, w io.Writer) *report {
	start := time.Now()
	ctx := context.Background()
	rep := &report{Scenario: sc.Name, A: o.a, B: o.b, Started: start, Rules: o.rulesLabel}
	a := newSide("A", o.a, o.timeout, sc.Vars)
	b := newSide("B", o.b, o.timeout, sc.Vars)

	fmt.Fprintf(w, "bfdiff: scenario \"%s\" (%d steps)\n", sc.Name, len(sc.Steps))
	fmt.Fprintf(w, "  A = %s\n  B = %s\n  normalization: %s\n\n", o.a, o.b, rep.Rules)

	steps := sc.Steps
	if needsImplicitLogin(steps) {
		steps = append([]*Step{{Kind: StepLogin, Name: "login (implicit)"}}, steps...)
	}
	played := map[string]bool{} // names of the steps already played ("after" rules)
	for i, st := range steps {
		if o.until > 0 && i+1 > o.until {
			break
		}
		if st.wait > 0 {
			time.Sleep(st.wait)
		}
		res := playStep(ctx, i+1, st, sc, a, b, base, played, o)
		rep.Steps = append(rep.Steps, res)
		printStep(w, res, o)
		for _, n := range st.Names() {
			played[nameKey(n)] = true
		}
	}
	if v, ok := a.vars.values["gumi_user_id"]; ok {
		rep.AccountA = v.Text()
	}
	if v, ok := b.vars.values["gumi_user_id"]; ok {
		rep.AccountB = v.Text()
	}
	for _, r := range rep.Steps {
		rep.Summary.Steps++
		rep.Summary.Differences += r.Count
		switch r.Status {
		case statusOK:
			rep.Summary.OK++
		case statusDiff:
			rep.Summary.Diff++
		default:
			rep.Summary.Error++
		}
	}
	rep.ByPath = summarizePaths(rep.Steps)
	rep.Duration = time.Since(start).Round(time.Millisecond).String()
	printSummary(w, rep, o)
	return rep
}

// needsImplicitLogin reports whether a game request comes before any guest login.
func needsImplicitLogin(steps []*Step) bool {
	for _, st := range steps {
		switch st.Kind {
		case StepLogin:
			return false
		case StepGame:
			return true
		}
	}
	return false
}

// playStep plays a step on both sides and compares.
func playStep(ctx context.Context, n int, st *Step, sc *Scenario, a, b *side, base []*Rule, played map[string]bool, o *runOptions) *stepResult {
	res := &stepResult{Index: n, Name: st.Label(), Kind: st.Kind, Request: st.id, At: time.Now().Unix()}
	seq := st.Seq
	if seq == "" {
		seq = defaultSeq(n)
	}
	call := func(s *side) exchange {
		switch st.Kind {
		case StepLogin:
			return s.login(ctx, sc.Login)
		case StepHTTP:
			return s.httpStep(ctx, st)
		}
		return s.game(ctx, st, seq)
	}
	var exA, exB exchange
	if o.seq {
		exA = call(a)
		if o.stagger > 0 {
			time.Sleep(o.stagger)
		}
		exB = call(b)
	} else {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); exA = call(a) }()
		go func() { defer wg.Done(); exB = call(b) }()
		wg.Wait()
	}
	res.MsA, res.MsB = exA.dur.Milliseconds(), exB.dur.Milliseconds()

	for _, p := range []struct {
		s  *side
		ex exchange
	}{{a, exA}, {b, exB}} {
		if p.ex.err != nil {
			res.Errors = append(res.Errors, p.s.label+" : "+p.ex.err.Error())
		}
		if p.ex.doc != nil {
			res.Warnings = append(res.Warnings, doCaptures(st, p.s, p.ex.doc)...)
		}
		if len(p.s.vars.missing) > 0 {
			res.Warnings = append(res.Warnings, fmt.Sprintf("%s: variable(s) without capture, default value: %s",
				p.s.label, strings.Join(p.s.vars.missing, ", ")))
			p.s.vars.missing = nil
		}
	}
	if o.outDir != "" {
		dump(o.outDir, n, st, "a", exA)
		dump(o.outDir, n, st, "b", exB)
	}
	if exA.doc != nil {
		res.GameA = errorText(exA.doc)
	}
	if exB.doc != nil {
		res.GameB = errorText(exB.doc)
	}
	if exA.doc == nil || exB.doc == nil {
		res.Status = statusError
		return res
	}

	var rules []*Rule
	if !o.noRules {
		rules = append(append(rules, base...), st.Normalize...)
	}
	names := st.Names()
	newNormalizer(rules, names, played, a.aliases).Normalize(exA.doc)
	newNormalizer(rules, names, played, b.aliases).Normalize(exB.doc)
	res.Diffs, res.Count = compare(exA.doc, exB.doc, o.preview)
	switch {
	case len(res.Errors) > 0:
		res.Status = statusError
	case res.Count > 0:
		res.Status = statusDiff
	default:
		res.Status = statusOK
	}
	return res
}

// doCaptures reads the requested variables in the response (before normalization).
func doCaptures(st *Step, s *side, doc *Value) []string {
	var warn []string
	root := groupsOf(st, doc)
	for _, c := range st.captures {
		v, err := lookup(root, c.path)
		if err != nil {
			warn = append(warn, fmt.Sprintf("%s: capture {{%s}} (%s) failed: %v", s.label, c.name, c.raw, err))
			continue
		}
		s.vars.values[c.name] = v.Clone()
	}
	return warn
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// dump writes the decrypted request and response of one side (before normalization).
func dump(dir string, n int, st *Step, label string, ex exchange) {
	out := NewObject()
	out.Set("url", NewString(ex.url))
	if ex.sent != nil {
		if v, err := ParseJSON(ex.sent); err == nil {
			out.Set("request", v)
		} else {
			out.Set("request", NewString(string(ex.sent)))
		}
	}
	if ex.err != nil {
		out.Set("error", NewString(ex.err.Error()))
	}
	if ex.doc != nil {
		out.Set("response", ex.doc.Clone())
	}
	name := fmt.Sprintf("%03d-%s.%s.json", n, strings.Trim(unsafeName.ReplaceAllString(st.Label(), "_"), "_"), label)
	_ = os.WriteFile(filepath.Join(dir, name), out.Indent(), 0o644)
}

// summarizePaths groups the differences by field over the whole run.
func summarizePaths(steps []*stepResult) []pathSummary {
	type key struct{ kind, generic string }
	idx := map[key]*pathSummary{}
	var order []key
	for _, r := range steps {
		seen := map[key]bool{}
		for _, d := range r.Diffs {
			k := key{d.Kind, d.Generic}
			ps := idx[k]
			if ps == nil {
				ps = &pathSummary{Kind: d.Kind, Generic: d.Generic,
					Example: fmt.Sprintf("#%d %s: A=%s B=%s", r.Index, d.Path, d.A, d.B)}
				idx[k] = ps
				order = append(order, k)
			}
			ps.Count++
			if !seen[k] {
				seen[k] = true
				ps.Steps = append(ps.Steps, r.Index)
				if !strings.Contains(" "+ps.Names+" ", " "+r.Name+" ") {
					ps.Names = strings.TrimSpace(ps.Names + " " + r.Name)
				}
			}
		}
	}
	out := make([]pathSummary, 0, len(order))
	for _, k := range order {
		out = append(out, *idx[k])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if len(out[i].Steps) != len(out[j].Steps) {
			return len(out[i].Steps) > len(out[j].Steps)
		}
		return out[i].Count > out[j].Count
	})
	return out
}

func writeJSONFile(path string, v any) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	err = writeJSON(f, v)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
