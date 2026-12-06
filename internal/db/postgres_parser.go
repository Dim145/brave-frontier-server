package db

// Syntax analysis of the C++ SQL (SQLite dialect): recursive descent on the
// grammar of parse.y, operator precedence included. Only the part of the
// grammar the server uses is recognized; the rest is rejected with an error,
// so that a new request is never half translated.

import (
	"fmt"
	"strings"
)

type parser struct {
	src    string
	toks   []token
	i      int
	params map[string]int // distinct name -> rank (order of first appearance)
	nParam int
}

// parseError is a request the translation does not recognize.
type parseError struct{ msg string }

func (e *parseError) Error() string { return e.msg }

// parseSQL parses a request (a single one, like drogon) and returns its tree and the
// number of distinct parameters.
func parseSQL(src string) (st stmt, nParams int, err error) {
	toks, err := lexSQL(src)
	if err != nil {
		return nil, 0, &parseError{err.Error()}
	}
	p := &parser{src: src, toks: toks, params: map[string]int{}}
	defer func() {
		if r := recover(); r != nil {
			pe, ok := r.(*parseError)
			if !ok {
				panic(r)
			}
			st, err = nil, pe
		}
	}()
	if p.peek().kind == tkEOF || p.peek().kind == tkSemi {
		p.fail("empty query")
	}
	st = p.parseStatement()
	if p.peek().kind == tkSemi {
		semi := p.next()
		// Identical to drogon: after the ";", only whitespace (not even a comment).
		if !allCSpace(src[semi.end:]) {
			return nil, 0, &parseError{"Multiple semicolon separated statements are unsupported"}
		}
		return st, p.nParam, nil
	}
	if p.peek().kind != tkEOF {
		p.fail(fmt.Sprintf("near \"%s\": syntax error", p.peek().text))
	}
	return st, p.nParam, nil
}

func (p *parser) fail(msg string) {
	panic(&parseError{msg})
}

func (p *parser) peek() token { return p.toks[p.i] }

func (p *parser) peekN(n int) token {
	if p.i+n < len(p.toks) {
		return p.toks[p.i+n]
	}
	return p.toks[len(p.toks)-1]
}

func (p *parser) next() token {
	t := p.toks[p.i]
	if t.kind != tkEOF {
		p.i++
	}
	return t
}

// prevEnd returns the end of the last consumed lexeme.
func (p *parser) prevEnd() int {
	if p.i == 0 {
		return 0
	}
	return p.toks[p.i-1].end
}

func (p *parser) isKw(kw string) bool { return p.peek().upper() == kw }

func (p *parser) isKwN(n int, kw string) bool { return p.peekN(n).upper() == kw }

func (p *parser) acceptKw(kws ...string) bool {
	for k, kw := range kws {
		if !p.isKwN(k, kw) {
			return false
		}
	}
	p.i += len(kws)
	return true
}

func (p *parser) expectKw(kws ...string) {
	if !p.acceptKw(kws...) {
		p.fail(fmt.Sprintf("near \"%s\": syntax error (expected %s)", p.peek().text, strings.Join(kws, " ")))
	}
}

func (p *parser) isOp(op string) bool {
	t := p.peek()
	return t.kind == tkOp && t.text == op
}

func (p *parser) acceptOp(op string) bool {
	if p.isOp(op) {
		p.i++
		return true
	}
	return false
}

func (p *parser) expectOp(op string) token {
	if !p.isOp(op) {
		p.fail(fmt.Sprintf("near \"%s\": syntax error (expected %s)", p.peek().text, op))
	}
	return p.next()
}

// reservedHere lists keywords that cannot serve as an implicit alias or as a name.
var reservedWords = map[string]bool{
	"SELECT": true, "FROM": true, "WHERE": true, "GROUP": true, "ORDER": true, "LIMIT": true,
	"OFFSET": true, "UNION": true, "INTERSECT": true, "EXCEPT": true, "HAVING": true,
	"WINDOW": true, "ON": true, "USING": true, "JOIN": true, "LEFT": true, "RIGHT": true,
	"FULL": true, "INNER": true, "CROSS": true, "NATURAL": true, "OUTER": true, "AS": true,
	"SET": true, "VALUES": true, "RETURNING": true, "AND": true, "OR": true, "NOT": true,
	"WHEN": true, "THEN": true, "ELSE": true, "END": true, "CASE": true, "INTO": true,
	"DO": true, "INDEXED": true, "COLLATE": true, "ASC": true, "DESC": true, "IS": true,
	"IN": true, "LIKE": true, "GLOB": true, "BETWEEN": true, "ESCAPE": true, "NULL": true,
	"DEFAULT": true, "WITH": true, "ISNULL": true, "NOTNULL": true, "EXISTS": true,
	"DISTINCT": true, "ALL": true, "BY": true, "CONFLICT": true,
}

