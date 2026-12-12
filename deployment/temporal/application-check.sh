#!/bin/sh
# The real application workflow runs only against this disposable private stack.
set -eu
umask 077
deploy_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
repo_dir=$(CDPATH= cd -- "$deploy_dir/../.." && pwd)
fixture_root=$(mktemp -d "${TMPDIR:-/tmp}/rill-temporal-application.XXXXXXXX")
fixture_suffix=$(basename "$fixture_root" | tr '[:upper:]' '[:lower:]')
fixture_suffix=${fixture_suffix##*.}
fixture_project="rill-temporal-application-$fixture_suffix"
namespace="rill-application-fixture-$fixture_suffix"
postgres_image=$(python3 - "$deploy_dir/images.json" <<'PY'
import json,sys
image=next(image for image in json.load(open(sys.argv[1]))['images'] if image['repository']=='postgres')
print('postgres:'+image['version']+'@'+image['index_digest'])
PY
)
export FINALFM_TEMPORAL_DATA_DIR="$fixture_root/data"
export FINALFM_TEMPORAL_POSTGRES_PASSWORD_FILE="$fixture_root/postgres-password"
export FINALFM_TEMPORAL_HOST_PORT=0
compose() { docker compose -p "$fixture_project" -f "$deploy_dir/compose.yaml" "$@"; }
cleanup() {
  fixture_status=$?
  if [ "$fixture_status" -ne 0 ]; then
    compose logs --no-color --tail 30 temporal >&2 || true
  fi
  compose down --remove-orphans >/dev/null 2>&1 || true
  docker run --rm --user 0 --entrypoint /bin/sh -v "$fixture_root:/fixture" "$postgres_image" \
    -c 'rm -rf /fixture/data; rm -f /fixture/postgres-password /fixture/schema.log' >/dev/null
  rmdir -- "$fixture_root"
}
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
python3 - "$fixture_root" <<'PY'
from pathlib import Path
import secrets,sys
root=Path(sys.argv[1])
(root/'data'/'postgres').mkdir(parents=True,mode=0o700)
# The pinned embedded server template requires the validated URL-safe alphabet.
(root/'postgres-password').write_text(secrets.token_urlsafe(32)+'\n')
(root/'postgres-password').chmod(0o440)
PY
docker run --rm --user 0 --entrypoint /bin/sh -v "$fixture_root:/fixture" "$postgres_image" \
  -c 'chown 999:1000 /fixture/data/postgres; chmod 0700 /fixture/data/postgres; chown 0:1000 /fixture/postgres-password; chmod 0440 /fixture/postgres-password'
compose config --quiet
compose pull >/dev/null
compose up -d --wait --wait-timeout 120 postgres
if ! compose run --rm --no-deps admin /bin/sh /rill/schema.sh bootstrap >"$fixture_root/schema.log" 2>&1; then
  tail -40 "$fixture_root/schema.log" >&2
  exit 1
fi
compose up -d --wait --wait-timeout 180 temporal
compose run --rm --no-deps admin temporal --address temporal:7233 operator cluster health
compose run --rm --no-deps admin temporal --address temporal:7233 operator namespace create --namespace "$namespace" --retention 1d >/dev/null
fixture_container=$(compose ps -q temporal)
port_mappings=$(docker inspect --format '{{json .NetworkSettings.Ports}}' "$fixture_container")
postgres_container=$(compose ps -q postgres)
postgres_ports=$(docker inspect --format '{{json .NetworkSettings.Ports}}' "$postgres_container")
python3 - "$port_mappings" "$postgres_ports" <<'PY'
import json,sys
ports=json.loads(sys.argv[1])
assert set(ports)=={'7233/tcp'}, 'unexpected fixture host ports'
bindings=ports['7233/tcp']
assert len(bindings)==1 and bindings[0]['HostIp']=='127.0.0.1' and int(bindings[0]['HostPort'])>0, 'Temporal must publish only one loopback API port'
assert not any(json.loads(sys.argv[2]).values()), 'PostgreSQL must not publish a host port'
print('Verified host exposure: one loopback-only Temporal API port; PostgreSQL private')
PY
FINALFM_TEST_TEMPORAL_ADDRESS=$(compose port temporal 7233)
export FINALFM_TEST_TEMPORAL_ADDRESS
export FINALFM_TEST_TEMPORAL_NAMESPACE="$namespace"
cd "$repo_dir"
scripts/go.sh test -race -count=1 -timeout=4m -run '^TestTemporalApplicationPreparationResumesAfterWorkerRestart$' -v ./internal/api
