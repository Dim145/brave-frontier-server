package db

// Port of gimuserver/db/DatabaseInterface.cpp/.h: building of the SELECT,
// UPDATE, INSERT OR IGNORE … RETURNING *, upsert and DELETE queries from
// cells. The SQL text produced is the C++ one, to the character.
//
//	db.DatabaseInterface.Read(ctx, d, "user_info",
//		db.Data("level"), db.Lookup("id", userID))

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// DatabaseInterface holds the static methods of db::DatabaseInterface.
var DatabaseInterface databaseInterface

type databaseInterface struct{}

// Read reads rows (DatabaseInterface::read): the Data cells give the
// columns, the Lookup/LookupIn cells the WHERE (none: the whole
// table). Affected is the number of rows.
func (databaseInterface) Read(ctx context.Context, d Database, table string, cells ...Cell) (InterfaceResult[Result], error) {
	data := cellsFor(cells, UseData)
	lookup := lookupCells(cells)
	if err := validate(d, table, data); err != nil {
		return InterfaceResult[Result]{}, err
	}

	selectSQL := "SELECT " + joinNames(data)
	var binds Cells
	whereSQL, err := buildWhere(d, lookup, 1, &binds)
	if err != nil {
		return InterfaceResult[Result]{}, err
	}
	sql := selectSQL + " FROM " + table
	if len(lookup) > 0 {
		sql += " WHERE " + whereSQL
	}
	sql += ";"

	res, err := execCells(ctx, d, sql, binds)
	if err != nil {
		return InterfaceResult[Result]{}, err
	}
	return InterfaceResult[Result]{Data: res, Affected: int64(res.Len())}, nil
}

// Update modifies rows (DatabaseInterface::update): the Data cells give
// the SET, the Lookup/LookupIn cells the WHERE (none: the whole
// table). Affected is affectedRows().
func (databaseInterface) Update(ctx context.Context, d Database, table string, cells ...Cell) (InterfaceResult[struct{}], error) {
	data := cellsFor(cells, UseData)
	lookup := lookupCells(cells)
	if err := validate(d, table, data); err != nil {
		return InterfaceResult[struct{}]{}, err
	}

	var setSQL strings.Builder
	for i, c := range data {
		if i > 0 {
			setSQL.WriteString(", ")
		}
		setSQL.WriteString(c.Name + " = $" + strconv.Itoa(i+1))
	}
	var binds Cells
	whereSQL, err := buildWhere(d, lookup, len(data)+1, &binds)
	if err != nil {
		return InterfaceResult[struct{}]{}, err
	}
	sql := "UPDATE " + table + " SET " + setSQL.String()
	if len(lookup) > 0 {
		sql += " WHERE " + whereSQL
	}
	sql += ";"

	res, err := execCells(ctx, d, sql, append(slices.Clip(data), binds...))
	if err != nil {
		return InterfaceResult[struct{}]{}, err
	}
	return InterfaceResult[struct{}]{Affected: res.AffectedRows()}, nil
}

// Insert inserts a row (DatabaseInterface::insert): INSERT OR IGNORE …
// RETURNING *. Lookup cells are ignored. Data holds the inserted row;
// Affected is the number of rows returned, or affectedRows() when SQLite
// inserted none.
func (databaseInterface) Insert(ctx context.Context, d Database, table string, cells ...Cell) (InterfaceResult[Result], error) {
	data := cellsFor(cells, UseData)
	if err := validate(d, table, data); err != nil {
		return InterfaceResult[Result]{}, err
	}

	sql := "INSERT OR IGNORE INTO " + table +
		" (" + joinNames(data) + ") VALUES (" + placeholders(len(data)) + ") RETURNING *;"

	res, err := execCells(ctx, d, sql, data)
	if err != nil {
		return InterfaceResult[Result]{}, err
	}
	affected := int64(res.Len())
	if res.Empty() {
		affected = res.AffectedRows()
	}
	return InterfaceResult[Result]{Data: res, Affected: affected}, nil
}

// Upsert inserts a row or merges it on a conflict on conflict
// (DatabaseInterface::upsert): the columns of accumulate are added up
// (col = col + excluded.col), the other columns outside the conflict replaced;
// with no column to assign, DO NOTHING. Affected is affectedRows().
func (databaseInterface) Upsert(ctx context.Context, d Database, table string, cells Cells, conflict Keys, accumulate Keys) (InterfaceResult[struct{}], error) {
	data := cellsFor(cells, UseData)
	if err := validate(d, table, data); err != nil {
		return InterfaceResult[struct{}]{}, err
	}
	if len(conflict) == 0 {
		logger(d).Error("Upsert without a conflict target on table: " + table)
		return InterfaceResult[struct{}]{}, ErrUpsertWithoutConflict
	}

	// The columns of the conflict target identify the row: never reassigned.
	var setSQL strings.Builder
	for _, c := range data {
		key := c.Name
		if slices.Contains(conflict, key) {
			continue
		}
		if setSQL.Len() > 0 {
			setSQL.WriteString(", ")
		}
		if slices.Contains(accumulate, key) {
			setSQL.WriteString(key + " = " + key + " + excluded." + key)
		} else {
			setSQL.WriteString(key + " = excluded." + key)
		}
	}
	action := "NOTHING"
	if setSQL.Len() > 0 {
		action = "UPDATE SET " + setSQL.String()
	}
	sql := "INSERT INTO " + table +
		" (" + joinNames(data) + ") VALUES (" + placeholders(len(data)) + ")" +
		" ON CONFLICT(" + strings.Join(conflict, ", ") + ") DO " + action + ";"

	res, err := execCells(ctx, d, sql, data)
	if err != nil {
		return InterfaceResult[struct{}]{}, err
	}
	return InterfaceResult[struct{}]{Affected: res.AffectedRows()}, nil
}