// ident reads a name (bare or quoted identifier), keeping its case.
func (p *parser) ident() string {
	t := p.peek()
	switch t.kind {
	case tkIdent:
		if reservedWords[t.upper()] {
			p.fail(fmt.Sprintf("near \"%s\": syntax error (name expected)", t.text))
		}
		p.i++
		return t.val
	case tkQuotedIdent:
		p.i++
		return t.val
	case tkString:
		// SQLite accepts a string as a name in some places (alias, column).
		p.i++
		return t.val
	}
	p.fail(fmt.Sprintf("near \"%s\": syntax error (name expected)", t.text))
	return ""
}

func (p *parser) isIdentTok() bool {
	t := p.peek()
	return t.kind == tkQuotedIdent || (t.kind == tkIdent && !reservedWords[t.upper()])
}

// qualifiedName reads [schema.]name.
func (p *parser) qualifiedName() (schema, name string) {
	name = p.ident()
	if p.acceptOp(".") {
		schema, name = name, p.ident()
	}
	return
}

// ---- Statements ----

func (p *parser) parseStatement() stmt {
	switch {
	case p.isKw("WITH"):
		save := p.i
		p.parseWith()
		// WITH … SELECT | INSERT | UPDATE | DELETE
		kw := p.peek().upper()
		p.i = save
		switch kw {
		case "INSERT", "REPLACE":
			return p.parseInsert()
		case "UPDATE":
			return p.parseUpdate()
		case "DELETE":
			return p.parseDelete()
		}
		return p.parseSelect()
	case p.isKw("SELECT") || p.isKw("VALUES"):
		return p.parseSelect()
	case p.isKw("INSERT") || p.isKw("REPLACE"):
		return p.parseInsert()
	case p.isKw("UPDATE"):
		return p.parseUpdate()
	case p.isKw("DELETE"):
		return p.parseDelete()
	case p.isKw("CREATE"):
		return p.parseCreate()
	case p.isKw("ALTER"):
		return p.parseAlter()
	case p.isKw("DROP"):
		return p.parseDrop()
	case p.isKw("BEGIN"):
		p.next()
		p.acceptKw("DEFERRED")
		p.acceptKw("IMMEDIATE")
		p.acceptKw("EXCLUSIVE")
		p.acceptKw("TRANSACTION")
		return &txStmt{op: "BEGIN"}
	case p.isKw("COMMIT") || p.isKw("END"):
		p.next()
		p.acceptKw("TRANSACTION")
		return &txStmt{op: "COMMIT"}
	case p.isKw("ROLLBACK"):
		p.next()
		p.acceptKw("TRANSACTION")
		if p.isKw("TO") {
			p.fail("ROLLBACK TO not supported")
		}
		return &txStmt{op: "ROLLBACK"}
	case p.isKw("PRAGMA"):
		p.next()
		name := p.ident()
		for p.peek().kind != tkEOF && p.peek().kind != tkSemi {
			p.next()
		}
		return &pragmaStmt{name: name}
	}
	p.fail(fmt.Sprintf("near \"%s\": syntax error", p.peek().text))
	return nil
}

func (p *parser) parseWith() *withClause {
	if !p.acceptKw("WITH") {
		return nil
	}
	w := &withClause{recursive: p.acceptKw("RECURSIVE")}
	for {
		c := &cte{name: p.ident()}
		if p.acceptOp("(") {
			for {
				c.cols = append(c.cols, p.ident())
				if !p.acceptOp(",") {
					break
				}
			}
			p.expectOp(")")
		}
		p.expectKw("AS")
		p.acceptKw("NOT")
		p.acceptKw("MATERIALIZED")
		p.expectOp("(")
		c.sel = p.parseSelect()
		p.expectOp(")")
		w.ctes = append(w.ctes, c)
		if !p.acceptOp(",") {
			break
		}
	}
	return w
}

func (p *parser) parseSelect() *selectStmt {
	s := &selectStmt{pos: p.peek().pos}
	s.with = p.parseWith()
	s.cores = append(s.cores, p.parseSelectCore())
	for {
		var op string
		switch {
		case p.acceptKw("UNION", "ALL"):
			op = "UNION ALL"
		case p.acceptKw("UNION"):
			op = "UNION"
		case p.acceptKw("INTERSECT"):
			op = "INTERSECT"
		case p.acceptKw("EXCEPT"):
			op = "EXCEPT"
		}
		if op == "" {
			break
		}
		s.ops = append(s.ops, op)
		s.cores = append(s.cores, p.parseSelectCore())
	}
	if p.acceptKw("ORDER", "BY") {
		s.orderBy = p.parseOrderTerms()
	}
	if p.acceptKw("LIMIT") {
		s.limit = p.parseExpr()
		if p.acceptKw("OFFSET") {
			s.offset = p.parseExpr()
		} else if p.acceptOp(",") {
			// LIMIT a, b: offset a, limit b.
			s.offset = s.limit
			s.limit = p.parseExpr()
		}
	}
	s.end = p.prevEnd()
	return s
}

