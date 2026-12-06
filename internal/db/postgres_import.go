package db

// Import of a SQLite database (the C++ oracle's or a Go server's) into a PostgreSQL
// database: schema migrated first, then all tables copied as is, rowid included
// (the natural order of the rows stays SQLite's), and the identity sequences
// realigned on sqlite_sequence (AUTOINCREMENT counters) and the largest ids. All
// of it in one transaction: on error, nothing is imported.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// ImportOptions holds the settings of ImportSQLite.
type ImportOptions struct {
	// Replace: the PostgreSQL database already has data; it is replaced. Without it,
	// an already initialized database is rejected.
	Replace bool
	// Log: the log (slog.Default() otherwise).
	Log *slog.Logger
}

// ImportReport describes what was copied.
type ImportReport struct {
	Tables int
	Rows   int64
}

// ImportSQLite copies the SQLite database path into the PostgreSQL database d
// (OpenPostgres). The SQLite database must have all the server's migrations (otherwise:
// migrate it first by starting the SQLite server, or "bfserver migrate", on it). The
// Go extension tables may be missing (oracle database): they then stay empty.
func ImportSQLite(ctx context.Context, path string, d *DB, opts ImportOptions) (ImportReport, error) {
	var rep ImportReport
	log := opts.Log
	if log == nil {
		log = slog.Default()
	}
	pc, ok := d.conn.(*pgConnection)
	if !ok {
		return rep, errors.New("import-sqlite: the target database is not PostgreSQL")
	}
	// A copy (database and WAL) in a temporary directory: the source may be in WAL
	// mode in a read-only directory, and it is never modified.
	tmp, err := os.MkdirTemp("", "bf-import-")
	if err != nil {
		return rep, err
	}
	defer os.RemoveAll(tmp)
	copyPath := filepath.Join(tmp, "source.sqlite")
	for _, suffix := range []string{"", "-wal"} {
		if err := copyFile(path+suffix, copyPath+suffix); err != nil {
			if suffix != "" && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return rep, fmt.Errorf("SQLite database %s: %w", path+suffix, err)
		}
	}
	src, err := openSqlite3Connection(copyPath)
	if err != nil {
		return rep, fmt.Errorf("SQLite database %s: %w", path, err)
	}
	defer src.close()
	query := func(sql string, args ...any) (Result, error) {
		params, err := bindValues(args)
		if err != nil {
			return Result{}, err
		}
		res, err := src.execSql(sql, params)
		if err != nil {
			return Result{}, err
		}
		return Result{impl: res}, nil
	}

	// All the server's migrations, in the source.
	var all []migrationEntry
	registerMigrations(&all)
	done, err := query("SELECT hash FROM migration_status;")
	if err != nil {
		return rep, fmt.Errorf("SQLite database without migration_status: %w", err)
	}
	have := map[string]bool{}
	for _, row := range done.Rows() {
		have[row.String("hash")] = true
	}
	var missing []string
	for _, m := range all {
		if !have[m.name] {
			missing = append(missing, m.name)
		}
	}
	if len(missing) > 0 {
		return rep, fmt.Errorf("the SQLite database lacks %d server migration(s) (including %s): first run the server"+
			" in SQLite mode (or \"bfserver migrate\") on it", len(missing), missing[0])
	}

	// Go extension (migration_extensions.go): a source without the extension tables
	// (oracle database, older Go server) imports; these tables stay empty and the target
	// keeps its own tracking of the extension migrations. A source that has this
	// tracking must have all the extension migrations.
	srcTables := map[string]bool{}
	listed, err := query("SELECT name FROM sqlite_master WHERE type = 'table';")
	if err != nil {
		return rep, err
	}
	for _, row := range listed.Rows() {
		srcTables[row.String("name")] = true
	}
	if srcTables[ExtensionStatusTable] {
		extDone, err := query("SELECT hash FROM " + ExtensionStatusTable + ";")
		if err != nil {
			return rep, err
		}
		have := map[string]bool{}
		for _, row := range extDone.Rows() {
			have[row.String("hash")] = true
		}
		for _, name := range extensionMigrationNames() {
			if !have[name] {
				return rep, fmt.Errorf("the SQLite database lacks the extension migration %s: first run the server"+
					" in SQLite mode (or \"bfserver migrate\") on it", name)
			}
		}
	}

	// The target: already initialized? Then schema migrated (the computed values of the
	// migrations are replaced by the copied data).
	d.lock <- struct{}{}
	initialized := false
	if res, err := pc.run("SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema()" +
		" AND table_name = 'migration_status'"); err == nil && len(res) == 1 && len(res[0].rows) == 1 {
		if cnt, err := pc.run("SELECT count(*) FROM migration_status"); err == nil && string(cnt[0].rows[0][0]) != "0" {
			initialized = true
		}
	}
	d.release()
	if initialized && !opts.Replace {
		return rep, errors.New("the PostgreSQL database already has data: -replace to replace it")
	}
	if err := d.Migrate(ctx, refMigrationEnv()); err != nil {
		return rep, fmt.Errorf("PostgreSQL migrations: %w", err)
	}

	cat := pc.tr.ref.catalog()
	var tables []*catTable
	absent := map[string]bool{} // extension tables the source does not have
	for _, t := range cat.tables {
		if t.temp {
			continue
		}
		if !srcTables[t.name] && IsExtensionTable(t.name) {
			absent[t.name] = true
		}
		tables = append(tables, t)
	}
	// sqlite_sequence first: the triggers of the INTEGER PRIMARY KEY tables then
	// find the source's counters there and do not change them.
	slices.SortFunc(tables, func(a, b *catTable) int {
		if (a.name == "sqlite_sequence") != (b.name == "sqlite_sequence") {
			if a.name == "sqlite_sequence" {
				return -1
			}
			return 1
		}
		return strings.Compare(a.name, b.name)
	})

	d.lock <- struct{}{}
	defer d.release()
	if _, err := pc.run("BEGIN"); err != nil {
		return rep, err
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = pc.run("ROLLBACK")
		}
	}()
	var names []string
	for _, t := range tables {
		// The target's tracking of extension migrations stays if the source has none:
		// its schema already has them (Migrate above).
		if absent[t.name] && t.name == ExtensionStatusTable {
			continue
		}
		names = append(names, pgIdent(t.name))
	}
	if _, err := pc.run("TRUNCATE " + strings.Join(names, ", ") + " RESTART IDENTITY"); err != nil {
		return rep, fmt.Errorf("TRUNCATE: %w", err)
	}
	for _, t := range tables {
		if absent[t.name] {
			what := "left empty"
			if t.name == ExtensionStatusTable {
				what = "PostgreSQL database tracking kept"
			}
			log.Info(fmt.Sprintf("import-sqlite: %s missing from the source (Go extension), %s", t.name, what))
			continue
		}
		n, err := importTable(query, pc, t)
		if err != nil {
			return rep, fmt.Errorf("table %s: %w", t.name, err)
		}
		rep.Tables++
		rep.Rows += n
		log.Info(fmt.Sprintf("import-sqlite: %s, %d row(s)", t.name, n))
	}
	// The hidden rowid of the tables without INTEGER PRIMARY KEY: the sequence restarts
	// after the largest (INTEGER PRIMARY KEY tables follow sqlite_sequence, copied).
	for _, t := range tables {
		if t.ipk != "" {
			continue
		}
		col := pgRowidColumn
		sql := "SELECT setval(pg_get_serial_sequence(" + pgQuote(pgIdent(t.name)) + ", " + pgQuote(col) + "), GREATEST(m, 1), m > 0)" +
			" FROM (SELECT COALESCE(max(" + pgIdent(col) + "), 0) AS m FROM " + pgIdent(t.name) + ") bf_m"
		if _, err := pc.run(sql); err != nil {
			return rep, fmt.Errorf("sequence of %s: %w", t.name, err)
		}
	}
	if _, err := pc.run("COMMIT"); err != nil {
		return rep, err
	}
	committed = true
	pc.tr.reset()
	return rep, nil
}

