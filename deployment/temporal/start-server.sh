#!/bin/sh
set -eu
# Keep the password out of Compose output and process arguments. The official
# server renders its embedded configuration from this process environment.
POSTGRES_PWD="$(cat /run/secrets/postgres_password)"
test -n "$POSTGRES_PWD"
export POSTGRES_PWD
exec /etc/temporal/entrypoint.sh
