package db

// Generation of PostgreSQL SQL from the analyzed SQLite tree. Main rules
// (details in README.md):
//
//   - booleans: SQLite has none (0/1). A comparison used as a value becomes
//     CAST(… AS INTEGER); a value used as a condition becomes (… <> 0);
//   - affinity: a parameter or a literal compared with a column takes the column's
//     affinity, as in SQLite (an integer compared with a TEXT column becomes text);
//   - functions: IFNULL → COALESCE, multi-argument MAX/MIN → bf_max/bf_min (NULL
//     if an argument is NULL), instr → strpos, date/strftime → bf_date/bf_strftime,
//     random() → bf_random() (64-bit integer), CAST(x AS INTEGER) → bf_int (numeric
//     prefix, truncation);
//   - division and modulo by zero: NULL, as in SQLite (NULLIF);
//   - ORDER BY: NULLS FIRST in ASC, NULLS LAST in DESC (SQLite's order), then
//     SQLite's natural order to break ties (postgres_order.go);
//   - INSERT OR IGNORE → ON CONFLICT DO NOTHING; INSERT OR REPLACE → ON CONFLICT (key)
//     DO UPDATE of all columns; upsert: columns of the existing row
//     qualified;
//   - "*" expanded from the catalog (the hidden rowid column is not included).
//
// The result is a template: text and parameters, rendered as literals at each
// execution (simple protocol, like SQLite's bound values).

import (
	"fmt"
	"strconv"
	"strings"
)

type exprCtx int

const (
	ctxValue exprCtx = iota
	ctxBool
)

// selRole is the role of a SELECT request, which decides the order to guarantee.
type selRole int

const (
	roleTop     selRole = iota // result returned to the caller
	roleScalar                 // scalar subquery: first row
	roleExists                 // EXISTS, IN: set
	roleDerived                // derived table, CTE
	roleInsert                 // source of an INSERT: insertion order (rowid)
)

// tplPart is a piece of template, text or parameter.
type tplPart struct {
	text  string
	param int // -1: text
	hint  paramHint
}

// emitter is the generation of one request.
type emitter struct {
	b     strings.Builder
	parts []tplPart
	cat   *catalog
	order *orderer
	src   string
	// qualify: in DO UPDATE, unqualified columns of the target to qualify.
	qualify *source
	// orderAlias: in ORDER BY, a bare alias is rendered by its name.
	orderAlias bool
	// colWant: wanted types of the columns of the next core (compound).
	colWant []sqlType
	err     error
}

func (e *emitter) fail(format string, args ...any) {
	if e.err == nil {
		e.err = fmt.Errorf(format, args...)
	}
}

func (e *emitter) w(s string) { e.b.WriteString(s) }

func (e *emitter) flush() {
	if e.b.Len() > 0 {
		e.parts = append(e.parts, tplPart{text: e.b.String(), param: -1})
		e.b.Reset()
	}
}

func (e *emitter) param(idx int, hint paramHint) {
	e.flush()
	e.parts = append(e.parts, tplPart{param: idx, hint: hint})
}

// sub generates into a separate emitter and returns its text (no parameters).
func (e *emitter) textOf(fn func()) []tplPart {
	saved, savedParts := e.b.String(), e.parts
	e.b.Reset()
	e.parts = nil
	fn()
	e.flush()
	out := e.parts
	e.b.Reset()
	e.b.WriteString(saved)
	e.parts = savedParts
	return out
}

func (e *emitter) writeParts(parts []tplPart) {
	for _, p := range parts {
		if p.param < 0 {
			e.w(p.text)
		} else {
			e.param(p.param, p.hint)
		}
	}
}

// pgReserved lists PostgreSQL keywords an identifier cannot be without quotes
// (reserved words, type and function names).
var pgReserved = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`all analyse analyze and any array as asc asymmetric both case cast check
		collate column constraint create current_catalog current_date current_role current_time
		current_timestamp current_user default deferrable desc distinct do else end except false fetch
		for foreign from grant group having in initially intersect into lateral leading limit localtime
		localtimestamp not null offset on only or order placing primary references returning select
		session_user some symmetric system_user table then to trailing true union unique user using
		variadic when where window with authorization binary collation concurrently cross current_schema
		freeze full ilike inner is isnull join left like natural notnull outer overlaps right similar
		tablesample verbose between bigint bit boolean char character coalesce dec decimal exists
		extract float greatest grouping inout int integer interval least national nchar none normalize
		nullif numeric out overlay position precision real row setof smallint substring time timestamp
		treat trim values varchar xmlattributes xmlconcat xmlelement xmlexists xmlforest xmlnamespaces
		xmlparse xmlpi xmlroot xmlserialize xmltable json json_array json_arrayagg json_exists
		json_object json_objectagg json_query json_scalar json_serialize json_table json_value
		merge_action`) {
		pgReserved[w] = true
	}
}

// pgIdent renders a SQLite identifier (case-insensitive) for PostgreSQL: in
// lowercase, quoted if needed.
func pgIdent(name string) string {
	low := asciiLower(name)
	plain := low != ""
	for i := 0; i < len(low); i++ {
		c := low[i]
		if !(c == '_' || (c >= 'a' && c <= 'z') || (i > 0 && (c >= '0' && c <= '9' || c == '$'))) {
			plain = false
			break
		}
	}
	if plain && !pgReserved[low] {
		return low
	}
	return `"` + strings.ReplaceAll(low, `"`, `""`) + `"`
}

// pgQuote renders a string literal (standard_conforming_strings on).
func pgQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// pgSchema returns the translated SQLite schema (main: the default one, temp: pg_temp).
func pgSchema(schema string) string {
	switch strings.ToLower(schema) {
	case "", "main":
		return ""
	case "temp", "temporary":
		return "pg_temp."
	}
	return pgIdent(schema) + "."
}

// ---- Expressions ----

// affOf returns the affinity an expression imposes on a comparison (column or CAST).
func affOf(x expr) affinity {
	switch v := x.(type) {
	case *colExpr:
		if v.alias != nil {
			return affOf(v.alias)
		}
		return v.aff
	case *castExpr:
		return v.aff
	case *collateExpr:
		return affOf(v.x)
	case *subqueryExpr:
		if len(v.sel.cores) > 0 && len(v.sel.cores[0].outCols) > 0 {
			return v.sel.cores[0].outCols[0].aff
		}
	}
	return affNone
}

func isNumericAff(a affinity) bool {
	return a == affInteger || a == affReal || a == affNumeric
}

