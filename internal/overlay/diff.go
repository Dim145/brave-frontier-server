package overlay

// Differences between two versions of an overlay file, following the JSON (plan § 4.13):
// record lists by their key (id of the archives, key of the MST tables), objects key by
// key; otherwise a unified text diff on the indented JSON (Myers, myers.go). Additions "+",
// removals "−", changes "~": the symbol is in the text, never the colour alone.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"bfserver/internal/i18n"
)

// Operations of a diff line.
const (
	OpAdd     = "+"
	OpDel     = "−"
	OpMod     = "~"
	OpContext = " "
)

// DiffLine is a diff line. Path, Old, New and Text are data, or a text of the package stored
// with i18n.Encode ("… (order)", "3 element(s)", "too many differences…"): show them with
// i18n.Decode (template function decode).
type DiffLine struct {
	Op   string // OpAdd, OpDel, OpMod, OpContext
	Path string // location ("records[id=3000].pool[2]"), empty for a text diff
	Old  string // value before (compact JSON, truncated)
	New  string // value after
	Text string // text line (text diff)
}

// Class returns the CSS class of the .diff component.
func (l DiffLine) Class() string {
	switch l.Op {
	case OpAdd:
		return "diff-add"
	case OpDel:
		return "diff-del"
	case OpMod:
		return "diff-mod"
	}
	return ""
}

// Word returns the operation in words, for screen readers (the symbol is hidden from them);
// nil for a line without an operation.
func (l DiffLine) Word() *i18n.Msg {
	var m i18n.Msg
	switch l.Op {
	case OpAdd:
		m = tr.N("added")
	case OpDel:
		m = tr.N("removed")
	case OpMod:
		m = tr.N("changed")
	default:
		return nil
	}
	return &m
}

// Diff holds the differences of a file.
type Diff struct {
	// Mode: "json" (following the JSON), "text" (line diff), "new" (file created),
	// "delete" (file deleted), "same" (identical).
	Mode                    string
	Lines                   []DiffLine
	Added, Removed, Changed int
	// Truncated: only the first lines are kept.
	Truncated bool
	limit     int // lines kept, 0: maxDiffLines
}

// Empty reports whether there is no difference.
func (d Diff) Empty() bool { return d.Mode == "same" }

// Summary returns "2 addition(s), 1 removal(s), 3 change(s)".
func (d Diff) Summary() i18n.Msg {
	switch d.Mode {
	case "same":
		return tr.N("identical")
	case "new":
		return tr.N("file created")
	case "delete":
		return tr.N("file deleted")
	}
	return tr.M("%d addition(s), %d removal(s), %d change(s)", d.Added, d.Removed, d.Changed)
}

const (
	maxDiffLines = 400
	maxValueText = 240
)

func (d *Diff) add(l DiffLine) {
	switch l.Op {
	case OpAdd:
		d.Added++
	case OpDel:
		d.Removed++
	case OpMod:
		d.Changed++
	}
	limit := d.limit
	if limit == 0 {
		limit = maxDiffLines
	}
	if len(d.Lines) >= limit {
		d.Truncated = true
		return
	}
	d.Lines = append(d.Lines, l)
}

// ImageDiff returns the differences between the image's file (archive_root) and the override
// of a whole file of server/archive (rotation, calendar…), which replaces it entirely; false
// for another kind of file, or without one of the two files.
func (s *Service) ImageDiff(p string) (Diff, bool) {
	spec, ok := Lookup(p)
	if !ok || spec.Kind.ID != KindWhole {
		return Diff{}, false
	}
	overlay, present, err := s.readFile(p)
	if err != nil || !present {
		return Diff{}, false
	}
	image := s.archiveBase(spec.Archive)
	if image == nil {
		return Diff{}, false
	}
	return DiffFiles(spec, image, true, overlay, true), true
}

// DiffFiles returns the differences from old to new (present or not).
func DiffFiles(spec Spec, old []byte, oldPresent bool, nw []byte, newPresent bool) Diff {
	switch {
	case !oldPresent && !newPresent:
		return Diff{Mode: "same"}
	case oldPresent && newPresent && bytes.Equal(old, nw):
		return Diff{Mode: "same"}
	case !oldPresent:
		d := Diff{Mode: "new"}
		d.Added = countLines(nw)
		return d
	case !newPresent:
		d := Diff{Mode: "delete"}
		d.Removed = countLines(old)
		return d
	}
	var a, b any
	if decode(old, &a) == nil && decode(nw, &b) == nil {
		if jsonEqual(a, b) {
			return Diff{Mode: "same"}
		}
		d := Diff{Mode: "json"}
		diffValue(&d, keyOf(spec), "", a, b, 0)
		return d
	}
	return textDiff(indentOr(old), indentOr(nw))
}

