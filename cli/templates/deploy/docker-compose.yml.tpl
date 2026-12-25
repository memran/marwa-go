# The whole platform on one server. install.sh sets it up; to try it on your own
# machine:   docker compose up -d --build
# Only the database for development: compose.dev.yml.
name: [[.Name]]-server

x-defaults: &defaults
  restart: unless-stopped
  networks: [internal]
  logging:
    driver: json-file
    options: { max-size: 20m, max-file: "5" }

x-check: &check
  interval: 10s
  timeout: 5s
  retries: 6
  start_period: 30s
  start_interval: 1s

x-app: &app
  <<: *defaults
  image: [[.Name]]
  build: .
  # Settings of the application and its modules; the ones below win.
  env_file: .env
  environment: &app-env
    APP_NAME: [[.Name]]
    APP_ENV: production
    APP_URL: "${APP_URL:-http://localhost:8070}"
    HTTP_ADDR: ":8080"
    TRUST_PROXY: "true"
    AUTO_MIGRATE: "false"
    STORAGE_DIR: /storage
    DATABASE_URL: "postgres://app:${APP_DB_PASSWORD:?run deploy/gen-env.sh}@postgresql:5432/app"
    VALKEY_ADDR: valkey:6379
    VALKEY_PASSWORD: "${VALKEY_PASSWORD:?run deploy/gen-env.sh}"
    NATS_URL: nats://nats:4222
    NATS_TOKEN: "${NATS_TOKEN:?run deploy/gen-env.sh}"
    # For modules that use ClickHouse; it runs with the profile analytics.
    CLICKHOUSE_URL: "clickhouse://app:${CLICKHOUSE_PASSWORD:?run deploy/gen-env.sh}@clickhouse:9000/app"
[[- if .SaaS]]
    # Without a mail server, mails go to the log: docker compose logs worker
    MAIL_LOG: "${MAIL_LOG:-true}"
[[- end]]
  # The public network is the way out, for mail and webhooks for example.
  networks: [internal, public]
  volumes: ["files:/storage"]
  depends_on:
    migrate: { condition: service_completed_successfully }
    nats: { condition: service_healthy }
    valkey: { condition: service_healthy }
  stop_grace_period: 60s
  healthcheck: { <<: *check, test: [CMD, /app, health] }

