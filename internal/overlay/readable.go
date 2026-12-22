package overlay

// A difference in words: the records that changed, each with its fields and their values before
// and after, instead of the paths of the JSON (diff.go). The columns of the MST tables, whose
// names are codes in the files, take the names of their packet. The web admin and the
// diagnostics show it; the raw difference stays available next to it.

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"sync"

	"bfserver/internal/i18n"
)

// RecordChange is a record of a file that was added, removed or changed.
type RecordChange struct {
	Op string // OpAdd, OpDel, OpMod
	// ID identifies the record in its file ("3000"), "" for the fields of the file itself; Name
	// is the name it carries, "" without one.
	ID, Name string
	// Section is the list that holds the record ("records", "rows"…), "" for the file itself.
	Section string
	Fields  []FieldChange
}

// FieldChange is a field of a record. Old and New are values as text, data; empty: none.
type FieldChange struct {
	Op       string
	Name     i18n.Msg // the field, in words
	Old, New string
	// OldAt, NewAt: the same values when they are dates (Unix seconds), 0 otherwise.
	OldAt, NewAt int64
}

// Changes is a difference in words.
type Changes struct {
	Records []RecordChange
	// Added, Removed, Changed count records, those past the limit included.
	Added, Removed, Changed int
	// More is the number of records left out; Opaque: the content is not JSON.
	More   int
	Opaque bool
}

// Total is the number of records touched.
func (c Changes) Total() int { return c.Added + c.Removed + c.Changed }

const (
	maxRecordChanges = 40
	maxFieldChanges  = 12
	maxReadableLines = 20_000
)

// Readable returns the difference from old to nw in words. A file created or deleted shows its
// records as added or removed.
func Readable(spec Spec, old []byte, oldPresent bool, nw []byte, newPresent bool) Changes {
	var a, b any
	okA, okB := oldPresent && decode(old, &a) == nil, newPresent && decode(nw, &b) == nil
	switch {
	case (oldPresent && !okA) || (newPresent && !okB):
		return Changes{Opaque: true}
	case !okA && !okB:
		return Changes{}
	case !okA:
		a = emptied(b)
	case !okB:
		b = emptied(a)
	}
	d := Diff{Mode: "json", limit: maxReadableLines}
	key := keyOf(spec)
	diffValue(&d, key, "", a, b, 0)
	columns := columnNames(spec)

	var out Changes
	at := map[string]int{} // section and key -> index in out.Records, -1: left out
	for _, l := range d.Lines {
		path := l.Path
		if m, ok := i18n.DecodeMsg(path); ok { // "records (order)"
			path = ""
			if len(m.Args) > 0 {
				path, _ = m.Args[0].(string)
			}
			l = DiffLine{Op: OpMod, Path: join(path, "order")}
			path = l.Path
		}
		section, id, rest := splitPath(path)
		whole := id != "" && rest == ""
		op := OpMod
		if whole {
			op = l.Op
		}
		where := section + "[" + id
		if id == "" {
			where = ""
		}
		i, seen := at[where]
		if !seen {
			switch op {
			case OpAdd:
				out.Added++
			case OpDel:
				out.Removed++
			default:
				out.Changed++
			}
			if len(out.Records) >= maxRecordChanges {
				at[where] = -1
				out.More++
				continue
			}
			i = len(out.Records)
			at[where] = i
			r := RecordChange{Op: op, ID: plainKey(id), Section: section}
			if id == "" {
				r.Section = ""
			} else {
				r.Name = recordName(key, columns, section, id, b, a)
			}
			out.Records = append(out.Records, r)
		}
		if i < 0 || whole || len(out.Records[i].Fields) >= maxFieldChanges {
			continue
		}
		name := rest
		if id == "" {
			name = path
		}
		f := FieldChange{Op: l.Op, Name: fieldName(columns, name), Old: plainValue(l.Old), New: plainValue(l.New)}
		if isDate(columns, name) {
			f.OldAt, f.NewAt = unixValue(f.Old), unixValue(f.New)
		}
		out.Records[i].Fields = append(out.Records[i].Fields, f)
	}
	return out
}

// emptied returns v without the elements of its lists, to compare a file with nothing.
func emptied(v any) any {
	switch t := v.(type) {
	case []any:
		return []any{}
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			if _, ok := x.([]any); ok {
				x = []any{}
			} else if k != "format" && k != "table" {
				continue
			}
			out[k] = x
		}
		return out
	}
	return nil
}

// splitPath cuts "records[id=3000].pool[2].weight" into the section, the key of the record and
// the field.
func splitPath(p string) (section, id, rest string) {
	open := strings.IndexByte(p, '[')
	if open < 0 {
		return "", "", p
	}
	end := strings.IndexByte(p[open:], ']')
	if end < 0 || !strings.Contains(p[open:open+end], "=") {
		return "", "", p // a list without keys: its place says nothing
	}
	end += open
	return p[:open], p[open+1 : end], strings.TrimPrefix(p[end+1:], ".")
}

// plainKey writes the key of a record without its column: "id=3000" gives "3000".
func plainKey(id string) string {
	var parts []string
	for _, p := range strings.Split(id, ",") {
		_, v, ok := strings.Cut(p, "=")
		if !ok {
			v = p
		}
		parts = append(parts, plainValue(v))
	}
	return strings.Join(parts, ", ")
}

// plainValue writes a compact JSON value as text: a string without its quotes.
func plainValue(v string) string {
	if m, ok := i18n.DecodeMsg(v); ok {
		return m.String()
	}
	var s string
	if strings.HasPrefix(v, `"`) && json.Unmarshal([]byte(v), &s) == nil {
		return s
	}
	return v
}

func unixValue(v string) int64 {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 1_200_000_000 || n > 4_000_000_000 {
		return 0
	}
	return n
}