// emitCompared generates a comparison operand, applying to it the affinity of the
// other operand, as SQLite does.
func (e *emitter) emitCompared(x expr, other affinity) {
	own := affOf(x)
	_, isLit := x.(*litExpr)
	_, isParam := x.(*paramExpr)
	switch {
	case isNumericAff(other) && !isLit && !isParam && (own == affText || (own == affNone && x.base().ty == tyText)):
		// Numeric column against text: SQLite converts the text to a number if it looks
		// like one (a non-numeric text stays greater than any number).
		e.w("bf_numaff(")
		e.emitExpr(x, ctxValue)
		e.w(")")
		return
	case other == affText && own == affNone && !isLit && !isParam:
		switch numType(x.base().ty) {
		case tyInt, tyReal:
			// TEXT column against numeric expression: the TEXT affinity converts it.
			e.emitText(x)
			return
		}
	}
	if own == affNone && other != affNone && other != affBlob {
		switch v := x.(type) {
		case *paramExpr:
			hint := hintNone
			if other == affText {
				hint = hintText
			} else if isNumericAff(other) {
				hint = hintNumeric
			}
			e.param(v.idx, hint)
			return
		case *litExpr:
			if other == affText && (v.kind == litInt || v.kind == litFloat) {
				e.w(pgQuote(v.val))
				return
			}
			if isNumericAff(other) && v.kind == litString {
				if n, ok := sqliteNumeric(v.val); ok {
					e.w(n)
				} else {
					e.w("'Infinity'::double precision")
				}
				return
			}
		}
	}
	e.emitExpr(x, ctxValue)
}

func (e *emitter) emitExpr(x expr, ctx exprCtx) {
	if x == nil {
		e.w("NULL")
		return
	}
	isBool := x.base().ty == tyBool
	if ctx == ctxBool && !isBool {
		if lit, ok := x.(*litExpr); ok {
			switch lit.kind {
			case litTrue:
				e.w("TRUE")
				return
			case litFalse:
				e.w("FALSE")
				return
			case litNull:
				e.w("NULL")
				return
			case litInt:
				if v, err := strconv.ParseInt(lit.val, 0, 64); err == nil {
					if v != 0 {
						e.w("TRUE")
					} else {
						e.w("FALSE")
					}
					return
				}
			}
		}
		e.w("(")
		e.emitValue(x)
		e.w(" <> 0)")
		return
	}
	if ctx == ctxValue && isBool {
		e.w("CAST(")
		e.emitBool(x)
		e.w(" AS INTEGER)")
		return
	}
	if isBool {
		e.emitBool(x)
	} else {
		e.emitValue(x)
	}
}

// emitBool generates a boolean expression (comparison, AND, OR…).
func (e *emitter) emitBool(x expr) {
	switch v := x.(type) {
	case *binaryExpr:
		switch v.op {
		case "AND", "OR":
			e.w("(")
			e.emitExpr(v.l, ctxBool)
			e.w(" " + v.op + " ")
			e.emitExpr(v.r, ctxBool)
			e.w(")")
		case "IS", "ISNOT":
			e.w("(")
			e.emitCompared(v.l, affOf(v.r))
			if v.op == "IS" {
				e.w(" IS NOT DISTINCT FROM ")
			} else {
				e.w(" IS DISTINCT FROM ")
			}
			e.emitCompared(v.r, affOf(v.l))
			e.w(")")
		default:
			op := v.op
			switch op {
			case "==":
				op = "="
			case "!=":
				op = "<>"
			}
			e.w("(")
			e.emitCompared(v.l, affOf(v.r))
			e.w(" " + op + " ")
			e.emitCompared(v.r, affOf(v.l))
			e.w(")")
		}
	case *unaryExpr:
		e.w("(NOT ")
		e.emitExpr(v.x, ctxBool)
		e.w(")")
	case *betweenExpr:
		aff := affOf(v.x)
		e.w("(")
		e.emitCompared(v.x, affNone)
		if v.not {
			e.w(" NOT")
		}
		e.w(" BETWEEN ")
		e.emitCompared(v.lo, aff)
		e.w(" AND ")
		e.emitCompared(v.hi, aff)
		e.w(")")
	case *inExpr:
		if v.sel == nil && len(v.list) == 0 {
			// SQLite accepts IN (): always false (NOT IN: always true).
			if v.not {
				e.w("TRUE")
			} else {
				e.w("FALSE")
			}
			return
		}
		aff := affOf(v.x)
		e.w("(")
		e.emitCompared(v.x, affNone)
		if v.not {
			e.w(" NOT")
		}
		e.w(" IN (")
		if v.sel != nil {
			e.emitSelect(v.sel, roleExists)
		} else {
			for i, item := range v.list {
				if i > 0 {
					e.w(", ")
				}
				e.emitCompared(item, aff)
			}
		}
		e.w("))")
	case *existsExpr:
		e.w("(")
		if v.not {
			e.w("NOT ")
		}
		e.w("EXISTS (")
		e.emitSelect(v.sel, roleExists)
		e.w("))")
	case *isNullExpr:
		e.w("(")
		e.emitExpr(v.x, ctxValue)
		if v.not {
			e.w(" IS NOT NULL)")
		} else {
			e.w(" IS NULL)")
		}
	case *likeExpr:
		if v.op != "LIKE" {
			e.fail("%s not supported", v.op)
			return
		}
		// SQLite's LIKE: ASCII case-insensitive, no escape character by default;
		// ILIKE under the "C" collation.
		e.w("(")
		e.emitExpr(v.x, ctxValue)
		e.w(` COLLATE "C"`)
		if v.not {
			e.w(" NOT")
		}
		e.w(" ILIKE ")
		e.emitExpr(v.pattern, ctxValue)
		e.w(" ESCAPE ")
		if v.escape != nil {
			e.emitExpr(v.escape, ctxValue)
		} else {
			e.w("''")
		}
		e.w(")")
	case *colExpr:
		if v.alias != nil {
			e.emitExpr(v.alias, ctxBool)
			return
		}
		e.emitValue(x)
	case *collateExpr:
		e.emitBool(v.x)
	case *caseExpr, *funcExpr, *subqueryExpr:
		e.emitValue(x)
	default:
		e.emitValue(x)
	}
}

// emitValue generates a non-boolean expression.
func (e *emitter) emitValue(x expr) {
	switch v := x.(type) {
	case *litExpr:
		e.emitLiteral(v)
	case *paramExpr:
		e.param(v.idx, hintNone)
	case *colExpr:
		e.emitCol(v)
	case *unaryExpr:
		switch v.op {
		case "-":
			e.w("(-")
			e.emitExpr(v.x, ctxValue)
			e.w(")")
		case "+":
			e.emitExpr(v.x, ctxValue)
		case "~":
			e.w("(~")
			e.emitExpr(v.x, ctxValue)
			e.w(")")
		default:
			e.emitBool(x)
		}
	case *binaryExpr:
		switch v.op {
		case "||":
			e.w("(")
			e.emitText(v.l)
			e.w(" || ")
			e.emitText(v.r)
			e.w(")")
		case "/", "%":
			e.w("(")
			e.emitExpr(v.l, ctxValue)
			e.w(" " + v.op + " ")
			if lit, ok := v.r.(*litExpr); ok && (lit.kind == litInt || lit.kind == litFloat) && strings.Trim(lit.val, "0.") != "" {
				e.emitExpr(v.r, ctxValue)
			} else {
				// SQLite: division by zero → NULL.
				e.w("NULLIF(")
				e.emitExpr(v.r, ctxValue)
				e.w(", 0)")
			}
			e.w(")")
		case "+", "-", "*", "&", "|", "<<", ">>":
			e.w("(")
			e.emitExpr(v.l, ctxValue)
			e.w(" " + v.op + " ")
			e.emitExpr(v.r, ctxValue)
			e.w(")")
		case "->", "->>":
			e.fail("operator %s not supported", v.op)
		default:
			e.emitBool(x)
		}
	case *caseExpr:
		e.emitCase(v)
	case *castExpr:
		e.emitCast(v)
	case *funcExpr:
		e.emitFunc(v)
	case *subqueryExpr:
		e.w("(")
		e.emitSelect(v.sel, roleScalar)
		e.w(")")
	case *collateExpr:
		switch strings.ToUpper(v.coll) {
		case "BINARY":
			e.w("(")
			e.emitExpr(v.x, ctxValue)
			e.w(` COLLATE "C")`)
		default:
			e.fail("COLLATE %s not supported", v.coll)
		}
	default:
		e.emitBool(x)
	}
}

