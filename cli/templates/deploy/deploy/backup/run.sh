#!/bin/bash
# Keeps /backup so that the database can be restored to any moment of the last
# days: a full copy every BACKUP_EVERY seconds, and all changes in between,
# which arrive within moments. ClickHouse, if it is used, gets a daily copy only.
#   /backup/base/TIME/   base.tar.gz, pg_wal.tar.gz, start (first WAL file needed)
#   /backup/wal/         the changes
set -uo pipefail
every=${BACKUP_EVERY:-86400} keep=${BACKUP_KEEP:-7} dir=/backup
mkdir -p $dir/base $dir/wal || exit 1
say() { echo "$(date -u +%FT%TZ) $*"; }
sql() { psql "$DATABASE_URL" -XqAt -v ON_ERROR_STOP=1 -c "$1"; }

stream() {
  while :; do
    # After a failover the new primary has no slot, and might have dropped
    # changes that are not here yet: only a new full copy is sure to be complete.
    if [ "$(sql "SELECT count(*) FROM pg_replication_slots WHERE slot_name = 'app_backup'")" = 0 ]; then
      pg_receivewal -d "$DATABASE_URL" --slot=app_backup --create-slot --if-not-exists && touch $dir/base/needed
    fi
    pg_receivewal -d "$DATABASE_URL" -D $dir/wal --slot=app_backup --synchronous --no-loop
    say "changes not received, will repeat"; sleep 2
  done
}

full() {
  local name; name=$(date -u +%Y%m%dT%H%M%SZ)
  local new=$dir/base/$name.part start
  # What made this copy necessary counts until it is complete, also over a crash.
  touch $dir/base/incomplete; rm -rf $dir/base/*.part $dir/base/needed
  start=$(sql "SELECT pg_walfile_name(pg_current_wal_lsn())") || return 1
  pg_basebackup -d "$DATABASE_URL" -D "$new" -Ft -z -X stream --checkpoint=fast || return 1
  echo "$start" > "$new/start" && sync && mv "$new" "$dir/base/$name" || return 1
  rm $dir/base/incomplete
  # Drop the oldest, and the changes that no copy needs any more.
  ls -d $dir/base/*Z | head -n -"$keep" | xargs -r rm -rf
  pg_archivecleanup $dir/wal "$(cat "$(ls -d $dir/base/*Z | head -1)/start")"
  say "full copy $name, $(du -sh "$dir/base/$name" | cut -f1)"
}

analytics() {
  [ "${BACKUP_ANALYTICS:-false}" = true ] && [ -n "${CLICKHOUSE_HTTP:-}" ] || return 0
  local name; name=app-$(date -u +%Y%m%dT%H%M%SZ).zip
  curl -sS --fail-with-body --max-time 21600 -H "X-ClickHouse-User: app" -H "X-ClickHouse-Key: $CLICKHOUSE_PASSWORD" \
    "$CLICKHOUSE_HTTP" --data-binary "BACKUP DATABASE app TO File('/backup/$name')" || return 1
  say "ClickHouse copy $name"
}

trap 'kill $(jobs -p) 2>/dev/null; exit 0' TERM INT
until sql 'SELECT 1' >/dev/null 2>&1; do say "waiting for the database"; sleep 5 & wait $!; done
stream &
sleep 3
while :; do
  last=$(ls -d $dir/base/*Z 2>/dev/null | tail -1)
  if [ -z "$last" ] || [ -e $dir/base/needed ] || [ -e $dir/base/incomplete ] || [ $(( $(date +%s) - $(stat -c %Y "$last") )) -ge "$every" ]; then
    if full; then analytics || say "ClickHouse was not copied"; else say "full copy failed, will repeat"; sleep 60 & wait $!; fi
  fi
  sleep 10 & wait $!
done
