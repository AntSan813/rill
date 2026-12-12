#!/usr/bin/env bash
set -euo pipefail
task_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
export GOCACHE="${GOCACHE:-$task_root/.tools/build-cache}"
export GOMODCACHE="${GOMODCACHE:-$task_root/.tools/module-cache}"
export GOTOOLCHAIN=local
if command -v go >/dev/null 2>&1; then
  exec go "$@"
elif [[ -x "$task_root/.tools/go/bin/go" ]]; then
  exec "$task_root/.tools/go/bin/go" "$@"
else
  printf '%s\n' 'Install Go or run: python3 scripts/bootstrap-go.py' >&2
  exit 1
fi