func (p *parser) parseOrderTerms() []orderTerm {
	var terms []orderTerm
	for {
		t := orderTerm{x: p.parseExpr()}
		if p.acceptKw("COLLATE") {
			coll := p.ident()
			t.x = &collateExpr{exprBase: exprBase{pos: t.x.base().pos, end: p.prevEnd()}, x: t.x, coll: coll}
		}
		if p.acceptKw("DESC") {
			t.desc = true
		} else {
			p.acceptKw("ASC")
		}
		if p.acceptKw("NULLS", "FIRST") {
			t.nulls = "FIRST"
		} else if p.acceptKw("NULLS", "LAST") {
			t.nulls = "LAST"
		}
		terms = append(terms, t)
		if !p.acceptOp(",") {
			return terms
		}
	}
}

func (p *parser) parseSelectCore() *selectCore {
	c := &selectCore{pos: p.peek().pos}
	if p.acceptKw("VALUES") {
		for {
			p.expectOp("(")
			c.values = append(c.values, p.parseExprList())
			p.expectOp(")")
			if !p.acceptOp(",") {
				break
			}
		}
		c.end = p.prevEnd()
		return c
	}
	p.expectKw("SELECT")
	if p.acceptKw("DISTINCT") {
		c.distinct = true
	} else {
		p.acceptKw("ALL")
	}
	for {
		c.cols = append(c.cols, p.parseResultCol())
		if !p.acceptOp(",") {
			break
		}
	}
	if p.acceptKw("FROM") {
		c.from = p.parseFrom()
	}
	if p.acceptKw("WHERE") {
		c.where = p.parseExpr()
	}
	if p.acceptKw("GROUP", "BY") {
		c.groupBy = p.parseExprList()
		if p.acceptKw("HAVING") {
			c.having = p.parseExpr()
		}
	} else if p.acceptKw("HAVING") {
		c.having = p.parseExpr()
	}
	if p.isKw("WINDOW") {
		p.fail("WINDOW not supported")
	}
	c.end = p.prevEnd()
	return c
}

func (p *parser) parseExprList() []expr {
	var list []expr
	for {
		list = append(list, p.parseExpr())
		if !p.acceptOp(",") {
			return list
		}
	}
}

func (p *parser) parseResultCol() resultCol {
	start := p.peek().pos
	if p.acceptOp("*") {
		return resultCol{pos: start, end: p.prevEnd(), star: true}
	}
	// t.*
	if (p.peek().kind == tkIdent || p.peek().kind == tkQuotedIdent) && p.peekN(1).kind == tkOp &&
		p.peekN(1).text == "." && p.peekN(2).kind == tkOp && p.peekN(2).text == "*" {
		name := p.next().val
		p.next()
		p.next()
		return resultCol{pos: start, end: p.prevEnd(), star: true, table: name}
	}
	x := p.parseExpr()
	rc := resultCol{pos: start, end: p.prevEnd(), x: x}
	if p.acceptKw("AS") {
		rc.alias, rc.hasAlias = p.ident(), true
	} else if p.isIdentTok() || p.peek().kind == tkString {
		rc.alias, rc.hasAlias = p.ident(), true
	}
	return rc
}

// parseFrom parses the FROM clause, flattened into a list of items linked by their join.
func (p *parser) parseFrom() []*fromItem {
	var items []*fromItem
	op := ""
	for {
		it := p.parseFromItem()
		it.joinOp = op
		// Join constraint (except the "ON CONFLICT" of a following upsert).
		if p.isKw("ON") && !p.isKwN(1, "CONFLICT") {
			p.next()
			it.on = p.parseExpr()
		} else if p.acceptKw("USING") {
			p.expectOp("(")
			for {
				it.using = append(it.using, p.ident())
				if !p.acceptOp(",") {
					break
				}
			}
			p.expectOp(")")
		}
		items = append(items, it)
		op = p.parseJoinOp()
		if op == "" {
			return items
		}
	}
}

func (p *parser) parseJoinOp() string {
	if p.acceptOp(",") {
		return ","
	}
	var words []string
	for {
		kw := p.peek().upper()
		switch kw {
		case "NATURAL", "LEFT", "RIGHT", "FULL", "INNER", "CROSS", "OUTER":
			words = append(words, kw)
			p.next()
			continue
		case "JOIN":
			words = append(words, kw)
			p.next()
			return strings.Join(words, " ")
		}
		if len(words) > 0 {
			p.fail(fmt.Sprintf("near \"%s\": syntax error (JOIN expected)", p.peek().text))
		}
		return ""
	}
}

func (p *parser) parseFromItem() *fromItem {
	it := &fromItem{}
	if p.acceptOp("(") {
		if p.isKw("SELECT") || p.isKw("VALUES") || p.isKw("WITH") {
			it.sel = p.parseSelect()
			p.expectOp(")")
		} else {
			p.fail("parenthesized join not supported")
		}
	} else {
		it.schema, it.table = p.qualifiedName()
		if p.isOp("(") {
			p.fail("table function not supported: " + it.table)
		}
	}
	if p.acceptKw("AS") {
		it.alias = p.ident()
	} else if p.isIdentTok() {
		it.alias = p.ident()
	}
	if p.acceptKw("INDEXED", "BY") {
		p.ident()
	} else {
		p.acceptKw("NOT", "INDEXED")
	}
	return it
}

