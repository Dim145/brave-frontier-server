package db

// Reference database of the PostgreSQL translation: an in-memory SQLite database,
// migrated by the same migrations as the real database. It gives the translation:
//
//   - the catalog (tables, columns and their affinity, keys, indexes), to resolve
//     names, expand "*" and choose conversions;
//   - SQLite's plan (EXPLAIN QUERY PLAN) for each request, from which we derive the
//     order in which SQLite returns rows when the request does not set it
//     (postgres_order.go).
//
// SQLite's plan depends only on the schema and the request: no server database has
// statistics (no ANALYZE), so the planner keeps its default estimates. The
// temporary tables of the migrations are recreated there as they come.

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
)

// catColumn is a column of a SQLite table.
type catColumn struct {
	name     string // declared name
	declType string
	aff      affinity
	notNull  bool
	pk       int // rank in the primary key (0: not in the key)
}

// catIndex is an index (including those of PRIMARY KEY and UNIQUE constraints).
type catIndex struct {
	name    string
	table   string
	cols    []string // key columns, in order ("": expression)
	desc    []bool
	unique  bool
	partial bool
	origin  string // c (CREATE INDEX), u (UNIQUE), pk
}

// catTable is a table.
type catTable struct {
	name    string // declared name
	temp    bool
	cols    []*catColumn
	byName  map[string]*catColumn // lowercase name
	ipk     string                // INTEGER PRIMARY KEY column (rowid alias), lowercase
	autoinc bool
	pkCols  []string // declared primary key, lowercase
	indexes []*catIndex
}

// rowidCol returns the column that holds the rowid on the PostgreSQL side: the INTEGER
// PRIMARY KEY column, or the hidden "rowid" column added to every other table.
func (t *catTable) rowidCol() string {
	if t.ipk != "" {
		return t.ipk
	}
	return pgRowidColumn
}

// pgRowidColumn is the hidden column that holds SQLite's rowid in tables without
// INTEGER PRIMARY KEY.
const pgRowidColumn = "rowid"

type catalog struct {
	tables  map[string]*catTable // lowercase name
	indexes map[string]*catIndex
}

func (c *catalog) table(name string) *catTable {
	if c == nil {
		return nil
	}
	return c.tables[strings.ToLower(name)]
}

// columnAffinity returns the affinity of a declared type (rules of section 3.1 of
// "Datatypes In SQLite").
func columnAffinity(declType string) affinity {
	t := strings.ToUpper(declType)
	switch {
	case strings.Contains(t, "INT"):
		return affInteger
	case strings.Contains(t, "CHAR"), strings.Contains(t, "CLOB"), strings.Contains(t, "TEXT"):
		return affText
	case t == "" || strings.Contains(t, "BLOB"):
		return affBlob
	case strings.Contains(t, "REAL"), strings.Contains(t, "FLOA"), strings.Contains(t, "DOUB"):
		return affReal
	}
	return affNumeric
}

// refDB is the reference database. Its methods are safe for concurrent use.
type refDB struct {
	mu   sync.Mutex
	db   *DB
	conn *sqlite3Connection
	cat  *catalog
}

// refMigrationEnv returns a neutral migration environment. The reference database
// serves only for its schema: the computed values of the migrations do not matter.
func refMigrationEnv() *MigrationEnv {
	return &MigrationEnv{
		UnixNow:             func() int64 { return 0 },
		GameDayShiftAt:      func(int64) int64 { return 0 },
		DayClockKeys:        DayClockKeys{DailyTasks: "a", DailySpin: "b", Gifts: "c"},
		RandomElgifSkillSQL: func() string { return "0" },
		ElgifUnitID:         1,
		AchievementTradeMst: func() []AchievementTradeOffer { return nil },
		UnitEvoMst:          func() []UnitEvo { return nil },
	}
}

