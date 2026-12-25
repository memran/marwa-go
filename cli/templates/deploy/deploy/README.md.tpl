# [[.Name]] on a server of your own

`docker-compose.yml` runs everything on one Linux server:

| Service | |
|---|---|
| `web` | Caddy: the way in, with HTTPS certificates that renew themselves |
| `api` | answers requests[[if .SaaS]] and has the web interface[[end]] |
| `worker` | jobs, scheduled tasks and what modules run in the background |
| `migrate` | brings the database up to date at each start, then ends |
| `postgresql`, `valkey`, `nats` | database, cache and limits, live events and JetStream |
| `clickhouse` | for modules with analytics; only with `--analytics` |
| `backup` | see below |

The databases are in a network without a way out, and none of their ports is open.

## Install

Copy the project to the server, for example to `/opt/[[.Name]]`, and run there:

```sh
sudo sh install.sh                                          # asks
sudo sh install.sh --unattended --domain app.example.com[[if .SaaS]] --admin-email you@example.com[[end]]
```

It installs Docker if it is missing, makes the credentials in `.env`, prepares the directory for backups, opens the ports in `ufw` or `firewalld`, builds and starts everything. For a host name, its DNS entry has to lead to the server first, and ports 80 and 443 have to be reachable.

**Only if `go.mod` has a `replace` line** with a directory of your computer: the server cannot see that directory. Run `go mod vendor -o deploy/vendor` before copying the project, and again after each change there.

**Update:** copy the new version over the old one and run `sudo sh install.sh --unattended` again. Migrations only go forward; to go back, restore a backup.

**On your own computer**, `docker compose up -d --build` does for a try: http://localhost:8070. `go run .` with `compose.dev.yml` is better for development.

## Settings

All are in `.env`; `docker compose run --rm api config` lists what the application understands. Run `docker compose up -d` after a change. `POSTGRES_PASSWORD` and `APP_DB_PASSWORD` count only when the database is created.
[[- if .SaaS]]

- **Mail:** `SMTP_HOST`, `SMTP_PORT`, `SMTP_USER`, `SMTP_PASSWORD`, `MAIL_FROM`, then `MAIL_LOG=false`. Until then mails, with their links, are in `docker compose logs worker`.
- **Only invited people:** `REGISTRATION=false`
- **Another administrator:** `docker compose exec api /app staff:create you@example.com`. In production they need two-step login.
[[- end]]
- **A private network without a public name:** `SITE_ADDRESS=app.lan` and `SITE_TLS=tls internal`, `APP_URL=https://app.lan`, `WEB_HTTP=80`, `WEB_HTTPS=443`. Browsers warn until they trust the certificate of Caddy. Plain HTTP from other machines does not work, because sessions need HTTPS.

## Protocols of your own

A module whose `Run` method listens, for SMPP, HEP or SIP for example, runs in `worker`. Open its port there: `ports: ["2775:2775"]` or `["9060:9060/udp"]`. `install.sh` opens the same ports in the firewall.

For a service that has to start and stop by itself, give the module a command (`app.Commander`) and add a service with `<<: *app` and `command: [NAME]`.

Streams of messages or packets belong into JetStream (`App.NATS`), and large amounts of records into ClickHouse (`CLICKHOUSE_URL`).

## Backups

`backup` makes a full copy of PostgreSQL every day and saves all changes in between within moments. It keeps 7 days (`BACKUP_KEEP`). ClickHouse gets a daily copy, if it is used; remove old ones yourself.

- **Copy the directory to another place** daily. A backup on the server it is made from does not survive that server.
- **Keep `.env` separately.** `SECRETS_KEY` decrypts what is sealed in the database.
- **Files** that modules store are in the volume `[[.Name]]-server_files`, which is not part of this. Use S3 (`S3_BUCKET`), or copy it as well.

```sh
sudo sh deploy/restore.sh                        # lists the backups
sudo sh deploy/restore.sh latest                 # up to the last change
sudo sh deploy/restore.sh "2026-12-25 14:30Z"    # as it was at that time
docker compose up -d
```

The database as it was before stays in a volume `..._postgresql-before-TIME`, and the backups so far in `before-TIME` of the directory. Remove both once you are sure. On a new server, copy the project, `.env` and the backups, run `sudo sh install.sh --unattended --no-start`, then restore.

**Try it** every few months on another server. A backup that was never restored is a hope.
