# The tools of PostgreSQL, and curl for backups of ClickHouse.
FROM postgres:18-bookworm
RUN apt-get update && apt-get install -y --no-install-recommends curl && rm -rf /var/lib/apt/lists/*
RUN install -d -o postgres -g postgres /backup
COPY backup/run.sh /usr/local/bin/app-backup
RUN chmod 755 /usr/local/bin/app-backup
USER postgres
ENTRYPOINT ["app-backup"]