func (p *parser) parseReturning() []resultCol {
	if !p.acceptKw("RETURNING") {
		return nil
	}
	var cols []resultCol
	for {
		cols = append(cols, p.parseResultCol())
		if !p.acceptOp(",") {
			return cols
		}
	}
}

func (p *parser) parseConflictAction() string {
	if !p.acceptKw("OR") {
		return ""
	}
	kw := p.peek().upper()
	switch kw {
	case "IGNORE", "REPLACE", "ABORT", "FAIL", "ROLLBACK":
		p.next()
		return kw
	}
	p.fail(fmt.Sprintf("near \"%s\": syntax error", p.peek().text))
	return ""
}

func (p *parser) parseInsert() *insertStmt {
	s := &insertStmt{pos: p.peek().pos}
	s.with = p.parseWith()
	if p.acceptKw("REPLACE") {
		s.or = "REPLACE"
	} else {
		p.expectKw("INSERT")
		s.or = p.parseConflictAction()
	}
	p.expectKw("INTO")
	s.schema, s.table = p.qualifiedName()
	if p.acceptKw("AS") {
		s.alias = p.ident()
	}
	if p.acceptOp("(") {
		for {
			s.cols = append(s.cols, p.ident())
			if !p.acceptOp(",") {
				break
			}
		}
		p.expectOp(")")
	}
	switch {
	case p.acceptKw("DEFAULT", "VALUES"):
		s.defaultValues = true
	case p.isKw("VALUES"):
		p.next()
		for {
			p.expectOp("(")
			s.values = append(s.values, p.parseExprList())
			p.expectOp(")")
			if !p.acceptOp(",") {
				break
			}
		}
	default:
		s.sel = p.parseSelect()
	}
	for p.isKw("ON") && p.isKwN(1, "CONFLICT") {
		p.next()
		p.next()
		u := &upsertClause{}
		if p.acceptOp("(") {
			u.target = p.parseOrderTerms()
			p.expectOp(")")
			if p.acceptKw("WHERE") {
				u.targetWhere = p.parseExpr()
			}
		}
		p.expectKw("DO")
		if p.acceptKw("NOTHING") {
			u.doNothing = true
		} else {
			p.expectKw("UPDATE", "SET")
			u.sets = p.parseSetClauses()
			if p.acceptKw("WHERE") {
				u.where = p.parseExpr()
			}
		}
		s.upserts = append(s.upserts, u)
	}
	s.returning = p.parseReturning()
	s.end = p.prevEnd()
	return s
}

func (p *parser) parseSetClauses() []setClause {
	var sets []setClause
	for {
		var sc setClause
		if p.acceptOp("(") {
			for {
				sc.cols = append(sc.cols, p.ident())
				if !p.acceptOp(",") {
					break
				}
			}
			p.expectOp(")")
		} else {
			sc.cols = []string{p.ident()}
		}
		p.expectOp("=")
		sc.x = p.parseExpr()
		sets = append(sets, sc)
		if !p.acceptOp(",") {
			return sets
		}
	}
}

func (p *parser) parseUpdate() *updateStmt {
	s := &updateStmt{pos: p.peek().pos}
	s.with = p.parseWith()
	p.expectKw("UPDATE")
	s.or = p.parseConflictAction()
	s.schema, s.table = p.qualifiedName()
	if p.acceptKw("AS") {
		s.alias = p.ident()
	}
	p.expectKw("SET")
	s.sets = p.parseSetClauses()
	if p.acceptKw("FROM") {
		s.from = p.parseFrom()
	}
	if p.acceptKw("WHERE") {
		s.where = p.parseExpr()
	}
	s.returning = p.parseReturning()
	if p.isKw("ORDER") || p.isKw("LIMIT") {
		p.fail("UPDATE … ORDER BY/LIMIT not supported")
	}
	s.end = p.prevEnd()
	return s
}

func (p *parser) parseDelete() *deleteStmt {
	s := &deleteStmt{pos: p.peek().pos}
	s.with = p.parseWith()
	p.expectKw("DELETE", "FROM")
	s.schema, s.table = p.qualifiedName()
	if p.acceptKw("AS") {
		s.alias = p.ident()
	}
	if p.acceptKw("WHERE") {
		s.where = p.parseExpr()
	}
	s.returning = p.parseReturning()
	if p.isKw("ORDER") || p.isKw("LIMIT") {
		p.fail("DELETE … ORDER BY/LIMIT not supported")
	}
	s.end = p.prevEnd()
	return s
}

// ---- DDL ----

func (p *parser) parseCreate() stmt {
	p.expectKw("CREATE")
	temp := p.acceptKw("TEMP") || p.acceptKw("TEMPORARY")
	switch {
	case p.acceptKw("TABLE"):
		return p.parseCreateTable(temp)
	case p.acceptKw("UNIQUE", "INDEX"):
		return p.parseCreateIndex(true)
	case p.acceptKw("INDEX"):
		return p.parseCreateIndex(false)
	}
	p.fail(fmt.Sprintf("CREATE %s not supported", p.peek().text))
	return nil
}