// emitText generates an operand of || (SQLite converts everything to text).
func (e *emitter) emitText(x expr) {
	switch x.base().ty {
	case tyText:
		e.emitExpr(x, ctxValue)
	case tyReal:
		e.w("bf_text(")
		e.emitExpr(x, ctxValue)
		e.w(")")
	default:
		if lit, ok := x.(*litExpr); ok && lit.kind == litString {
			e.emitLiteral(lit)
			return
		}
		e.w("CAST(")
		e.emitExpr(x, ctxValue)
		e.w(" AS TEXT)")
	}
}

// emitAs generates a branch of a CASE, a COALESCE… converted to text if the result
// mixes text and numbers (PostgreSQL requires a common type).
func (e *emitter) emitAs(x expr, want sqlType) {
	if want == tyText {
		switch numType(x.base().ty) {
		case tyInt, tyReal:
			e.emitText(x)
			return
		}
	}
	e.emitExpr(x, ctxValue)
}

func (e *emitter) emitLiteral(v *litExpr) {
	switch v.kind {
	case litInt:
		e.w(v.val)
	case litFloat:
		e.w("CAST(" + v.val + " AS DOUBLE PRECISION)")
	case litString:
		e.w(pgQuote(v.val))
	case litBlob:
		e.w(pgBlob(v.val))
	case litNull:
		e.w("NULL")
	case litTrue:
		e.w("1")
	case litFalse:
		e.w("0")
	case litCurrentDate:
		e.w("bf_date('now')")
	case litCurrentTime:
		e.w("bf_time('now')")
	case litCurrentTimestamp:
		e.w("bf_datetime('now')")
	}
}

func pgBlob(b string) string {
	const hexDigits = "0123456789abcdef"
	var sb strings.Builder
	sb.WriteString(`'\x`)
	for i := 0; i < len(b); i++ {
		sb.WriteByte(hexDigits[b[i]>>4])
		sb.WriteByte(hexDigits[b[i]&15])
	}
	sb.WriteString("'::bytea")
	return sb.String()
}

func (e *emitter) emitCol(c *colExpr) {
	if c.alias != nil {
		if e.orderAlias {
			e.w(pgIdent(c.column))
			return
		}
		e.w("(")
		e.emitExpr(c.alias, ctxValue)
		e.w(")")
		return
	}
	name := c.column
	if c.rowid && c.src != nil && c.src.table != nil {
		name = c.src.table.rowidCol()
	} else if c.col != nil {
		name = c.col.name
	}
	switch {
	case c.table != "":
		if c.schema != "" {
			e.w(pgSchema(c.schema))
		}
		e.w(pgIdent(c.table) + ".")
	case e.qualify != nil && c.src == e.qualify:
		e.w(pgIdent(e.qualify.name) + ".")
	}
	e.w(pgIdent(name))
}

func (e *emitter) emitCase(v *caseExpr) {
	want := v.ty
	e.w("CASE")
	if v.operand != nil {
		e.w(" ")
		e.emitExpr(v.operand, ctxValue)
	}
	for _, w := range v.whens {
		e.w(" WHEN ")
		if v.operand != nil {
			e.emitCompared(w.cond, affOf(v.operand))
		} else {
			e.emitExpr(w.cond, ctxBool)
		}
		e.w(" THEN ")
		e.emitAs(w.then, want)
	}
	if v.els != nil {
		e.w(" ELSE ")
		e.emitAs(v.els, want)
	}
	e.w(" END")
}

func (e *emitter) emitCast(v *castExpr) {
	switch v.aff {
	case affInteger:
		if numType(v.x.base().ty) == tyInt {
			e.w("CAST(")
			e.emitExpr(v.x, ctxValue)
			e.w(" AS BIGINT)")
			return
		}
		e.w("bf_int(")
		e.emitExpr(v.x, ctxValue)
		e.w(")")
	case affText:
		e.emitText(v.x)
	case affReal:
		e.w("bf_real(")
		e.emitExpr(v.x, ctxValue)
		e.w(")")
	case affNumeric:
		e.w("bf_numeric(")
		e.emitExpr(v.x, ctxValue)
		e.w(")")
	default:
		e.w("CAST(")
		e.emitExpr(v.x, ctxValue)
		e.w(" AS BYTEA)")
	}
}

func (e *emitter) emitArgs(args []expr, want sqlType) {
	for i, a := range args {
		if i > 0 {
			e.w(", ")
		}
		e.emitAs(a, want)
	}
}

func (e *emitter) emitFunc(f *funcExpr) {
	call := func(name string, want sqlType) {
		e.w(name + "(")
		e.emitArgs(f.args, want)
		e.w(")")
	}
	n := len(f.args)
	switch f.name {
	case "count":
		e.w("count(")
		if f.star {
			e.w("*")
		} else {
			if f.distinct {
				e.w("DISTINCT ")
			}
			e.emitArgs(f.args, tyUnknown)
		}
		e.w(")")
	case "sum", "avg":
		e.w(f.name + "(")
		if f.distinct {
			e.w("DISTINCT ")
		}
		e.emitArgs(f.args, tyUnknown)
		e.w(")")
	case "total":
		e.w("COALESCE(CAST(sum(")
		if f.distinct {
			e.w("DISTINCT ")
		}
		e.emitArgs(f.args, tyUnknown)
		e.w(") AS DOUBLE PRECISION), 0)")
	case "max", "min":
		if n == 1 {
			e.w(f.name + "(")
			if f.distinct {
				e.w("DISTINCT ")
			}
			e.emitArgs(f.args, tyUnknown)
			e.w(")")
			return
		}
		// Scalar MAX/MIN: NULL as soon as an argument is NULL (GREATEST would ignore it).
		call("bf_"+f.name, f.ty)
	case "coalesce", "ifnull":
		call("COALESCE", f.ty)
	case "nullif":
		call("NULLIF", f.ty)
	case "iif":
		if n != 3 {
			e.fail("iif: 3 arguments expected")
			return
		}
		e.w("CASE WHEN ")
		e.emitExpr(f.args[0], ctxBool)
		e.w(" THEN ")
		e.emitAs(f.args[1], f.ty)
		e.w(" ELSE ")
		e.emitAs(f.args[2], f.ty)
		e.w(" END")
	case "abs":
		call("abs", tyUnknown)
	case "random":
		e.w("bf_random()")
	case "lower", "upper":
		e.w(f.name + "(")
		if n == 1 {
			e.emitText(f.args[0])
		}
		e.w(` COLLATE "C")`)
	case "length":
		if n != 1 {
			e.fail("length: 1 argument expected")
			return
		}
		switch f.args[0].base().ty {
		case tyBlob:
			call("octet_length", tyUnknown)
		default:
			e.w("length(")
			e.emitText(f.args[0])
			e.w(")")
		}
	case "instr":
		if n != 2 {
			e.fail("instr: 2 arguments expected")
			return
		}
		e.w("strpos(")
		e.emitText(f.args[0])
		e.w(", ")
		e.emitText(f.args[1])
		e.w(")")
	case "date", "time", "datetime", "julianday", "unixepoch":
		e.w("bf_" + f.name + "(")
		for i, a := range f.args {
			if i > 0 {
				e.w(", ")
			}
			e.emitText(a)
		}
		e.w(")")
	case "strftime":
		e.w("bf_strftime(")
		for i, a := range f.args {
			if i > 0 {
				e.w(", ")
			}
			e.emitText(a)
		}
		e.w(")")
	case "substr", "substring":
		// Same meaning as SQLite for a positive start (the server uses no other).
		e.w("substr(")
		for i, a := range f.args {
			if i > 0 {
				e.w(", ")
			}
			if i == 0 {
				e.emitText(a)
			} else {
				e.emitExpr(a, ctxValue)
			}
		}
		e.w(")")
	case "group_concat":
		// Order of the values: that of the rows received, as in SQLite.
		e.w("string_agg(")
		if f.distinct {
			e.w("DISTINCT ")
		}
		if n >= 1 {
			e.emitText(f.args[0])
		}
		e.w(", ")
		if n >= 2 {
			e.emitText(f.args[1])
		} else {
			e.w("','")
		}
		e.w(")")
	case "replace", "trim", "ltrim", "rtrim":
		e.w(f.name + "(")
		for i, a := range f.args {
			if i > 0 {
				e.w(", ")
			}
			e.emitText(a)
		}
		e.w(")")
	default:
		e.fail("function %s not supported", f.name)
	}
}

