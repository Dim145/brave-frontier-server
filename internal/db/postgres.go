package db

// PostgreSQL engine (Go extension, BF_DB_DRIVER=postgres): the same SQL as the C++,
// translated at run time, on a PostgreSQL database. See README.md ("PostgreSQL") and
// docs/postgresql.md.

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// OpenPostgres opens a PostgreSQL database (url: postgres://…). As with Open, Migrate
// must be called next. The schema, the data and the bf_* compatibility functions
// live in the current schema of the connection (search_path).
//
// A single connection, serialized like the SQLite one; a single server per database.
func OpenPostgres(url string, opts ...Option) (*DB, error) {
	cfg, err := pgconn.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL: %w", err)
	}
	if cfg.RuntimeParams == nil {
		cfg.RuntimeParams = map[string]string{}
	}
	pgSessionParams(cfg.RuntimeParams)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	conn, err := connectRetry(ctx, cfg)
	if err != nil {
		return nil, err
	}
	ref, err := newRefDB()
	if err != nil {
		conn.Close(context.Background())
		return nil, err
	}
	pc := &pgConnection{cfg: cfg, conn: conn, tr: newTranslator(ref)}
	d := &DB{conn: pc, lock: make(chan struct{}, 1), log: slog.Default()}
	for _, o := range opts {
		o(d)
	}
	pc.log = d.log
	pc.tr.log = d.log
	if _, err := pc.run(pgCompatSQL); err != nil {
		d.Close()
		return nil, fmt.Errorf("PostgreSQL: compatibility functions: %w", err)
	}
	version := conn.ParameterStatus("server_version")
	d.log.Info("PostgreSQL " + version + ": database " + cfg.Database + " on " + cfg.Host)
	if res, err := pc.run("SELECT datcollate, datctype FROM pg_database WHERE datname = current_database()"); err == nil &&
		len(res) == 1 && len(res[0].rows) == 1 {
		coll, ctype := string(res[0].rows[0][0]), string(res[0].rows[0][1])
		if !isCLocale(coll) || !isCLocale(ctype) {
			d.log.Warn("PostgreSQL: the database is not in the C locale (" + coll + ", " + ctype + "): TEXT columns " +
				"compare in \"C\", but lower()/upper() and computed texts follow the database locale")
		}
	}
	return d, nil
}

// pgSessionParams fills in the session settings of the connection.
func pgSessionParams(params map[string]string) {
	// Session settings expected by the translation: dates in UTC (SQLite's "now"),
	// strings without backslash escaping, floats at full precision.
	//
	// Then the timeouts (review 127, 4-04), which the URL can change like the others
	// ("?lock_timeout=5s&statement_timeout=0"): without them, a request waiting on a
	// lock held by another session (ALTER TABLE, LOCK, VACUUM FULL, a psql console
	// left in a transaction) waited forever while holding the only connection, and the
	// whole server with it, /healthz included. lock_timeout follows SQLite's busy_timeout
	// (10 s); statement_timeout bounds every request. The error takes the usual path:
	// the request fails and its transaction is rolled back.
	for k, v := range map[string]string{
		"TimeZone":                    "UTC",
		"DateStyle":                   "ISO, YMD",
		"standard_conforming_strings": "on",
		"extra_float_digits":          "3",
		"client_min_messages":         "warning",
		"application_name":            "bfserver",
		"lock_timeout":                "10s",
		"statement_timeout":           "60s",
	} {
		if _, ok := params[k]; !ok {
			params[k] = v
		}
	}
	// Forced whatever the URL says (review DB-2): every bound value is rendered as a
	// literal by pgQuote, which only doubles quotes; with backslash escapes active, a
	// player's string could close the literal and inject SQL.
	params["standard_conforming_strings"] = "on"
}

func isCLocale(s string) bool {
	switch strings.ToUpper(s) {
	case "C", "POSIX", "C.UTF-8", "C.UTF8":
		return true
	}
	return false
}

// connectRetry: PostgreSQL may start at the same time as the server.
func connectRetry(ctx context.Context, cfg *pgconn.Config) (*pgconn.PgConn, error) {
	var last error
	for {
		conn, err := pgconn.ConnectConfig(ctx, cfg)
		if err == nil {
			return conn, nil
		}
		last = err
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("PostgreSQL: connection failed: %w", last)
		case <-time.After(time.Second):
		}
	}
}