func (p *parser) parseCreateTable(temp bool) *createTableStmt {
	s := &createTableStmt{temp: temp}
	s.ifNotExists = p.acceptKw("IF", "NOT", "EXISTS")
	s.schema, s.name = p.qualifiedName()
	if p.acceptKw("AS") {
		s.asSelect = p.parseSelect()
		return s
	}
	p.expectOp("(")
	for {
		if p.isKw("CONSTRAINT") || p.isKw("PRIMARY") || p.isKw("UNIQUE") || p.isKw("CHECK") || p.isKw("FOREIGN") {
			s.cons = append(s.cons, p.parseTableConstraint())
		} else {
			if len(s.cons) > 0 {
				p.fail("column after a table constraint")
			}
			s.cols = append(s.cols, p.parseColDef())
		}
		if !p.acceptOp(",") {
			break
		}
	}
	p.expectOp(")")
	for {
		if p.acceptKw("WITHOUT") {
			if strings.ToUpper(p.ident()) != "ROWID" {
				p.fail("WITHOUT ROWID expected")
			}
			s.withoutRowid = true
		} else if p.acceptKw("STRICT") {
		} else {
			break
		}
		if !p.acceptOp(",") {
			break
		}
	}
	return s
}

// parseTypeName reads a declared type: one or more words, then (n) or (n, m).
func (p *parser) parseTypeName() string {
	var words []string
	for p.peek().kind == tkIdent && !colConstraintStart[p.peek().upper()] {
		words = append(words, p.next().val)
	}
	typ := strings.Join(words, " ")
	if typ != "" && p.isOp("(") {
		start := p.next().pos
		depth := 1
		for depth > 0 && p.peek().kind != tkEOF {
			t := p.next()
			if t.kind == tkOp && t.text == "(" {
				depth++
			} else if t.kind == tkOp && t.text == ")" {
				depth--
			}
		}
		typ += p.src[start:p.prevEnd()]
	}
	return typ
}

var colConstraintStart = map[string]bool{
	"CONSTRAINT": true, "PRIMARY": true, "NOT": true, "NULL": true, "UNIQUE": true, "CHECK": true,
	"DEFAULT": true, "COLLATE": true, "REFERENCES": true, "GENERATED": true, "AS": true,
}

func (p *parser) parseConflictClause() {
	if p.isKw("ON") && p.isKwN(1, "CONFLICT") {
		p.next()
		p.next()
		p.next() // ROLLBACK | ABORT | FAIL | IGNORE | REPLACE
	}
}

func (p *parser) parseColDef() *colDef {
	c := &colDef{name: p.ident()}
	c.typ = p.parseTypeName()
	for {
		if p.acceptKw("CONSTRAINT") {
			p.ident()
		}
		cc := &colConstraint{}
		switch {
		case p.acceptKw("PRIMARY", "KEY"):
			cc.kind = "PRIMARY KEY"
			if p.acceptKw("DESC") {
				cc.desc = true
			} else {
				p.acceptKw("ASC")
			}
			p.parseConflictClause()
			cc.autoinc = p.acceptKw("AUTOINCREMENT")
			c.pk = true
			c.autoinc = cc.autoinc
		case p.acceptKw("NOT", "NULL"):
			cc.kind = "NOT NULL"
			p.parseConflictClause()
		case p.acceptKw("NULL"):
			cc.kind = "NULL"
		case p.acceptKw("UNIQUE"):
			cc.kind = "UNIQUE"
			p.parseConflictClause()
		case p.acceptKw("CHECK"):
			cc.kind = "CHECK"
			p.expectOp("(")
			cc.x = p.parseExpr()
			p.expectOp(")")
		case p.acceptKw("DEFAULT"):
			cc.kind = "DEFAULT"
			if p.acceptOp("(") {
				cc.x = p.parseExpr()
				p.expectOp(")")
			} else if p.isOp("-") || p.isOp("+") {
				cc.x = p.parseUnary()
			} else {
				cc.x = p.parsePrimary()
			}
		case p.acceptKw("COLLATE"):
			cc.kind = "COLLATE"
			cc.coll = p.ident()
		case p.isKw("REFERENCES"):
			start := p.peek().pos
			p.next()
			p.qualifiedName()
			if p.acceptOp("(") {
				for !p.acceptOp(")") {
					p.next()
				}
			}
			for p.isKw("ON") || p.isKw("MATCH") || p.isKw("DEFERRABLE") || p.isKw("NOT") {
				p.next()
				for p.peek().kind == tkIdent && !colConstraintStart[p.peek().upper()] && !p.isKw("ON") {
					p.next()
				}
			}
			cc.kind = "REFERENCES"
			cc.raw = p.src[start:p.prevEnd()]
		case p.isKw("GENERATED") || p.isKw("AS"):
			p.fail("generated column not supported")
		default:
			return c
		}
		c.cons = append(c.cons, cc)
	}
}