// importTable copies a table, rowid included, in batches of rows.
func importTable(query func(string, ...any) (Result, error), pc *pgConnection, t *catTable) (int64, error) {
	cols := make([]string, 0, len(t.cols)+1)
	sel := make([]string, 0, len(t.cols)+1)
	if t.ipk == "" {
		cols = append(cols, pgRowidColumn)
		sel = append(sel, "rowid")
	}
	for _, c := range t.cols {
		cols = append(cols, pgIdent(c.name))
		// typeof() keeps the storage class of each value.
		sel = append(sel, `"`+strings.ReplaceAll(c.name, `"`, `""`)+`"`)
	}
	var typeofs []string
	for _, s := range sel {
		typeofs = append(typeofs, "typeof("+s+")")
	}
	rows, err := query("SELECT " + strings.Join(sel, ", ") + ", " + strings.Join(typeofs, ", ") +
		" FROM \"" + strings.ReplaceAll(t.name, `"`, `""`) + "\" ORDER BY rowid;")
	if err != nil {
		return 0, err
	}
	affs := make([]affinity, 0, len(cols))
	if t.ipk == "" {
		affs = append(affs, affInteger)
	}
	for _, c := range t.cols {
		affs = append(affs, c.aff)
	}
	head := "INSERT INTO " + pgIdent(t.name) + " (" + strings.Join(cols, ", ") + ") OVERRIDING SYSTEM VALUE VALUES "
	var b strings.Builder
	n := 0
	flush := func() error {
		if n == 0 {
			return nil
		}
		_, err := pc.run(head + b.String())
		b.Reset()
		n = 0
		return err
	}
	var total int64
	nc := len(cols)
	for _, row := range rows.Rows() {
		if n > 0 {
			b.WriteString(", ")
		}
		b.WriteString("(")
		for i := 0; i < nc; i++ {
			if i > 0 {
				b.WriteString(", ")
			}
			lit, err := importLiteral(row.At(i), row.At(nc+i).String(), affs[i])
			if err != nil {
				return total, fmt.Errorf("column %s: %w", cols[i], err)
			}
			b.WriteString(lit)
		}
		b.WriteString(")")
		n++
		total++
		if n >= 500 {
			if err := flush(); err != nil {
				return total, err
			}
		}
	}
	return total, flush()
}