// Remove deletes rows (DatabaseInterface::remove). At least one
// Lookup/LookupIn cell is needed: no deletion of the whole table.
func (databaseInterface) Remove(ctx context.Context, d Database, table string, cells ...Cell) (InterfaceResult[struct{}], error) {
	lookup := lookupCells(cells)
	if err := validate(d, table, lookup); err != nil {
		return InterfaceResult[struct{}]{}, err
	}
	var binds Cells
	whereSQL, err := buildWhere(d, lookup, 1, &binds)
	if err != nil {
		return InterfaceResult[struct{}]{}, err
	}
	sql := "DELETE FROM " + table + " WHERE " + whereSQL + ";"

	res, err := execCells(ctx, d, sql, binds)
	if err != nil {
		return InterfaceResult[struct{}]{}, err
	}
	return InterfaceResult[struct{}]{Affected: res.AffectedRows()}, nil
}

// validate is DatabaseInterface::validate. cells is the mandatory part
// (data for read/update/insert, predicates for remove).
func validate(d Database, table string, cells Cells) error {
	if isNilDatabase(d) || table == "" || len(cells) == 0 {
		logger(d).Error(fmt.Sprintf("Invalid database interface call: db=%d, table='%s', cells_empty=%d",
			b2i(!isNilDatabase(d)), table, b2i(len(cells) == 0)))
		return ErrInvalidCall
	}
	return nil
}

// buildWhere is DatabaseInterface::buildWhere. It numbers the $n starting from
// from and appends to binds the cells to bind in that order, IN lists
// expanded.
func buildWhere(d Database, lookup Cells, from int, binds *Cells) (string, error) {
	var sql strings.Builder
	placeholder := from
	for _, c := range lookup {
		if sql.Len() > 0 {
			sql.WriteString(" AND ")
		}
		if c.Use != UseLookupIn {
			sql.WriteString(c.Name + " = $" + strconv.Itoa(placeholder))
			placeholder++
			*binds = append(*binds, c)
			continue
		}
		if len(c.List) == 0 {
			logger(d).Error("Empty IN list for column: " + c.Name)
			return "", ErrEmptyInList
		}
		sql.WriteString(c.Name + " IN (")
		for i, v := range c.List {
			if i > 0 {
				sql.WriteString(", ")
			}
			sql.WriteString("$" + strconv.Itoa(placeholder))
			placeholder++
			*binds = append(*binds, Lookup(c.Name, v))
		}
		sql.WriteString(")")
	}
	return sql.String(), nil
}

// execCells binds the cells in order (DatabaseInterface::bind) and
// executes the query.
//
// Identical to the C++: a cell without a value throws invalid_argument during
// binding; the SqlBinder, destroyed while the exception propagates, still
// executes the query with the parameters already bound, without reading the result
// (but an error rolls back a transaction). We do the same before returning
// ErrValueLessCell.
func execCells(ctx context.Context, d Database, sql string, cells Cells) (Result, error) {
	args := make([]any, 0, len(cells))
	for _, c := range cells {
		if c.Value == nil {
			logger(d).Error("Cannot bind value-less database cell: " + c.Name)
			_, _ = d.Exec(ctx, sql, args...)
			return Result{}, ErrValueLessCell
		}
		args = append(args, c.Value)
	}
	return d.Exec(ctx, sql, args...)
}

// cellsFor is getCellsFor<Use>, the cells of a role, in order.
func cellsFor(cells Cells, use Use) Cells {
	var out Cells
	for _, c := range cells {
		if c.Use == use {
			out = append(out, c)
		}
	}
	return out
}

// lookupCells is getLookupCells, the predicates (equality and IN) in order.
func lookupCells(cells Cells) Cells {
	var out Cells
	for _, c := range cells {
		if c.Use == UseLookup || c.Use == UseLookupIn {
			out = append(out, c)
		}
	}
	return out
}

func joinNames(cells Cells) string {
	var b strings.Builder
	for i, c := range cells {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(c.Name)
	}
	return b.String()
}

// placeholders: "$1, $2, … $n".
func placeholders(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if i > 1 {
			b.WriteString(", ")
		}
		b.WriteString("$" + strconv.Itoa(i))
	}
	return b.String()
}

func isNilDatabase(d Database) bool {
	switch x := d.(type) {
	case nil:
		return true
	case *DB:
		return x == nil
	case *Tx:
		return x == nil
	}
	return false
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}