// ---- SELECT ----

func (e *emitter) emitWith(w *withClause) {
	if w == nil {
		return
	}
	e.w("WITH ")
	if w.recursive {
		e.w("RECURSIVE ")
	}
	for i, c := range w.ctes {
		if i > 0 {
			e.w(", ")
		}
		e.w(pgIdent(c.name))
		if len(c.cols) > 0 {
			e.w(" (")
			for j, col := range c.cols {
				if j > 0 {
					e.w(", ")
				}
				e.w(pgIdent(col))
			}
			e.w(")")
		}
		e.w(" AS (")
		e.emitSelect(c.sel, roleDerived)
		e.w(")")
	}
	e.w(" ")
}

// emitSelect generates a complete SELECT request according to its role.
func (e *emitter) emitSelect(s *selectStmt, role selRole) {
	e.emitWith(s.with)
	plan := e.order.plan(s, role)
	if len(s.cores) == 1 {
		c := s.cores[0]
		if plan.distinctWrap != nil {
			e.emitDistinctWrap(s, c, plan)
		} else {
			e.emitCore(c)
			e.emitOrderBy(s, plan.keys)
		}
	} else {
		// PostgreSQL requires one type per column of the compound: mixed text and numbers
		// become text (SQLite returns each value with its type, the same text).
		saved := e.colWant
		e.colWant = compoundTypes(s)
		for i, c := range s.cores {
			if i > 0 {
				e.w(" " + s.ops[i-1] + " ")
			}
			if keys := plan.armKeys[c]; len(keys) > 0 {
				e.w("(")
				e.emitCore(c)
				e.writeOrderKeys(keys)
				e.w(")")
			} else {
				e.emitCore(c)
			}
		}
		e.colWant = saved
		e.emitOrderBy(s, plan.keys)
	}
	e.emitLimit(s, role)
}

// emitOrderBy generates the user's terms, then the tie-breaking keys.
func (e *emitter) emitOrderBy(s *selectStmt, keys []orderKey) {
	if len(s.orderBy) == 0 && len(keys) == 0 {
		return
	}
	e.w(" ORDER BY ")
	seen := map[string]bool{}
	for i, t := range s.orderBy {
		if i > 0 {
			e.w(", ")
		}
		seen[partsText(e.textOf(func() { e.emitExpr(t.x, ctxValue) }))] = true
		if c, ok := t.x.(*colExpr); ok && c.src != nil && c.alias == nil {
			name := c.column
			if c.col != nil {
				name = c.col.name
			} else if c.rowid && c.src.table != nil {
				name = c.src.table.rowidCol()
			}
			seen[pgIdent(c.src.name)+"."+pgIdent(name)] = true
		}
		e.emitOrderTerm(s, t)
	}
	// A key already sorted by the user no longer breaks any tie.
	var rest []orderKey
	for _, k := range keys {
		if !seen[partsText(k.expr)] {
			rest = append(rest, k)
		}
	}
	if len(s.orderBy) > 0 && len(rest) > 0 {
		e.w(", ")
	}
	e.writeKeys(rest)
}

func (e *emitter) writeOrderKeys(keys []orderKey) {
	if len(keys) == 0 {
		return
	}
	e.w(" ORDER BY ")
	e.writeKeys(keys)
}

func (e *emitter) writeKeys(keys []orderKey) {
	for i, k := range keys {
		if i > 0 {
			e.w(", ")
		}
		e.writeParts(k.expr)
		if k.desc {
			e.w(" DESC NULLS LAST")
		} else {
			e.w(" NULLS FIRST")
		}
	}
}

func (e *emitter) emitOrderTerm(s *selectStmt, t orderTerm) {
	// A bare integer designates a produced column, as in PostgreSQL.
	if lit, ok := t.x.(*litExpr); ok && lit.kind == litInt {
		e.w(lit.val)
	} else if c, ok := t.x.(*colExpr); ok && c.alias != nil {
		e.w(pgIdent(c.column))
	} else if c, ok := t.x.(*colExpr); ok && len(s.cores) > 1 && c.table == "" {
		e.w(pgIdent(c.column))
	} else {
		e.emitExpr(t.x, ctxValue)
	}
	desc := t.desc
	if desc {
		e.w(" DESC")
	}
	switch {
	case t.nulls == "FIRST":
		e.w(" NULLS FIRST")
	case t.nulls == "LAST":
		e.w(" NULLS LAST")
	case desc:
		e.w(" NULLS LAST")
	default:
		e.w(" NULLS FIRST")
	}
}

func (e *emitter) emitLimit(s *selectStmt, role selRole) {
	if s.limit == nil {
		if role == roleScalar && !s.isAggregateOnly() {
			// SQLite reads only the first row of a scalar subquery.
			e.w(" LIMIT 1")
		}
		return
	}
	if v, ok := intLiteral(s.limit); ok {
		if v >= 0 {
			e.w(" LIMIT " + strconv.FormatInt(v, 10))
		}
	} else {
		// SQLite: a negative limit is no limit.
		e.w(" LIMIT CAST(CASE WHEN ")
		e.emitExpr(s.limit, ctxValue)
		e.w(" < 0 THEN NULL ELSE ")
		e.emitExpr(s.limit, ctxValue)
		e.w(" END AS BIGINT)")
	}
	if s.offset != nil {
		if v, ok := intLiteral(s.offset); ok {
			if v > 0 {
				e.w(" OFFSET " + strconv.FormatInt(v, 10))
			}
		} else {
			e.w(" OFFSET CAST(GREATEST(")
			e.emitExpr(s.offset, ctxValue)
			e.w(", 0) AS BIGINT)")
		}
	}
}

