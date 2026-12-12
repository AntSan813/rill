#!/bin/sh
set -eu
umask 077
if [ "$#" -ne 1 ] || [ -e "$1" ]; then
  echo 'Use backup.sh NEW_PRIVATE_DIRECTORY after stopping Rill and Temporal' >&2
  exit 2
fi
backup_dir="$1"
deploy_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
compose() { docker compose -f "$deploy_dir/compose.yaml" "$@"; }
if [ -n "$(compose ps --status running -q temporal)" ]; then
  echo 'Stop the Temporal server before taking a paired recovery snapshot' >&2
  exit 2
fi
mkdir -m 0700 -- "$backup_dir"
for database in rill_temporal rill_temporal_visibility; do
  compose exec -T postgres pg_dump -U temporal -d "$database" --format=custom --no-owner --no-acl >"$backup_dir/$database.dump"
done
cp "$deploy_dir/images.json" "$deploy_dir/compose.yaml" "$backup_dir/"
(cd "$backup_dir" && sha256sum rill_temporal.dump rill_temporal_visibility.dump images.json compose.yaml >FILES.sha256)
echo 'Temporal recovery snapshot created; pair it with the stopped Rill recovery archive'
