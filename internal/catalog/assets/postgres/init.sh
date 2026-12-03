#!/bin/sh
set -eu

# The bootstrap account owns the cluster; the application owns its database.
psql --username "$POSTGRES_USER" --dbname postgres --set=ON_ERROR_STOP=1 \
  --set=app_user="$SHIP_DB_USER" --set=app_password="$SHIP_DB_PASSWORD" \
  --set=app_db="$SHIP_DB_NAME" <<'SQL'
CREATE ROLE :"app_user" LOGIN PASSWORD :'app_password';
CREATE DATABASE :"app_db" OWNER :"app_user";
SQL