// isAggregateOnly reports a single aggregated core without GROUP BY (a single row).
func (s *selectStmt) isAggregateOnly() bool {
	if len(s.cores) != 1 {
		return false
	}
	c := s.cores[0]
	if len(c.groupBy) > 0 || c.values != nil {
		return false
	}
	for _, rc := range c.cols {
		if rc.x != nil && hasAggregate(rc.x) {
			return true
		}
	}
	return false
}

func intLiteral(x expr) (int64, bool) {
	switch v := x.(type) {
	case *litExpr:
		if v.kind == litInt {
			n, err := strconv.ParseInt(v.val, 0, 64)
			return n, err == nil
		}
	case *unaryExpr:
		if v.op == "-" {
			if n, ok := intLiteral(v.x); ok {
				return -n, true
			}
		}
	}
	return 0, false
}

// emitCore generates a SELECT (or VALUES) core.
func (e *emitter) emitCore(c *selectCore) {
	if c.values != nil {
		e.w("VALUES ")
		for i, row := range c.values {
			if i > 0 {
				e.w(", ")
			}
			e.w("(")
			for j, x := range row {
				if j > 0 {
					e.w(", ")
				}
				e.emitExpr(x, ctxValue)
			}
			e.w(")")
		}
		return
	}
	e.w("SELECT ")
	if c.distinct {
		e.w("DISTINCT ")
	}
	e.emitResultCols(c.cols, c.sc.sources)
	e.emitFrom(c.from)
	if c.where != nil {
		e.w(" WHERE ")
		e.emitExpr(c.where, ctxBool)
	}
	if len(c.groupBy) > 0 {
		e.w(" GROUP BY ")
		for i, g := range c.groupBy {
			if i > 0 {
				e.w(", ")
			}
			e.emitExpr(g, ctxValue)
		}
	}
	if c.having != nil {
		e.w(" HAVING ")
		e.emitExpr(c.having, ctxBool)
	}
}

// compoundTypes returns the common type of each column of a compound.
func compoundTypes(s *selectStmt) []sqlType {
	n := len(s.cores[0].outCols)
	out := make([]sqlType, n)
	for i := 0; i < n; i++ {
		var types []sqlType
		for _, c := range s.cores {
			if i < len(c.outCols) {
				types = append(types, c.outCols[i].ty)
			}
		}
		out[i] = unifyTypes(types)
	}
	return out
}

// emitResultCols generates the column list, "*" expanded from the catalog.
func (e *emitter) emitResultCols(cols []resultCol, sources []*source) {
	want := e.colWant
	e.colWant = nil
	pos := 0
	first := true
	sep := func() {
		if !first {
			e.w(", ")
		}
		first = false
		pos++
	}
	for _, rc := range cols {
		if rc.star {
			for _, src := range sources {
				if rc.table != "" && !strings.EqualFold(rc.table, src.name) {
					continue
				}
				e.emitStar(src, sep)
			}
			continue
		}
		sep()
		if pos-1 < len(want) {
			e.emitAs(rc.x, want[pos-1])
		} else {
			e.emitExpr(rc.x, ctxValue)
		}
		if rc.hasAlias {
			e.w(" AS " + pgIdent(rc.alias))
		}
	}
}

func (e *emitter) emitStar(src *source, sep func()) {
	for _, col := range e.starColumns(src) {
		sep()
		e.w(col)
	}
}

// starColumns returns "src.*" expanded (columns of the catalog or of the derived
// table, without the hidden rowid); a table unknown to the catalog stays "src.*".
func (e *emitter) starColumns(src *source) []string {
	ref := pgIdent(src.name)
	var out []string
	switch {
	case src.table != nil:
		for _, c := range src.table.cols {
			out = append(out, ref+"."+pgIdent(c.name))
		}
	case src.sel != nil:
		for _, c := range src.cols {
			out = append(out, ref+"."+pgIdent(c.name))
		}
	default:
		out = append(out, ref+".*")
	}
	return out
}

func (e *emitter) emitFrom(items []*fromItem) {
	if len(items) == 0 {
		return
	}
	e.w(" FROM ")
	for i, it := range items {
		if i > 0 {
			switch op := it.joinOp; {
			case op == ",":
				e.w(", ")
			case strings.Contains(op, "NATURAL"):
				e.fail("NATURAL JOIN not supported")
			case strings.HasPrefix(op, "LEFT"):
				e.w(" LEFT JOIN ")
			case strings.HasPrefix(op, "RIGHT"):
				e.w(" RIGHT JOIN ")
			case strings.HasPrefix(op, "FULL"):
				e.w(" FULL JOIN ")
			default:
				// JOIN, INNER JOIN, CROSS JOIN: with no constraint, a Cartesian product
				// (SQLite also accepts CROSS JOIN … ON).
				if it.on == nil && len(it.using) == 0 {
					e.w(" CROSS JOIN ")
				} else {
					e.w(" JOIN ")
				}
			}
		}
		e.emitFromItem(it)
		if it.on != nil {
			e.w(" ON ")
			e.emitExpr(it.on, ctxBool)
		} else if len(it.using) > 0 {
			e.w(" USING (")
			for j, u := range it.using {
				if j > 0 {
					e.w(", ")
				}
				e.w(pgIdent(u))
			}
			e.w(")")
		}
	}
}

func (e *emitter) emitFromItem(it *fromItem) {
	if it.sel != nil {
		e.w("(")
		e.emitSelect(it.sel, roleDerived)
		e.w(") AS " + pgIdent(it.alias))
		return
	}
	e.w(pgSchema(it.schema) + pgIdent(it.table))
	if it.alias != "" {
		e.w(" AS " + pgIdent(it.alias))
	}
}

