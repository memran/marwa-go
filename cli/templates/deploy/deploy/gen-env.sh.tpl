#!/bin/sh
# Adds missing random credentials to .env. Existing values are never changed.
set -eu
cd "$(dirname "$0")/.."
umask 077
touch .env
add() { # name, octets, prefix
  grep -q "^$1=." .env && return 0
  sed "/^$1=$/d" .env > .env.new && cat .env.new > .env && rm .env.new
  echo "$1=${3:-}$(openssl rand -hex "$2")" >> .env
  echo "added $1"
}
add POSTGRES_PASSWORD 24
add APP_DB_PASSWORD 24
add VALKEY_PASSWORD 24
add NATS_TOKEN 24 t
add CLICKHOUSE_PASSWORD 24
# Encrypts secrets in the database. Keep a copy: without it they are lost.
add SECRETS_KEY 32
[[- if .SaaS]]
# The first administrator, created at the start if there is none.
grep -q '^ADMIN_EMAIL=' .env || { echo 'ADMIN_EMAIL=admin@example.com' >> .env; echo 'added ADMIN_EMAIL'; }
add ADMIN_PASSWORD 12
[[- end]]