services:
  # Answers requests[[if .SaaS]], with the web interface[[end]]. Reached through web only.
  api:
    <<: *app
    command: [serve, -only, web]

  # Jobs, scheduled tasks and what modules run in the background.
  worker:
    <<: *app
    command: [serve, -only, worker]
    # Ports of protocols of your own, for modules whose Run method listens:
    # ports: ["2775:2775", "9060:9060/udp"]

  migrate:
    <<: *app
    command: [migrate]
    restart: on-failure:5
    depends_on: { postgresql: { condition: service_healthy } }
    healthcheck: { disable: true }

  # The way in. Plain HTTP for this machine by default; with a host name in
  # SITE_ADDRESS, HTTPS with a certificate that it gets by itself.
  web:
    <<: *defaults
    image: caddy:2-alpine
    environment: { SITE_ADDRESS: "${SITE_ADDRESS:-:80}", SITE_TLS: "${SITE_TLS:-}" }
    networks: [internal, public]
    ports: ["${WEB_HTTP:-127.0.0.1:8070}:80", "${WEB_HTTPS:-127.0.0.1:8470}:443"]
    volumes: ["./deploy/config/Caddyfile:/etc/caddy/Caddyfile:ro", "./deploy/certs:/certs:ro", "caddy-data:/data"]
    depends_on: { api: { condition: service_started } }
    healthcheck: { <<: *check, test: [CMD, wget, -qO-, "http://127.0.0.1:2019/config/"] }

  postgresql:
    <<: *defaults
    image: postgres:18-bookworm
    command: [postgres, -c, config_file=/etc/postgresql/app.conf, -c, hba_file=/etc/postgresql/pg_hba.conf, -c, "listen_addresses=*"]
    environment:
      POSTGRES_PASSWORD: "${POSTGRES_PASSWORD:?run deploy/gen-env.sh}"
      # The application must not be a superuser, because those ignore row level security.
      APP_DB_PASSWORD: "${APP_DB_PASSWORD:?run deploy/gen-env.sh}"
    shm_size: 256m
    volumes:
      - ./deploy/config/postgresql.conf:/etc/postgresql/app.conf:ro
      - ./deploy/config/pg_hba.conf:/etc/postgresql/pg_hba.conf:ro
      - ./deploy/config/init-db.sh:/docker-entrypoint-initdb.d/app.sh:ro
      - postgresql-data:/var/lib/postgresql
    healthcheck: { <<: *check, test: [CMD, pg_isready, -h, 127.0.0.1, -U, app, -d, app] }

  valkey:
    <<: *defaults
    image: valkey/valkey:9-alpine
    # Only what expires is given up when the memory is full.
    command: [sh, -c, 'exec valkey-server --requirepass "$$REDISCLI_AUTH" --maxmemory 512mb --maxmemory-policy volatile-lru --appendonly yes']
    environment: { REDISCLI_AUTH: "${VALKEY_PASSWORD:?run deploy/gen-env.sh}" }
    volumes: ["valkey-data:/data"]
    healthcheck: { <<: *check, test: [CMD-SHELL, "valkey-cli ping | grep -q PONG"] }

  # Live events; with JetStream for modules that need streams (App.NATS).
  nats:
    <<: *defaults
    image: nats:2.12-alpine
    command: [-c, /etc/nats/nats.conf]
    environment: { NATS_TOKEN: "${NATS_TOKEN:?run deploy/gen-env.sh}" }
    volumes: ["./deploy/config/nats.conf:/etc/nats/nats.conf:ro", "nats-data:/data"]
    healthcheck: { <<: *check, test: [CMD, wget, -qO-, "http://127.0.0.1:8222/healthz"] }

  clickhouse:
    <<: *defaults
    profiles: [analytics]
    image: clickhouse/clickhouse-server:25.8
    environment:
      CLICKHOUSE_DB: app
      CLICKHOUSE_USER: app
      CLICKHOUSE_PASSWORD: "${CLICKHOUSE_PASSWORD:?run deploy/gen-env.sh}"
    # Analytics must not starve the rest.
    cpus: "${CLICKHOUSE_CPUS:-2}"
    mem_limit: "${CLICKHOUSE_MEMORY:-4g}"
    ulimits: { nofile: 262144 }
    volumes: ["./deploy/config/clickhouse.xml:/etc/clickhouse-server/config.d/app.xml:ro", "clickhouse-data:/var/lib/clickhouse", "${BACKUP_CLICKHOUSE:-backup-clickhouse}:/backup"]
    # Not 127.0.0.1, which answers already while the first start sets things up.
    healthcheck: { <<: *check, test: [CMD-SHELL, 'wget -qO- "http://$$(hostname -i | cut -d" " -f1):8123/ping"'] }

  # See deploy/README.md. install.sh turns it on.
  backup:
    <<: *defaults
    profiles: [backup]
    image: [[.Name]]-backup
    build: { context: deploy, dockerfile: docker/backup.Dockerfile }
    environment:
      DATABASE_URL: "postgres://postgres:${POSTGRES_PASSWORD:?run deploy/gen-env.sh}@postgresql:5432/app"
      CLICKHOUSE_HTTP: http://clickhouse:8123
      CLICKHOUSE_PASSWORD: "${CLICKHOUSE_PASSWORD:?run deploy/gen-env.sh}"
      BACKUP_KEEP: "${BACKUP_KEEP:-7}"
      BACKUP_ANALYTICS: "${BACKUP_ANALYTICS:-false}"
    volumes: ["${BACKUP_POSTGRESQL:-backup-postgresql}:/backup"]
    depends_on: { migrate: { condition: service_completed_successfully } }
    # Unhealthy without a full copy of the last two days.
    healthcheck: { test: [CMD-SHELL, "find /backup/base -maxdepth 1 -name '*Z' -mmin -2900 | grep -q ."], interval: 60s, start_period: 1h, start_interval: 2s }

networks:
  public:
  internal:
    internal: true

volumes:
  files:
  postgresql-data:
  valkey-data:
  nats-data:
  clickhouse-data:
  caddy-data:
  backup-postgresql:
  backup-clickhouse:
