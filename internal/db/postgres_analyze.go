package db

// Semantic analysis of the SQLite tree before translation: scopes, column resolution
// (tables, derived tables, CTEs, result aliases, excluded), expression types and
// SQLite affinity. A column unknown to the catalog is not an error (intermediate
// schema of a migration): it keeps an unknown type and goes through to PostgreSQL
// as is.

import (
	"strings"
)

// srcColumn is a column of a source (derived table, CTE, VALUES).
type srcColumn struct {
	name string
	ty   sqlType
	aff  affinity
	x    expr // expression of the derived table (nil for a table)
}

// source is an element of FROM, the target of an UPDATE/DELETE/INSERT, or excluded.
type source struct {
	name     string    // reference name: alias, or table name
	table    *catTable // base table (nil: derived or unknown)
	tableRef string    // table name as written (table unknown to the catalog)
	cols     []srcColumn
	sel      *selectStmt // derived table or CTE
	cte      *cte
	excluded bool
	item     *fromItem
}

// scope is a name-resolution scope.
type scope struct {
	parent  *scope
	sources []*source
	core    *selectCore      // result aliases
	ctes    map[string]*cte  // visible CTEs
	cteSrc  map[*cte]*source // columns of the analyzed CTEs
}

func (sc *scope) lookupCTE(name string) (*cte, *source) {
	for s := sc; s != nil; s = s.parent {
		if c, ok := s.ctes[strings.ToLower(name)]; ok {
			return c, s.cteSrc[c]
		}
	}
	return nil, nil
}

// analyzer is the analysis of one request.
type analyzer struct {
	cat      *catalog
	src      string // SQLite text (names of expression columns)
	nDerived int
}

func (a *analyzer) analyzeStmt(st stmt) {
	switch s := st.(type) {
	case *selectStmt:
		a.analyzeSelect(s, nil)
	case *insertStmt:
		a.analyzeInsert(s)
	case *updateStmt:
		a.analyzeUpdate(s)
	case *deleteStmt:
		a.analyzeDelete(s)
	case *createTableStmt:
		for _, c := range s.cols {
			for _, cc := range c.cons {
				if cc.x != nil {
					a.analyzeExprIn(cc.x, a.tableScope(s.name, c), false)
				}
			}
		}
		for _, tc := range s.cons {
			if tc.x != nil {
				a.analyzeExprIn(tc.x, a.tableScope(s.name, nil), false)
			}
		}
	case *createIndexStmt:
		sc := &scope{sources: []*source{a.tableSource(s.table, "")}}
		for _, t := range s.cols {
			a.analyzeExprIn(t.x, sc, false)
		}
		if s.where != nil {
			a.analyzeExprIn(s.where, sc, false)
		}
	}
}

// tableScope returns a scope over a table being created (CHECK, DEFAULT).
func (a *analyzer) tableScope(name string, _ *colDef) *scope {
	return &scope{sources: []*source{a.tableSource(name, "")}}
}

func (a *analyzer) tableSource(name, alias string) *source {
	src := &source{name: name, tableRef: name, table: a.cat.table(name)}
	if alias != "" {
		src.name = alias
	}
	return src
}

func (a *analyzer) withScope(w *withClause, outer *scope) *scope {
	if w == nil {
		return outer
	}
	sc := &scope{parent: outer, ctes: map[string]*cte{}, cteSrc: map[*cte]*source{}}
	for _, c := range w.ctes {
		// A CTE sees the previous ones (and itself if RECURSIVE).
		sc.ctes[strings.ToLower(c.name)] = c
		a.analyzeSelect(c.sel, sc)
		src := &source{name: c.name, sel: c.sel, cte: c}
		src.cols = a.selectColumns(c.sel)
		for i := range src.cols {
			if i < len(c.cols) {
				src.cols[i].name = c.cols[i]
			}
		}
		sc.cteSrc[c] = src
	}
	return sc
}

// selectColumns returns the columns produced by a request (those of the first core).
func (a *analyzer) selectColumns(s *selectStmt) []srcColumn {
	if len(s.cores) == 0 {
		return nil
	}
	cols := make([]srcColumn, len(s.cores[0].outCols))
	copy(cols, s.cores[0].outCols)
	return cols
}

