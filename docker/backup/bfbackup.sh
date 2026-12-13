#!/bin/sh
# bfbackup: backup agent of the game server (docs/operations.md § 4, docs/web/backups.md).
#
# The web admin ("Backups" page) writes the settings into the game database; this agent reads
# them every BF_BACKUP_POLL seconds and does the work with restic:
#   - backups, every interval_s: the database (pg_dump, custom format, uncompressed so that
#     restic deduplicates and compresses it), the balance overlay and, if chosen, the other game
#     files, each as a restic snapshot (tags database, overlay, files); then the retention policy
#     (restic forget, prune once a day);
#   - a restore test every restore_interval_s: the latest database snapshot restored into a
#     throwaway PostgreSQL started inside this container (tables and players counted against the
#     numbers recorded at backup time), the latest overlay snapshot restored and its files
#     counted, and restic check reading back check_percent % of the data;
#   - the requests of the admin ("Back up now", "Test restore now", "Check destination").
# Results go to backup_runs, the heartbeat to backup_agent; the game server exports them in
# /metrics. The contract (tables, columns, JSON details) is in docs/web/backups.md.
#
# Environment (docker/prod/compose.backup.yaml passes the game server's values):
#   DATABASE_URL         the game database (PostgreSQL only)
#   BF_STORAGE           local or s3, like the game server
#   BF_S3_ENDPOINT, BF_S3_BUCKET, BF_S3_PREFIX, BF_S3_ACCESS_KEY, BF_S3_SECRET_KEY,
#   BF_S3_REGION, BF_S3_SECURE, BF_S3_BUCKET_LOOKUP
#                        the game bucket (BF_STORAGE=s3), only read
#   BF_BALANCE_ROOT      the overlay, relative to the bucket prefix          ./balance
#   BF_BACKUP_POLL       seconds between two reads of settings and requests  30
#   BF_BACKUP_RETRY      seconds before a failed scheduled backup is retried 900
#   BF_BACKUP_HOST       host name written in the snapshots                  bfbackup
# BF_STORAGE=local: the overlay and the game files are mounted read-only at /stage/overlay and
# /stage/files. A "local" destination is a folder under /backup (a disk or share mounted there).
set -u
umask 077

VERSION=1
STATE=/var/lib/bfbackup
POLL=${BF_BACKUP_POLL:-30}
RETRY=${BF_BACKUP_RETRY:-900}
HOST=${BF_BACKUP_HOST:-bfbackup}
US=$(printf '\037')
RUN=$(mktemp -d)
LOG=$RUN/cmd.log
OUT=$RUN/out.json

log() { printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*"; }
now() { date +%s; }

# sql STATEMENT [-v name=value]...: one statement on the game database, rows on stdout, fields
# separated by \037. The statement goes through stdin, where psql replaces :'name' with the
# quoted value and :name with the raw value (numbers only).
sql() {
	_stmt=$1
	shift
	printf '%s\n' "$_stmt" | psql -X -q -At -F "$US" -v ON_ERROR_STOP=1 -d "$DB_URL" "$@"
}

# setup_db: DB_URL is DATABASE_URL without its password, which goes into a 0600 pgpass file
# instead of the command lines of psql and pg_dump (visible to ps).
setup_db() {
	DB_URL=$DATABASE_URL
	_pw=$(printf '%s' "$DATABASE_URL" | sed -n 's|^[a-z]*://[^:/@]*:\([^@]*\)@.*|\1|p')
	[ -n "$_pw" ] || return 0
	case $_pw in
	*%*) _pw=$(printf '%s' "$_pw" | sed 's/%\([0-9A-Fa-f][0-9A-Fa-f]\)/\\x\1/g' | xargs -0 printf '%b') ;;
	esac
	printf '*:*:*:*:%s\n' "$(printf '%s' "$_pw" | sed 's/\\/\\\\/g; s/:/\\:/g')" >"$RUN/pgpass"
	export PGPASSFILE="$RUN/pgpass"
	DB_URL=$(printf '%s' "$DATABASE_URL" | sed 's|^\([a-z]*://[^:/@]*\):[^@]*@|\1@|')
}