// emitDistinctWrap generates a SELECT DISTINCT whose rows SQLite returns in the order
// of their first encounter: DISTINCT ON keeps the first of each group, the enclosing
// request puts them back in that order.
func (e *emitter) emitDistinctWrap(s *selectStmt, c *selectCore, plan selectPlan) {
	n := len(c.outCols)
	e.w("SELECT ")
	for i := 0; i < n; i++ {
		if i > 0 {
			e.w(", ")
		}
		e.w("bf_d.bf_c" + strconv.Itoa(i+1))
	}
	e.w(" FROM (SELECT DISTINCT ON (")
	for i := 0; i < n; i++ {
		if i > 0 {
			e.w(", ")
		}
		e.w(strconv.Itoa(i + 1))
	}
	e.w(") ")
	// The produced columns (positional aliases bf_c1…), then the natural-order keys.
	var colTexts [][]tplPart
	for _, rc := range c.cols {
		if rc.star {
			for _, src := range c.sc.sources {
				if rc.table != "" && !strings.EqualFold(rc.table, src.name) {
					continue
				}
				for _, col := range e.starColumns(src) {
					colTexts = append(colTexts, []tplPart{{text: col, param: -1}})
				}
			}
			continue
		}
		x := rc.x
		colTexts = append(colTexts, e.textOf(func() { e.emitExpr(x, ctxValue) }))
	}
	for i, ct := range colTexts {
		if i > 0 {
			e.w(", ")
		}
		e.writeParts(ct)
		e.w(" AS bf_c" + strconv.Itoa(i+1))
	}
	for i, k := range plan.distinctWrap {
		e.w(", ")
		e.writeParts(k.expr)
		e.w(" AS bf_k" + strconv.Itoa(i+1))
	}
	e.emitFrom(c.from)
	if c.where != nil {
		e.w(" WHERE ")
		e.emitExpr(c.where, ctxBool)
	}
	if len(c.groupBy) > 0 {
		e.w(" GROUP BY ")
		for i, g := range c.groupBy {
			if i > 0 {
				e.w(", ")
			}
			e.emitExpr(g, ctxValue)
		}
	}
	if c.having != nil {
		e.w(" HAVING ")
		e.emitExpr(c.having, ctxBool)
	}
	e.w(" ORDER BY ")
	for i := 0; i < n; i++ {
		if i > 0 {
			e.w(", ")
		}
		e.w(strconv.Itoa(i+1) + " NULLS FIRST")
	}
	for i, k := range plan.distinctWrap {
		e.w(", bf_k" + strconv.Itoa(i+1))
		if k.desc {
			e.w(" DESC NULLS LAST")
		} else {
			e.w(" NULLS FIRST")
		}
	}
	e.w(") AS bf_d")
	// Final order: the user's terms (on the produced columns), then first
	// encounter.
	e.w(" ORDER BY ")
	first := true
	for _, t := range s.orderBy {
		pos := outputPosition(c, t.x)
		if pos == 0 {
			e.fail("ORDER BY of a SELECT DISTINCT outside the returned columns")
			return
		}
		if !first {
			e.w(", ")
		}
		first = false
		e.w("bf_d.bf_c" + strconv.Itoa(pos))
		if t.desc {
			e.w(" DESC NULLS LAST")
		} else {
			e.w(" NULLS FIRST")
		}
	}
	for i, k := range plan.distinctWrap {
		if !first {
			e.w(", ")
		}
		first = false
		e.w("bf_d.bf_k" + strconv.Itoa(i+1))
		if k.desc {
			e.w(" DESC NULLS LAST")
		} else {
			e.w(" NULLS FIRST")
		}
	}
}

// outputPosition returns the rank (1…) of the produced column an ORDER BY term designates.
func outputPosition(c *selectCore, x expr) int {
	if v, ok := intLiteral(x); ok {
		return int(v)
	}
	if col, ok := x.(*colExpr); ok {
		for i, oc := range c.outCols {
			if strings.EqualFold(oc.name, col.column) {
				return i + 1
			}
		}
	}
	return 0
}

// ---- INSERT, UPDATE, DELETE ----

func (e *emitter) emitTableName(schema, table string) {
	e.w(pgSchema(schema) + pgIdent(table))
}

// emitReturning generates the user's RETURNING, then the hidden columns.
func (e *emitter) emitReturning(cols []resultCol, target *source, hidden []string) {
	if len(cols) == 0 && len(hidden) == 0 {
		return
	}
	e.w(" RETURNING ")
	first := true
	sep := func() {
		if !first {
			e.w(", ")
		}
		first = false
	}
	for _, rc := range cols {
		if rc.star {
			if target != nil && target.table != nil {
				for _, c := range target.table.cols {
					sep()
					e.w(pgIdent(c.name))
				}
			} else {
				sep()
				e.w("*")
			}
			continue
		}
		sep()
		e.emitExpr(rc.x, ctxValue)
		if rc.hasAlias {
			e.w(" AS " + pgIdent(rc.alias))
		}
	}
	for _, h := range hidden {
		sep()
		e.w(h)
	}
}

func (e *emitter) emitInsert(s *insertStmt, tpl *pgTemplate) {
	e.emitWith(s.with)
	e.w("INSERT INTO ")
	e.emitTableName(s.schema, s.table)
	if s.alias != "" {
		e.w(" AS " + pgIdent(s.alias))
	}
	cols := s.cols
	if len(cols) == 0 && !s.defaultValues && s.tab != nil {
		for _, c := range s.tab.cols {
			cols = append(cols, c.name)
		}
	}
	if len(cols) > 0 {
		e.w(" (")
		for i, c := range cols {
			if i > 0 {
				e.w(", ")
			}
			e.w(pgIdent(c))
		}
		e.w(")")
	}
	switch {
	case s.defaultValues:
		e.w(" DEFAULT VALUES")
	case s.sel != nil:
		e.w(" ")
		e.emitSelect(s.sel, roleInsert)
	default:
		e.w(" VALUES ")
		for i, row := range s.values {
			if i > 0 {
				e.w(", ")
			}
			e.w("(")
			for j, x := range row {
				if j > 0 {
					e.w(", ")
				}
				e.emitExpr(x, ctxValue)
			}
			e.w(")")
		}
	}
	target := s.sc.sources[0]
	if len(s.upserts) > 1 {
		e.fail("multiple ON CONFLICT clauses not supported")
		return
	}
	upsertUpdate := false
	switch {
	case len(s.upserts) == 1:
		u := s.upserts[0]
		e.w(" ON CONFLICT")
		if len(u.target) > 0 {
			e.w(" (")
			for i, t := range u.target {
				if i > 0 {
					e.w(", ")
				}
				e.emitExpr(t.x, ctxValue)
			}
			e.w(")")
			if u.targetWhere != nil {
				e.w(" WHERE ")
				e.emitExpr(u.targetWhere, ctxBool)
			}
		}
		if u.doNothing {
			e.w(" DO NOTHING")
		} else {
			upsertUpdate = true
			e.w(" DO UPDATE SET ")
			e.qualify = target
			for i, set := range u.sets {
				if i > 0 {
					e.w(", ")
				}
				if len(set.cols) != 1 {
					e.fail("SET (a, b) = … not supported")
					return
				}
				e.w(pgIdent(set.cols[0]) + " = ")
				e.emitExpr(set.x, ctxValue)
			}
			if u.where != nil {
				e.w(" WHERE ")
				e.emitExpr(u.where, ctxBool)
			}
			e.qualify = nil
		}
	case s.or == "IGNORE":
		e.w(" ON CONFLICT DO NOTHING")
	case s.or == "REPLACE":
		e.emitReplace(s, cols)
	}
	// last_insert_rowid(): the rowid of the inserted rows, as hidden columns.
	var hidden []string
	if s.tab != nil {
		hidden = append(hidden, pgIdent(s.tab.rowidCol()))
		tpl.rowidHidden = true
		if upsertUpdate {
			hidden = append(hidden, "CAST((xmax = 0) AS INTEGER)")
			tpl.xmaxHidden = true
		}
	}
	e.emitReturning(s.returning, target, hidden)
	tpl.hidden = len(hidden)
}

