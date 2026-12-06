package db

// Translation of a SQLite query into a PostgreSQL template: parsing, semantic analysis against
// the catalog of the reference database, then generation (or override).
// The template is kept per query text: the game code always passes the same strings.

import (
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
)

type stmtKind int

const (
	kSelect stmtKind = iota
	kInsert
	kUpdate
	kDelete
	kDDL
	kTx
)

// pgTemplate is a translated query.
type pgTemplate struct {
	parts   []tplPart
	nParams int // distinct parameters of the SQLite query
	kind    stmtKind
	txOp    string   // BEGIN, COMMIT, ROLLBACK
	names   []string // SQLite names of the returned columns
	rows    bool     // the query returns rows to the caller (SELECT, RETURNING)
	// Hidden columns at the end of the row (INSERT): rowid, then "inserted" (upsert).
	hidden      int
	rowidHidden bool
	xmaxHidden  bool
	replay      bool // temporary schema: replayed on the reference database
	notes       []string
	override    bool
}

// text returns the PostgreSQL SQL, parameters as $n (logs, tests).
func (t *pgTemplate) text() string {
	return partsText(t.parts)
}

// translator is the translation, with its cache.
type translator struct {
	mu    sync.Mutex
	ref   *refDB
	cache *lruCache[translation] // templates and rejections, per query text
	log   *slog.Logger           // translation notes (debugging)
}

// translation is a template, or the rejection of the translation (also kept).
type translation struct {
	tpl *pgTemplate
	err error
}

// Bounds of the translation cache (review 127, 4-02): the texts of the code all fit in it.
// Lists of ids received from the client are written into the text, as the player and the
// amounts of BumpArchiveCounters were (bound since): without a bound, each MissionEnd kept a
// new text until shutdown. An evicted text is simply translated again the next time it comes.
const (
	kMaxTranslations    = 2048
	kMaxTranslationSQL  = 4096    // bytes of text of one kept query
	kMaxTranslationText = 2 << 20 // bytes of text of all the kept queries
)

func newTranslator(ref *refDB) *translator {
	return &translator{ref: ref, cache: newLRU[translation](kMaxTranslations, kMaxTranslationText, nil)}
}

// reset empties the cache (after a schema change).
func (tr *translator) reset() {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.cache.clear()
}

// translate returns the template of a query (cached).
func (tr *translator) translate(sql string) (*pgTemplate, error) {
	tr.mu.Lock()
	if t, ok := tr.cache.get(sql); ok {
		tr.mu.Unlock()
		return t.tpl, t.err
	}
	tr.mu.Unlock()
	t, err := tr.build(sql)
	if err == nil && len(t.notes) > 0 && tr.log != nil {
		tr.log.Debug("PostgreSQL: SQLite natural order incomplete", "sql", sql, "notes", strings.Join(t.notes, " ; "))
	}
	if err != nil {
		t = nil
	}
	if len(sql) <= kMaxTranslationSQL {
		tr.mu.Lock()
		if _, ok := tr.cache.get(sql); !ok {
			tr.cache.put(sql, translation{tpl: t, err: err})
		}
		tr.mu.Unlock()
	}
	return t, err
}

// build translates a query, without cache.
func (tr *translator) build(sql string) (*pgTemplate, error) {
	st, nParams, err := parseSQL(sql)
	if err != nil {
		return nil, err
	}
	var cat *catalog
	if tr.ref != nil {
		cat = tr.ref.catalog()
	}
	if cat == nil {
		cat = &catalog{tables: map[string]*catTable{}, indexes: map[string]*catIndex{}}
	}
	a := &analyzer{cat: cat, src: sql}
	a.analyzeStmt(st)
	t := &pgTemplate{nParams: nParams}
	e := &emitter{cat: cat, src: sql}
	e.order = &orderer{ref: tr.ref, src: sql, top: st, render: func(x expr) []tplPart {
		return e.textOf(func() { e.emitExpr(x, ctxValue) })
	}}
	switch s := st.(type) {
	case *selectStmt:
		t.kind, t.rows = kSelect, true
		t.names = columnNames(s.cores[0].outCols)
		e.emitSelect(s, roleTop)
	case *insertStmt:
		t.kind = kInsert
		if len(s.returning) > 0 {
			t.rows = true
			t.names = a.returningNames(s.returning, s.tab)
		}
		e.emitInsert(s, t)
	case *updateStmt:
		t.kind = kUpdate
		if len(s.returning) > 0 {
			t.rows = true
			t.names = a.returningNames(s.returning, s.tab)
		}
		e.emitUpdate(s)
	case *deleteStmt:
		t.kind = kDelete
		if len(s.returning) > 0 {
			t.rows = true
			t.names = a.returningNames(s.returning, s.tab)
		}
		e.emitDelete(s)
	case *createTableStmt:
		t.kind = kDDL
		t.replay = s.temp || strings.EqualFold(s.schema, "temp")
		e.emitCreateTable(s)
	case *createIndexStmt:
		t.kind = kDDL
		tab := cat.table(s.table)
		t.replay = strings.EqualFold(s.schema, "temp") || (tab != nil && tab.temp)
		e.emitCreateIndex(s)
	case *alterTableStmt:
		t.kind = kDDL
		if tab := cat.table(s.table); tab != nil && tab.temp {
			t.replay = true
		}
		e.emitAlter(s)
	case *dropStmt:
		t.kind = kDDL
		if strings.EqualFold(s.schema, "temp") {
			t.replay = true
		} else if s.kind == "TABLE" {
			if tab := cat.table(s.name); tab != nil && tab.temp {
				t.replay = true
			}
		} else if ix, ok := cat.indexes[strings.ToLower(s.name)]; ok {
			if tab := cat.table(ix.table); tab != nil && tab.temp {
				t.replay = true
			}
		}
		e.emitDrop(s)
	case *txStmt:
		t.kind, t.txOp = kTx, s.op
		e.w(s.op)
	case *pragmaStmt:
		return nil, &parseError{"PRAGMA " + s.name + " has no equivalent in PostgreSQL"}
	default:
		return nil, &parseError{"query not supported"}
	}
	if e.err != nil {
		return nil, &parseError{e.err.Error()}
	}
	e.flush()
	t.parts = e.parts
	t.notes = e.order.notes
	if ov, ok := pgOverrides[sql]; ok {
		t.parts = overrideParts(ov)
		t.override = true
		t.hidden, t.rowidHidden, t.xmaxHidden = 0, false, false
	}
	return t, nil
}