# errtext: the end of the last command's output, for the run's error column, without progress
# lines and Go stack frames.
errtext() {
	grep -v -E '^[[:space:]]|^\[[0-9:]+\]|^(main|runtime|github\.com|golang\.org)[./]' "$LOG" 2>/dev/null |
		tail -n 8 | cut -c1-400
}

# human BYTES: 12.3 MB.
human() { awk -v b="$1" 'BEGIN { split("B KB MB GB TB", u, " "); i = 1; while (b >= 1000 && i < 5) { b /= 1000; i++ }; if (i == 1) printf "%d %s", b, u[i]; else printf "%.1f %s", b, u[i] }'; }

# r ARGS...: restic on the destination of the settings (apply_settings).
r() {
	# shellcheck disable=SC2086 # RESTIC_OPTS holds several options
	restic --cache-dir "$STATE/cache" $RESTIC_OPTS "$@"
}

# --- Runs and heartbeat -----------------------------------------------------------------------

# run_start KIND CAUSE: creates a running row; sets RUN_ID.
run_start() {
	RUN_ID=$(sql "INSERT INTO backup_runs (kind, cause, started_at, finished_at, status, summary, details, error) VALUES (:'kind', :'cause', :now, 0, 'running', '', '{}', '') RETURNING id" \
		-v kind="$1" -v cause="$2" -v now="$(now)") || RUN_ID=0
}

# run_finish STATUS SUMMARY DETAILS ERROR: closes the row of RUN_ID, then trims the history.
run_finish() {
	LAST_STATUS=$1
	[ "$RUN_ID" -gt 0 ] 2>/dev/null || return 0
	sql "UPDATE backup_runs SET finished_at = :now, status = :'st', summary = :'sum', details = :'det', error = :'err' WHERE id = :id" \
		-v now="$(now)" -v st="$1" -v sum="$2" -v det="$3" -v err="$4" -v id="$RUN_ID" ||
		log "could not record the result of run $RUN_ID"
	sql "DELETE FROM backup_runs WHERE id <= (SELECT max(id) - 1000 FROM backup_runs)" >/dev/null 2>&1
}

# repo_state STATUS ERROR: the destination's state, sent by the heartbeat.
repo_state() {
	printf '%s' "$1" >"$RUN/repo_status"
	printf '%s' "$2" >"$RUN/repo_error"
	now >"$RUN/repo_checked_at"
}

heartbeat() {
	sql "INSERT INTO backup_agent (id, last_seen, version, tools, sources, settings_revision, repo_status, repo_error, repo_checked_at) VALUES (1, :now, :'ver', :'tools', :'src', :rev, :'rs', :'re', :rc) ON CONFLICT (id) DO UPDATE SET last_seen = EXCLUDED.last_seen, version = EXCLUDED.version, tools = EXCLUDED.tools, sources = EXCLUDED.sources, settings_revision = EXCLUDED.settings_revision, repo_status = EXCLUDED.repo_status, repo_error = EXCLUDED.repo_error, repo_checked_at = EXCLUDED.repo_checked_at" \
		-v now="$(now)" -v ver="$VERSION" -v tools="$TOOLS" -v src="$SOURCES" \
		-v rev="$(cat "$RUN/revision" 2>/dev/null || echo 0)" \
		-v rs="$(cat "$RUN/repo_status" 2>/dev/null || echo unknown)" \
		-v re="$(cat "$RUN/repo_error" 2>/dev/null)" \
		-v rc="$(cat "$RUN/repo_checked_at" 2>/dev/null || echo 0)" >/dev/null
}

# --- Settings ---------------------------------------------------------------------------------