// emitReplace generates INSERT OR REPLACE. SQLite deletes the conflicting row then
// inserts: absent columns get their default back and the row gets a new rowid.
func (e *emitter) emitReplace(s *insertStmt, cols []string) {
	t := s.tab
	if t == nil {
		e.fail("INSERT OR REPLACE on an unknown table: %s", s.table)
		return
	}
	target := t.pkCols
	if len(target) == 0 {
		for _, ix := range t.indexes {
			if ix.unique && !ix.partial {
				target = ix.cols
				break
			}
		}
	}
	if len(target) == 0 {
		// Without a uniqueness constraint, REPLACE is an INSERT.
		return
	}
	e.w(" ON CONFLICT (")
	for i, c := range target {
		if i > 0 {
			e.w(", ")
		}
		e.w(pgIdent(c))
	}
	e.w(") DO UPDATE SET ")
	given := map[string]bool{}
	for _, c := range cols {
		given[strings.ToLower(c)] = true
	}
	first := true
	for _, c := range t.cols {
		low := strings.ToLower(c.name)
		if !first {
			e.w(", ")
		}
		first = false
		if given[low] || low == t.ipk {
			// The rowid of the proposed row: the one SQLite gives the reinserted row.
			e.w(pgIdent(c.name) + " = EXCLUDED." + pgIdent(c.name))
		} else {
			e.w(pgIdent(c.name) + " = DEFAULT")
		}
	}
	if t.ipk == "" {
		e.w(", " + pgRowidColumn + " = EXCLUDED." + pgRowidColumn)
	}
}

func (e *emitter) emitUpdate(s *updateStmt) {
	switch s.or {
	case "", "ABORT", "FAIL", "ROLLBACK":
	default:
		e.fail("UPDATE OR %s not supported", s.or)
		return
	}
	e.emitWith(s.with)
	e.w("UPDATE ")
	e.emitTableName(s.schema, s.table)
	if s.alias != "" {
		e.w(" AS " + pgIdent(s.alias))
	}
	e.w(" SET ")
	for i, set := range s.sets {
		if i > 0 {
			e.w(", ")
		}
		if len(set.cols) != 1 {
			e.fail("SET (a, b) = … not supported")
			return
		}
		e.w(pgIdent(set.cols[0]) + " = ")
		e.emitExpr(set.x, ctxValue)
	}
	e.emitFrom(s.from)
	if s.where != nil {
		e.w(" WHERE ")
		e.emitExpr(s.where, ctxBool)
	}
	e.emitReturning(s.returning, s.sc.sources[0], nil)
}

func (e *emitter) emitDelete(s *deleteStmt) {
	e.emitWith(s.with)
	e.w("DELETE FROM ")
	e.emitTableName(s.schema, s.table)
	if s.alias != "" {
		e.w(" AS " + pgIdent(s.alias))
	}
	if s.where != nil {
		e.w(" WHERE ")
		e.emitExpr(s.where, ctxBool)
	}
	e.emitReturning(s.returning, s.sc.sources[0], nil)
}

// ---- DDL ----

// pgColumnType returns the PostgreSQL type of a SQLite column, from its affinity.
func pgColumnType(declType string) string {
	switch columnAffinity(declType) {
	case affInteger:
		return "BIGINT"
	case affText:
		return `TEXT COLLATE "C"`
	case affReal:
		return "DOUBLE PRECISION"
	case affNumeric:
		return "NUMERIC"
	}
	return "BYTEA"
}

// isIPK reports whether the column is the rowid alias (INTEGER PRIMARY KEY, sole key).
func createTableIPK(s *createTableStmt) string {
	var pk []string
	for _, c := range s.cols {
		if c.pk {
			pk = append(pk, c.name)
		}
	}
	for _, tc := range s.cons {
		if tc.kind == "PRIMARY KEY" {
			for _, t := range tc.cols {
				if col, ok := t.x.(*colExpr); ok {
					pk = append(pk, col.column)
				}
			}
		}
	}
	if len(pk) != 1 {
		return ""
	}
	for _, c := range s.cols {
		if strings.EqualFold(c.name, pk[0]) && strings.EqualFold(strings.TrimSpace(c.typ), "INTEGER") {
			return strings.ToLower(c.name)
		}
	}
	return ""
}

func (e *emitter) emitColDef(c *colDef, ipk bool) {
	e.w(pgIdent(c.name) + " ")
	if ipk {
		// The rowid: given by the bf_rowid trigger (see emitCreateTable).
		e.w("BIGINT")
	} else {
		e.w(pgColumnType(c.typ))
	}
	for _, cc := range c.cons {
		switch cc.kind {
		case "PRIMARY KEY":
			e.w(" PRIMARY KEY")
		case "NOT NULL":
			e.w(" NOT NULL")
		case "UNIQUE":
			e.w(" UNIQUE")
		case "CHECK":
			e.w(" CHECK (")
			e.emitExpr(cc.x, ctxBool)
			e.w(")")
		case "DEFAULT":
			e.w(" DEFAULT ")
			e.emitDefault(cc.x)
		case "COLLATE":
			if !strings.EqualFold(cc.coll, "BINARY") {
				e.fail("COLLATE %s not supported", cc.coll)
			}
		case "REFERENCES":
			// Foreign keys: SQLite does not enforce them (foreign_keys disabled).
		}
	}
}

// emitDefault generates a DEFAULT (constant, or expression in parentheses).
func (e *emitter) emitDefault(x expr) {
	if lit, ok := x.(*litExpr); ok {
		e.emitLiteral(lit)
		return
	}
	if u, ok := x.(*unaryExpr); ok && (u.op == "-" || u.op == "+") {
		if lit, ok := u.x.(*litExpr); ok && (lit.kind == litInt || lit.kind == litFloat) {
			e.w(u.op)
			e.emitLiteral(lit)
			return
		}
	}
	e.w("(")
	e.emitExpr(x, ctxValue)
	e.w(")")
}

func (e *emitter) emitCreateTable(s *createTableStmt) {
	if s.withoutRowid {
		e.fail("WITHOUT ROWID not supported")
		return
	}
	if s.asSelect != nil {
		e.fail("CREATE TABLE … AS SELECT not supported")
		return
	}
	e.w("CREATE ")
	if s.temp || strings.EqualFold(s.schema, "temp") {
		e.w("TEMPORARY ")
	}
	e.w("TABLE ")
	if s.ifNotExists {
		e.w("IF NOT EXISTS ")
	}
	e.w(pgIdent(s.name) + " (")
	ipk := createTableIPK(s)
	for i, c := range s.cols {
		if i > 0 {
			e.w(", ")
		}
		e.emitColDef(c, strings.EqualFold(c.name, ipk))
	}
	if ipk == "" {
		// The hidden rowid: only its order matters (new rows come after).
		e.w(", " + pgRowidColumn + " BIGINT GENERATED BY DEFAULT AS IDENTITY")
	}
	for _, tc := range s.cons {
		switch tc.kind {
		case "PRIMARY KEY", "UNIQUE":
			e.w(", " + tc.kind + " (")
			for i, t := range tc.cols {
				if i > 0 {
					e.w(", ")
				}
				e.emitExpr(t.x, ctxValue)
			}
			e.w(")")
		case "CHECK":
			e.w(", CHECK (")
			e.emitExpr(tc.x, ctxBool)
			e.w(")")
		}
	}
	e.w(")")
	if ipk != "" {
		e.emitRowidTrigger(s, ipk)
	}
}