func (p *parser) parseTableConstraint() *tableConstraint {
	tc := &tableConstraint{}
	if p.acceptKw("CONSTRAINT") {
		tc.name = p.ident()
	}
	switch {
	case p.acceptKw("PRIMARY", "KEY"):
		tc.kind = "PRIMARY KEY"
		p.expectOp("(")
		tc.cols = p.parseOrderTerms()
		p.expectOp(")")
		p.parseConflictClause()
	case p.acceptKw("UNIQUE"):
		tc.kind = "UNIQUE"
		p.expectOp("(")
		tc.cols = p.parseOrderTerms()
		p.expectOp(")")
		p.parseConflictClause()
	case p.acceptKw("CHECK"):
		tc.kind = "CHECK"
		p.expectOp("(")
		tc.x = p.parseExpr()
		p.expectOp(")")
	default:
		p.fail("table constraint not supported: " + p.peek().text)
	}
	return tc
}

func (p *parser) parseCreateIndex(unique bool) *createIndexStmt {
	s := &createIndexStmt{unique: unique}
	s.ifNotExists = p.acceptKw("IF", "NOT", "EXISTS")
	s.schema, s.name = p.qualifiedName()
	p.expectKw("ON")
	s.table = p.ident()
	p.expectOp("(")
	s.cols = p.parseOrderTerms()
	p.expectOp(")")
	if p.acceptKw("WHERE") {
		s.where = p.parseExpr()
	}
	return s
}

func (p *parser) parseAlter() *alterTableStmt {
	p.expectKw("ALTER", "TABLE")
	s := &alterTableStmt{}
	s.schema, s.table = p.qualifiedName()
	switch {
	case p.acceptKw("ADD"):
		p.acceptKw("COLUMN")
		s.action = "ADD COLUMN"
		s.col = p.parseColDef()
	case p.acceptKw("DROP"):
		p.acceptKw("COLUMN")
		s.action = "DROP COLUMN"
		s.name = p.ident()
	case p.acceptKw("RENAME", "TO"):
		s.action = "RENAME TO"
		s.newName = p.ident()
	case p.acceptKw("RENAME"):
		p.acceptKw("COLUMN")
		s.action = "RENAME COLUMN"
		s.name = p.ident()
		p.expectKw("TO")
		s.newName = p.ident()
	default:
		p.fail("ALTER TABLE not supported: " + p.peek().text)
	}
	return s
}

func (p *parser) parseDrop() *dropStmt {
	p.expectKw("DROP")
	s := &dropStmt{}
	switch {
	case p.acceptKw("TABLE"):
		s.kind = "TABLE"
	case p.acceptKw("INDEX"):
		s.kind = "INDEX"
	default:
		p.fail("DROP not supported: " + p.peek().text)
	}
	s.ifExists = p.acceptKw("IF", "EXISTS")
	s.schema, s.name = p.qualifiedName()
	return s
}

// ---- Expressions (precedence of parse.y) ----

func (p *parser) parseExpr() expr { return p.parseOr() }

func (p *parser) parseOr() expr {
	l := p.parseAnd()
	for p.acceptKw("OR") {
		r := p.parseAnd()
		l = &binaryExpr{exprBase: exprBase{pos: l.base().pos, end: r.base().end}, op: "OR", l: l, r: r}
	}
	return l
}

func (p *parser) parseAnd() expr {
	l := p.parseNot()
	for p.acceptKw("AND") {
		r := p.parseNot()
		l = &binaryExpr{exprBase: exprBase{pos: l.base().pos, end: r.base().end}, op: "AND", l: l, r: r}
	}
	return l
}

func (p *parser) parseNot() expr {
	if p.isKw("NOT") {
		start := p.next().pos
		x := p.parseNot()
		return &unaryExpr{exprBase: exprBase{pos: start, end: x.base().end}, op: "NOT", x: x}
	}
	return p.parseEquality()
}

