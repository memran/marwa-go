#!/bin/sh
# Restores the database from a backup, on this server or a new one.
#
#   sudo deploy/restore.sh                      lists the backups
#   sudo deploy/restore.sh latest               everything up to the last change that was saved
#   sudo deploy/restore.sh "2026-12-25 14:30Z"  as it was at that time
#   ... --analytics                             also ClickHouse, from its last daily copy
#   ... --from before-TIME                      from the backups made before an earlier restore
#   ... --yes                                   does not ask
#
# The present database is kept in a volume *_postgresql-before-TIME, which is
# never removed by itself. With --analytics, ClickHouse is replaced for good. Files
# (the volume *_files) are not part of this; see deploy/README.md.
set -eu
cd "$(dirname "$0")/.."
get() { sed -n "s/^$1=//p" .env | tail -1; }
dir=$(get BACKUP_POSTGRESQL); [ -d "$dir" ] || { echo "restore: no backups in '$dir'; see BACKUP_POSTGRESQL in .env" >&2; exit 1; }
target=; analytics=; yes=; set=$dir
while [ $# -gt 0 ]; do
  case $1 in --analytics) analytics=1;; --yes) yes=1;; --from) set=$dir/${2:-}; [ -d "$set/base" ] || { echo "restore: $set is not a set of backups" >&2; exit 1; }; shift;;
    -*) echo "restore: unknown option $1" >&2; exit 1;; *) target=$1;; esac
  shift
done
for old in "$dir"/before-*; do [ ! -d "$old" ] || [ "$set" != "$dir" ] || echo "Backups from before an earlier restore: --from ${old##*/}"; done
copies=$(cd "$set/base" 2>/dev/null && ls -d ./*Z 2>/dev/null | sed 's,./,,' | sort)
[ -n "$copies" ] || { echo "restore: there is no complete backup in $set/base" >&2; exit 1; }
ls "$set"/wal/* >/dev/null 2>&1 || { echo "restore: there are no changes in $set/wal" >&2; exit 1; }
[ -n "$target" ] || { echo "Full copies, each good for any later time:"; echo "$copies"; exit 0; }

# The last full copy before the wanted time.
base=
if [ "$target" = latest ]; then base=$(echo "$copies" | tail -1)
else
  when=$(date -u -d "$target" +%Y%m%dT%H%M%SZ); target=$(date -u -d "$target" '+%F %T+00')
  for c in $copies; do [ "$(printf '%s\n%s\n' "$c" "$when" | sort | head -1)" = "$c" ] && base=$c; done
  [ -n "$base" ] || { echo "restore: the oldest backup is of $(echo "$copies" | head -1)" >&2; exit 1; }
fi
copy=
if [ -n "$analytics" ]; then
  for c in "$(get BACKUP_CLICKHOUSE)"/app-*.zip; do [ ! -e "$c" ] || copy=${c##*/}; done
  [ -n "$copy" ] || { echo "restore: there is no copy of ClickHouse" >&2; exit 1; }
fi
echo "This replaces the database with the backup of $base plus changes up to: $target."
echo "Valkey and NATS start empty. The present database is kept in a volume."
[ -z "$copy" ] || echo "It also DELETES the present ClickHouse data and restores $copy."
if [ -z "$yes" ]; then printf 'Continue? (yes) '; read -r a; [ "$a" = yes ] || exit 1; fi

project=$(docker compose config --format json | sed -n 's/^ *"name": "\(.*\)",$/\1/p' | head -1)
image=postgres:18-bookworm; data=/var/lib/postgresql/18/docker
saved=; volume=${project}_postgresql-data; before=${project}_postgresql-before-$(date -u +%Y%m%dT%H%M%SZ)
docker compose down
run() { docker run --rm -i --user root -v "$volume:/var/lib/postgresql" "$@"; }

if docker volume inspect "$volume" >/dev/null 2>&1; then
  docker volume create "$before" >/dev/null
  run -v "$before:/before" --entrypoint sh "$image" -c 'cp -a /var/lib/postgresql/. /before/ && find /var/lib/postgresql -mindepth 1 -delete'
  echo "The database as it was is in the volume $before."; saved=1
