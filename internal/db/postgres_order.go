package db

// Row order: a request without ORDER BY (or whose ORDER BY leaves ties) returns its
// rows in SQLite's "natural" order, that of its plan: the nested loops, each in
// the order of its access (rowid for a table scan, index columns then rowid for an
// index), the groups of a GROUP BY in the order of their key, the union in the order
// of its columns. SQLite's sort is stable and keeps this order between ties.
// PostgreSQL guarantees nothing of the kind (an updated row changes place): we add
// the keys of this order to the ORDER BY.
//
// The plan comes from SQLite itself: EXPLAIN QUERY PLAN on the reference database, for
// the request (or the subquery, its correlated references replaced by "?"). The
// rowid is the INTEGER PRIMARY KEY column, or the hidden "rowid" column the
// translation adds to the other tables. When the plan cannot be translated (flattened
// derived table…), we stop at the keys already found: any resulting difference is
// fixed by an override (postgres_overrides.go).

import (
	"regexp"
	"sort"
	"strings"
)

// orderKey is an added sort key.
type orderKey struct {
	expr []tplPart
	desc bool
}

// selectPlan is the order to guarantee for a SELECT request.
type selectPlan struct {
	keys         []orderKey                 // after the user's ORDER BY
	armKeys      map[*selectCore][]orderKey // arms of a UNION ALL
	distinctWrap []orderKey                 // SELECT DISTINCT: order of first encounter
}

// orderer computes the order keys of a request.
type orderer struct {
	ref    *refDB
	src    string // SQLite text of the whole request
	top    stmt
	render func(x expr) []tplPart
	notes  []string // what could not be translated (debug log)
}

func (o *orderer) note(s string) { o.notes = append(o.notes, s) }

// plan returns the order of a SELECT according to its role.
func (o *orderer) plan(s *selectStmt, role selRole) selectPlan {
	var p selectPlan
	if o == nil || o.ref == nil {
		return p
	}
	switch role {
	case roleExists, roleDerived:
		if s.limit == nil {
			return p
		}
	}
	if len(s.cores) > 1 {
		if len(s.orderBy) > 0 {
			return p
		}
		allAll := true
		for _, op := range s.ops {
			if op != "UNION ALL" {
				allAll = false
			}
		}
		if !allAll {
			// UNION, INTERSECT, EXCEPT: SQLite returns the result sorted on all columns.
			for i := range s.cores[0].outCols {
				p.keys = append(p.keys, orderKey{expr: []tplPart{{text: itoaInt(i + 1), param: -1}}})
			}
			return p
		}
		p.armKeys = map[*selectCore][]orderKey{}
		for _, c := range s.cores {
			if c.values != nil {
				continue
			}
			keys, _ := o.coreKeys(s, c, o.coreText(s, c), false)
			p.armKeys[c] = keys
		}
		return p
	}
	c := s.cores[0]
	if c.values != nil || len(c.from) == 0 || s.isAggregateOnly() {
		// VALUES (order kept), a single row without FROM, an aggregate without GROUP BY.
		return p
	}
	if len(c.groupBy) > 0 {
		// Groups in the order of their key (sort or index).
		for _, g := range c.groupBy {
			p.keys = append(p.keys, orderKey{expr: o.render(g)})
		}
		return p
	}
	keys, ok := o.coreKeys(s, c, o.selectText(s), true)
	if !ok || len(keys) == 0 {
		return p
	}
	if c.distinct {
		if keysAreOutputs(keys, c, o) {
			p.keys = keys
		} else {
			p.distinctWrap = keys
		}
		return p
	}
	p.keys = keys
	return p
}

// keysAreOutputs reports whether all keys are produced columns (DISTINCT without wrapping).
func keysAreOutputs(keys []orderKey, c *selectCore, o *orderer) bool {
	outs := map[string]bool{}
	for _, oc := range c.outCols {
		if oc.x != nil {
			outs[partsText(o.render(oc.x))] = true
		}
	}
	for _, k := range keys {
		if !outs[partsText(k.expr)] {
			return false
		}
	}
	return true
}

func partsText(parts []tplPart) string {
	var b strings.Builder
	for _, p := range parts {
		if p.param >= 0 {
			b.WriteString("$" + itoaInt(p.param+1))
		} else {
			b.WriteString(p.text)
		}
	}
	return b.String()
}

