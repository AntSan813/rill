#!/bin/sh
set -eu
SQL_PASSWORD="$(cat /run/secrets/postgres_password)"
test -n "$SQL_PASSWORD"
export SQL_PASSWORD
exec "$@"
