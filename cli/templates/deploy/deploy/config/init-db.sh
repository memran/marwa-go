#!/bin/sh
# Runs once, when the database is empty.
set -eu
psql -v ON_ERROR_STOP=1 -U postgres -v password="$APP_DB_PASSWORD" <<'END'
CREATE ROLE app LOGIN PASSWORD :'password';
CREATE DATABASE app OWNER app;
END