func (a *analyzer) analyzeSelect(s *selectStmt, outer *scope) {
	s.outer = outer
	sc := a.withScope(s.with, outer)
	for _, c := range s.cores {
		a.analyzeCore(c, sc)
	}
	// Column types of a compound: those of the first core, otherwise of the next ones.
	if len(s.cores) > 1 {
		first := s.cores[0]
		for i := range first.outCols {
			if first.outCols[i].ty != tyUnknown && first.outCols[i].ty != tyNull {
				continue
			}
			for _, c := range s.cores[1:] {
				if i < len(c.outCols) && c.outCols[i].ty != tyUnknown && c.outCols[i].ty != tyNull {
					first.outCols[i].ty = c.outCols[i].ty
					break
				}
			}
		}
	}
	// ORDER BY: aliases and columns of the first core (simple request) or produced
	// columns (compound).
	osc := s.cores[0].sc
	for _, t := range s.orderBy {
		if len(s.cores) > 1 {
			a.analyzeExprIn(t.x, &scope{parent: sc, core: s.cores[0]}, true)
		} else {
			a.analyzeExprIn(t.x, osc, true)
		}
	}
	if s.limit != nil {
		a.analyzeExprIn(s.limit, sc, false)
	}
	if s.offset != nil {
		a.analyzeExprIn(s.offset, sc, false)
	}
}

func (a *analyzer) analyzeCore(c *selectCore, outer *scope) {
	sc := &scope{parent: outer, core: c}
	c.sc = sc
	if c.values != nil {
		for _, row := range c.values {
			for _, x := range row {
				a.analyzeExprIn(x, outer, false)
			}
		}
		for i := range c.values[0] {
			c.outCols = append(c.outCols, srcColumn{name: "column" + itoaInt(i+1), ty: c.values[0][i].base().ty})
		}
		return
	}
	for _, it := range c.from {
		src := a.fromSource(it, outer)
		it.src = src
		sc.sources = append(sc.sources, src)
		if it.on != nil {
			a.analyzeExprIn(it.on, sc, false)
		}
	}
	for i := range c.cols {
		rc := &c.cols[i]
		if rc.star {
			for _, src := range sc.sources {
				if rc.table != "" && !strings.EqualFold(rc.table, src.name) {
					continue
				}
				c.outCols = append(c.outCols, a.sourceColumns(src)...)
			}
			continue
		}
		a.analyzeExprIn(rc.x, sc, false)
		c.outCols = append(c.outCols, srcColumn{name: a.resultName(rc), ty: rc.x.base().ty, aff: rc.x.base().aff, x: rc.x})
	}
	if c.where != nil {
		a.analyzeExprIn(c.where, sc, true)
	}
	for _, g := range c.groupBy {
		a.analyzeExprIn(g, sc, true)
	}
	if c.having != nil {
		a.analyzeExprIn(c.having, sc, true)
	}
}

// resultName returns the name SQLite gives a result column (sqlite3_column_name):
// the alias, the declared name of a column, otherwise the text of the expression.
func (a *analyzer) resultName(rc *resultCol) string {
	if rc.hasAlias {
		return rc.alias
	}
	if c, ok := rc.x.(*colExpr); ok {
		switch {
		case c.col != nil:
			return c.col.name
		case c.derived != nil:
			return c.derived.name
		case c.rowid && c.src != nil && c.src.table != nil && c.src.table.ipk != "":
			return c.src.table.byName[c.src.table.ipk].name
		}
		return c.column
	}
	// The text of the expression, as written (sqlite3DbSpanDup).
	if rc.pos >= 0 && rc.end <= len(a.src) && rc.pos < rc.end {
		return a.src[rc.pos:rc.end]
	}
	return ""
}

func (a *analyzer) sourceColumns(src *source) []srcColumn {
	if src.table != nil {
		cols := make([]srcColumn, len(src.table.cols))
		for i, c := range src.table.cols {
			cols[i] = srcColumn{name: c.name, ty: affType(c.aff), aff: c.aff}
		}
		return cols
	}
	return src.cols
}