func (p *parser) parseEquality() expr {
	l := p.parseComparison()
	for {
		start := l.base().pos
		t := p.peek()
		switch {
		case t.kind == tkOp && (t.text == "=" || t.text == "==" || t.text == "!=" || t.text == "<>"):
			p.next()
			r := p.parseComparison()
			l = &binaryExpr{exprBase: exprBase{pos: start, end: r.base().end}, op: t.text, l: l, r: r}
		case p.isKw("IS"):
			p.next()
			op := "IS"
			if p.acceptKw("NOT") {
				op = "ISNOT"
			}
			if p.acceptKw("DISTINCT", "FROM") {
				if op == "IS" {
					op = "ISNOT"
				} else {
					op = "IS"
				}
			}
			if op == "IS" && p.isKw("NULL") || op == "ISNOT" && p.isKw("NULL") {
				p.next()
				l = &isNullExpr{exprBase: exprBase{pos: start, end: p.prevEnd()}, x: l, not: op == "ISNOT"}
				continue
			}
			r := p.parseComparison()
			l = &binaryExpr{exprBase: exprBase{pos: start, end: r.base().end}, op: op, l: l, r: r}
		case p.isKw("ISNULL"):
			p.next()
			l = &isNullExpr{exprBase: exprBase{pos: start, end: p.prevEnd()}, x: l}
		case p.isKw("NOTNULL"):
			p.next()
			l = &isNullExpr{exprBase: exprBase{pos: start, end: p.prevEnd()}, x: l, not: true}
		case p.isKw("NOT") && p.isKwN(1, "NULL"):
			p.next()
			p.next()
			l = &isNullExpr{exprBase: exprBase{pos: start, end: p.prevEnd()}, x: l, not: true}
		case p.isKw("IN") || (p.isKw("NOT") && p.isKwN(1, "IN")):
			not := p.acceptKw("NOT")
			p.expectKw("IN")
			in := &inExpr{x: l, not: not}
			if p.acceptOp("(") {
				if p.isKw("SELECT") || p.isKw("VALUES") || p.isKw("WITH") {
					in.sel = p.parseSelect()
				} else if !p.isOp(")") {
					in.list = p.parseExprList()
				}
				p.expectOp(")")
			} else {
				p.fail("IN table not supported")
			}
			in.pos, in.end = start, p.prevEnd()
			l = in
		case p.isKw("BETWEEN") || (p.isKw("NOT") && p.isKwN(1, "BETWEEN")):
			not := p.acceptKw("NOT")
			p.expectKw("BETWEEN")
			lo := p.parseComparison()
			p.expectKw("AND")
			hi := p.parseComparison()
			l = &betweenExpr{exprBase: exprBase{pos: start, end: hi.base().end}, x: l, lo: lo, hi: hi, not: not}
		case p.isKw("LIKE") || p.isKw("GLOB") || (p.isKw("NOT") && (p.isKwN(1, "LIKE") || p.isKwN(1, "GLOB"))):
			not := p.acceptKw("NOT")
			op := p.next().upper()
			pat := p.parseComparison()
			lk := &likeExpr{x: l, op: op, pattern: pat, not: not}
			if p.acceptKw("ESCAPE") {
				lk.escape = p.parseComparison()
			}
			lk.pos, lk.end = start, p.prevEnd()
			l = lk
		case p.isKw("MATCH") || p.isKw("REGEXP"):
			p.fail(p.peek().text + " not supported")
		default:
			return l
		}
	}
}

func (p *parser) parseComparison() expr {
	l := p.parseBit()
	for {
		t := p.peek()
		if t.kind == tkOp && (t.text == "<" || t.text == "<=" || t.text == ">" || t.text == ">=") {
			p.next()
			r := p.parseBit()
			l = &binaryExpr{exprBase: exprBase{pos: l.base().pos, end: r.base().end}, op: t.text, l: l, r: r}
			continue
		}
		return l
	}
}

func (p *parser) parseBinaryLevel(ops []string, sub func() expr) expr {
	l := sub()
	for {
		t := p.peek()
		matched := false
		if t.kind == tkOp {
			for _, op := range ops {
				if t.text == op {
					matched = true
					break
				}
			}
		}
		if !matched {
			return l
		}
		p.next()
		r := sub()
		l = &binaryExpr{exprBase: exprBase{pos: l.base().pos, end: r.base().end}, op: t.text, l: l, r: r}
	}
}

func (p *parser) parseBit() expr {
	return p.parseBinaryLevel([]string{"&", "|", "<<", ">>"}, p.parseAdd)
}

func (p *parser) parseAdd() expr {
	return p.parseBinaryLevel([]string{"+", "-"}, p.parseMul)
}

func (p *parser) parseMul() expr {
	return p.parseBinaryLevel([]string{"*", "/", "%"}, p.parseConcat)
}

func (p *parser) parseConcat() expr {
	l := p.parseBinaryLevel([]string{"||", "->", "->>"}, p.parseCollate)
	return l
}

func (p *parser) parseCollate() expr {
	x := p.parseUnary()
	for p.acceptKw("COLLATE") {
		coll := p.ident()
		x = &collateExpr{exprBase: exprBase{pos: x.base().pos, end: p.prevEnd()}, x: x, coll: coll}
	}
	return x
}

func (p *parser) parseUnary() expr {
	t := p.peek()
	if t.kind == tkOp && (t.text == "-" || t.text == "+" || t.text == "~") {
		p.next()
		x := p.parseUnary()
		return &unaryExpr{exprBase: exprBase{pos: t.pos, end: x.base().end}, op: t.text, x: x}
	}
	return p.parsePrimary()
}

func (p *parser) param(t token) *paramExpr {
	pe := &paramExpr{exprBase: exprBase{pos: t.pos, end: t.end}, name: t.val}
	if t.val == "?" {
		pe.idx = p.nParam
		p.nParam++
		return pe
	}
	if strings.HasPrefix(t.val, "?") {
		var n int
		fmt.Sscanf(t.val[1:], "%d", &n)
		pe.idx = n - 1
		if n > p.nParam {
			p.nParam = n
		}
		return pe
	}
	idx, ok := p.params[t.val]
	if !ok {
		idx = p.nParam
		p.params[t.val] = idx
		p.nParam++
	}
	pe.idx = idx
	return pe
}