// newRefDB creates the reference database: in-memory SQLite, all migrations.
func newRefDB() (*refDB, error) {
	conn, err := openSqlite3Connection(":memory:")
	if err != nil {
		return nil, err
	}
	d := &DB{conn: conn, lock: make(chan struct{}, 1), log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err := d.Migrate(context.Background(), refMigrationEnv()); err != nil {
		d.Close()
		return nil, fmt.Errorf("reference database: %w", err)
	}
	r := &refDB{db: d, conn: conn}
	if err := r.reload(); err != nil {
		d.Close()
		return nil, err
	}
	return r, nil
}

func (r *refDB) close() {
	if r != nil && r.db != nil {
		r.db.Close()
	}
}

func (r *refDB) query(sql string, args ...any) (Result, error) {
	params, err := bindValues(args)
	if err != nil {
		return Result{}, err
	}
	res, err := r.conn.execSql(sql, params)
	if err != nil {
		return Result{}, err
	}
	return Result{impl: res}, nil
}

// catalog returns the current catalog.
func (r *refDB) catalog() *catalog {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cat
}

// replay runs on the reference database a schema request executed on PostgreSQL
// (temporary tables of the migrations), then reloads the catalog. An error is
// ignored: the reference already has the final schema of the ordinary tables.
func (r *refDB) replay(sql string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, err := r.query(sql); err == nil {
		_ = r.reloadLocked()
	}
}

func (r *refDB) reload() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reloadLocked()
}

func (r *refDB) reloadLocked() error {
	cat := &catalog{tables: map[string]*catTable{}, indexes: map[string]*catIndex{}}
	for _, schema := range []string{"main", "temp"} {
		master := "sqlite_schema"
		if schema == "temp" {
			master = "sqlite_temp_schema"
		}
		res, err := r.query("SELECT name, sql FROM " + master +
			" WHERE type = 'table' AND (name NOT LIKE 'sqlite_%' OR name = 'sqlite_sequence') ORDER BY name;")
		if err != nil {
			return err
		}
		for _, row := range res.Rows() {
			t := &catTable{name: row.String("name"), temp: schema == "temp", byName: map[string]*catColumn{}}
			t.autoinc = strings.Contains(strings.ToUpper(row.String("sql")), "AUTOINCREMENT")
			cols, err := r.query("SELECT name, type, \"notnull\", pk FROM pragma_table_info($1, $2) ORDER BY cid;", t.name, schema)
			if err != nil {
				return err
			}
			var pk []*catColumn
			for _, c := range cols.Rows() {
				col := &catColumn{name: c.String("name"), declType: c.String("type"), notNull: c.Int32("notnull") != 0,
					pk: int(c.Int32("pk"))}
				col.aff = columnAffinity(col.declType)
				t.cols = append(t.cols, col)
				t.byName[strings.ToLower(col.name)] = col
				if col.pk > 0 {
					pk = append(pk, col)
				}
			}
			ordered := make([]string, len(pk))
			for _, c := range pk {
				if c.pk-1 < len(ordered) {
					ordered[c.pk-1] = strings.ToLower(c.name)
				}
			}
			t.pkCols = ordered
			if len(pk) == 1 && strings.EqualFold(pk[0].declType, "INTEGER") {
				t.ipk = strings.ToLower(pk[0].name)
			}
			idx, err := r.query("SELECT name, \"unique\", origin, partial FROM pragma_index_list($1, $2) ORDER BY seq DESC;", t.name, schema)
			if err != nil {
				return err
			}
			for _, ir := range idx.Rows() {
				ci := &catIndex{name: ir.String("name"), table: t.name, unique: ir.Int32("unique") != 0,
					origin: ir.String("origin"), partial: ir.Int32("partial") != 0}
				xi, err := r.query("SELECT cid, name, \"desc\", key FROM pragma_index_xinfo($1, $2) ORDER BY seqno;", ci.name, schema)
				if err != nil {
					return err
				}
				for _, x := range xi.Rows() {
					if x.Int32("key") == 0 {
						continue
					}
					name := ""
					if x.Int32("cid") >= 0 {
						name = strings.ToLower(x.String("name"))
					}
					ci.cols = append(ci.cols, name)
					ci.desc = append(ci.desc, x.Int32("desc") != 0)
				}
				t.indexes = append(t.indexes, ci)
				cat.indexes[strings.ToLower(ci.name)] = ci
			}
			// A temporary table hides an ordinary table of the same name, as in SQLite.
			cat.tables[strings.ToLower(t.name)] = t
		}
	}
	r.cat = cat
	return nil
}

// planRow is a row of EXPLAIN QUERY PLAN.
type planRow struct {
	id, parent int
	detail     string
}

// explain returns SQLite's plan for a request (SQLite text, unbound parameters).
func (r *refDB) explain(sql string) ([]planRow, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res, err := r.query("EXPLAIN QUERY PLAN " + sql)
	if err != nil {
		return nil, err
	}
	rows := make([]planRow, 0, res.Len())
	for _, row := range res.Rows() {
		rows = append(rows, planRow{id: int(row.At(0).Int32()), parent: int(row.At(1).Int32()), detail: row.At(3).String()})
	}
	return rows, nil
}