// affType returns the type of a value read from a column of this affinity.
func affType(aff affinity) sqlType {
	switch aff {
	case affInteger:
		return tyInt
	case affText:
		return tyText
	case affReal:
		return tyReal
	}
	return tyUnknown
}

func (a *analyzer) fromSource(it *fromItem, outer *scope) *source {
	if it.sel != nil {
		a.analyzeSelect(it.sel, outer)
		if it.alias == "" {
			// PostgreSQL: a name for the derived table (no effect on its columns).
			a.nDerived++
			it.alias = "bf_derived_" + itoaInt(a.nDerived)
		}
		src := &source{name: it.alias, sel: it.sel, item: it}
		src.cols = a.selectColumns(it.sel)
		return src
	}
	if it.schema == "" || strings.EqualFold(it.schema, "main") || strings.EqualFold(it.schema, "temp") {
		if c, csrc := outer.lookupCTE(it.table); c != nil && it.schema == "" {
			src := &source{name: it.table, sel: c.sel, cte: c, item: it}
			if it.alias != "" {
				src.name = it.alias
			}
			if csrc != nil {
				src.cols = csrc.cols
			}
			return src
		}
	}
	src := a.tableSource(it.table, it.alias)
	src.item = it
	return src
}

func (a *analyzer) targetScope(table, alias string, extra []*fromItem) (*scope, *source) {
	src := a.tableSource(table, alias)
	sc := &scope{sources: []*source{src}}
	for _, it := range extra {
		s := a.fromSource(it, sc)
		it.src = s
		sc.sources = append(sc.sources, s)
	}
	for _, it := range extra {
		if it.on != nil {
			a.analyzeExprIn(it.on, sc, false)
		}
	}
	return sc, src
}

func (a *analyzer) analyzeInsert(s *insertStmt) {
	outer := a.withScope(s.with, nil)
	s.tab = a.cat.table(s.table)
	for _, row := range s.values {
		for _, x := range row {
			a.analyzeExprIn(x, outer, false)
		}
	}
	if s.sel != nil {
		a.analyzeSelect(s.sel, outer)
	}
	sc, _ := a.targetScope(s.table, s.alias, nil)
	sc.parent = outer
	s.sc = sc
	for _, u := range s.upserts {
		for _, t := range u.target {
			a.analyzeExprIn(t.x, sc, false)
		}
		if u.targetWhere != nil {
			a.analyzeExprIn(u.targetWhere, sc, false)
		}
		// DO UPDATE: the existing row (the table) and excluded.
		usc := &scope{parent: outer, sources: []*source{sc.sources[0], {name: "excluded", table: s.tab, tableRef: s.table, excluded: true}}}
		for _, set := range u.sets {
			a.analyzeExprIn(set.x, usc, false)
		}
		if u.where != nil {
			a.analyzeExprIn(u.where, usc, false)
		}
	}
	for i := range s.returning {
		if !s.returning[i].star {
			a.analyzeExprIn(s.returning[i].x, sc, false)
		}
	}
}

func (a *analyzer) analyzeUpdate(s *updateStmt) {
	outer := a.withScope(s.with, nil)
	s.tab = a.cat.table(s.table)
	sc, _ := a.targetScope(s.table, s.alias, s.from)
	sc.parent = outer
	s.sc = sc
	for _, set := range s.sets {
		a.analyzeExprIn(set.x, sc, false)
	}
	if s.where != nil {
		a.analyzeExprIn(s.where, sc, false)
	}
	for i := range s.returning {
		if !s.returning[i].star {
			a.analyzeExprIn(s.returning[i].x, sc, false)
		}
	}
}

func (a *analyzer) analyzeDelete(s *deleteStmt) {
	outer := a.withScope(s.with, nil)
	s.tab = a.cat.table(s.table)
	sc, _ := a.targetScope(s.table, s.alias, nil)
	sc.parent = outer
	s.sc = sc
	if s.where != nil {
		a.analyzeExprIn(s.where, sc, false)
	}
	for i := range s.returning {
		if !s.returning[i].star {
			a.analyzeExprIn(s.returning[i].x, sc, false)
		}
	}
}

