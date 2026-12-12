# Private self-hosted Temporal

This deployment runs the production Temporal server, a dedicated PostgreSQL cluster and a private Temporal Web UI on the existing Rill host. It has no Temporal Cloud, external database or Elasticsearch dependency. Rill's SQLite database and audio remain in their existing location. PostgreSQL stores Temporal execution history and visibility in two separate databases. The application and workers do not depend on the UI.

The [Compose file](compose.yaml) pins official Temporal server/admin-tools 1.32.1, UI 2.56.0 and PostgreSQL 16.15 images by manifest digest. [images.json](images.json) records the verified registry metadata and amd64 image digests. The server uses its production entrypoint; schema creation and migration are explicit operator actions. [Temporal's deployment guide](https://docs.temporal.io/self-hosted-guide/deployment) requires the production server image and matching schema tools. The [tagged server entrypoint](https://github.com/temporalio/temporal/blob/v1.32.1/docker/scripts/sh/entrypoint.sh) and [official PostgreSQL setup example](https://github.com/temporalio/samples-server/blob/main/compose/scripts/setup-postgres.sh) establish the commands used here.

## Host capacity and limits

The read-only October 16 host inspection found Ubuntu 24.04.5 on amd64, 1,905 MiB physical memory, 1,416 MiB available at idle, no swap and 49 GiB free disk. Rill's cgroup used approximately 50 MiB, with a recorded 79 MiB peak. Docker, Podman and PostgreSQL were absent. This is a capacity observation, not evidence that sustained listening and production fit alongside Temporal.

The later live-host observation supplied for this change found approximately 1 GiB available, Temporal using 158 MiB and PostgreSQL using 48 MiB, still without swap. The caps remain Temporal 640 MiB, PostgreSQL 256 MiB and one-off administration 256 MiB; the UI adds 128 MiB. Temporal's Go soft limit is 448 MiB. Database connection pools are small; PostgreSQL retains durable WAL/fsync defaults. Container logs rotate at three 10 MiB files. The permanent runtime caps total 1,024 MiB, before Docker overhead and changes to Rill's workload. There is no high availability: a host or disk outage stops coordination and application services together.

The application slot units use `OOMScoreAdjust=-500`; PostgreSQL, Temporal and the UI use `oom_score_adj: 300`. This biases host OOM selection toward the containers, which Docker restarts under `unless-stopped`; it is not an OOM guarantee. Container memory and swap caps remain equal, so the host swapfile provides breathing room for host processes without expanding container budgets. The health observation reports Linux `MemAvailable` below 150 MiB. A previous application start-limit failure requires `systemctl reset-failed` on the live application unit reported by the installed `slot_state` helper before starting it.

Before activation, measure a representative fixture workload on the host with Rill running, including worker/server restart and cached playback. Require no OOM kills or restart loop, stable queue latency and at least 250 MiB available memory through the trial. If the trial fails, retain cached listening and the disabled durable path until a concrete host resize is approved. Do not add a paid VM implicitly.

`NUM_HISTORY_SHARDS=128` is an initial capacity choice. Temporal [fixes this value on first start](https://docs.temporal.io/references/service-configuration#numhistoryshards); changing the environment later does not resize the cluster. Preserve it during recovery. Expansion beyond that cluster's measured capacity requires a separately planned migration.

## Private layout and credentials

Install these reviewed files under root-owned `/srv/finalfm-temporal/`. Use `/var/lib/finalfm-temporal/postgres/` for the database bind mount, separate from `/var/lib/finalfm`. The parent directory is `root:root` mode `0700`; its `postgres` child is UID `999`, GID `1000`, mode `0700`, matching the pinned image. The server runs as UID/GID `1000`; PostgreSQL runs as UID `999`, GID `1000`.

The published ports are `127.0.0.1:7233` for the API and `127.0.0.1:8233` for the UI. PostgreSQL and internal Temporal roles have no host bindings. PostgreSQL stays on an internal bridge. Temporal and the UI also join a dedicated ordinary bridge because Docker does not publish host ports from an exclusively internal network; both bindings remain loopback-only. Do not expose these ports through Nginx or firewall rules or attach unrelated containers to these networks. Local trusted processes can reach them; this is a single-host trust boundary, not tenant authentication.

The UI has no authentication and uses `TEMPORAL_ADDRESS=temporal:7233`. Its root filesystem is read-only, with writable temporary storage and an anonymous configuration volume populated from the image's template. Renew that volume when upgrading the UI, using `docker compose up -d --no-deps --renew-anon-volumes --wait ui` with the installed Compose environment. It contains generated UI configuration, not PostgreSQL history. Access it only through the pinned operator SSH identity:

```sh
ssh -F /dev/null -N -L 8233:127.0.0.1:8233 \
  -i "$HOME/.config/finalfm-deploy/ssh/rill-deploy-ed25519" \
  -o ExitOnForwardFailure=yes -o GatewayPorts=no -o IdentitiesOnly=yes \
  -o IdentityAgent=none -o ForwardAgent=no -o BatchMode=yes \
  -o StrictHostKeyChecking=yes \
  -o UserKnownHostsFile="$HOME/.config/finalfm-deploy/ssh/known_hosts" \
  -o GlobalKnownHostsFile=/dev/null ubuntu@192.0.2.10
```

Use the configured `RILL_DEPLOY_KEY_PATH`/`RILL_DEPLOY_KNOWN_HOSTS_PATH` instead if those paths were explicitly overridden, then open `http://127.0.0.1:8233`. The UI exposes workflow references and operator actions; keep the tunnel local and close it when finished.

Keep `FINALFM_TEMPORAL_POSTGRES_PASSWORD` in the existing [SOPS deployment source](../../docs/deployment.md#encrypted-deployment-secrets). Use a cryptographically generated 32–128 character URL-safe token: ASCII letters, digits, `_` and `-` only. The renderer writes only a dedicated `temporal-postgres-password` file, never the password in `runtime.env`. Never enter it in Compose YAML, a command argument, an example or a tracked plaintext file. `FINALFM_TEMPORAL_POSTGRES_PASSWORD_FILE` is a nonsecret Compose setting pointing to the stable `/etc/finalfm/temporal-postgres-password` alias. The resolved parent directory remains root-only (`0700`); this one mounted file is `root:1000` mode `0440`, permitting both non-root container users to read it. Existing application, SMTP and backup secret files retain `0600`. Promotion rechecks ownership, modes, group, private parent and content hashes. Existing three-file installations remain valid when this optional password is absent.

The pinned server's [embedded configuration template](https://github.com/temporalio/temporal/blob/v1.32.1/common/config/config_template_embedded.yaml) interpolates database passwords inside YAML quotes without escaping; a quote-bearing fixture was confirmed to prevent startup. The URL-safe contract rejects quotes, backslashes and whitespace before deployment and retains high entropy without maintaining a fork of upstream configuration. This limit applies to this database password, not provider or SMTP secrets.

Compose's local file-backed secrets do not remap ownership. The wrappers read the file without tracing and export only the database variable required by their process; Rill and providers receive no database password through these containers.

The PostgreSQL role owns this isolated cluster. It must not be reused for another application or shared database. Password rotation must coordinate PostgreSQL's role password and container recreation; changing an atomically selected secret path does not update an already mounted inode or the database role. Preserve the previous secret set until the coordinated rotation and recovery check pass.

Install [compose.env.example](compose.env.example) as root-owned `/etc/finalfm-temporal/compose.env`, mode `0600`, after provisioning that directory as `root:root` mode `0700`. It contains paths, not credentials:

```dotenv
FINALFM_TEMPORAL_POSTGRES_PASSWORD_FILE=/etc/finalfm/temporal-postgres-password
FINALFM_TEMPORAL_DATA_DIR=/var/lib/finalfm-temporal
FINALFM_TEMPORAL_HOST_PORT=7233
```

Install the reviewed promoter/secret renderer before deploying the encrypted password; the deployment client's existing hash preflight refuses stale host tools. The optional stable alias is added during authorized promotion without replacing the existing three-file selection. These assets do not install services or change the encrypted manifest by themselves.

## Initial installation

Install Docker Engine and the Compose v2 plugin from a reviewed Ubuntu/Docker package source; record the installed versions. Do not grant the application user Docker socket membership. Provision the directories above, install the reviewed deployment files, deploy the SOPS password with the new renderer, and keep production Stop and current attempt allowances unchanged. Client enablement does not itself require a database password because a separately operated private Temporal service can be used; this host's Compose bootstrap requires the rendered file explicitly.

Run from `/srv/finalfm-temporal` as the trusted operator. Load the generated path configuration without exposing values:

```sh
set -a
. /etc/finalfm-temporal/compose.env
set +a
docker compose config --quiet
docker compose pull
docker compose up -d --wait --wait-timeout 120 postgres
docker compose run --rm --no-deps admin /bin/sh /rill/schema.sh bootstrap
docker compose up -d --wait --wait-timeout 180 temporal
docker compose run --rm --no-deps admin temporal --address temporal:7233 operator cluster health
docker compose run --rm --no-deps admin temporal --address temporal:7233 operator namespace create --namespace rill --retention 30d
docker compose run --rm --no-deps admin temporal --address temporal:7233 operator namespace describe --namespace rill
```

Bootstrap deliberately refuses existing databases. If an interrupted bootstrap leaves partial state, inspect the schema versions and correct that isolated installation explicitly; do not interpret every create error as success. Upgrades use the matching version's tools and `schema.sh upgrade` after the paired recovery snapshot. Never migrate automatically on application startup.

Install [rill-temporal.service](rill-temporal.service) only after the bootstrap succeeds, then enable it for reboot recovery. Rill must not `Require` this service: cached HTTP and playback start independently while the workflow runtime reconnects.

## Apply the operations update on the existing host

These commands are for the operator to run during an agreed maintenance window; they have not been run automatically. Stage the reviewed repository files at `/home/ubuntu/rill-ops-hardening/`; this directory is an upload location, not a source build on the host. Retain the installed secret paths, production Stop, allowances, worker interval and any deliberate systemd drop-ins. The host already has Docker, the bootstrapped databases and `/etc/finalfm-temporal/compose.env`. Install the reviewed host tools before promoting the new application: the deployment client's hash preflight includes `scheduled_backup.py`. If an S3 copy is already running, let it finish before replacing its installed tools.

Install the complete shared host-tool set from the operator checkout first. This uses the same pinned identity, atomic replacements and full-set hash checks as bootstrap; it leaves the live application and timers running. Wait for any active backup/copy job to finish first.

```sh
python3 deployment/deploy.py --host home --install-host-tools
```

Now promote a verified Rill artifact containing `/health/workflows` through the [existing deployment procedure](../../docs/deployment.md#encrypted-deployment-secrets) from the development server. Application archives do not update these privileged tools. After promotion succeeds, continue on the host. Run the complete enclosing block; its exit trap restores the health and backup timers even on failure:

```sh
(
set -eu
rill_app_unit=$(sudo python3 -c 'import sys; sys.path.insert(0,"/srv/finalfm/ops"); import slot_state; print(slot_state.live_service())')
rill_stopped=false
restore_services() {
  result=$?
  trap - EXIT
  if [ "$rill_stopped" = true ]; then
    sudo systemctl start "$rill_app_unit" || result=1
  fi
  sudo systemctl start finalfm-backup.timer finalfm-health.timer || result=1
  exit "$result"
}
trap restore_services EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
cd /home/ubuntu/rill-ops-hardening
sudo systemctl stop finalfm-health.timer finalfm-backup.timer
sudo systemctl stop finalfm-health.service finalfm-backup.service
rill_active_swap=$(swapon --show=NAME --noheadings --raw)
if ! printf '%s\n' "$rill_active_swap" | grep -Fxq /swapfile; then
  if [ -e /swapfile ] || [ -L /swapfile ]; then
    test -f /swapfile
    test ! -L /swapfile
    sudo chmod 600 /swapfile
  else
    sudo fallocate -l 2G /swapfile
    sudo chmod 600 /swapfile
    sudo mkswap /swapfile
  fi
  sudo swapon /swapfile
fi
if ! sudo grep -Eq '^[[:space:]]*/swapfile[[:space:]]+' /etc/fstab; then
  printf '%s\n' '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab >/dev/null
fi
printf '%s\n' 'vm.swappiness=10' | sudo tee /etc/sysctl.d/60-rill-memory.conf >/dev/null
sudo chmod 0644 /etc/sysctl.d/60-rill-memory.conf
sudo sysctl --load=/etc/sysctl.d/60-rill-memory.conf
swapon --show
free -m

sudo install -o root -g root -m 0644 \
  deployment/temporal/compose.yaml deployment/temporal/images.json /srv/finalfm-temporal/
sudo install -o root -g root -m 0644 deployment/finalfm@.service /etc/systemd/system/finalfm@.service
sudo install -o root -g root -m 0644 deployment/temporal/rill-temporal.service /etc/systemd/system/rill-temporal.service
sudo install -o root -g root -m 0644 deployment/finalfm-health.service /etc/systemd/system/finalfm-health.service
sudo sed -i 's@https://192\.0\.2\.10@https://your-domain.example@' /etc/systemd/system/finalfm-health.service

sudo docker compose --env-file /etc/finalfm-temporal/compose.env \
  -f /srv/finalfm-temporal/compose.yaml config --quiet
sudo docker compose --env-file /etc/finalfm-temporal/compose.env \
  -f /srv/finalfm-temporal/compose.yaml pull ui
rill_stopped=true
sudo systemctl stop "$rill_app_unit"
sudo systemctl daemon-reload
sudo systemctl reset-failed "$rill_app_unit"
sudo systemctl restart rill-temporal.service
sudo systemctl start "$rill_app_unit"
rill_stopped=false

sudo docker compose --env-file /etc/finalfm-temporal/compose.env \
  -f /srv/finalfm-temporal/compose.yaml ps --all
curl --fail --silent --show-error --output /dev/null http://127.0.0.1:8233/
sudo systemctl show "$rill_app_unit" --property=OOMScoreAdjust
sudo systemctl start finalfm-backup.service
timeout 60 python3 - <<'PY'
import json
import sys
import time
import urllib.request
sys.path.insert(0, "/srv/finalfm/ops")
import slot_state

opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
while True:
    try:
        with opener.open(f"http://127.0.0.1:{slot_state.live_port()}/health/workflows", timeout=2) as response:
            status = json.load(response)
        if all(status.get(field) is True for field in ("enabled", "connected", "polling")):
            print(json.dumps(status))
            break
    except (OSError, ValueError):
        pass
    time.sleep(2)
PY
sudo systemctl start finalfm-health.service
sudo journalctl -u finalfm-backup.service -u finalfm-health.service --since '10 minutes ago' --no-pager
)
```

An active `/swapfile` is reused; an existing inactive regular file is enabled without reformatting, and an existing fstab entry for that path is preserved. Invalid existing files fail safely instead of being overwritten. The backup runs online without restarting Rill. The readiness wait allows up to 60 seconds for the next background poller sample after the explicit maintenance restart (normally 15 seconds). Require `enabled`, `connected` and `polling` to be true; healthy activity saturation retains `polling=true` and is reported separately. Also require both database dumps in the local receipt, all three containers healthy, and no new OOM/restart loop. The health unit remains `--defer-cloud-backup`; this update does not activate S3. After the local set succeeds, use the separately authorized [S3 procedure](../../docs/s3-backups.md) and isolated restore rehearsal before claiming cloud recovery. The maintenance block restarts Temporal and the application, and is outside the zero-downtime promotion guarantee. Install/adopt slots through the [deployment procedure](../../docs/deployment.md) first; this block never starts or converts another app slot.

`rill-temporal.service` remains an idempotent Compose launcher with `RemainAfterExit`: its systemd active state does not establish container health. The existing root health unit reads `docker compose ps --all --format json` for PostgreSQL and Temporal and emits findings in the existing JSON journal record. The application user receives no Docker socket permissions.

The application's encrypted runtime settings for this host are:

```dotenv
FINALFM_TEMPORAL_ENABLED=true
FINALFM_TEMPORAL_ADDRESS=127.0.0.1:7233
FINALFM_TEMPORAL_NAMESPACE=rill
FINALFM_TEMPORAL_TASK_QUEUE=rill-workflows-v1
FINALFM_TEMPORAL_TLS=false
```

Leave `FINALFM_TEMPORAL_API_KEY` unset for this private self-hosted service. Do not enable the application path before its exact release and recovery checks pass. Enabling Temporal does not release production Stop, refill allowances or authorize a paid provider trial.

## Recovery and upgrades

Temporal and Rill contain different parts of one operation's state. Backing up only SQLite omits scheduling; backing up only PostgreSQL omits effect receipts and private drafts. The daily [scheduled backup](../scheduled_backup.py) now includes `snapshot/`, `release.tar.gz` and, when Temporal is installed, `temporal/` containing `rill_temporal.dump`, `rill_temporal_visibility.dump`, `compose.yaml`, `images.json` and `FILES.sha256`. The receipt pins each dump/configuration checksum. Dumps use `pg_dump -Fc` through the PostgreSQL container, reading its mounted password file inside the container; no password value enters argv. Only an absent installation skips the dumps; a broken installed service fails the backup and preserves the previous success.

The scheduled backup uses SQLite's online backup API and immutable audio links or copies while Rill remains serving, then takes independently consistent PostgreSQL dumps. Exact SQLite/Temporal pairing is not required: SQLite holds effect receipts and immutable operation identities; Temporal scheduling can be rebuilt by the dispatcher within the original ten-minute production deadline. The pair can contain different progress points. Recovery reuses available receipts; it cannot recover writes after the SQLite recovery point, promise every in-flight operation completes, renew deadlines or make an uncertain provider attempt safe to repeat. [S3 copying](../s3_backup.py) transfers the same archive and verifies both dump hashes/completeness before upload and after exact-version retrieval. That proves byte integrity, not a PostgreSQL restore.

Retain a quiesced paired maintenance snapshot before the first durable operation and before upgrades:

1. Stop Rill and await the worker's clean shutdown. Stop the Temporal server and UI (`docker compose stop ui temporal`), leaving PostgreSQL available for dumps. No application effects or workflow writes may continue during the pair.
2. Create the existing Rill database/audio/release recovery archive under its established maintenance lock. Run `./backup.sh NEW_PRIVATE_DIRECTORY` to dump both Temporal databases and record the exact deployment configuration and digests. Retain the Rill archive digest alongside that directory; backup files are private.
3. Start Temporal, verify cluster/namespace health, then restart the same compatible Rill release. Inspect pending operation IDs and receipts before considering any deliberate retry. A restored or uncertain provider attempt cannot become an automatic new charge.

Restore order is SQLite/audio and its matching Rill artifact first while all services are stopped, then PostgreSQL, then Temporal, then Rill's workers. Rehearse into an empty alternate data directory and a separate Compose project, keeping original directories untouched. Validate the archive/`temporal/FILES.sha256`, start only fresh PostgreSQL with the same pinned image and protected password file, and create both databases before streaming the dumps:

```sh
# Trusted root shell, using the isolated project's reviewed Compose environment.
compose() { docker compose --env-file /etc/finalfm-temporal/compose.env -f /srv/finalfm-temporal/compose.yaml "$@"; }
compose up -d --wait --wait-timeout 120 postgres
for database in rill_temporal rill_temporal_visibility; do
  compose exec -T postgres createdb -U temporal "$database"
  compose exec -T postgres pg_restore -U temporal -d "$database" \
    --exit-on-error --no-owner --no-acl <"/var/backups/finalfm/restore-set/temporal/$database.dump"
done
compose up -d --wait --wait-timeout 180 temporal ui
compose run --rm --no-deps admin temporal --address temporal:7233 operator namespace describe --namespace rill
```

The shown paths are the production restore paths; an isolated rehearsal must substitute its separate environment/project, loopback port and empty data directory before running them. `createdb`/`pg_restore` use PostgreSQL's local socket trust already configured for this dedicated container; the bootstrap still reads the mounted password file. Do not run schema bootstrap over restored databases. Verify the namespace and a known retained Run ID where present, then start the matching Rill archive only with isolated fixture configuration and providers disabled. Promote a restored set only after those checks succeed. The [disaster restore runbook](../../docs/deployment.md#deliberate-disaster-restore) defines live-data replacement and authorization.

On restart, the dispatcher re-submits saved nonterminal station preparations under the same stable Workflow IDs every five seconds. Existing executions are joined; missing executions are reconstructed. Saved Activity receipts reuse drafts, reviews, publications and recordings rather than repeating their effects. A dispatched result lost before receipt persistence remains interrupted/uncertain; no automatic new paid attempt is authorized. Expired operations retain their original deadline and terminate rather than obtaining a fresh ten minutes. Completed immutable publications and cached audio remain readable independently of Temporal.

The bootstrap PostgreSQL image creates the required `temporal` role; dumps omit ownership and ACL restoration, so no old password hash is needed. Preserve `NUM_HISTORY_SHARDS`, namespace, task queue, deployment images, Rill artifact and effect receipts. Schema downgrades are not automatic. Retain a compatible server/application pair or perform forward repair after an incompatible migration.

Older scheduled archives without `temporal/` remain readable but contain no Temporal history. Retain paired sets locally and verify an exact download/restore before claiming cloud recovery. Do not copy a live PostgreSQL data directory or delete Compose volumes as a recovery procedure.

## Isolated verification

For this operations update, registry inspection resolved UI 2.56.0 with `docker buildx imagetools inspect temporalio/ui:2.56.0`; the image/index and amd64 digests are recorded in `images.json`. Local Go/Python fixtures cover readiness, worker-poller identity/freshness, health thresholds, both dump commands without passwords in argv and S3 set validation. Negative controls disable each key protection and must fail its regression test. Compose configuration validation does not start services. Swap creation, sysctl loading, unit installation, container restart/UI rendering, live poller observations, a real scheduled PostgreSQL dump and restore, and S3 recovery remain host checks for the operator; none were performed by this change. The earlier service/recovery fixture evidence below remains separate.

On a development Docker host, run:

```sh
python3 deployment/temporal/fixture-check.py
```

The check uses only the pinned production images, unique disposable project/data directories, an ephemeral loopback port and a generated fixture password. It bootstraps both schemas, creates an unpolled fictional workflow, checks its exact Run ID after a server restart, then dumps and restores both databases into a new directory and checks the same Run ID. It reports idle container memory and removes its containers/data. It starts no Rill worker and makes no paid provider request. Passing establishes local service/schema/recovery behavior; it does not establish host capacity, application replay correctness, voice quality or physical-device playback.

The October 16 local execution passed schema bootstrap, cluster/namespace health, exact-run restart, the committed backup helper and checksum verification, and exact-run restore into a fresh directory in 57.8 seconds. Its idle observation was 90.38 MiB for Temporal and 73.83 MiB for PostgreSQL. Those measurements were taken on the development Docker host under the configured limits, not on the current production home host.

Run the real application workflow check separately:

```sh
deployment/temporal/application-check.sh
```

This helper provisions a fresh disposable namespace and passes its loopback address explicitly to the gated Go integration test. Ordinary Go tests skip the integration unless both `FINALFM_TEST_TEMPORAL_ADDRESS` and `FINALFM_TEST_TEMPORAL_NAMESPACE` are supplied. The helper checks the actual Docker port mappings: one loopback Temporal API binding and no PostgreSQL host binding.

The application check submits an authenticated station preparation request and receives HTTP 202. Real Temporal workers run fixture draft/review Activities, retain a rejected review, and stop before Temporal acknowledges that saved review. A replacement worker resumes the same parent and child Run IDs through actual Activity redelivery, then completes the single corrective revision, re-review, immutable publication and protected fixture audio. It verifies the original draft/review receipts are unchanged, exactly six fixture attempts settle, and repeated preparation/status/cached audio requests make no further attempts after the worker stops. The October 16 race-enabled execution passed in 33.2 seconds. These are fixture transports; the check makes no paid provider call and establishes no real speech or device quality.