func (p *parser) parsePrimary() expr {
	t := p.peek()
	switch t.kind {
	case tkInteger:
		p.next()
		return &litExpr{exprBase: exprBase{pos: t.pos, end: t.end}, kind: litInt, val: t.val}
	case tkFloat:
		p.next()
		return &litExpr{exprBase: exprBase{pos: t.pos, end: t.end}, kind: litFloat, val: t.val}
	case tkString:
		p.next()
		return &litExpr{exprBase: exprBase{pos: t.pos, end: t.end}, kind: litString, val: t.val}
	case tkBlob:
		p.next()
		return &litExpr{exprBase: exprBase{pos: t.pos, end: t.end}, kind: litBlob, val: t.val}
	case tkParam:
		p.next()
		return p.param(t)
	case tkOp:
		if t.text == "(" {
			p.next()
			if p.isKw("SELECT") || p.isKw("VALUES") || p.isKw("WITH") {
				sel := p.parseSelect()
				p.expectOp(")")
				return &subqueryExpr{exprBase: exprBase{pos: t.pos, end: p.prevEnd()}, sel: sel}
			}
			x := p.parseExpr()
			if p.isOp(",") {
				p.fail("row value (a, b) not supported")
			}
			p.expectOp(")")
			// The span keeps the parentheses (SQLite column name).
			b := x.base()
			b.pos, b.end = t.pos, p.prevEnd()
			return x
		}
	case tkIdent, tkQuotedIdent:
		kw := t.upper()
		if t.kind == tkIdent && !(p.peekN(1).kind == tkOp && p.peekN(1).text == ".") {
			switch kw {
			case "NULL":
				p.next()
				return &litExpr{exprBase: exprBase{pos: t.pos, end: t.end}, kind: litNull}
			case "TRUE":
				if !p.isOpN(1, "(") {
					p.next()
					return &litExpr{exprBase: exprBase{pos: t.pos, end: t.end}, kind: litTrue}
				}
			case "FALSE":
				if !p.isOpN(1, "(") {
					p.next()
					return &litExpr{exprBase: exprBase{pos: t.pos, end: t.end}, kind: litFalse}
				}
			case "CURRENT_TIME":
				p.next()
				return &litExpr{exprBase: exprBase{pos: t.pos, end: t.end}, kind: litCurrentTime}
			case "CURRENT_DATE":
				p.next()
				return &litExpr{exprBase: exprBase{pos: t.pos, end: t.end}, kind: litCurrentDate}
			case "CURRENT_TIMESTAMP":
				p.next()
				return &litExpr{exprBase: exprBase{pos: t.pos, end: t.end}, kind: litCurrentTimestamp}
			case "CAST":
				p.next()
				p.expectOp("(")
				x := p.parseExpr()
				p.expectKw("AS")
				typ := p.parseTypeName()
				p.expectOp(")")
				return &castExpr{exprBase: exprBase{pos: t.pos, end: p.prevEnd()}, x: x, typeName: typ}
			case "CASE":
				p.next()
				ce := &caseExpr{}
				if !p.isKw("WHEN") {
					ce.operand = p.parseExpr()
				}
				for p.acceptKw("WHEN") {
					cond := p.parseExpr()
					p.expectKw("THEN")
					then := p.parseExpr()
					ce.whens = append(ce.whens, caseWhen{cond: cond, then: then})
				}
				if len(ce.whens) == 0 {
					p.fail("CASE without WHEN")
				}
				if p.acceptKw("ELSE") {
					ce.els = p.parseExpr()
				}
				p.expectKw("END")
				ce.pos, ce.end = t.pos, p.prevEnd()
				return ce
			case "EXISTS":
				p.next()
				p.expectOp("(")
				sel := p.parseSelect()
				p.expectOp(")")
				return &existsExpr{exprBase: exprBase{pos: t.pos, end: p.prevEnd()}, sel: sel}
			case "RAISE":
				p.fail("RAISE not supported")
			}
		}
		// Function call.
		if p.isOpN(1, "(") && t.kind == tkIdent {
			p.next()
			p.next()
			f := &funcExpr{name: strings.ToLower(t.val)}
			if p.acceptOp("*") {
				f.star = true
			} else if !p.isOp(")") {
				f.distinct = p.acceptKw("DISTINCT")
				f.args = p.parseExprList()
				if p.isKw("ORDER") {
					p.fail("ORDER BY in an aggregate not supported")
				}
			}
			p.expectOp(")")
			if p.isKw("FILTER") || p.isKw("OVER") {
				p.fail(p.peek().text + " not supported")
			}
			f.pos, f.end = t.pos, p.prevEnd()
			return f
		}
		if t.kind == tkIdent && reservedWords[kw] {
			p.fail(fmt.Sprintf("near \"%s\": syntax error", t.text))
		}
		// Column: [schema.][table.]column.
		p.next()
		c := &colExpr{column: t.val}
		if p.acceptOp(".") {
			c.table, c.column = c.column, p.ident()
			if p.acceptOp(".") {
				c.schema, c.table, c.column = c.table, c.column, p.ident()
			}
		}
		c.pos, c.end = t.pos, p.prevEnd()
		return c
	}
	p.fail(fmt.Sprintf("near \"%s\": syntax error", t.text))
	return nil
}

func (p *parser) isOpN(n int, op string) bool {
	t := p.peekN(n)
	return t.kind == tkOp && t.text == op
}