// recordName returns the name a record carries in the first of the documents that holds it.
func recordName(key func(string, map[string]any) (string, bool), columns map[string]string, section, id string, docs ...any) string {
	for _, d := range docs {
		list := d
		if section != "" {
			m, _ := d.(map[string]any)
			list = m[section]
		}
		items, _ := list.([]any)
		for _, it := range items {
			obj, _ := it.(map[string]any)
			if k, ok := key(section, obj); obj == nil || !ok || k != id {
				continue
			}
			for _, want := range []string{"name", "title", "label", "unit_name", "title_en"} {
				for k, v := range obj {
					if s, ok := v.(string); ok && s != "" && columnName(columns, k) == want {
						return clipTo(s, 80)
					}
				}
			}
		}
	}
	return ""
}

// ---- Names of the fields ----------------------------------------------------------------------

var columnCache sync.Map // reflect.Type -> map[string]string

// columnNames returns the names of the columns of a table's rows, nil for a file whose keys are
// already words.
func columnNames(spec Spec) map[string]string {
	table := spec.Table
	if spec.Kind.ID == KindUnitMst {
		table = "unit_mst.json"
	}
	t := rowTypes[mstTables[table].Wrapper]
	if table == "" || t == nil || t.Kind() != reflect.Struct {
		return nil
	}
	if m, ok := columnCache.Load(t); ok {
		return m.(map[string]string)
	}
	out := map[string]string{}
	for i := range t.NumField() {
		f := t.Field(i)
		if name, _, _ := strings.Cut(f.Tag.Get("json"), ","); name != "" && f.Tag.Get("kdl") != "" {
			out[name] = f.Tag.Get("kdl")
		}
	}
	columnCache.Store(t, out)
	return out
}

func columnName(columns map[string]string, k string) string {
	if n, ok := columns[k]; ok {
		return n
	}
	return k
}

// fieldWords are the fields an operator meets most, in words.
var fieldWords = map[string]i18n.Msg{
	"name": tr.N("Name##field"), "title": tr.N("Title##field"), "label": tr.N("Label##field"), "gems": tr.N("Price in gems##field"),
	"price": tr.N("Price##field"), "weight": tr.N("Weight in the draw##field"), "start_date": tr.N("Start##field"),
	"end_date": tr.N("End##field"), "start": tr.N("Start##field"), "end": tr.N("End##field"), "open": tr.N("Opens##field"),
	"close": tr.N("Closes##field"), "opens_at": tr.N("Opens##field"), "closes_at": tr.N("Closes##field"), "from": tr.N("From##field"), "until": tr.N("Until##field"),
	"enabled": tr.N("Active##field"), "active": tr.N("Active##field"), "disp_order": tr.N("Order on screen##field"),
	"priority": tr.N("Priority##field"), "order": tr.N("Order##field"), "rarity": tr.N("Rarity##field"), "cost": tr.N("Cost##field"),
	"level": tr.N("Level##field"), "count": tr.N("Quantity##field"), "rewards": tr.N("Rewards##field"), "pool": tr.N("Pool##field"),
	"banner": tr.N("Banner##field"), "img": tr.N("Image##field"), "image": tr.N("Image##field"), "background": tr.N("Background image##field"),
	"bg_img": tr.N("Background image##field"), "description": tr.N("Description##field"), "caption_msg": tr.N("Caption##field"),
	"detail_msg": tr.N("Detailed text##field"), "text": tr.N("Text##field"), "message": tr.N("Message##field"), "rate": tr.N("Rate##field"),
	"gacha_id_list": tr.N("Gates of the tile##field"), "days": tr.N("Days##field"), "weekly": tr.N("Weekly times##field"), "daily": tr.N("Daily times##field"),
	"energy": tr.N("Energy##field"), "zel": tr.N("Zel##field"), "karma": tr.N("Karma##field"), "exp": tr.N("Experience##field"),
	"token": tr.N("Token##field"), "first_week": tr.N("First week##field"), "posts": tr.N("Posts##field"),
}

// lastName returns the last named part of a field path, a code turned into its name.
func lastName(columns map[string]string, path string) string {
	parts := strings.Split(path, ".")
	last := parts[len(parts)-1]
	if i := strings.IndexByte(last, '['); i > 0 {
		last = last[:i]
	}
	return columnName(columns, last)
}

// fieldName writes a field in words ("start_date" gives "Start"); an unknown one from its name.
func fieldName(columns map[string]string, path string) i18n.Msg {
	name := lastName(columns, path)
	own, known := fieldWords[name]
	if !known {
		own = Raw(humanize(name))
	}
	// An element of a plain list: its rank, from 1.
	if open := strings.LastIndexByte(path, '['); open > 0 && strings.HasSuffix(path, "]") {
		if n, err := strconv.Atoi(path[open+1 : len(path)-1]); err == nil {
			own = tr.M("%s %d##rank in a list", own, n+1)
		}
	}
	// A field inside a list of the record: the list first ("Pool, Weight in the draw").
	if head, _, nested := strings.Cut(path, "."); nested {
		if top := lastName(columns, head); top != name {
			return tr.M("%s, %s", fieldName(columns, head), own)
		}
	}
	return own
}

func humanize(name string) string {
	s := strings.TrimSpace(strings.ReplaceAll(name, "_", " "))
	if s == "" {
		return name
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func isDate(columns map[string]string, path string) bool {
	n := lastName(columns, path)
	for _, w := range []string{"date", "start", "end", "open", "close", "from", "until", "time"} {
		if n == w || strings.HasSuffix(n, "_"+w) || strings.HasPrefix(n, w+"_") || strings.HasSuffix(n, "s_at") {
			return true
		}
	}
	return strings.HasSuffix(n, "_at")
}