read_settings() {
	_row=$(sql "SELECT enabled, dest_kind, dest_url, dest_bucket, dest_path, dest_region, dest_bucket_lookup, dest_user, dest_secret, repo_password, item_database, item_overlay, item_files, interval_s, keep_last, keep_daily, keep_weekly, keep_monthly, restore_interval_s, check_percent, revision FROM backup_settings WHERE id = 1") || return 1
	[ -n "$_row" ] || return 1
	IFS=$US read -r S_ENABLED S_KIND S_URL S_BUCKET S_PATH S_REGION S_LOOKUP S_USER S_SECRET S_PASSWORD \
		S_DB S_OVERLAY S_FILES S_INTERVAL S_KEEP_LAST S_KEEP_DAILY S_KEEP_WEEKLY S_KEEP_MONTHLY \
		S_RESTORE_INTERVAL S_CHECK_PERCENT S_REVISION <<EOF
$_row
EOF
}

# apply_settings: restic's environment for the destination of the settings. Secrets go through
# the environment and a 0600 file, never through the command line.
apply_settings() {
	unset AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_DEFAULT_REGION RESTIC_REST_USERNAME RESTIC_REST_PASSWORD
	RESTIC_OPTS=""
	case $S_KIND in
	s3)
		RESTIC_REPOSITORY="s3:${S_URL%/}/$S_BUCKET${S_PATH:+/$S_PATH}"
		export AWS_ACCESS_KEY_ID="$S_USER" AWS_SECRET_ACCESS_KEY="$S_SECRET" AWS_DEFAULT_REGION="${S_REGION:-us-east-1}"
		RESTIC_OPTS="-o s3.bucket-lookup=${S_LOOKUP:-auto} -o s3.region=${S_REGION:-us-east-1}"
		;;
	rest)
		RESTIC_REPOSITORY="rest:${S_URL%/}/"
		if [ -n "$S_USER" ]; then
			export RESTIC_REST_USERNAME="$S_USER" RESTIC_REST_PASSWORD="$S_SECRET"
		fi
		;;
	local)
		case /$S_PATH/ in
		*/../* | //) return 1 ;;
		esac
		RESTIC_REPOSITORY="/backup/$S_PATH"
		;;
	*) return 1 ;;
	esac
	[ -n "$S_PASSWORD" ] || return 1
	export RESTIC_REPOSITORY
	printf '%s' "$S_PASSWORD" >"$RUN/password"
	export RESTIC_PASSWORD_FILE="$RUN/password"
}

# setup_sources: where the overlay and the game files are read (rclone remote "src" for S3).
setup_sources() {
	BAL=${BF_BALANCE_ROOT:-./balance}
	BAL=${BAL#./}
	BAL=${BAL#/}
	BAL=${BAL%/}
	SRC_OVERLAY=""
	SRC_FILES=""
	FILES_EXCLUDE=""
	case ${BF_STORAGE:-local} in
	s3)
		_ep=${BF_S3_ENDPOINT:-}
		case $_ep in
		http://* | https://*) ;;
		*) if [ "${BF_S3_SECURE:-true}" = false ]; then _ep="http://$_ep"; else _ep="https://$_ep"; fi ;;
		esac
		export RCLONE_CONFIG=/dev/null RCLONE_CONFIG_SRC_TYPE=s3 RCLONE_CONFIG_SRC_PROVIDER=Other \
			RCLONE_CONFIG_SRC_ENDPOINT="$_ep" RCLONE_CONFIG_SRC_REGION="${BF_S3_REGION:-us-east-1}" \
			RCLONE_CONFIG_SRC_ACCESS_KEY_ID="${BF_S3_ACCESS_KEY:-}" RCLONE_CONFIG_SRC_SECRET_ACCESS_KEY="${BF_S3_SECRET_KEY:-}"
		if [ "${BF_S3_BUCKET_LOOKUP:-auto}" = dns ]; then
			export RCLONE_CONFIG_SRC_FORCE_PATH_STYLE=false
		else
			export RCLONE_CONFIG_SRC_FORCE_PATH_STYLE=true
		fi
		_root="src:${BF_S3_BUCKET:-}"
		_pfx=$(printf '%s' "${BF_S3_PREFIX:-}" | sed 's:^/*::; s:/*$::')
		[ -n "$_pfx" ] && _root="$_root/$_pfx"
		SRC_OVERLAY="$_root/$BAL"
		SRC_FILES=$_root
		FILES_EXCLUDE="/$BAL/**"
		SOURCES="database: postgres; overlay: ${SRC_OVERLAY#src:}; files: ${SRC_FILES#src:} (without $BAL/)"
		;;
	*)
		SOURCES="database: postgres; overlay: /stage/overlay (mounted); files: /stage/files (mounted)"
		;;
	esac
}

# --- Destination ------------------------------------------------------------------------------

# rt ARGS...: restic with a 2-minute limit (restic retries an unreachable destination for about
# 15 minutes, during which the page's requests would wait).
rt() {
	# shellcheck disable=SC2086 # RESTIC_OPTS holds several options
	timeout 120 restic --cache-dir "$STATE/cache" $RESTIC_OPTS "$@"
}

# ensure_repo CAUSE: opens the destination's repository, creates it if it does not exist.
ensure_repo() {
	run_start repo_check "$1"
	_init=false
	rt cat config >/dev/null 2>"$LOG"
	_rc=$?
	if [ $_rc -eq 10 ]; then
		log "destination: no repository yet, creating it"
		if rt init >"$LOG" 2>&1; then _init=true; _rc=0; else _rc=1; fi
	fi
	if [ $_rc -eq 0 ]; then
		_n=$(rt snapshots --json 2>"$LOG" | jq length) || _n=0
		repo_state ok ""
		log "destination: ready, $_n snapshot(s)"
		# A new or empty repository gets a backup and a restore test right away.
		if [ "${_n:-0}" -eq 0 ]; then FRESH=1; fi
		run_finish ok "destination ready, $_n snapshot(s)$([ $_init = true ] && echo ', repository created')" \
			"{\"repo\":{\"snapshots\":${_n:-0},\"initialized\":$_init}}" ""
		return 0
	fi
	_err=$(errtext)
	[ $_rc -eq 12 ] && _err="wrong repository password. $_err"
	case $_rc in 124 | 130 | 143) _err="no answer from the destination within 2 minutes. $_err" ;; esac
	repo_state error "$_err"
	log "destination: unusable (restic exit $_rc)"
	run_finish error "destination unusable" "{}" "$_err"
	return 1
}

# --- Backup -----------------------------------------------------------------------------------

backup_database() {
	_t0=$(now)
	_tables=$(sql "SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_type = 'BASE TABLE'" 2>"$LOG") &&
		_users=$(sql "SELECT count(*) FROM user_info" 2>"$LOG") || {
		ITEM_ERR="database unreadable: $(errtext)"
		return 1
	}
	if ! r backup --host "$HOST" --tag database --tag "tables=$_tables" --tag "users=$_users" \
		--stdin-filename bf.dump --json --stdin-from-command -- \
		pg_dump --dbname="$DB_URL" --format=custom --compress=0 >"$OUT" 2>"$LOG"; then
		ITEM_ERR="pg_dump or restic failed: $(errtext)"
		return 1
	fi
	# shellcheck disable=SC2046 # word splitting wanted: one field per word
	set -- $(jq -r 'select(.message_type == "summary") | "\(.snapshot_id[0:8]) \(.total_bytes_processed)"' "$OUT")
	[ $# -eq 2 ] || {
		ITEM_ERR="no summary from restic"
		return 1
	}
	ITEM_JSON="\"database\":{\"snapshot\":\"$1\",\"bytes\":$2,\"tables\":$_tables,\"users\":$_users,\"seconds\":$(($(now) - _t0))}"
	ITEM_SUMMARY="database $(human "$2"), $_users player(s)"
}

# backup_tree NAME SOURCE EXCLUDE: copies SOURCE (rclone remote; empty: already mounted) into
# /stage/NAME, then backs it up.
backup_tree() {
	_name=$1
	_dir=/stage/$1
	_t0=$(now)
	if [ -n "$2" ]; then
		set -- sync "$2" "$_dir" --fast-list --checkers 8 --transfers 4 --s3-no-check-bucket ${3:+--exclude "$3"}
		if ! rclone "$@" >"$LOG" 2>&1; then
			if grep -q "directory not found" "$LOG"; then
				# Nothing under that prefix: an empty overlay.
				find "$_dir" -mindepth 1 -delete 2>/dev/null
			else
				ITEM_ERR="copy from the game bucket failed: $(errtext)"
				return 1
			fi
		fi
	fi
	if ! r backup --host "$HOST" --tag "$_name" --json "$_dir" >"$OUT" 2>"$LOG"; then
		ITEM_ERR="restic failed: $(errtext)"
		return 1
	fi
	# shellcheck disable=SC2046 # word splitting wanted: one field per word
	set -- $(jq -r 'select(.message_type == "summary") | "\(.snapshot_id[0:8]) \(.total_files_processed) \(.total_bytes_processed)"' "$OUT")
	[ $# -eq 3 ] || {
		ITEM_ERR="no summary from restic"
		return 1
	}
	ITEM_JSON="\"$_name\":{\"snapshot\":\"$1\",\"files\":$2,\"bytes\":$3,\"seconds\":$(($(now) - _t0))}"
	ITEM_SUMMARY="$_name $2 file(s), $(human "$3")"
}

# retention: restic forget with the settings' policy, on this agent's snapshots; prune (which
# frees the space) at most once a day. keep_last 0: no retention (append-only destination, whose
# old snapshots are removed on its side).
retention() {
	[ "$S_KEEP_LAST" -gt 0 ] || return 0
	set -- forget --host "$HOST" --keep-last "$S_KEEP_LAST"
	[ "$S_KEEP_DAILY" -gt 0 ] && set -- "$@" --keep-daily "$S_KEEP_DAILY"
	[ "$S_KEEP_WEEKLY" -gt 0 ] && set -- "$@" --keep-weekly "$S_KEEP_WEEKLY"
	[ "$S_KEEP_MONTHLY" -gt 0 ] && set -- "$@" --keep-monthly "$S_KEEP_MONTHLY"
	_prune=0
	if [ $(($(now) - $(cat "$STATE/last_prune" 2>/dev/null || echo 0))) -ge 86400 ]; then
		set -- "$@" --prune
		_prune=1
	fi
	r "$@" >"$LOG" 2>&1 || return 1
	[ $_prune = 1 ] && now >"$STATE/last_prune"
	return 0
}

# do_backup CAUSE
do_backup() {
	run_start backup "$1"
	log "backup: start (run $RUN_ID, $1)"
	_items=""
	_sum=""
	_errs=""
	for _it in database overlay files; do
		case $_it in
		database) [ "$S_DB" = 1 ] || continue ;;
		overlay) [ "$S_OVERLAY" = 1 ] || continue ;;
		files) [ "$S_FILES" = 1 ] || continue ;;
		esac
		ITEM_JSON=""
		ITEM_SUMMARY=""
		ITEM_ERR=""
		case $_it in
		database) backup_database ;;
		overlay) backup_tree overlay "$SRC_OVERLAY" "" ;;
		files) backup_tree files "$SRC_FILES" "$FILES_EXCLUDE" ;;
		esac
		if [ -n "$ITEM_JSON" ]; then
			_items="$_items${_items:+,}$ITEM_JSON"
			_sum="$_sum${_sum:+; }$ITEM_SUMMARY"
		else
			_errs="$_errs${_errs:+
}$_it: $ITEM_ERR"
			log "backup: $_it failed"
		fi
	done
	if [ -z "$_errs" ] && ! retention; then
		_errs="retention (restic forget) failed: $(errtext)
(An append-only destination refuses deletions: set \"Keep last\" to 0 and remove old snapshots on its side.)"
	fi
	_repo=""
	if _n=$(r snapshots --json 2>/dev/null | jq length) && _b=$(r stats --mode raw-data --json 2>/dev/null | jq '.total_size'); then
		_repo=",\"repo\":{\"snapshots\":$_n,\"bytes\":$_b}"
	fi
	if [ -z "$_errs" ]; then
		log "backup: done: $_sum"
		run_finish ok "$_sum" "{\"items\":{$_items}$_repo}" ""
	else
		run_finish error "${_sum:-nothing backed up}" "{\"items\":{$_items}$_repo}" "$_errs"
	fi
}

# --- Restore test -----------------------------------------------------------------------------

# latest TAG: "id time tag tag…" of the latest snapshot of this agent with that tag, or nothing.
latest() {
	r snapshots --json --host "$HOST" --tag "$1" --latest 1 2>"$LOG" |
		jq -r 'sort_by(.time) | last // empty | "\(.short_id) \(.time | sub("\\.[0-9]+"; "") | try fromdateiso8601 catch 0) \(.summary.total_files_processed // 0) \((.tags // []) | join(" "))"'
}

# tagval NAME TAGS...: the value of NAME=value among the tags.
tagval() {
	_k=$1
	shift
	for _t in "$@"; do
		case $_t in "$_k"=*) printf '%s' "${_t#*=}" && return 0 ;; esac
	done
	printf '%s' 0
}

restore_database() {
	# shellcheck disable=SC2046 # word splitting wanted: one field per word
	set -- $(latest database)
	[ $# -ge 2 ] || {
		ITEM_ERR="no database snapshot $(errtext)"
		return 1
	}
	_id=$1
	_time=$2
	shift 3
	_et=$(tagval tables "$@")
	_eu=$(tagval users "$@")
	_w=$WORK
	r dump "$_id" /bf.dump >"$_w/bf.dump" 2>"$LOG" || {
		ITEM_ERR="restic dump failed: $(errtext)"
		return 1
	}
	if ! { initdb -D "$_w/pg" -U postgres --auth=trust --locale=C --encoding=UTF8 --no-sync &&
		pg_ctl -D "$_w/pg" -l "$_w/pg.log" -w -o "-c listen_addresses='' -c unix_socket_directories='$_w' -c fsync=off -c full_page_writes=off -c synchronous_commit=off -c shared_buffers=32MB" start; } >"$LOG" 2>&1; then
		ITEM_ERR="throwaway PostgreSQL did not start: $(errtext)"
		return 1
	fi
	PG_RUNNING=1
	if ! { createdb -h "$_w" -U postgres -T template0 --locale=C --encoding=UTF8 bf &&
		pg_restore -h "$_w" -U postgres -d bf --no-owner --no-privileges --exit-on-error "$_w/bf.dump"; } >"$LOG" 2>&1; then
		ITEM_ERR="pg_restore failed: $(errtext)"
		return 1
	fi
	_rt=$(psql -X -At -h "$_w" -U postgres -d bf -c "SELECT count(*) FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'" 2>"$LOG") &&
		_ru=$(psql -X -At -h "$_w" -U postgres -d bf -c "SELECT count(*) FROM user_info" 2>"$LOG") || {
		ITEM_ERR="restored database unreadable: $(errtext)"
		return 1
	}
	ITEM_JSON="\"database\":{\"snapshot\":\"$_id\",\"snapshot_time\":$_time,\"tables\":$_rt,\"users\":$_ru,\"expected_tables\":$_et,\"expected_users\":$_eu}"
	ITEM_SUMMARY="database $_id: $_rt tables, $_ru player(s)"
	if [ "$_rt" != "$_et" ]; then
		ITEM_ERR="$_rt tables restored, $_et at backup time"
		return 1
	fi
	if [ "$_eu" -gt 0 ] && [ "$_ru" -eq 0 ]; then
		ITEM_ERR="no player restored, $_eu at backup time"
		return 1
	fi
}

restore_overlay() {
	# shellcheck disable=SC2046 # word splitting wanted: one field per word
	set -- $(latest overlay)
	[ $# -ge 3 ] || {
		ITEM_ERR="no overlay snapshot $(errtext)"
		return 1
	}
	_id=$1
	_ef=$3
	r restore "$_id" --target "$WORK/overlay" >"$LOG" 2>&1 || {
		ITEM_ERR="restic restore failed: $(errtext)"
		return 1
	}
	_rf=$(find "$WORK/overlay" -type f | wc -l)
	ITEM_JSON="\"overlay\":{\"snapshot\":\"$_id\",\"files\":$_rf,\"expected_files\":$_ef}"
	ITEM_SUMMARY="overlay $_id: $_rf file(s)"
	[ "$_rf" -eq "$_ef" ] || {
		ITEM_ERR="$_rf overlay file(s) restored, $_ef at backup time"
		return 1
	}
}

stop_pg() {
	if [ "${PG_RUNNING:-0}" = 1 ]; then
		pg_ctl -D "$WORK/pg" -m immediate -w stop >/dev/null 2>&1
		PG_RUNNING=0
	fi
}

# do_restore_test CAUSE
do_restore_test() {
	run_start restore_test "$1"
	log "restore test: start (run $RUN_ID, $1)"
	WORK=$STATE/restore
	rm -rf "$WORK"
	mkdir -p "$WORK"
	_parts=""
	_sum=""
	_errs=""
	for _it in database overlay; do
		case $_it in
		database) [ "$S_DB" = 1 ] || continue ;;
		overlay) [ "$S_OVERLAY" = 1 ] || continue ;;
		esac
		ITEM_JSON=""
		ITEM_SUMMARY=""
		ITEM_ERR=""
		"restore_$_it"
		_rc=$?
		[ "$_it" = database ] && stop_pg
		[ -n "$ITEM_JSON" ] && _parts="$_parts${_parts:+,}$ITEM_JSON" && _sum="$_sum${_sum:+; }$ITEM_SUMMARY"
		if [ $_rc -ne 0 ]; then
			_errs="$_errs${_errs:+
}$_it: $ITEM_ERR"
			log "restore test: $_it failed"
		fi
	done
	rm -rf "$WORK"
	_pct=$S_CHECK_PERCENT
	if [ "$_pct" -gt 0 ]; then
		r check --read-data-subset="$_pct%" >"$LOG" 2>&1
	else
		r check >"$LOG" 2>&1
	fi
	if [ $? -eq 0 ]; then _ok=true; else
		_ok=false
		_errs="$_errs${_errs:+
}restic check: $(errtext)"
	fi
	_parts="$_parts${_parts:+,}\"check\":{\"percent\":$_pct,\"ok\":$_ok}"
	_sum="$_sum${_sum:+; }check $([ $_ok = true ] && echo ok || echo FAILED)"
	if [ -z "$_errs" ]; then
		log "restore test: done: $_sum"
		run_finish ok "$_sum" "{$_parts}" ""
	else
		run_finish error "$_sum" "{$_parts}" "$_errs"
	fi
}

# --- Main loop --------------------------------------------------------------------------------

# due KIND INTERVAL RETRY: true if the latest run of KIND started INTERVAL seconds ago or more
# (RETRY seconds if it failed), or if there is none.
due() {
	_last=$(sql "SELECT started_at, status FROM backup_runs WHERE kind = :'k' ORDER BY id DESC LIMIT 1" -v k="$1") || return 1
	[ -z "$_last" ] && return 0
	_started=${_last%%"$US"*}
	_status=${_last#*"$US"}
	_age=$(($(now) - _started))
	[ "$_status" = running ] && return 1
	[ "$_status" = error ] && [ "$_age" -ge "$3" ] && return 0
	[ "$_age" -ge "$2" ]
}

handle_request() { # REQUEST_ID KIND
	RUN_ID=0
	case $2 in
	backup) do_backup manual ;;
	restore_test) do_restore_test manual ;;
	repo_check) ensure_repo manual ;;
	*) log "unknown request kind: $2" ;;
	esac
	sql "UPDATE backup_requests SET run_id = :rid WHERE id = :id" -v rid="${RUN_ID:-0}" -v id="$1" >/dev/null
}

[ -n "${DATABASE_URL:-}" ] || {
	log "FATAL: DATABASE_URL is empty: bfbackup supports the PostgreSQL database only"
	exit 1
}
mkdir -p "$STATE/cache"
setup_db
TOOLS="restic $(restic version | awk '{print $2}'), pg_dump $(pg_dump --version | awk '{print $NF}'), rclone $(rclone version 2>/dev/null | awk 'NR == 1 {print $2}')"
setup_sources
log "bfbackup $VERSION ($TOOLS); $SOURCES"

# The tables come with the game server's migrations: wait for them.
_waited=0
until sql "SELECT revision FROM backup_settings WHERE id = 1" >/dev/null 2>"$LOG"; do
	[ $((_waited % 60)) -eq 0 ] && log "waiting for the game database and its backup tables: $(grep -m 1 -E 'ERROR|FATAL|error' "$LOG" | cut -c1-300)"
	sleep 5
	_waited=$((_waited + 5))
done
sql "UPDATE backup_runs SET status = 'error', finished_at = :now, error = 'interrupted (agent restarted)' WHERE status = 'running'" -v now="$(now)" >/dev/null
sql "DELETE FROM backup_requests WHERE taken_at > 0 AND taken_at < :old" -v old=$(($(now) - 90 * 86400)) >/dev/null
printf unknown >"$RUN/repo_status"

(while :; do
	heartbeat 2>/dev/null || log "heartbeat: database unreachable"
	sleep 30
done) &
HEARTBEAT=$!
trap 'kill $HEARTBEAT 2>/dev/null; stop_pg; log "stopped"; exit 0' TERM INT

APPLIED=-1
FRESH=0
LAST_STATUS=""
while :; do
	if read_settings 2>"$LOG"; then
		_reqs=$(sql "UPDATE backup_requests SET taken_at = :now WHERE taken_at = 0 RETURNING id, kind" -v now="$(now)" 2>"$LOG")
		if [ -z "$S_KIND" ] || ! apply_settings; then
			# Not configured: requests are taken and dropped (the page shows them without a run).
			[ -n "$_reqs" ] && log "requests dropped: backups are not configured"
		elif [ "$S_ENABLED" != 1 ]; then
			# Configured but disabled: only "Check destination".
			printf '%s\n' "$_reqs" | while IFS=$US read -r _rid _rkind; do
				[ "$_rkind" = repo_check ] && handle_request "$_rid" "$_rkind"
			done
		else
			printf '%s' "$S_REVISION" >"$RUN/revision"
			if [ "$S_REVISION" != "$APPLIED" ]; then
				log "settings revision $S_REVISION"
				ensure_repo schedule
				APPLIED=$S_REVISION
			elif [ "$(cat "$RUN/repo_status")" = error ] &&
				[ $(($(now) - $(cat "$RUN/repo_checked_at" 2>/dev/null || echo 0))) -ge 300 ]; then
				ensure_repo schedule
			fi
			if [ -n "$_reqs" ]; then
				printf '%s\n' "$_reqs" >"$RUN/requests"
				while IFS=$US read -r _rid _rkind; do
					[ -n "$_rid" ] && handle_request "$_rid" "$_rkind"
				done <"$RUN/requests"
			fi
			if [ "$(cat "$RUN/repo_status")" = ok ]; then
				if [ "$FRESH" = 1 ] || due backup "$S_INTERVAL" "$RETRY"; then
					do_backup schedule
				fi
				if { [ "$FRESH" = 1 ] && [ "$LAST_STATUS" = ok ]; } || { [ -n "$(sql "SELECT id FROM backup_runs WHERE kind = 'backup' AND status = 'ok' LIMIT 1")" ] &&
					due restore_test "$S_RESTORE_INTERVAL" "$S_RESTORE_INTERVAL"; }; then
					do_restore_test schedule
				fi
				FRESH=0
			elif due backup "$S_INTERVAL" "$RETRY"; then
				# Destination unusable: the due backup is recorded as failed (alert, admin page).
				run_start backup schedule
				run_finish error "destination unusable" "{}" "$(cat "$RUN/repo_error")"
			fi
		fi
	else
		log "settings unreadable: $(tail -n 1 "$LOG")"
	fi
	sleep "$POLL" &
	wait $!
done