// analyzeExprIn resolves and types an expression in a scope. allowAlias: the result
// aliases of the scope's core are visible (WHERE, GROUP BY, HAVING, ORDER BY).
func (a *analyzer) analyzeExprIn(e expr, sc *scope, allowAlias bool) {
	if e == nil {
		return
	}
	b := e.base()
	switch x := e.(type) {
	case *litExpr:
		switch x.kind {
		case litInt, litTrue, litFalse:
			b.ty = tyInt
		case litFloat:
			b.ty = tyReal
		case litString, litCurrentDate, litCurrentTime, litCurrentTimestamp:
			b.ty = tyText
		case litBlob:
			b.ty = tyBlob
		case litNull:
			b.ty = tyNull
		}
	case *paramExpr:
		b.ty = tyUnknown
	case *colExpr:
		a.resolveCol(x, sc, allowAlias)
	case *unaryExpr:
		a.analyzeExprIn(x.x, sc, allowAlias)
		switch x.op {
		case "NOT":
			b.ty = tyBool
		case "~":
			b.ty = tyInt
		default:
			b.ty = numType(x.x.base().ty)
		}
	case *binaryExpr:
		a.analyzeExprIn(x.l, sc, allowAlias)
		a.analyzeExprIn(x.r, sc, allowAlias)
		switch x.op {
		case "OR", "AND", "=", "==", "!=", "<>", "<", "<=", ">", ">=", "IS", "ISNOT":
			b.ty = tyBool
		case "||":
			b.ty = tyText
		case "&", "|", "<<", ">>":
			b.ty = tyInt
		default:
			lt, rt := numType(x.l.base().ty), numType(x.r.base().ty)
			switch {
			case lt == tyInt && rt == tyInt:
				b.ty = tyInt
			case lt == tyReal || rt == tyReal:
				b.ty = tyReal
			case lt == tyNull || rt == tyNull:
				b.ty = tyNull
			default:
				b.ty = tyUnknown
			}
		}
	case *betweenExpr:
		a.analyzeExprIn(x.x, sc, allowAlias)
		a.analyzeExprIn(x.lo, sc, allowAlias)
		a.analyzeExprIn(x.hi, sc, allowAlias)
		b.ty = tyBool
	case *inExpr:
		a.analyzeExprIn(x.x, sc, allowAlias)
		for _, v := range x.list {
			a.analyzeExprIn(v, sc, allowAlias)
		}
		if x.sel != nil {
			a.analyzeSelect(x.sel, sc)
		}
		b.ty = tyBool
	case *existsExpr:
		a.analyzeSelect(x.sel, sc)
		b.ty = tyBool
	case *isNullExpr:
		a.analyzeExprIn(x.x, sc, allowAlias)
		b.ty = tyBool
	case *likeExpr:
		a.analyzeExprIn(x.x, sc, allowAlias)
		a.analyzeExprIn(x.pattern, sc, allowAlias)
		a.analyzeExprIn(x.escape, sc, allowAlias)
		b.ty = tyBool
	case *caseExpr:
		a.analyzeExprIn(x.operand, sc, allowAlias)
		var types []sqlType
		for _, w := range x.whens {
			a.analyzeExprIn(w.cond, sc, allowAlias)
			a.analyzeExprIn(w.then, sc, allowAlias)
			types = append(types, w.then.base().ty)
		}
		if x.els != nil {
			a.analyzeExprIn(x.els, sc, allowAlias)
			types = append(types, x.els.base().ty)
		}
		b.ty = unifyTypes(types)
	case *castExpr:
		a.analyzeExprIn(x.x, sc, allowAlias)
		b.aff = columnAffinity(x.typeName)
		if x.typeName == "" {
			b.aff = affBlob
		}
		b.ty = affType(b.aff)
		if b.aff == affBlob {
			b.ty = tyBlob
		}
	case *funcExpr:
		for _, arg := range x.args {
			a.analyzeExprIn(arg, sc, allowAlias)
		}
		b.ty = funcType(x)
	case *subqueryExpr:
		x.sel.scalar = true
		a.analyzeSelect(x.sel, sc)
		if cols := a.selectColumns(x.sel); len(cols) > 0 {
			b.ty = cols[0].ty
		}
	case *collateExpr:
		a.analyzeExprIn(x.x, sc, allowAlias)
		b.ty = x.x.base().ty
		b.aff = x.x.base().aff
	}
}