// selectText returns the standalone SQLite text of a SELECT (subquery included), its
// correlated references replaced by "?".
func (o *orderer) selectText(s *selectStmt) string {
	if sel, ok := o.top.(*selectStmt); ok && sel == s {
		return o.src
	}
	return o.spanText(s.pos, s.end, s)
}

// coreText returns the text of an arm of a compound.
func (o *orderer) coreText(s *selectStmt, c *selectCore) string {
	return o.spanText(c.pos, c.end, s)
}

// spanText returns the text [pos, end) of the request, the columns resolved outside s
// replaced by "?".
func (o *orderer) spanText(pos, end int, s *selectStmt) string {
	inner := map[*source]bool{}
	collectSources(s, inner)
	var outer [][2]int
	walkSelectExprs(s, func(x expr) {
		c, ok := x.(*colExpr)
		if !ok || c.src == nil {
			return
		}
		if !inner[c.src] {
			outer = append(outer, [2]int{c.pos, c.end})
		}
	})
	sort.Slice(outer, func(i, j int) bool { return outer[i][0] < outer[j][0] })
	var b strings.Builder
	at := pos
	for _, r := range outer {
		if r[0] < at || r[1] > end {
			continue
		}
		b.WriteString(o.src[at:r[0]])
		b.WriteString("?")
		at = r[1]
	}
	b.WriteString(o.src[at:end])
	return b.String()
}

// collectSources gathers the sources declared in a SELECT and its subqueries.
func collectSources(s *selectStmt, out map[*source]bool) {
	if s == nil {
		return
	}
	if s.with != nil {
		for _, c := range s.with.ctes {
			collectSources(c.sel, out)
		}
	}
	for _, c := range s.cores {
		if c.sc != nil {
			for _, src := range c.sc.sources {
				out[src] = true
			}
		}
		for _, it := range c.from {
			if it.sel != nil {
				collectSources(it.sel, out)
			}
		}
	}
	walkSelectExprs(s, func(x expr) {
		switch v := x.(type) {
		case *subqueryExpr:
			collectSources(v.sel, out)
		case *existsExpr:
			collectSources(v.sel, out)
		case *inExpr:
			collectSources(v.sel, out)
		}
	})
}

// walkSelectExprs visits every expression of a SELECT, subqueries included.
func walkSelectExprs(s *selectStmt, fn func(expr)) {
	if s == nil {
		return
	}
	if s.with != nil {
		for _, c := range s.with.ctes {
			walkSelectExprs(c.sel, fn)
		}
	}
	for _, c := range s.cores {
		for _, rc := range c.cols {
			walkExpr(rc.x, fn)
		}
		for _, it := range c.from {
			walkSelectExprs(it.sel, fn)
			walkExpr(it.on, fn)
		}
		walkExpr(c.where, fn)
		for _, g := range c.groupBy {
			walkExpr(g, fn)
		}
		walkExpr(c.having, fn)
		for _, row := range c.values {
			for _, x := range row {
				walkExpr(x, fn)
			}
		}
	}
	for _, t := range s.orderBy {
		walkExpr(t.x, fn)
	}
	walkExpr(s.limit, fn)
	walkExpr(s.offset, fn)
}

func walkExpr(x expr, fn func(expr)) {
	if x == nil {
		return
	}
	fn(x)
	switch v := x.(type) {
	case *unaryExpr:
		walkExpr(v.x, fn)
	case *binaryExpr:
		walkExpr(v.l, fn)
		walkExpr(v.r, fn)
	case *betweenExpr:
		walkExpr(v.x, fn)
		walkExpr(v.lo, fn)
		walkExpr(v.hi, fn)
	case *inExpr:
		walkExpr(v.x, fn)
		for _, i := range v.list {
			walkExpr(i, fn)
		}
		walkSelectExprs(v.sel, fn)
	case *existsExpr:
		walkSelectExprs(v.sel, fn)
	case *isNullExpr:
		walkExpr(v.x, fn)
	case *likeExpr:
		walkExpr(v.x, fn)
		walkExpr(v.pattern, fn)
		walkExpr(v.escape, fn)
	case *caseExpr:
		walkExpr(v.operand, fn)
		for _, w := range v.whens {
			walkExpr(w.cond, fn)
			walkExpr(w.then, fn)
		}
		walkExpr(v.els, fn)
	case *castExpr:
		walkExpr(v.x, fn)
	case *funcExpr:
		for _, a := range v.args {
			walkExpr(a, fn)
		}
	case *subqueryExpr:
		walkSelectExprs(v.sel, fn)
	case *collateExpr:
		walkExpr(v.x, fn)
	}
}

// hasAggregate reports whether the expression contains an aggregate (outside subqueries).
func hasAggregate(x expr) bool {
	found := false
	var visit func(expr)
	visit = func(e expr) {
		if e == nil || found {
			return
		}
		switch v := e.(type) {
		case *funcExpr:
			switch v.name {
			case "count", "sum", "avg", "total", "group_concat", "string_agg":
				found = true
				return
			case "max", "min":
				if len(v.args) == 1 {
					found = true
					return
				}
			}
			for _, a := range v.args {
				visit(a)
			}
		case *unaryExpr:
			visit(v.x)
		case *binaryExpr:
			visit(v.l)
			visit(v.r)
		case *betweenExpr:
			visit(v.x)
			visit(v.lo)
			visit(v.hi)
		case *inExpr:
			visit(v.x)
			for _, i := range v.list {
				visit(i)
			}
		case *isNullExpr:
			visit(v.x)
		case *caseExpr:
			visit(v.operand)
			for _, w := range v.whens {
				visit(w.cond)
				visit(w.then)
			}
			visit(v.els)
		case *castExpr:
			visit(v.x)
		case *collateExpr:
			visit(v.x)
		case *likeExpr:
			visit(v.x)
			visit(v.pattern)
		}
	}
	visit(x)
	return found
}

var (
	reLoop     = regexp.MustCompile(`^(SCAN|SEARCH) (\S+)(.*)$`)
	reIndex    = regexp.MustCompile(` USING (?:COVERING )?INDEX (\S+)`)
	reAutoCols = regexp.MustCompile(`\(([^)]*)\)`)
)

// planLoop is a loop of the plan.
type planLoop struct {
	name string
	rest string
	row  planRow
}

// coreKeys returns the keys of a core's natural order, from SQLite's plan. full:
// the text is the whole request (ORDER BY included), to detect a backward index
// scan.
func (o *orderer) coreKeys(s *selectStmt, c *selectCore, text string, full bool) ([]orderKey, bool) {
	rows, err := o.ref.explain(text)
	if err != nil {
		o.note("SQLite plan unavailable: " + err.Error())
		return nil, false
	}
	var loops []planLoop
	tempOrder := false
	for _, r := range rows {
		if r.parent != 0 {
			continue
		}
		switch {
		case strings.HasPrefix(r.detail, "USE TEMP B-TREE FOR") && strings.Contains(r.detail, "ORDER BY"):
			tempOrder = true
		case strings.HasPrefix(r.detail, "MULTI-INDEX OR"):
			// The rows come term after term: approximated by the rowid.
			for _, child := range rows {
				if child.parent != r.id {
					continue
				}
				for _, gc := range rows {
					if gc.parent == child.id {
						if m := reLoop.FindStringSubmatch(gc.detail); m != nil {
							loops = append(loops, planLoop{name: m[2], rest: "", row: r})
							o.note("MULTI-INDEX OR approximated by the rowid")
						}
						break
					}
				}
				break
			}
		default:
			if m := reLoop.FindStringSubmatch(r.detail); m != nil {
				loops = append(loops, planLoop{name: m[2], rest: m[3], row: r})
			}
		}
	}
	var keys []orderKey
	for li, l := range loops {
		if l.name == "CONSTANT" {
			continue
		}
		src := findSource(c, l.name)
		if src == nil {
			o.note("loop named " + l.name + " outside the FROM (flattened subquery?)")
			break
		}
		lk, ok := o.loopKeys(src, l.rest)
		if !ok {
			break
		}
		if li == 0 && full && !tempOrder && len(s.orderBy) > 0 && reversedScan(s.orderBy[0], src, lk) {
			for i := range lk {
				lk[i].desc = !lk[i].desc
			}
		}
		keys = append(keys, lk...)
	}
	return keys, true
}