func countLines(b []byte) int {
	if len(b) == 0 {
		return 0
	}
	return bytes.Count(bytes.TrimRight(b, "\n"), []byte("\n")) + 1
}

// decode parses JSON with numbers as text (json.Number), to compare without rounding.
func decode(b []byte, out *any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if dec.More() {
		return fmt.Errorf("text after the value")
	}
	return nil
}

func jsonEqual(a, b any) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return bytes.Equal(ja, jb)
}

// keyOf returns the key of a file's records (columns of an MST table, "id").
func keyOf(spec Spec) func(path string, obj map[string]any) (string, bool) {
	var mstKey []string
	if spec.Kind.ID == KindMst {
		mstKey = knownMstKey(spec.Table)
	}
	return func(path string, obj map[string]any) (string, bool) {
		if len(mstKey) > 0 && path == "rows" {
			var parts []string
			for _, k := range mstKey {
				v, ok := obj[k]
				if !ok {
					return "", false
				}
				parts = append(parts, k+"="+short(v))
			}
			return strings.Join(parts, ","), true
		}
		for _, k := range []string{"id", "gate", "day", "mission", "key"} {
			if v, ok := obj[k]; ok {
				switch v.(type) {
				case string, json.Number:
					return k + "=" + short(v), true
				}
			}
		}
		return "", false
	}
}

// knownMstKey returns the known key of an MST table (forge, knownKeys), nil otherwise.
func knownMstKey(table string) []string {
	switch table {
	case "gacha_mst.json":
		return []string{"7Ffmi96v"}
	case "gacha_category_mst.json":
		return []string{"vx9uyQVQ"}
	case "mission_mst.json":
		return []string{"j28VNcUW"}
	case "dungeon_mst.json":
		return []string{"MHx05sXt"}
	case "area_mst.json":
		return []string{"VjCY7rX4"}
	case "unit_evo_mst.json":
		return []string{"pn16CNah"}
	case "achievement_trade_mst.json":
		return []string{"Mdgsh04u"}
	case "guild_point_exchange_mst.json":
		return []string{"Yxo3bEic"}
	case "daily_task_prize_mst.json":
		return []string{"d83aQ39U"}
	case "login_campaign_reward_mst.json":
		return []string{"H1Dkq93v", "n0He37p1"}
	case "item_mst.json":
		return []string{"kixHbe54"}
	case "unit_selector_gacha_ticket_mst.json":
		return []string{"XIvaD6Jp"}
	case "summon_ticket_v2_mst.json":
		return []string{"b0D2iq2d"}
	}
	return nil
}