// numType returns the type of an arithmetic operand (a boolean counts as an integer).
func numType(t sqlType) sqlType {
	if t == tyBool {
		return tyInt
	}
	return t
}

// unifyTypes returns the common type of several branches (CASE, COALESCE, MAX…).
func unifyTypes(types []sqlType) sqlType {
	out := tyNull
	for _, t := range types {
		t = numType(t)
		switch {
		case t == tyNull:
		case out == tyNull:
			out = t
		case out == t:
		case (out == tyInt && t == tyReal) || (out == tyReal && t == tyInt):
			out = tyReal
		case t == tyUnknown:
		case out == tyUnknown:
			out = t
		default:
			// Mixed text and number: SQLite returns one or the other; text carries them all.
			out = tyText
		}
	}
	if out == tyNull && len(types) == 0 {
		return tyUnknown
	}
	return out
}

func funcType(f *funcExpr) sqlType {
	argType := func(i int) sqlType {
		if i < len(f.args) {
			return numType(f.args[i].base().ty)
		}
		return tyUnknown
	}
	all := func() sqlType {
		var types []sqlType
		for _, arg := range f.args {
			types = append(types, arg.base().ty)
		}
		return unifyTypes(types)
	}
	switch f.name {
	case "count", "length", "instr", "random", "unicode", "changes", "total_changes", "last_insert_rowid", "unixepoch", "sign":
		return tyInt
	case "sum", "abs":
		return argType(0)
	case "total", "avg", "julianday", "round":
		return tyReal
	case "max", "min", "coalesce", "ifnull", "iif":
		if f.name == "iif" && len(f.args) == 3 {
			return unifyTypes([]sqlType{f.args[1].base().ty, f.args[2].base().ty})
		}
		return all()
	case "nullif":
		return argType(0)
	case "lower", "upper", "trim", "ltrim", "rtrim", "replace", "substr", "substring", "date", "time",
		"datetime", "strftime", "printf", "format", "hex", "quote", "typeof", "char", "group_concat", "string_agg":
		return tyText
	case "zeroblob", "randomblob", "unhex":
		return tyBlob
	}
	return tyUnknown
}

// resolveCol resolves a column: sources of the scope, then enclosing scopes;
// unqualified, a result alias as a last resort (SQLite extension).
func (a *analyzer) resolveCol(c *colExpr, sc *scope, allowAlias bool) {
	name := strings.ToLower(c.column)
	isRowid := name == "rowid" || name == "oid" || name == "_rowid_"
	outer := false
	for s := sc; s != nil; s = s.parent {
		for _, src := range s.sources {
			if c.table != "" && !strings.EqualFold(c.table, src.name) {
				continue
			}
			if src.table != nil {
				if col, ok := src.table.byName[name]; ok {
					c.src, c.col, c.outer = src, col, outer
					c.ty, c.aff = affType(col.aff), col.aff
					return
				}
				if isRowid {
					c.src, c.rowid, c.outer = src, true, outer
					c.ty, c.aff = tyInt, affInteger
					return
				}
				continue
			}
			for i := range src.cols {
				if strings.EqualFold(src.cols[i].name, c.column) {
					c.src, c.derived, c.outer = src, &src.cols[i], outer
					c.ty, c.aff = src.cols[i].ty, src.cols[i].aff
					return
				}
			}
			if c.table != "" && src.table == nil && src.sel == nil {
				// Table unknown to the catalog: the column goes through as is.
				c.src, c.outer = src, outer
				c.ty = tyUnknown
				return
			}
		}
		if allowAlias && c.table == "" && s.core != nil && s == sc {
			for i := range s.core.cols {
				rc := &s.core.cols[i]
				if rc.hasAlias && strings.EqualFold(rc.alias, c.column) && rc.x != nil {
					c.alias = rc.x
					c.ty, c.aff = rc.x.base().ty, rc.x.base().aff
					return
				}
			}
		}
		if s.core != nil || s.sources != nil {
			outer = true
		}
	}
	c.ty = tyUnknown
}

func itoaInt(i int) string {
	if i < 10 {
		return string(rune('0' + i))
	}
	return itoaInt(i/10) + string(rune('0'+i%10))
}
