# bfbackup: the backup agent of the game server (docs/operations.md § 4).
# The game server (scratch image) has no pg_dump: this container does the work. It reads its
# settings from the game database (table backup_settings, written by the web admin, page
# "Backups"), backs up the database and the game files with restic to the destination chosen
# there, tests a restore every week into a throwaway PostgreSQL started inside the container,
# and writes its results back to the database (backup_runs, backup_agent); the game server
# exports them in /metrics.
#
# Same PostgreSQL major as the game database: pg_dump 18 reads PostgreSQL 13 to 18. restic and
# rclone are static binaries copied from their official images, at pinned versions.
FROM restic/restic:0.20.0 AS restic
FROM rclone/rclone:1.75.2 AS rclone

FROM postgres:18.6-alpine
RUN apk add --no-cache jq
COPY --from=restic /usr/bin/restic /usr/local/bin/restic
COPY --from=rclone /usr/local/bin/rclone /usr/local/bin/rclone
COPY bfbackup.sh /usr/local/bin/bfbackup
# State (restic cache, restore tests) and staging of the game files copied from S3: owned by the
# postgres user (uid 70), so that a new Docker volume mounted there inherits that owner.
# /backup: mount point of a "local" destination (a disk or a share mounted on the host).
RUN chmod 0755 /usr/local/bin/bfbackup \
 && install -d -o postgres -g postgres -m 0700 /var/lib/bfbackup \
 && install -d -o postgres -g postgres -m 0700 /stage /stage/overlay /stage/files \
 && install -d -o postgres -g postgres -m 0700 /backup
# initdb refuses to run as root, and the agent needs no privilege.
USER postgres
ENTRYPOINT ["/usr/local/bin/bfbackup"]