// findSource returns the source of a core that a plan loop names (alias, otherwise name).
func findSource(c *selectCore, name string) *source {
	if c.sc == nil {
		return nil
	}
	for _, src := range c.sc.sources {
		if strings.EqualFold(src.name, name) {
			return src
		}
	}
	// Derived table without alias: "(subquery-N)".
	if strings.HasPrefix(name, "(subquery-") {
		var derived []*source
		for _, src := range c.sc.sources {
			if src.sel != nil && src.item != nil && strings.HasPrefix(src.name, "bf_derived_") {
				derived = append(derived, src)
			}
		}
		if len(derived) == 1 {
			return derived[0]
		}
	}
	return nil
}

// loopKeys returns the keys of a loop from its access.
func (o *orderer) loopKeys(src *source, rest string) ([]orderKey, bool) {
	ref := pgIdent(src.name)
	key := func(col string, desc bool) orderKey {
		return orderKey{expr: []tplPart{{text: ref + "." + pgIdent(col), param: -1}}, desc: desc}
	}
	if src.table == nil {
		if src.sel != nil {
			return o.derivedKeys(src)
		}
		o.note("table unknown to the catalog: " + src.name)
		return nil, false
	}
	t := src.table
	rowid := key(t.rowidCol(), false)
	switch {
	case strings.HasPrefix(rest, " USING INTEGER PRIMARY KEY"):
		return []orderKey{rowid}, true
	case strings.Contains(rest, " USING AUTOMATIC"):
		var keys []orderKey
		if m := reAutoCols.FindStringSubmatch(rest); m != nil {
			for _, cond := range strings.Split(m[1], " AND ") {
				col := strings.TrimRight(strings.TrimLeft(cond, " "), "=<>?")
				if c, ok := t.byName[strings.ToLower(col)]; ok {
					keys = append(keys, key(c.name, false))
				}
			}
		}
		return append(keys, rowid), true
	}
	if m := reIndex.FindStringSubmatch(rest); m != nil {
		ix := findIndex(t, m[1])
		if ix == nil {
			o.note("unknown index: " + m[1])
			return []orderKey{rowid}, true
		}
		var keys []orderKey
		for i, col := range ix.cols {
			if col == "" {
				o.note("index on an expression: " + ix.name)
				return keys, false
			}
			keys = append(keys, key(col, ix.desc[i]))
		}
		return append(keys, rowid), true
	}
	return []orderKey{rowid}, true
}

func findIndex(t *catTable, name string) *catIndex {
	for _, ix := range t.indexes {
		if strings.EqualFold(ix.name, name) {
			return ix
		}
	}
	return nil
}

// derivedKeys returns the order of a derived table or a CTE scanned as is,
// expressed by its produced columns (only a GROUP BY on produced columns can be
// expressed).
func (o *orderer) derivedKeys(src *source) ([]orderKey, bool) {
	s := src.sel
	if s == nil || len(s.cores) != 1 || len(s.orderBy) > 0 {
		o.note("order of a derived table not expressible: " + src.name)
		return nil, false
	}
	c := s.cores[0]
	if len(c.groupBy) == 0 {
		o.note("order of a derived table without GROUP BY: " + src.name)
		return nil, false
	}
	ref := pgIdent(src.name)
	var keys []orderKey
	for _, g := range c.groupBy {
		gt := partsText(o.render(g))
		found := false
		for _, oc := range src.cols {
			if oc.x != nil && partsText(o.render(oc.x)) == gt {
				keys = append(keys, orderKey{expr: []tplPart{{text: ref + "." + pgIdent(oc.name), param: -1}}})
				found = true
				break
			}
		}
		if !found {
			o.note("group key missing from the columns of " + src.name)
			return keys, false
		}
	}
	return keys, true
}

// reversedScan: SQLite scans the index backwards for an ORDER BY … DESC it
// satisfies without sorting; the ties then come out backwards too.
func reversedScan(t orderTerm, src *source, keys []orderKey) bool {
	x := t.x
	if c, ok := x.(*colExpr); ok && c.alias != nil {
		x = c.alias
	}
	c, ok := x.(*colExpr)
	if !ok || c.src != src {
		return false
	}
	name := strings.ToLower(c.column)
	if c.rowid && src.table != nil {
		name = src.table.rowidCol()
	}
	want := pgIdent(src.name) + "." + pgIdent(name)
	for _, k := range keys {
		if partsText(k.expr) == want {
			return t.desc != k.desc
		}
	}
	return false
}
