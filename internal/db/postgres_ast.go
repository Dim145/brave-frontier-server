package db

// Syntax tree of the C++ SQL (SQLite dialect), the subset the server uses: SELECT
// (WITH, compounds, joins, subqueries, VALUES), INSERT (OR IGNORE/REPLACE, upsert,
// RETURNING), UPDATE, DELETE, CREATE TABLE/INDEX, ALTER TABLE, DROP, transactions.
// Each node keeps its position in the source text: SQLite's column names and the
// requests submitted to its planner depend on it.

// sqlType is the type of an expression, as the translation needs it.
type sqlType int

const (
	tyUnknown sqlType = iota // parameter, unknown column, dynamic value
	tyNull
	tyInt
	tyReal
	tyText
	tyBlob
	tyBool // comparison, AND, OR, NOT, EXISTS…: 0/1 in SQLite, boolean in PostgreSQL
)

// affinity is SQLite's type affinity (column or CAST).
type affinity int

const (
	affNone affinity = iota
	affText
	affNumeric
	affInteger
	affReal
	affBlob
)

// expr is an expression.
type expr interface {
	span() (int, int)
	base() *exprBase
}

type exprBase struct {
	pos, end int
	ty       sqlType
	aff      affinity
}

func (e *exprBase) span() (int, int) { return e.pos, e.end }
func (e *exprBase) base() *exprBase  { return e }

type litKind int

const (
	litInt litKind = iota
	litFloat
	litString
	litBlob
	litNull
	litTrue
	litFalse
	litCurrentTime      // CURRENT_TIME
	litCurrentDate      // CURRENT_DATE
	litCurrentTimestamp // CURRENT_TIMESTAMP
)

type litExpr struct {
	exprBase
	kind litKind
	val  string // text of the number, value of the string or bytes of the blob
}

// paramExpr is a bound parameter ($1, ?…). idx: rank of the distinct name in the
// request (order of first appearance, as in SQLite), hence the bound argument.
type paramExpr struct {
	exprBase
	name string
	idx  int
}

// paramHint is the affinity SQLite would apply to the parameter in a comparison.
type paramHint int

const (
	hintNone    paramHint = iota
	hintText              // compared with a TEXT column: a number becomes text
	hintNumeric           // compared with a numeric column: a numeric text becomes a number
)

// colExpr is a column, possibly qualified (schema.table.column).
type colExpr struct {
	exprBase
	schema, table, column string
	src                   *source    // resolved source (nil: unknown)
	col                   *catColumn // resolved column (nil: rowid, derived or unknown column)
	derived               *srcColumn // column of a derived table
	outer                 bool       // correlated reference (enclosing scope)
	rowid                 bool       // rowid, oid, _rowid_ (or the INTEGER PRIMARY KEY column)
	alias                 expr       // result alias used in WHERE/ORDER BY… (replaced)
}

type unaryExpr struct {
	exprBase
	op string // "-", "+", "~", "NOT"
	x  expr
}

type binaryExpr struct {
	exprBase
	op   string // OR AND = == != <> < <= > >= IS ISNOT + - * / % || & | << >>
	l, r expr
}

type betweenExpr struct {
	exprBase
	x, lo, hi expr
	not       bool
}

type inExpr struct {
	exprBase
	x    expr
	list []expr
	sel  *selectStmt
	not  bool
}

type existsExpr struct {
	exprBase
	sel *selectStmt
	not bool
}

type isNullExpr struct {
	exprBase
	x   expr
	not bool
}

type caseWhen struct {
	cond, then expr
}

type caseExpr struct {
	exprBase
	operand expr
	whens   []caseWhen
	els     expr
}

type castExpr struct {
	exprBase
	x        expr
	typeName string
}

type funcExpr struct {
	exprBase
	name     string // lowercase
	distinct bool
	star     bool
	args     []expr
}

type subqueryExpr struct {
	exprBase
	sel *selectStmt
}

type collateExpr struct {
	exprBase
	x    expr
	coll string
}

type likeExpr struct {
	exprBase
	op         string // LIKE, GLOB
	x, pattern expr
	escape     expr
	not        bool
}

