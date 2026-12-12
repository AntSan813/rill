#!/usr/bin/env bash
set -euo pipefail
task_root="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$task_root"
task_artifact="${1:-$(cat .tools/release/artifact.path)}"
# Isolation encloses both the client and server. Only loopback is brought up;
# the inner smoke also checks the namespace has no other network interface.
task_namespace=(unshare --net)
if [[ "$(id -u)" != 0 ]]; then
  task_namespace=(unshare --user --map-root-user --net)
fi
exec "${task_namespace[@]}" /bin/bash -c '
  set -euo pipefail
  ip link set dev lo up
  exec python3 scripts/release-smoke.py "$1" --require-network-isolation
' finalfm-smoke "$task_artifact"
