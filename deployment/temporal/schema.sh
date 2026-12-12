#!/bin/sh
set -eu
case "${1:-}" in
  bootstrap|upgrade) mode="$1" ;;
  *) echo 'Use schema.sh bootstrap or schema.sh upgrade' >&2; exit 2 ;;
esac
: "${POSTGRES_SEEDS:?PostgreSQL endpoint is required}"
: "${POSTGRES_USER:?PostgreSQL user is required}"
: "${SQL_PASSWORD:?Protected PostgreSQL password is required}"

for database in rill_temporal rill_temporal_visibility; do
  if [ "$database" = rill_temporal ]; then
    schema=/etc/temporal/schema/postgresql/v12/temporal/versioned
  else
    schema=/etc/temporal/schema/postgresql/v12/visibility/versioned
  fi
  if [ "$mode" = bootstrap ]; then
    # Deliberately refuse an existing database instead of interpreting errors
    # as success. A failed partial bootstrap needs operator inspection.
    temporal-sql-tool --plugin postgres12 --ep "$POSTGRES_SEEDS" -u "$POSTGRES_USER" -p 5432 --db "$database" create
    temporal-sql-tool --plugin postgres12 --ep "$POSTGRES_SEEDS" -u "$POSTGRES_USER" -p 5432 --db "$database" setup-schema -v 0.0
  fi
  temporal-sql-tool --plugin postgres12 --ep "$POSTGRES_SEEDS" -u "$POSTGRES_USER" -p 5432 --db "$database" update-schema -d "$schema"
done