// emitRowidTrigger: the INTEGER PRIMARY KEY column gets its id as in SQLite,
// through a BEFORE INSERT trigger: the largest rowid + 1; with AUTOINCREMENT, at
// least sqlite_sequence + 1, and sqlite_sequence follows every proposed rowid (even
// of a row ignored or merged by an upsert, as in SQLite). A table, not a sequence:
// a rolled-back transaction gives its ids back, as in SQLite. An explicit id is
// kept.
func (e *emitter) emitRowidTrigger(s *createTableStmt, ipk string) {
	autoinc := false
	for _, c := range s.cols {
		if strings.EqualFold(c.name, ipk) && c.autoinc {
			autoinc = true
		}
	}
	e.w("; " + rowidTriggerSQL(s.schema, s.name, ipk, autoinc))
}

// rowidFunction returns the name of the function behind the bf_rowid trigger of table.
func rowidFunction(table string) string {
	return "bf_rowid_" + asciiLower(table)
}

// rowidTriggerSQL returns the statements, separated by "; ", that give table (in schema) the
// bf_rowid trigger of emitRowidTrigger on its INTEGER PRIMARY KEY column ipk. The function's
// body names the table and the column: a rename of either writes it again (emitAlter).
func rowidTriggerSQL(schema, table, ipk string, autoinc bool) string {
	var b strings.Builder
	tab, col, name := pgIdent(table), pgIdent(ipk), pgQuote(table)
	fn := pgIdent(rowidFunction(table))
	if autoinc {
		b.WriteString("CREATE TABLE IF NOT EXISTS sqlite_sequence (name TEXT COLLATE \"C\", seq BIGINT, " +
			pgRowidColumn + " BIGINT GENERATED BY DEFAULT AS IDENTITY); ")
	}
	b.WriteString("CREATE OR REPLACE FUNCTION " + fn + "() RETURNS trigger LANGUAGE plpgsql AS $bf$ BEGIN ")
	if autoinc {
		b.WriteString("IF NEW." + col + " IS NULL THEN NEW." + col + " := GREATEST(COALESCE((SELECT max(seq) FROM sqlite_sequence" +
			" WHERE name = " + name + "), 0), COALESCE((SELECT max(" + col + ") FROM " + tab + "), 0)) + 1; END IF; " +
			"UPDATE sqlite_sequence SET seq = NEW." + col + " WHERE name = " + name + " AND seq < NEW." + col + "; " +
			"IF NOT FOUND AND NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name = " + name + ") THEN " +
			"INSERT INTO sqlite_sequence (name, seq) VALUES (" + name + ", NEW." + col + "); END IF; ")
	} else {
		b.WriteString("IF NEW." + col + " IS NULL THEN NEW." + col + " := COALESCE((SELECT max(" + col + ") FROM " + tab +
			"), 0) + 1; END IF; ")
	}
	b.WriteString("RETURN NEW; END $bf$; CREATE OR REPLACE TRIGGER bf_rowid BEFORE INSERT ON " + pgSchema(schema) + tab +
		" FOR EACH ROW EXECUTE FUNCTION " + fn + "()")
	return b.String()
}

// renamedRowidTrigger returns the statements that follow the rename of table into newTable
// (newTable: table for a column rename) or of its column col into newCol (col: "" for a
// table rename): the bf_rowid trigger written again for the new names, its former function
// dropped and, with AUTOINCREMENT, the table's sqlite_sequence row renamed as SQLite does. ""
// when the rename does not touch the trigger. The catalog holds the final schema of the
// migrations (the reference database runs them all at open): the table is looked up under
// either name.
func (e *emitter) renamedRowidTrigger(schema, table, newTable, col, newCol string) string {
	tab := e.cat.table(table)
	if tab == nil {
		tab = e.cat.table(newTable)
	}
	if tab == nil || tab.ipk == "" {
		return ""
	}
	ipk := tab.ipk
	if col != "" {
		if !strings.EqualFold(col, ipk) && !strings.EqualFold(newCol, ipk) {
			return ""
		}
		ipk = newCol
	}
	out := "; " + rowidTriggerSQL(schema, newTable, ipk, tab.autoinc)
	if rowidFunction(table) != rowidFunction(newTable) {
		out += "; DROP FUNCTION IF EXISTS " + pgIdent(rowidFunction(table)) + "()"
	}
	if tab.autoinc && !strings.EqualFold(table, newTable) {
		out += "; UPDATE sqlite_sequence SET name = " + pgQuote(newTable) + " WHERE name = " + pgQuote(table)
	}
	return out
}

func (e *emitter) emitCreateIndex(s *createIndexStmt) {
	e.w("CREATE ")
	if s.unique {
		e.w("UNIQUE ")
	}
	e.w("INDEX ")
	if s.ifNotExists {
		e.w("IF NOT EXISTS ")
	}
	// The index goes into its table's schema (temp.x: the temporary table).
	e.w(pgIdent(s.name) + " ON " + pgIdent(s.table) + " (")
	for i, t := range s.cols {
		if i > 0 {
			e.w(", ")
		}
		e.emitExpr(t.x, ctxValue)
		if t.desc {
			e.w(" DESC")
		}
	}
	e.w(")")
	if s.where != nil {
		e.w(" WHERE ")
		e.emitExpr(s.where, ctxBool)
	}
}

func (e *emitter) emitAlter(s *alterTableStmt) {
	e.w("ALTER TABLE ")
	e.emitTableName(s.schema, s.table)
	switch s.action {
	case "ADD COLUMN":
		e.w(" ADD COLUMN ")
		e.emitColDef(s.col, false)
	case "DROP COLUMN":
		e.w(" DROP COLUMN " + pgIdent(s.name))
	case "RENAME COLUMN":
		e.w(" RENAME COLUMN " + pgIdent(s.name) + " TO " + pgIdent(s.newName))
		// The trigger's function names the INTEGER PRIMARY KEY column.
		e.w(e.renamedRowidTrigger(s.schema, s.table, s.table, s.name, s.newName))
	case "RENAME TO":
		e.w(" RENAME TO " + pgIdent(s.newName))
		// The trigger follows the table, but its function still reads the former name: every
		// insert without an id would fail ("relation … does not exist").
		e.w(e.renamedRowidTrigger(s.schema, s.table, s.newName, "", ""))
	}
}

func (e *emitter) emitDrop(s *dropStmt) {
	e.w("DROP " + s.kind + " ")
	if s.ifExists {
		e.w("IF EXISTS ")
	}
	e.emitTableName(s.schema, s.name)
}

// sqliteNumeric returns the conversion of a text by SQLite's NUMERIC affinity (well
// formed number, surrounding whitespace allowed). Returns the PostgreSQL literal of
// the number.
func sqliteNumeric(s string) (string, bool) {
	t := strings.TrimFunc(s, func(r rune) bool { return r < 0x80 && cIsSpace(byte(r)) })
	if t == "" {
		return "", false
	}
	if n, err := strconv.ParseInt(t, 10, 64); err == nil {
		if n < 0 {
			return "(" + strconv.FormatInt(n, 10) + ")", true
		}
		return strconv.FormatInt(n, 10), true
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		if !(isDigit(c) || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-') {
			return "", false
		}
	}
	f, err := strconv.ParseFloat(t, 64)
	if err != nil {
		return "", false
	}
	return "CAST(" + strconv.FormatFloat(f, 'g', 17, 64) + " AS DOUBLE PRECISION)", true
}