// pgCompatSQL holds the functions that give PostgreSQL SQLite's behaviour (see
// README.md). Recreated at each open.
const pgCompatSQL = `
CREATE OR REPLACE FUNCTION bf_max(VARIADIC a anycompatiblearray) RETURNS anycompatible
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS
$$ SELECT CASE WHEN array_position(a, NULL) IS NOT NULL THEN NULL ELSE (SELECT max(x) FROM unnest(a) AS x) END $$;

CREATE OR REPLACE FUNCTION bf_min(VARIADIC a anycompatiblearray) RETURNS anycompatible
LANGUAGE sql IMMUTABLE PARALLEL SAFE AS
$$ SELECT CASE WHEN array_position(a, NULL) IS NOT NULL THEN NULL ELSE (SELECT min(x) FROM unnest(a) AS x) END $$;

CREATE OR REPLACE FUNCTION bf_random() RETURNS bigint
LANGUAGE sql VOLATILE PARALLEL SAFE AS
$$ SELECT (floor(random() * 18446744073709551614::numeric) - 9223372036854775807)::bigint $$;

CREATE OR REPLACE FUNCTION bf_int(v bigint) RETURNS bigint LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v $$;
CREATE OR REPLACE FUNCTION bf_int(v integer) RETURNS bigint LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v::bigint $$;
CREATE OR REPLACE FUNCTION bf_int(v boolean) RETURNS bigint LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v::int::bigint $$;
CREATE OR REPLACE FUNCTION bf_int(v double precision) RETURNS bigint LANGUAGE sql IMMUTABLE PARALLEL SAFE AS
$$ SELECT CASE WHEN v IS NULL THEN NULL WHEN v <> v THEN 0
  WHEN v >= 9223372036854775807 THEN 9223372036854775807
  WHEN v <= -9223372036854775808 THEN -9223372036854775808 ELSE trunc(v)::bigint END $$;
CREATE OR REPLACE FUNCTION bf_int(v numeric) RETURNS bigint LANGUAGE sql IMMUTABLE PARALLEL SAFE AS
$$ SELECT CASE WHEN v IS NULL THEN NULL WHEN v >= 9223372036854775807 THEN 9223372036854775807
  WHEN v <= -9223372036854775808 THEN -9223372036854775808 ELSE trunc(v)::bigint END $$;
CREATE OR REPLACE FUNCTION bf_int(v text) RETURNS bigint LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE AS $$
DECLARE m text;
BEGIN
  IF v IS NULL THEN RETURN NULL; END IF;
  m := substring(v from '^[ \t\n\r\f\v]*([+-]?[0-9]+)');
  IF m IS NULL THEN RETURN 0; END IF;
  BEGIN
    RETURN m::bigint;
  EXCEPTION WHEN numeric_value_out_of_range THEN
    IF left(m, 1) = '-' THEN RETURN -9223372036854775808; END IF;
    RETURN 9223372036854775807;
  END;
END $$;

CREATE OR REPLACE FUNCTION bf_real(v double precision) RETURNS double precision LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v $$;
CREATE OR REPLACE FUNCTION bf_real(v bigint) RETURNS double precision LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v::double precision $$;
CREATE OR REPLACE FUNCTION bf_real(v integer) RETURNS double precision LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v::double precision $$;
CREATE OR REPLACE FUNCTION bf_real(v numeric) RETURNS double precision LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v::double precision $$;
CREATE OR REPLACE FUNCTION bf_real(v text) RETURNS double precision LANGUAGE sql IMMUTABLE PARALLEL SAFE AS
$$ SELECT COALESCE(substring(v from '^[ \t\n\r\f\v]*([+-]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?)')::double precision, 0) $$;
CREATE OR REPLACE FUNCTION bf_numeric(v anyelement) RETURNS numeric LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT bf_real(v)::numeric $$;

-- Affinité NUMERIC de SQLite sur un texte comparé à un nombre : sa valeur s'il en a la
-- forme, sinon plus grand que tout nombre (un TEXT suit tout INTEGER ou REAL).
CREATE OR REPLACE FUNCTION bf_numaff(v text) RETURNS numeric LANGUAGE sql IMMUTABLE PARALLEL SAFE AS
$$ SELECT CASE WHEN v IS NULL THEN NULL
  WHEN v ~ '^[[:space:]]*[+-]?([0-9]+\.?[0-9]*|\.[0-9]+)([eE][+-]?[0-9]+)?[[:space:]]*$'
  THEN regexp_replace(v, '^[[:space:]]+|[[:space:]]+$', '', 'g')::numeric
  ELSE 'Infinity'::numeric END $$;
CREATE OR REPLACE FUNCTION bf_numaff(v bigint) RETURNS numeric LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v::numeric $$;
CREATE OR REPLACE FUNCTION bf_numaff(v double precision) RETURNS numeric LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v::numeric $$;

-- Texte d'un nombre comme SQLite : entier en décimal, réel en « %!.15g ».
CREATE OR REPLACE FUNCTION bf_text(v bigint) RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v::text $$;
CREATE OR REPLACE FUNCTION bf_text(v integer) RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v::text $$;
CREATE OR REPLACE FUNCTION bf_text(v text) RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v $$;
CREATE OR REPLACE FUNCTION bf_text(v boolean) RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS $$ SELECT v::int::text $$;
CREATE OR REPLACE FUNCTION bf_text(v double precision) RETURNS text LANGUAGE plpgsql IMMUTABLE PARALLEL SAFE AS $$
DECLARE e int; n numeric; s text;
BEGIN
  IF v IS NULL THEN RETURN NULL; END IF;
  IF v = 'Infinity'::double precision THEN RETURN 'Inf'; END IF;
  IF v = '-Infinity'::double precision THEN RETURN '-Inf'; END IF;
  IF v = 0 THEN RETURN '0.0'; END IF;
  e := floor(log(abs(v)::numeric));
  n := round(v::numeric, 14 - e);
  IF abs(n) >= power(10::numeric, e + 1) THEN e := e + 1; n := round(v::numeric, 14 - e); END IF;
  IF e < -4 OR e >= 15 THEN
    s := round(v::numeric / power(10::numeric, e), 14)::text;
    IF position('.' IN s) > 0 THEN s := rtrim(rtrim(s, '0'), '.'); END IF;
    IF position('.' IN s) = 0 THEN s := s || '.0'; END IF;
    RETURN s || 'e' || CASE WHEN e < 0 THEN '-' ELSE '+' END || lpad(abs(e)::text, 2, '0');
  END IF;
  s := n::text;
  IF position('.' IN s) > 0 THEN s := rtrim(rtrim(s, '0'), '.'); END IF;
  IF position('.' IN s) = 0 THEN s := s || '.0'; END IF;
  RETURN s;
END $$;
CREATE OR REPLACE FUNCTION bf_text(v numeric) RETURNS text LANGUAGE sql IMMUTABLE PARALLEL SAFE AS
$$ SELECT CASE WHEN scale(v) = 0 THEN v::text ELSE bf_text(v::double precision) END $$;

-- Valeur de temps de SQLite (date/heure, « now », jour julien, modificateurs), en UTC.
CREATE OR REPLACE FUNCTION bf_timeval(args text[]) RETURNS timestamp LANGUAGE plpgsql STABLE AS $$
DECLARE
  t timestamp; v text; m text; i int; n int; raw numeric; isnum boolean := false; parts text[];
BEGIN
  IF args IS NULL OR coalesce(array_length(args, 1), 0) = 0 THEN v := 'now'; ELSE v := args[1]; END IF;
  IF v IS NULL THEN RETURN NULL; END IF;
  v := btrim(v);
  IF lower(v) = 'now' THEN
    t := statement_timestamp() AT TIME ZONE 'UTC';
  ELSIF v ~ '^[0-9]{4}-[0-9]{2}-[0-9]{2}([ T][0-9]{2}:[0-9]{2}(:[0-9]{2}(\.[0-9]+)?)?)?$' THEN
    BEGIN t := replace(v, 'T', ' ')::timestamp; EXCEPTION WHEN others THEN RETURN NULL; END;
  ELSIF v ~ '^[0-9]{2}:[0-9]{2}(:[0-9]{2}(\.[0-9]+)?)?$' THEN
    BEGIN t := ('2000-01-01 ' || v)::timestamp; EXCEPTION WHEN others THEN RETURN NULL; END;
  ELSIF v ~ '^[+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+)$' THEN
    -- Un nombre : jour julien, ou secondes Unix avec le modificateur « unixepoch » qui suit.
    isnum := true;
    raw := v::numeric;
    BEGIN
      IF coalesce(array_length(args, 1), 1) >= 2 AND lower(btrim(args[2])) = 'unixepoch' THEN
        t := to_timestamp(raw::double precision) AT TIME ZONE 'UTC';
      ELSE
        t := to_timestamp(((raw - 2440587.5) * 86400)::double precision) AT TIME ZONE 'UTC';
      END IF;
    EXCEPTION WHEN others THEN
      RETURN NULL;
    END;
  ELSE
    RETURN NULL;
  END IF;
  FOR i IN 2 .. coalesce(array_length(args, 1), 1) LOOP
    m := lower(btrim(args[i]));
    IF m IS NULL THEN RETURN NULL; END IF;
    IF m = 'unixepoch' THEN
      IF NOT isnum OR i <> 2 THEN RETURN NULL; END IF;
    ELSIF m IN ('utc', 'localtime', 'auto', 'subsec', 'subsecond') THEN
      NULL;
    ELSIF m = 'start of day' THEN
      t := date_trunc('day', t);
    ELSIF m = 'start of month' THEN
      t := date_trunc('month', t);
    ELSIF m = 'start of year' THEN
      t := date_trunc('year', t);
    ELSIF m ~ '^weekday [0-6]$' THEN
      WHILE extract(dow FROM t)::int <> substr(m, 9, 1)::int LOOP t := t + interval '1 day'; END LOOP;
    ELSIF m ~ '^[+-]?[0-9]+ +(month|months|year|years)$' THEN
      -- Comme SQLite : le mois change, le jour reste, et un jour en trop passe au mois
      -- suivant (31 janvier + 1 mois = 3 mars).
      parts := regexp_split_to_array(m, ' +');
      n := parts[1]::int * CASE WHEN parts[2] LIKE 'year%' THEN 12 ELSE 1 END;
      n := extract(year FROM t)::int * 12 + extract(month FROM t)::int - 1 + n;
      t := make_timestamp(n / 12, n % 12 + 1, 1, 0, 0, 0) + (extract(day FROM t)::int - 1) * interval '1 day'
        + (t - date_trunc('day', t));
    ELSIF m ~ '^[+-]?([0-9]+(\.[0-9]*)?|\.[0-9]+) +(day|days|hour|hours|minute|minutes|second|seconds)$' THEN
      parts := regexp_split_to_array(m, ' +');
      t := t + (parts[1] || ' ' || parts[2])::interval;
    ELSE
      RETURN NULL;
    END IF;
  END LOOP;
  RETURN t;
END $$;

CREATE OR REPLACE FUNCTION bf_date(VARIADIC args text[]) RETURNS text LANGUAGE sql STABLE AS
$$ SELECT to_char(bf_timeval(args), 'YYYY-MM-DD') $$;
CREATE OR REPLACE FUNCTION bf_time(VARIADIC args text[]) RETURNS text LANGUAGE sql STABLE AS
$$ SELECT to_char(bf_timeval(args), 'HH24:MI:SS') $$;
CREATE OR REPLACE FUNCTION bf_datetime(VARIADIC args text[]) RETURNS text LANGUAGE sql STABLE AS
$$ SELECT to_char(bf_timeval(args), 'YYYY-MM-DD HH24:MI:SS') $$;
CREATE OR REPLACE FUNCTION bf_unixepoch(VARIADIC args text[]) RETURNS bigint LANGUAGE sql STABLE AS
$$ SELECT floor(extract(epoch FROM bf_timeval(args)))::bigint $$;
CREATE OR REPLACE FUNCTION bf_julianday(VARIADIC args text[]) RETURNS double precision LANGUAGE sql STABLE AS
$$ SELECT (extract(epoch FROM bf_timeval(args)) / 86400 + 2440587.5)::double precision $$;

CREATE OR REPLACE FUNCTION bf_strftime(fmt text, VARIADIC args text[]) RETURNS text LANGUAGE plpgsql STABLE AS $$
DECLARE t timestamp := bf_timeval(args); o text := ''; i int := 1; c text; piece text;
BEGIN
  IF t IS NULL OR fmt IS NULL THEN RETURN NULL; END IF;
  WHILE i <= length(fmt) LOOP
    c := substr(fmt, i, 1);
    IF c = '%' AND i < length(fmt) THEN
      i := i + 1;
      c := substr(fmt, i, 1);
      piece := CASE c
        WHEN 'd' THEN to_char(t, 'DD')
        WHEN 'e' THEN lpad(extract(day FROM t)::int::text, 2, ' ')
        WHEN 'f' THEN to_char(t, 'SS.MS')
        WHEN 'F' THEN to_char(t, 'YYYY-MM-DD')
        WHEN 'H' THEN to_char(t, 'HH24')
        WHEN 'I' THEN to_char(t, 'HH12')
        WHEN 'j' THEN to_char(t, 'DDD')
        WHEN 'J' THEN (extract(epoch FROM t) / 86400 + 2440587.5)::text
        WHEN 'k' THEN lpad(extract(hour FROM t)::int::text, 2, ' ')
        WHEN 'm' THEN to_char(t, 'MM')
        WHEN 'M' THEN to_char(t, 'MI')
        WHEN 'p' THEN to_char(t, 'AM')
        WHEN 's' THEN floor(extract(epoch FROM t))::bigint::text
        WHEN 'S' THEN to_char(t, 'SS')
        WHEN 'T' THEN to_char(t, 'HH24:MI:SS')
        WHEN 'u' THEN extract(isodow FROM t)::int::text
        WHEN 'w' THEN extract(dow FROM t)::int::text
        WHEN 'Y' THEN to_char(t, 'YYYY')
        WHEN '%' THEN '%'
        ELSE NULL END;
      IF piece IS NULL THEN RETURN NULL; END IF;
      o := o || piece;
    ELSE
      o := o || c;
    END IF;
    i := i + 1;
  END LOOP;
  RETURN o;
END $$;
`