// importLiteral turns a SQLite value (drogon text and storage class) into a
// PostgreSQL literal for a column of this affinity.
func importLiteral(f Field, storage string, aff affinity) (string, error) {
	if f.IsNull() {
		return "NULL", nil
	}
	s := f.String()
	switch storage {
	case "integer":
		if aff == affText {
			return pgQuote(s), nil
		}
		return s, nil
	case "real":
		v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return "", err
		}
		switch aff {
		case affText:
			return pgQuote(sqliteRealText(v)), nil
		case affInteger:
			if v != math.Trunc(v) {
				return "", fmt.Errorf("real %s in an INTEGER column", s)
			}
			return strconv.FormatFloat(v, 'f', -1, 64), nil
		}
		return "CAST(" + strconv.FormatFloat(v, 'g', 17, 64) + " AS DOUBLE PRECISION)", nil
	case "text":
		if aff == affInteger || aff == affReal || aff == affNumeric {
			if n, ok := sqliteNumeric(s); ok {
				return n, nil
			}
			return "", fmt.Errorf("text %q in a numeric column", s)
		}
		if strings.IndexByte(s, 0) >= 0 {
			return "", fmt.Errorf("text with a null byte")
		}
		return pgQuote(s), nil
	case "blob":
		if aff == affText {
			return pgQuote(s), nil
		}
		return pgBlob(s), nil
	}
	return "", fmt.Errorf("unknown storage class %q", storage)
}

func copyFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