// short returns a compact, truncated JSON value.
func short(v any) string {
	var s string
	switch t := v.(type) {
	case string:
		s = strconv.Quote(t)
	case json.Number:
		s = t.String()
	default:
		b, _ := json.Marshal(v)
		s = string(b)
	}
	return clip(s)
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// diffValue records the differences from a to b at location path.
func diffValue(d *Diff, key func(string, map[string]any) (string, bool), path string, a, b any, depth int) {
	if jsonEqual(a, b) {
		return
	}
	ma, okA := a.(map[string]any)
	mb, okB := b.(map[string]any)
	if okA && okB && depth < 12 {
		keys := map[string]bool{}
		for k := range ma {
			keys[k] = true
		}
		for k := range mb {
			keys[k] = true
		}
		names := make([]string, 0, len(keys))
		for k := range keys {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			va, inA := ma[k]
			vb, inB := mb[k]
			switch {
			case !inA:
				d.add(DiffLine{Op: OpAdd, Path: join(path, k), New: short(vb)})
			case !inB:
				d.add(DiffLine{Op: OpDel, Path: join(path, k), Old: short(va)})
			default:
				diffValue(d, key, join(path, k), va, vb, depth+1)
			}
		}
		return
	}
	la, okA := a.([]any)
	lb, okB := b.([]any)
	if okA && okB && depth < 12 {
		if diffKeyed(d, key, path, la, lb, depth) {
			return
		}
		if len(la) == len(lb) {
			for i := range la {
				diffValue(d, key, path+"["+strconv.Itoa(i)+"]", la[i], lb[i], depth+1)
			}
			return
		}
		diffList(d, path, la, lb)
		return
	}
	d.add(DiffLine{Op: OpMod, Path: path, Old: short(a), New: short(b)})
}

// diffKeyed compares two lists of objects that all carry a key (id…): by key. False if that
// is not the case (or if a key repeats).
func diffKeyed(d *Diff, key func(string, map[string]any) (string, bool), path string, la, lb []any, depth int) bool {
	index := func(list []any) (map[string]any, []string, bool) {
		m := map[string]any{}
		var order []string
		for _, v := range list {
			obj, ok := v.(map[string]any)
			if !ok {
				return nil, nil, false
			}
			k, ok := key(path, obj)
			if !ok {
				return nil, nil, false
			}
			if _, dup := m[k]; dup {
				return nil, nil, false
			}
			m[k] = obj
			order = append(order, k)
		}
		return m, order, true
	}
	if len(la) == 0 && len(lb) == 0 {
		return false
	}
	ma, oa, okA := index(la)
	mb, ob, okB := index(lb)
	if !okA || !okB {
		return false
	}
	for _, k := range oa {
		if vb, ok := mb[k]; ok {
			diffValue(d, key, path+"["+k+"]", ma[k], vb, depth+1)
		} else {
			d.add(DiffLine{Op: OpDel, Path: path + "[" + k + "]", Old: short(ma[k])})
		}
	}
	for _, k := range ob {
		if _, ok := ma[k]; !ok {
			d.add(DiffLine{Op: OpAdd, Path: path + "[" + k + "]", New: short(mb[k])})
		}
	}
	// Order matters (a rotation's pool is its calendar): a changed order is reported.
	var common []string
	for _, k := range oa {
		if _, ok := mb[k]; ok {
			common = append(common, k)
		}
	}
	var commonB []string
	for _, k := range ob {
		if _, ok := ma[k]; ok {
			commonB = append(commonB, k)
		}
	}
	if strings.Join(common, "\x00") != strings.Join(commonB, "\x00") {
		d.add(DiffLine{Op: OpMod, Path: i18n.Encode(tr.M("%s (order)", path)), Old: clip(strings.Join(common, " ; ")),
			New: clip(strings.Join(commonB, " ; "))})
	}
	return true
}

// clip returns a text truncated to maxValueText bytes.
func clip(s string) string { return clipTo(s, maxValueText) }

// clipTo returns s bounded to max bytes, cut between two characters ("…" beyond).
func clipTo(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// diffList compares two lists of different lengths, without a key: a diff of their elements
// (Myers on their compact texts).
func diffList(d *Diff, path string, la, lb []any) {
	ta := make([]string, len(la))
	for i, v := range la {
		ta[i] = short(v)
	}
	tb := make([]string, len(lb))
	for i, v := range lb {
		tb[i] = short(v)
	}
	ops, ok := myers(ta, tb, 1000)
	if !ok {
		d.add(DiffLine{Op: OpMod, Path: path, Old: i18n.Encode(tr.M("%d element(s)", len(la))),
			New: i18n.Encode(tr.M("%d element(s)", len(lb)))})
		return
	}
	for _, op := range ops {
		switch op.kind {
		case editDel:
			d.add(DiffLine{Op: OpDel, Path: path + "[" + strconv.Itoa(op.a) + "]", Old: ta[op.a]})
		case editAdd:
			d.add(DiffLine{Op: OpAdd, Path: path + "[" + strconv.Itoa(op.b) + "]", New: tb[op.b]})
		}
	}
}

// indentOr returns the indented JSON of b if it is JSON, otherwise b.
func indentOr(b []byte) []byte {
	var out bytes.Buffer
	if json.Indent(&out, b, "", "  ") == nil {
		return out.Bytes()
	}
	return b
}

// textDiff returns a unified diff of the lines, with three lines of context.
func textDiff(old, nw []byte) Diff {
	a := strings.Split(strings.TrimRight(string(old), "\n"), "\n")
	b := strings.Split(strings.TrimRight(string(nw), "\n"), "\n")
	d := Diff{Mode: "text"}
	ops, ok := myers(a, b, 1000)
	if !ok {
		d.add(DiffLine{Op: OpMod, Text: i18n.Encode(tr.M("too many differences to show them (%d lines before, %d after)", len(a), len(b)))})
		return d
	}
	// Context: 3 lines around each change.
	keep := make([]bool, len(ops))
	for i, op := range ops {
		if op.kind != editKeep {
			for j := max(0, i-3); j <= min(len(ops)-1, i+3); j++ {
				keep[j] = true
			}
		}
	}
	gap := false
	for i, op := range ops {
		if !keep[i] {
			gap = true
			continue
		}
		if gap && len(d.Lines) > 0 {
			d.Lines = append(d.Lines, DiffLine{Op: OpContext, Text: "…"})
		}
		gap = false
		switch op.kind {
		case editKeep:
			if len(d.Lines) < maxDiffLines {
				d.Lines = append(d.Lines, DiffLine{Op: OpContext, Text: a[op.a]})
			}
		case editDel:
			d.add(DiffLine{Op: OpDel, Text: a[op.a]})
		case editAdd:
			d.add(DiffLine{Op: OpAdd, Text: b[op.b]})
		}
	}
	return d
}