// columnNames returns the names of the returned columns.
func columnNames(cols []srcColumn) []string {
	names := make([]string, len(cols))
	for i, c := range cols {
		names[i] = c.name
	}
	return names
}

// returningNames returns the names of the columns of a RETURNING.
func (a *analyzer) returningNames(cols []resultCol, tab *catTable) []string {
	var names []string
	for i := range cols {
		rc := &cols[i]
		if rc.star {
			if tab != nil {
				for _, c := range tab.cols {
					names = append(names, c.name)
				}
			}
			continue
		}
		names = append(names, a.resultName(rc))
	}
	return names
}

// overrideParts returns the text of an override, its $n turned into parameters.
func overrideParts(sql string) []tplPart {
	var parts []tplPart
	var b strings.Builder
	inStr := false
	for i := 0; i < len(sql); i++ {
		c := sql[i]
		if inStr {
			b.WriteByte(c)
			if c == '\'' {
				inStr = false
			}
			continue
		}
		if c == '\'' {
			inStr = true
			b.WriteByte(c)
			continue
		}
		if c == '$' && i+1 < len(sql) && isDigit(sql[i+1]) {
			j := i + 1
			for j < len(sql) && isDigit(sql[j]) {
				j++
			}
			n, _ := strconv.Atoi(sql[i+1 : j])
			if b.Len() > 0 {
				parts = append(parts, tplPart{text: b.String(), param: -1})
				b.Reset()
			}
			parts = append(parts, tplPart{param: n - 1})
			i = j - 1
			continue
		}
		b.WriteByte(c)
	}
	if b.Len() > 0 {
		parts = append(parts, tplPart{text: b.String(), param: -1})
	}
	return parts
}

// render returns the PostgreSQL SQL of one execution, parameters rendered as literals.
func (t *pgTemplate) render(params []param) string {
	var b strings.Builder
	for _, p := range t.parts {
		if p.param < 0 {
			b.WriteString(p.text)
			continue
		}
		if p.param >= len(params) {
			// As in SQLite: an unbound parameter is NULL.
			b.WriteString("NULL")
			continue
		}
		renderParam(&b, params[p.param], p.hint)
	}
	return b.String()
}

// renderParam writes the bound value as a PostgreSQL literal. Integers stay numbers, strings
// untyped literals (PostgreSQL converts them according to the column, like SQLite's affinity);
// hint applies the affinity of a comparison.
func renderParam(b *strings.Builder, p param, hint paramHint) {
	switch p.format {
	case sqlite3TypeChar, sqlite3TypeShort, sqlite3TypeInt, sqlite3TypeInt64:
		s := strconv.FormatInt(p.i, 10)
		switch {
		case hint == hintText:
			b.WriteString(pgQuote(s))
		case p.i < 0:
			b.WriteString("(" + s + ")")
		default:
			b.WriteString(s)
		}
	case sqlite3TypeDouble:
		f := p.f
		switch {
		case math.IsNaN(f):
			// SQLite binds NaN as NULL.
			b.WriteString("NULL")
		case hint == hintText:
			b.WriteString(pgQuote(sqliteRealText(f)))
		case math.IsInf(f, 1):
			b.WriteString("'Infinity'::double precision")
		case math.IsInf(f, -1):
			b.WriteString("'-Infinity'::double precision")
		default:
			b.WriteString("CAST(" + strconv.FormatFloat(f, 'g', 17, 64) + " AS DOUBLE PRECISION)")
		}
	case sqlite3TypeText:
		s := p.b
		if i := strings.IndexByte(s, 0); i >= 0 {
			// As in drogon: length -1, the string stops at the first NUL byte.
			s = s[:i]
		}
		if hint == hintNumeric {
			if n, ok := sqliteNumeric(s); ok {
				b.WriteString(n)
			} else {
				// SQLite: a non-numeric text is greater than any number.
				b.WriteString("'Infinity'::double precision")
			}
			return
		}
		b.WriteString(pgQuote(s))
	case sqlite3TypeBlob:
		if len(p.b) == 0 {
			b.WriteString("NULL")
			return
		}
		b.WriteString(pgBlob(p.b))
	default:
		b.WriteString("NULL")
	}
}

// sqliteRealText returns a real converted to text by SQLite (printf "%!.15g").
func sqliteRealText(f float64) string {
	if math.IsInf(f, 0) {
		if f > 0 {
			return "Inf"
		}
		return "-Inf"
	}
	s := strconv.FormatFloat(f, 'g', 15, 64)
	mant, exp, hasExp := strings.Cut(s, "e")
	if !strings.Contains(mant, ".") {
		mant += ".0"
	}
	if !hasExp {
		return mant
	}
	sign := exp[0]
	digits := strings.TrimLeft(exp[1:], "0")
	for len(digits) < 2 {
		digits = "0" + digits
	}
	return mant + "e" + string(sign) + digits
}
