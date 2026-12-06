#!/usr/bin/env bash
# Loads a SQLite file (a copy of the oracle database) into the Go server of the bench, server
# stopped meanwhile, then waits for it to answer again (it restarts even if the load fails).
#   sqlite, s3: the file replaces gme.sqlite in the bfdb volume (the database stays SQLite in S3
#               mode: only the game files come from the bucket);
#   pg:         "bfserver import-sqlite -replace" into the PostgreSQL database of the stack.
# The file enters the containers by "docker cp", never through the shared mount.
#   load-db.sh path/to/gme.sqlite
source "$(dirname "$0")/lib.sh"
src=$1
[ -f "$src" ] || { echo "load-db.sh: $src missing" >&2; exit 2; }
compose_go stop bfserver >/dev/null 2>&1
if [ "$BENCH_MODE" = pg ]; then
    # TMPDIR: the import's working copy, in /data/db (writable by the image's user).
    cid=$(docker create --network "$BENCH_NET" -e TMPDIR=/data/db -e BF_LOG_LEVEL=warn \
        -e DATABASE_URL="postgres://bf:${BF_PG_PASSWORD:-bf}@postgres:5432/bf?sslmode=disable" \
        "bfserver:$BENCH_TAG" import-sqlite -replace /data/db/import.sqlite)
    docker cp "$src" "$cid:/data/db/import.sqlite" >/dev/null
else
    cid=$(docker create -v "${BENCH_PROJECT}_bfdb:/data/db" alpine:3.23 sh -c \
        'rm -f /data/db/gme.sqlite /data/db/gme.sqlite-wal /data/db/gme.sqlite-shm && mv /data/db/new.sqlite /data/db/gme.sqlite && chown -R 65532:65532 /data/db')
    docker cp "$src" "$cid:/data/db/new.sqlite" >/dev/null
fi
docker start -a "$cid"
status=$?
docker rm -v "$cid" >/dev/null
compose_go start bfserver >/dev/null 2>&1
wait_go || status=1
exit $status
