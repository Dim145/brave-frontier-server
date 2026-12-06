package main

// Normalization of responses before comparison.
//
// A rule designates fields by a path pattern (see path.go) and says what to do with them:
//
//	ignore     value not compared; the JSON type, the keys, their order and the length of
//	           arrays are still compared (structure only). For random draws.
//	opaque     content not compared: only the field's presence and its JSON type count
//	           (randomly drawn lists whose length varies).
//	alias      generated id: each side renames its values <namespace#n> in order
//	           of first appearance, over the whole run. Two servers that produce
//	           the same ids in the same places give the same aliases.
//	           "global": the value is also replaced everywhere else, including inside
//	           a longer string (random ids of at least 6 characters).
//	time       date (Unix seconds, milliseconds, "YYYY-MM-DD HH:MM:SS", RFC 3339):
//	           equal if the gap is under "tolerance" seconds (default 300).
//	drop       field removed on both sides (neither presence, nor order, nor value).
//	unordered  array compared regardless of the order of its elements.
//	replace    replaces in a string the matches of the regular expression
//	           "pattern" with "with" (ids embedded in a text).
//
// "requests" limits a rule to some steps: id ("NiYWKdzs") or request class
// ("HomeInfo", "HomeInfoRequest"), "login" (guest login) or path
// of an http step ("/dls"). "after" limits it to the steps played after a step of these
// requests: after a random draw (daily wheel, summon), the two accounts
// no longer have the same state.

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Rule is a normalization rule.
type Rule struct {
	Path      string   `json:"path"`
	Mode      string   `json:"mode"`
	As        string   `json:"as,omitempty"`
	Global    bool     `json:"global,omitempty"`
	Tolerance float64  `json:"tolerance,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
	With      string   `json:"with,omitempty"`
	Requests  []string `json:"requests,omitempty"`
	After     []string `json:"after,omitempty"`
	Why       string   `json:"why,omitempty"`

	pat     []pseg
	lastKey string
	re      *regexp.Regexp
	reqs    map[string]bool
	after   map[string]bool
}

// RuleSet is a rules file.
type RuleSet struct {
	Doc   string  `json:"doc,omitempty"`
	Rules []*Rule `json:"rules"`
}

//go:embed rules.json
var defaultRulesJSON []byte

// loadRules reads a rules file; "" gives the default (embedded) rules.
func loadRules(path string) ([]*Rule, error) {
	data := defaultRulesJSON
	if path != "" {
		var err error
		if data, err = os.ReadFile(path); err != nil {
			return nil, err
		}
	}
	var rs RuleSet
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rs); err != nil {
		return nil, fmt.Errorf("rules %s: %w", orDefault(path, "default"), err)
	}
	if err := compileRules(rs.Rules); err != nil {
		return nil, fmt.Errorf("rules %s: %w", orDefault(path, "default"), err)
	}
	return rs.Rules, nil
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// compileRules checks the rules and prepares patterns and expressions.
func compileRules(rules []*Rule) error {
	for _, r := range rules {
		if err := r.compile(); err != nil {
			return err
		}
	}
	return nil
}

func (r *Rule) compile() error {
	if r.pat != nil {
		return nil
	}
	pat, err := parsePattern(r.Path)
	if err != nil {
		return err
	}
	r.pat, r.lastKey = pat, patternLastKey(pat)
	switch r.Mode {
	case "ignore", "opaque", "drop", "unordered":
	case "alias":
		if r.As == "" {
			r.As = r.lastKey
			if r.As == "" {
				r.As = "id"
			}
		}
	case "time":
		if r.Tolerance <= 0 {
			r.Tolerance = 300
		}
	case "replace":
		if r.re, err = regexp.Compile(r.Pattern); err != nil {
			return fmt.Errorf("rule %q: %w", r.Path, err)
		}
	default:
		return fmt.Errorf("rule %q: unknown mode %q (ignore, opaque, alias, time, drop, unordered, replace)", r.Path, r.Mode)
	}
	r.reqs = nameSet(r.Requests)
	r.after = nameSet(r.After)
	return nil
}

// nameKey normalizes a request name: case ignored, "Request" suffix optional.
func nameKey(n string) string { return strings.ToLower(strings.TrimSuffix(n, "Request")) }

func nameSet(names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	m := map[string]bool{}
	for _, n := range names {
		m[nameKey(n)] = true
	}
	return m
}

// appliesTo says whether the rule concerns a step (designated by its names), given the names
// of the steps already played.
func (r *Rule) appliesTo(names []string, played map[string]bool) bool {
	if r.after != nil {
		ok := false
		for n := range r.after {
			if played[n] {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if r.reqs == nil {
		return true
	}
	for _, n := range names {
		if r.reqs[nameKey(n)] {
			return true
		}
	}
	return false
}

// aliasTable numbers the ids of one side, per namespace, over the whole run.
type aliasTable struct {
	byNS     map[string]map[string]string // namespace -> raw value -> alias
	global   map[string]string            // raw (global) values -> alias
	replacer *strings.Replacer
	dirty    bool
}

func newAliasTable() *aliasTable {
	return &aliasTable{byNS: map[string]map[string]string{}, global: map[string]string{}}
}

// values never renamed: "no id".
var aliasKeep = map[string]bool{"": true, "0": true, "-1": true}

func (t *aliasTable) alias(r *Rule, raw string) string {
	ns := t.byNS[r.As]
	if ns == nil {
		ns = map[string]string{}
		t.byNS[r.As] = ns
	}
	a, ok := ns[raw]
	if !ok {
		a = fmt.Sprintf("<%s#%d>", r.As, len(ns)+1)
		ns[raw] = a
	}
	if r.Global && len(raw) >= 6 {
		if _, ok := t.global[raw]; !ok {
			t.global[raw] = a
			t.dirty = true
		}
	}
	return a
}

// replaceGlobal replaces the known global ids in a string.
func (t *aliasTable) replaceGlobal(s string) string {
	if len(t.global) == 0 || len(s) < 6 {
		return s
	}
	if a, ok := t.global[s]; ok {
		return a
	}
	if t.dirty || t.replacer == nil {
		keys := make([]string, 0, len(t.global))
		for k := range t.global {
			keys = append(keys, k)
		}
		sort.Slice(keys, func(i, j int) bool { // longest first
			if len(keys[i]) != len(keys[j]) {
				return len(keys[i]) > len(keys[j])
			}
			return keys[i] < keys[j]
		})
		pairs := make([]string, 0, 2*len(keys))
		for _, k := range keys {
			pairs = append(pairs, k, t.global[k])
		}
		t.replacer = strings.NewReplacer(pairs...)
		t.dirty = false
	}
	return t.replacer.Replace(s)
}

// normalizer applies a rule set to a document, for one side.
type normalizer struct {
	rules   []*Rule // rules kept for the step
	aliases *aliasTable
}

// newNormalizer filters the rules that concern the step.
func newNormalizer(all []*Rule, names []string, played map[string]bool, aliases *aliasTable) *normalizer {
	n := &normalizer{aliases: aliases}
	for _, r := range all {
		if r.appliesTo(names, played) {
			n.rules = append(n.rules, r)
		}
	}
	return n
}

// Normalize transforms the document in place (marks, aliases, removals, sorts).
func (n *normalizer) Normalize(doc *Value) {
	var path pathBuf
	n.mark(doc, &path, false)
	n.numberAliases(doc)
	if len(n.aliases.global) > 0 {
		n.replaceGlobals(doc)
	}
}

// matching returns the rules whose pattern covers the path.
func (n *normalizer) matching(path pathBuf) []*Rule {
	var out []*Rule
	last := path.lastKey()
	for _, r := range n.rules {
		if r.lastKey != "" && r.lastKey != last {
			continue
		}
		if matchPattern(r.pat, path) {
			out = append(out, r)
		}
	}
	return out
}

// mark sets the marks (ignore, time, alias), applies replace and drop, sorts "unordered"
// arrays. Children are processed before their parent is sorted.
func (n *normalizer) mark(v *Value, path *pathBuf, ignored bool) {
	unordered := false
	for _, r := range n.matching(*path) {
		switch r.Mode {
		case "ignore":
			ignored = true
		case "opaque":
			v.opaque, ignored = true, true
		case "time":
			v.timeTol = r.Tolerance
		case "alias":
			if v.Kind == KString || v.Kind == KNumber {
				v.alias = r
			}
		case "replace":
			if v.Kind == KString {
				v.Str = r.re.ReplaceAllString(v.Str, r.With)
			}
		case "unordered":
			unordered = true
		}
	}
	if ignored {
		// No alias in an ignored value: its ids may differ from one side to
		// the other (randomly drawn list) and would shift the numbering of the following ones.
		v.alias = nil
	}
	v.ignored = ignored
	switch v.Kind {
	case KObject:
		kept := v.Obj[:0]
		for _, m := range v.Obj {
			*path = append(*path, seg{key: m.Key})
			drop := n.has(*path, "drop")
			if !drop {
				n.mark(m.Val, path, ignored)
				kept = append(kept, m)
			}
			*path = (*path)[:len(*path)-1]
		}
		v.Obj = kept
	case KArray:
		kept := v.Arr[:0]
		for i, e := range v.Arr {
			*path = append(*path, seg{index: i, isIdx: true})
			if !n.has(*path, "drop") {
				n.mark(e, path, ignored)
				kept = append(kept, e)
			}
			*path = (*path)[:len(*path)-1]
		}
		v.Arr = kept
		if unordered {
			keys := make([]string, len(v.Arr))
			for i, e := range v.Arr {
				keys[i] = string(canonical(e, nil))
			}
			idx := make([]int, len(v.Arr))
			for i := range idx {
				idx[i] = i
			}
			sort.SliceStable(idx, func(a, b int) bool { return keys[idx[a]] < keys[idx[b]] })
			sorted := make([]*Value, len(v.Arr))
			for i, j := range idx {
				sorted[i] = v.Arr[j]
			}
			v.Arr = sorted
		}
	}
}

func (n *normalizer) has(path pathBuf, mode string) bool {
	for _, r := range n.matching(path) {
		if r.Mode == mode {
			return true
		}
	}
	return false
}

// canonical writes a neutral form of a value to sort "unordered" arrays:
// ignored values or values to rename count only by their type.
func canonical(v *Value, b []byte) []byte {
	switch {
	case v.ignored && v.Kind != KObject && v.Kind != KArray:
		return append(b, "<"+v.Kind.String()+">"...)
	case v.alias != nil:
		return append(b, "<"+v.alias.As+">"...)
	case v.timeTol > 0:
		return append(b, "<date>"...)
	}
	switch v.Kind {
	case KArray:
		b = append(b, '[')
		for i, e := range v.Arr {
			if i > 0 {
				b = append(b, ',')
			}
			b = canonical(e, b)
		}
		return append(b, ']')
	case KObject:
		b = append(b, '{')
		for i, m := range v.Obj {
			if i > 0 {
				b = append(b, ',')
			}
			b = appendQuoted(b, m.Key)
			b = append(b, ':')
			b = canonical(m.Val, b)
		}
		return append(b, '}')
	}
	return v.AppendJSON(b)
}

// numberAliases replaces the marked ids with their alias, in document order.
func (n *normalizer) numberAliases(v *Value) {
	switch v.Kind {
	case KObject:
		for _, m := range v.Obj {
			n.numberAliases(m.Val)
		}
	case KArray:
		for _, e := range v.Arr {
			n.numberAliases(e)
		}
	case KString, KNumber:
		if v.alias != nil && !aliasKeep[v.Str] {
			v.Str = n.aliases.alias(v.alias, v.Str)
		}
	}
}

// replaceGlobals replaces everywhere the global ids already met.
func (n *normalizer) replaceGlobals(v *Value) {
	switch v.Kind {
	case KObject:
		for _, m := range v.Obj {
			n.replaceGlobals(m.Val)
		}
	case KArray:
		for _, e := range v.Arr {
			n.replaceGlobals(e)
		}
	case KString, KNumber:
		if v.alias == nil {
			if v.Kind == KString {
				v.Str = n.aliases.replaceGlobal(v.Str)
			} else if a, ok := n.aliases.global[v.Str]; ok {
				v.Str = a
			}
		}
	}
}

// parseTime reads a date: Unix seconds or milliseconds (number or string of digits),
// "YYYY-MM-DD HH:MM:SS" (UTC) or RFC 3339.
func parseTime(v *Value) (float64, bool) {
	s := strings.TrimSpace(v.Str)
	if v.Kind != KString && v.Kind != KNumber {
		return 0, false
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		if math.Abs(f) >= 1e12 { // milliseconds
			f /= 1000
		}
		return f, true
	}
	for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339, "2006-01-02T15:04:05", "2006/01/02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return float64(t.Unix()), true
		}
	}
	return 0, false
}