fi
# Recovery runs alone, so that nothing connects before it is finished.
failed() {
  [ -z "$saved" ] || { run -v "$before:/before:ro" --entrypoint sh "$image" -c 'find /var/lib/postgresql -mindepth 1 -delete; cp -a /before/. /var/lib/postgresql/' && echo "restore: failed; the database is as it was before" >&2; }
  exit 1
}
run -v "$set:/backup:ro" -e BASE="$base" -e DATA="$data" -e TARGET="$target" --entrypoint bash "$image" -s <<'END' || failed
set -euo pipefail
mkdir -p "$DATA"; tar -xzf "/backup/base/$BASE/base.tar.gz" -C "$DATA"; mkdir -p "$DATA/pg_wal"; tar -xzf "/backup/base/$BASE/pg_wal.tar.gz" -C "$DATA/pg_wal"
rm -f "$DATA"/standby.signal "$DATA"/postmaster.pid; touch "$DATA/recovery.signal"
# The newest changes are in a file that is not complete yet.
mkdir -p /tmp/wal; cp /backup/wal/* /tmp/wal/; for f in /tmp/wal/*.partial; do [ ! -e "$f" ] || [ -e "${f%.partial}" ] || mv "$f" "${f%.partial}"; done
chown -R postgres:postgres /var/lib/postgresql /tmp/wal; chmod 700 "$DATA"
printf 'local all all trust\n' > /tmp/hba; echo "max_connections = 500" > /tmp/conf
options=(-c config_file=/tmp/conf -c hba_file=/tmp/hba -c listen_addresses= -c max_wal_senders=10 -c hot_standby=on -c "restore_command=cp /tmp/wal/%f %p" -c recovery_target_action=promote)
[ "$TARGET" = latest ] || options+=(-c "recovery_target_time=$TARGET")
gosu postgres /usr/lib/postgresql/18/bin/pg_ctl -D "$DATA" -w -t 86400 -l /tmp/log start -o "$(printf '%q ' "${options[@]}")" >/dev/null || { tail -20 /tmp/log; exit 1; }
q() { gosu postgres psql -U postgres -d "${2:-app}" -XqAt -v ON_ERROR_STOP=1 -c "$1"; }
# PostgreSQL also gives up here if the changes end before the wanted time.
until [ "$(q 'SELECT pg_is_in_recovery()' 2>/dev/null)" = f ]; do
  gosu postgres /usr/lib/postgresql/18/bin/pg_ctl -D "$DATA" status >/dev/null || { grep -E 'FATAL|PANIC|last completed transaction' /tmp/log | tail -5; exit 1; }; sleep 1
done
grep -E 'last completed transaction|recovery stopping' /tmp/log || true
q "SELECT pg_drop_replication_slot(slot_name) FROM pg_replication_slots" >/dev/null
q CHECKPOINT
gosu postgres /usr/lib/postgresql/18/bin/pg_ctl -D "$DATA" -w -m fast stop >/dev/null
END

# What these hold belongs to the database as it was.
for v in nats-data valkey-data; do docker volume rm "${project}_$v" >/dev/null 2>&1 || true; done
# Backups start anew, since the changes of the past cannot be mixed with those to
# come. The old ones stay together, so that this can be repeated.
if [ "$set" = "$dir" ] || [ -d "$dir/base" ]; then
  old=$dir/before-$(date -u +%Y%m%dT%H%M%SZ); mkdir "$old"; for d in base wal; do [ ! -d "$dir/$d" ] || mv "$dir/$d" "$old/"; done
  chown -R 999:999 "$old"; echo "The backups so far are in $old. Remove them once you are sure."
fi

if [ -n "$analytics" ]; then
  docker volume rm "${project}_clickhouse-data" >/dev/null 2>&1 || true
  docker compose up -d --no-deps clickhouse
  # On an empty volume a temporary server comes first, on the loopback address only.
  n=0; until docker compose exec -T clickhouse sh -c 'clickhouse-client --host "$(hostname -i | cut -d" " -f1)" --user app --password "$CLICKHOUSE_PASSWORD" -q "SELECT 1"' >/dev/null 2>&1; do
    n=$((n + 1)); [ $n -lt 90 ] || { echo "restore: ClickHouse does not start; the database itself is restored" >&2; exit 1; }; sleep 1; done
  docker compose exec -T clickhouse sh -c "clickhouse-client --user app --password \"\$CLICKHOUSE_PASSWORD\" -q \"RESTORE DATABASE app FROM File('/backup/$copy') SETTINGS allow_different_database_def=1, allow_non_empty_tables=1\""
fi
echo "Restored. Start the platform with: docker compose up -d"