// ---- SELECT ----

type selectStmt struct {
	pos, end int
	with     *withClause
	cores    []*selectCore
	ops      []string // between two cores: UNION, UNION ALL, INTERSECT, EXCEPT
	orderBy  []orderTerm
	limit    expr
	offset   expr
	// Analysis.
	scalar bool // scalar subquery (SQLite reads only its first row)
	outer  *scope
}

type withClause struct {
	recursive bool
	ctes      []*cte
}

type cte struct {
	name string
	cols []string
	sel  *selectStmt
}

type selectCore struct {
	pos, end int
	distinct bool
	cols     []resultCol
	from     []*fromItem
	where    expr
	groupBy  []expr
	having   expr
	values   [][]expr // VALUES core (…), (…)
	// Analysis.
	sc      *scope
	outCols []srcColumn // produced columns (SQLite name, type)
}

type resultCol struct {
	pos, end int
	star     bool
	table    string // t.* (empty for *)
	x        expr
	alias    string
	hasAlias bool
}

type fromItem struct {
	joinOp        string // "" (first), ",", JOIN, LEFT JOIN, INNER JOIN, CROSS JOIN…
	schema, table string
	alias         string
	sel           *selectStmt // derived table
	on            expr
	using         []string
	src           *source
}

type orderTerm struct {
	x     expr
	desc  bool
	nulls string // "", FIRST, LAST
}

// ---- INSERT, UPDATE, DELETE ----

type insertStmt struct {
	pos, end      int
	with          *withClause
	or            string // "", IGNORE, REPLACE, ABORT, FAIL, ROLLBACK
	schema, table string
	alias         string
	cols          []string
	values        [][]expr
	sel           *selectStmt
	defaultValues bool
	upserts       []*upsertClause
	returning     []resultCol
	// Analysis.
	tab *catTable
	sc  *scope
}

type upsertClause struct {
	target      []orderTerm
	targetWhere expr
	doNothing   bool
	sets        []setClause
	where       expr
}

type setClause struct {
	cols []string
	x    expr
}

type updateStmt struct {
	pos, end      int
	with          *withClause
	or            string
	schema, table string
	alias         string
	sets          []setClause
	from          []*fromItem
	where         expr
	returning     []resultCol
	tab           *catTable
	sc            *scope
}

type deleteStmt struct {
	pos, end      int
	with          *withClause
	schema, table string
	alias         string
	where         expr
	returning     []resultCol
	tab           *catTable
	sc            *scope
}

// ---- DDL ----

type createTableStmt struct {
	temp, ifNotExists bool
	schema, name      string
	cols              []*colDef
	cons              []*tableConstraint
	withoutRowid      bool
	asSelect          *selectStmt
}

type colDef struct {
	name    string
	typ     string // declared type, as is (INTEGER(10)…)
	cons    []*colConstraint
	pk      bool
	autoinc bool
}

type colConstraint struct {
	kind    string // PRIMARY KEY, NOT NULL, NULL, UNIQUE, CHECK, DEFAULT, COLLATE, REFERENCES, GENERATED
	desc    bool
	autoinc bool
	x       expr   // CHECK, DEFAULT
	coll    string // COLLATE
	raw     string // REFERENCES… (source text)
}

type tableConstraint struct {
	name string
	kind string // PRIMARY KEY, UNIQUE, CHECK, FOREIGN KEY
	cols []orderTerm
	x    expr
}

type createIndexStmt struct {
	unique, ifNotExists bool
	schema, name        string
	table               string
	cols                []orderTerm
	where               expr
}

type alterTableStmt struct {
	schema, table string
	action        string // ADD COLUMN, DROP COLUMN, RENAME COLUMN, RENAME TO
	col           *colDef
	name, newName string
}

type dropStmt struct {
	kind         string // TABLE, INDEX
	ifExists     bool
	schema, name string
}

type txStmt struct {
	op string // BEGIN, COMMIT, ROLLBACK
}

type pragmaStmt struct {
	name string
}

// stmt is an analyzed request.
type stmt interface{}
