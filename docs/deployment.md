# Candidate builds and managed-service recovery

This guide covers static Linux/amd64 release builds, fresh managed-host provisioning, blue/green deployment, encrypted runtime secrets, and disaster recovery behind Cloudflare Tunnel (`cloudflare-tunnel` is the only supported managed-host ingress). Persistent SQLite/audio storage and local recovery archives stay on the managed host; optional Amazon Simple Storage Service (S3) cloud recovery is documented in [s3-backups.md](s3-backups.md). Initial launch disables the news worker and persists Production Stop until you verify health and explicitly enable production.

For a quick single-machine install without managing systemd or SOPS, use Docker Compose or build from source in the [Quickstart](../README.md#quickstart).

## Fresh host setup

Before running `--bootstrap-host` or any deployment command from a fresh checkout, initialize your local operator state (none of these personal files are tracked in git):

1. **Create your local host inventory** from the committed example (`deployment/hosts.json` is gitignored):
   ```sh
   cp deployment/hosts.example.json deployment/hosts.json
   ```
   Edit `deployment/hosts.json` with your target host's IP/hostname, SSH deploy user (with passwordless `sudo` on Ubuntu 24.04 amd64), dedicated SSH key filename, and `"ingress": "cloudflare-tunnel"`.
2. **Set your repository identity** (only needed if downloading CI release artifacts with `--github-revision`; defaults to `owner/rill`):
   ```sh
   export RILL_DEPLOY_REPOSITORY="<your-github-owner>/<your-repo>"
   ```
3. **Prepare a dedicated SSH identity and pinned `known_hosts`** under `~/.config/finalfm-deploy/ssh/`:
   ```sh
   mkdir -p ~/.config/finalfm-deploy/ssh
   chmod 700 ~/.config/finalfm-deploy ~/.config/finalfm-deploy/ssh
   ssh-keygen -t ed25519 -f ~/.config/finalfm-deploy/ssh/rill-deploy-ed25519 -N ""
   ssh-keyscan -H <host-ip> > ~/.config/finalfm-deploy/ssh/known_hosts
   ```
   Install the `.pub` key in the deploy user's `~/.ssh/authorized_keys` on the target host, verify the pinned fingerprint, and confirm passwordless `sudo -n true` works.
4. **Configure SOPS and age encryption** (required before encrypting `deployment/runtime.sops.env` or running `deployment/import_server_secrets.py`):
   Install `age` and `sops`, generate a dedicated age key outside the repository, and create `.sops.yaml` with your public recipient:
   ```sh
   age-keygen -o ~/.config/finalfm-deploy/age.key
   chmod 600 ~/.config/finalfm-deploy/age.key
   ```
   Create `.sops.yaml` in your private operator fork/branch pointing to the public `age1...` key printed above:
   ```yaml
   creation_rules:
     - path_regex: ^deployment/runtime\.sops\.env$
       age: age1<your-public-recipient>
   ```
   Keep plaintext `deployment/runtime.env`, `deployment/hosts.json`, and `age.key` / `*.agekey` out of git (all are listed in `.gitignore`), and back up `~/.config/finalfm-deploy/age.key` in a password manager.
5. **Inspect and bootstrap the host** once steps 1–3 are complete:
   ```sh
   python3 deployment/deploy.py --host primary --bootstrap-host --check
   python3 deployment/deploy.py --host primary --bootstrap-host
   ```

Provision any optional AWS backup resources in a dedicated AWS account using dedicated least-privilege credentials rather than ambient workstation AWS profiles.

## Hosts

[hosts.example.json](../deployment/hosts.example.json) shows the nonsecret schema for named deploy targets; copy it to `deployment/hosts.json` as shown in [Fresh host setup](#fresh-host-setup). The example table below uses RFC 5737 documentation addresses:

| Target | Address | Deploy user | Dedicated key filename | Ingress |
| --- | --- | --- | --- | --- |
| `primary` | `192.0.2.10` | `ubuntu` | `rill-deploy-ed25519` | `cloudflare-tunnel` |

Use `--host NAME`, then `RILL_DEPLOY_HOST`, then the file's default, in that order. Deploy, the operator client and the secrets importer use the same selection. Each deploy prints the selected name and address before any upload. Secure Shell (SSH) keys stay under `~/.config/finalfm-deploy/ssh/<key>`; targets use the pinned `known_hosts` file there. Existing `RILL_DEPLOY_KEY_PATH`, `RILL_DEPLOY_KNOWN_HOSTS_PATH`, `RILL_DEPLOY_KEY`, `RILL_DEPLOY_KNOWN_HOSTS` and `RILL_DEPLOY_USER` overrides remain available. `RILL_DEPLOY_ADDRESS` can override the selected address. Host-key checking, the dedicated identity and disabled agent forwarding remain mandatory.

```sh
python3 deployment/deploy.py --host primary --bootstrap-host --check
python3 deployment/deploy.py --host primary --bootstrap-host
scripts/rill-operator --host primary GET /v1/admin/pipeline
python3 deployment/import_server_secrets.py --host primary
```

The importer example is only for the one-time import when the encrypted destination does not exist. Review the bootstrap plan before applying it. The deploy client stages an explicit allowlist of repository files in a fresh private directory under the deploy user's home, invokes `sudo -n python3 .../bootstrap_host.py`, prints its result and returns its exit status. `--check` performs read-only system inspection: transport staging is removed afterward, and no packages, services, configuration or persistent host state are changed. Bootstrap does not decrypt deployment secrets or require a current release or application database.

### Fresh-host contract

[bootstrap_host.py](../deployment/bootstrap_host.py) accepts `--name`, `--ingress`, `--public-origin`, `--deploy-user`, `--source-dir` and `--check`. It also runs independently of the deploy client, including from future Amazon Elastic Compute Cloud (EC2) user-data after the same allowlisted files have been staged. Its pure planner consumes explicit source bytes and observed state; the executor applies only the ordered missing or changed resources. A second plan against a satisfied host is empty. It supports Ubuntu 24.04 on amd64. Only `cloudflare-tunnel` ingress is supported.

Bootstrap installs Nginx, Python, curl, flock, procps for nginx worker inspection, certificate authorities, unattended security updates, firewall tooling and installer prerequisites. Docker Community Edition (CE) 29.9.1 and Compose 5.6.0 come from Docker's official Advanced Package Tool (APT) repository, using its `signed-by` keyring and `/etc/apt/sources.list.d/docker.sources`. If either exact package version is unavailable, installation fails with the package and version; it does not silently select a different version. Cloudflared comes from Cloudflare's signed APT repository. Amazon Web Services Command Line Interface (AWS CLI) v2 uses the official Linux installer at `/usr/local/bin/aws`, skipped when v2 is already there. The isolated GNU Privacy Guard (GPG) keyring verifies the detached signature against the repository's public AWS signing key and its pinned fingerprint before extraction or execution. No AWS account command or ambient credentials are used. See the official [Docker installation](https://docs.docker.com/engine/install/ubuntu/), [Cloudflare packages](https://pkg.cloudflare.com/) and [AWS signature verification](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html) instructions.

The no-login `finalfm` system account has home `/var/lib/finalfm` and an explicitly allocated user identifier (UID) below 999. Bootstrap refuses an existing `finalfm` UID of 999: PostgreSQL owns that UID in the pinned container. The application receives no Docker group membership. `rill-operator` includes the deploy user; reconnect existing shells after membership changes. `ubuntu` must retain primary group identifier (GID) 1000, matching the promoter's `TEMPORAL_GID` and the mounted password group.

The plan provisions the application/state, release, artifact, selector, backup, operator-export, configuration and Temporal directories with explicit owners and modes. All installed Python host tools and operator wrappers are `root:root` mode `0755` under `/srv/finalfm/ops`, including their shared imports. The maintenance lock is created once as `root:finalfm` mode `0660`; reruns repair permissions without replacing its inode. The application directory is `finalfm:finalfm` mode `0700`. Temporal's parent data directory is `root:root` mode `0700`; only its `postgres` child is `999:1000` mode `0700`. Bootstrap does not recursively change database ownership.

Systemd receives the `finalfm@.service` application template, `finalfm-reconcile.service`, the Nginx reconciliation drop-in, Temporal, local-backup, health and S3-backup units and timers. Bootstrap provisions `/srv/finalfm/slots`, root-owned `/etc/finalfm/blue.env` and `green.env` port settings, and an initial `/etc/nginx/rill-upstream.conf` when absent. A recorded live slot determines that initial upstream; an unconverted legacy host retains port 8768. An existing managed upstream is preserved, including during an interrupted transition. Bootstrap preserves the installed legacy application unit and every slot selection. It removes obsolete slot boot links without stopping running applications and removes the old legacy admission drop-in before replacing application tools and units. It installs the reconciler and Nginx dependency before Nginx activation and enables reconciliation for subsequent boots. A reload of an already-running Nginx preserves the serving process; an initial Nginx start invokes reconciliation, which starts and verifies the selected backend before Nginx can start. An uninitialized host starts no application. Backup and health timers are enabled for boot but are started explicitly after data restoration and verification. The S3 timer is disabled and stopped. Bootstrap does not directly start Rill or Temporal, install a release, create SQLite or PostgreSQL data, select secrets, bootstrap Temporal schemas or create its namespace. It installs the nonsecret `/etc/finalfm-temporal/compose.env`, retaining the password-file alias `/etc/finalfm/temporal-postgres-password`, and pulls all four digest-pinned images directly without requiring a password. A migration restores both Temporal databases later. For a genuinely new deployment, use the explicit `schema.sh bootstrap` and namespace commands under [Temporal initial installation](../deployment/temporal/README.md#initial-installation) after selecting the password; never run them over a restored database.

Memory setup adds a 2 gibibyte (GiB) `/swapfile`, preserves an existing swap mount entry, enables it and persists `vm.swappiness=10`. A wrong-sized or unformatted existing swapfile requires inspection rather than automatic replacement. The existing out-of-memory priorities remain in the application and Compose units. Persistent journald is capped at 256 mebibytes (MiB), with a 64 MiB runtime cap. Uncomplicated Firewall (UFW) certifies `ssh-only` only with default-deny incoming traffic, exactly the TCP port 22 allowances for IPv4 and IPv6, enabled IPv6 filtering and the global IPv6 outbound rejection described below; IPv4 outbound traffic remains available. Additional inbound allowances are named and refused during inspection and before repair, including saved rules on an inactive firewall. Remove unexpected rules deliberately; bootstrap never resets the firewall or deletes them automatically. Docker-published ports bypass UFW, so the bootstrap validates that the two Temporal port bindings remain on `127.0.0.1` before any action. PostgreSQL publishes no host port.

### Home ingress and health

The managed target is the `rill-host` virtual machine (VM) on a Linux VM: Ubuntu 24.04, two virtual central processing units (CPUs), 4 GiB memory and a 40 GB disk. Its private address is `192.0.2.10`. The host/hypervisor firewall allows SSH only from the operator machine; there is no inbound internet route. Cloudflared initiates outbound connections to a remotely managed Cloudflare Tunnel. The dashboard's public Hypertext Transfer Protocol Secure (HTTPS) hostname `your-domain.example` routes to `http://127.0.0.1:80`. Cloudflare terminates Transport Layer Security (TLS). Nginx proxies through `upstream rill_app`, whose managed include selects blue at `127.0.0.1:8768` or green at `127.0.0.1:8769`.

The [tunnel site](../deployment/nginx-tunnel.conf.example) listens only on `127.0.0.1:80` and `[::1]:80`, replacing the packaged default site. Loopback binding keeps the trusted proxy-header boundary off the local network as well as the internet. A root-owned activation receipt is written only after validation and successful Nginx reload/start, so rerunning an interrupted bootstrap also applies files that were already written to disk. Preserve the domain site's streaming, range, request-limit, no-cache and timeout settings; no local certificate or HTTPS redirect is used. Nginx overwrites `X-Real-IP` and `X-Forwarded-For` with `CF-Connecting-IP`, and sets `X-Forwarded-Proto: https`. When that Cloudflare header is absent, Nginx omits those empty upstream headers and the Go account limiter uses the loopback socket peer. Invalid, multiple and non-loopback-forged `X-Real-IP` values remain untrusted. `/health/workflows` rejects forwarded requests, including local Nginx requests with `X-Forwarded-Proto`; host tools continue to use its direct loopback endpoint.

Bootstrap writes root-owned mode `0644` `/etc/finalfm/host.json` with `name`, `ingress` and `public_origin`. Health observations use this public origin and verify public HTTPS and its certificate. `/srv/finalfm/live-slot` is the authoritative JSON serving selection; health, backup, host-move and operator helpers resolve its unit and port through [slot_state.py](../deployment/slot_state.py). The promoter checks the host through `http://127.0.0.1:80` with `Host: your-domain.example`, verifying local readiness, the HTML shell and exact referenced script bytes independently of public Domain Name System (DNS) resolution. Normal promotion atomically commits that selection, then reconciliation derives the upstream include, runs `nginx -t` and gracefully reloads Nginx. Existing connections finish through the old workers. Nginx remains running throughout deployment.

`CLOUDFLARE_TUNNEL_TOKEN` is an optional host secret in the schema and required by the target promoter when `host.json` selects `cloudflare-tunnel`. Add it through the encrypted deployment editor; do not put a token in commands, unit arguments, logs or tracked plaintext. The renderer writes `cloudflared-token` as root-owned mode `0600` in the private selected set, aliased at `/etc/finalfm/cloudflared-token`. It never enters `runtime.env`. The [cloudflared unit](../deployment/cloudflared.service) runs hardened as root so it can read that private file, uses `--token-file`, waits for `network-online.target`, restarts automatically and is gated by `ConditionPathExists`. It pins `--edge-ip-version 4` on managed hosts and EC2 to use IPv4 egress without failed IPv6 edge dials; this controls the connector's connection to Cloudflare, independently of public client traffic. Bootstrap installs this unit and enables it without starting it. After selecting the token, the later host installation/cutover must explicitly start the connector; token rotation requires an explicit connector restart. Selecting a secret alone does not trigger either action. See Cloudflare's [run parameters](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/configure-tunnels/run-parameters/#edge-ip-version).

The VM also receives a global IPv6 address and default route through Stateless Address Autoconfiguration (SLAAC), but the host network IP filter admits only its configured IPv4 source address. Global IPv6 egress is silently dropped upstream. The bootstrap's existing `ssh-only` action uses `ufw insert 1 reject out to 2000::/3` so new global IPv6 connections fail promptly. UFW must have `IPV6=yes` in `/etc/default/ufw`; inspection checks that setting and that the actual `REJECT OUT` rule precedes every potentially overlapping IPv6 outbound user rule. Repair verifies the effective order again after enabling UFW. The destination range preserves `::1` for Nginx, link-local IPv6 and Neighbor Discovery Protocol (NDP), with IPv6 and networking left running. This host policy applies on managed hosts and EC2 alongside cloudflared's IPv4 pin. See Ubuntu's [UFW manual](https://manpages.ubuntu.com/manpages/noble/man8/ufw.8.html) for IPv6 filtering and rejection rules.

A disabled or missing UFW IPv6 setting requires operator correction before firewall mutation. An existing rejection shadowed by an earlier overlapping outbound rule also requires deliberate ordering; UFW can skip insertion of an existing duplicate, so bootstrap refuses that case and names the shadowing rule. An inactive firewall's saved rejection remains resumable by bootstrap when no other saved outbound rule can overlap global IPv6 traffic. If another such rule exists, its effective order is hidden while inactive; bootstrap names it and requires inspection and ordering before mutation. Unrelated IPv4 and disjoint IPv6 outbound rules are retained.

### Future EC2 placement

Use the same Ubuntu image family, `ubuntu` account with passwordless sudo, amd64 architecture, filesystem layout and bootstrap arguments on EC2. An EC2 security group replaces the hypervisor firewall as the outer ingress boundary; allow SSH only from the operator and keep service ports private. The bootstrap's UFW policy remains an additional host boundary. Keep the tunnel ingress until a separately planned ingress change. Moving application persistence to Amazon Relational Database Service (RDS) is separate work; this bootstrap retains SQLite and the private Temporal PostgreSQL layout.

Use an instance role for EC2 backups instead of host static backup keys. The current S3 reader deliberately requires a selected credential file and verifies an Identity and Access Management (IAM) user identity; role credential support and its account/principal checks must be adapted before activating EC2 cloud backups. Bootstrap itself is unchanged and does not enable S3 delivery or install account credentials. The host-move procedure below provides first installation, rehearsal, transfer, cutover and rollback.

## Moving production between hosts

The [operator coordinator](../deployment/move_host.py) uses the two named, pinned SSH connections constructed by `deploy.py`. Transfers pass from source through a private operator file to target; hosts never receive each other's keys. This procedure needs no AWS account or command. Keep deployment-secret values in the committed SOPS-encrypted source and decrypt them only through the existing deploy transport. SOPS configuration checks and local health checks do not establish provider availability.

Before a future move between managed hosts (for example, to EC2), add an `ec2` target to `deployment/hosts.json` with its actual address, deploy user, dedicated key and `cloudflare-tunnel` ingress, and pin its host key. `198.51.100.20` is a documentation address only. No `ec2` target is currently configured. Reuse the existing tunnel token and hostname. Prepare the configured target and update both hosts' tools:

```sh
python3 deployment/deploy.py --host ec2 --bootstrap-host --check
python3 deployment/deploy.py --host ec2 --bootstrap-host
python3 deployment/deploy.py --host primary --install-host-tools
python3 deployment/deploy.py --host ec2 --install-host-tools
python3 deployment/deploy.py --host primary --install-host-tools --check
python3 deployment/deploy.py --host ec2 --install-host-tools --check
```

The target needs its installed units, protected directories, pinned Temporal images and nonsecret Compose configuration. It needs no release, selected secrets, application database or Temporal schema. Both hosts' tools must match this checkout. Tool installation derives dependency order from the allowlisted Python imports, installing dependencies before their entry points; atomic replacements retain each tool's prior bytes. Interruption checks cover every file boundary when upgrading the retained `229bca9` tools. Preflight refuses identical names/addresses, a nonrunning source, a live target, a nonterminal move receipt, differing retained releases or insufficient disk. It reports source and target free space against an estimated archive budget, then checks actual compressed and expanded sizes before restoration. The operator also needs space for the relay archive. Do not use a global address override that resolves both names to one host.

Run an online rehearsal first:

```sh
python3 deployment/move_host.py rehearse --from primary --to ec2
```

A rehearsal accepts an empty tunnel target or that target's previous rehearsal. It leaves the source live, including when target startup or verification fails. SQLite's backup Application Programming Interface (API) supplies a consistent database snapshot; immutable audio is linked or copied while incomplete render scratch files are omitted. The manifest describes the copied database, rather than an earlier live query. Daily backups use the same online path without stopping Rill. The source visibility count and dump share one exported PostgreSQL transaction, so workflow changes during rehearsal cannot fabricate a parity failure. SQLite and the two Temporal databases remain independent online recovery points; rehearsal cannot prove a quiesced production pair or recover later source writes.

The archive retains `snapshot/`, its `backup.json`, the source's exact retained `release.tar.gz`, and both Temporal custom dumps with their existing checksum manifest. A value-free `move` field in `backup.json` adds namespace identity, the visibility snapshot's open-workflow count and dump hashes. This is needed to verify a new host without consulting a changing live source. Deployment secrets, environment files, connector tokens and certificate material remain outside the archive. Every embedded payload checksum and the outer transfer digest are checked on the operator and target. The existing recovery validator retains its 10,000,000,000-byte expanded-set bound; larger sets require a separately reviewed limit change. A fresh target uses the promoter's root-only `--first-install` mode: the same release verifier and immutable selection logic as promotion, refusing any existing current release, selection, secrets aliases or SQLite database, and starting nothing. The archive release supplies its digest; the local checkout is never substituted for the source release.

Before installing secrets or restoring data, the target's app, reconciler, Temporal, ingress and timers are persistently disabled and stopped, including triggered backup jobs. Move tooling atomically writes `/var/lib/finalfm-ops/maintenance-fence` under the same deploy lock used by manual reconciliation, before shutdown or disablement, then stops `finalfm-reconcile.service`. Lock contention refuses before traffic or writer shutdown. Reconcile leaves application units alone while that persistent fence exists; application slots have no independent boot jobs. Rehearsal cleanup, failed targets and source retirement retain the fence across reboot. Only deliberate cutover activation or an authorized source abort clears it, with a directory fsync before writer startup. Active rehearsal retains the fence; its explicit sandboxed start uses only the temporary check-mode override. All move shutdown paths share the same sequence: stop timers first, wait for their jobs to stop, stop Rill and wait for writers to exit, then stop containers. This prevents a late backup job from racing the stopped-data archive or restoration. Source quiescence retains PostgreSQL for the offline dumps; target fencing, retirement and failed-cutover cleanup stop it too. This prevents reboot activation during restoration or rehearsal. Source and target write durable receipts under `/var/lib/finalfm-ops/move-host.json` and `moves/<run>/receipt.json` before each consequential phase. An interrupted receipt blocks another move. Stable maintenance locks protect snapshot/restore and directory replacement; online archives use a shared lock beside the running source. The old target SQLite/audio directory and initialized PostgreSQL directory are retained, never silently deleted. Recreated PostgreSQL and Temporal containers mount the newly selected password file. No schema bootstrap runs over restored dumps.

Rehearsal starts the exact source binary with the promoter's local-deploy drop-in: refresh and Temporal workers are off. The persistent maintenance fence remains throughout rehearsal. The application is started explicitly with that `/run` sandbox while its boot links remain absent. After reboot removes the override, the persistent fence still prevents reconciliation from starting it. Starting nginx can invoke reconcile through its dependency, but the retained fence prevents that invocation from enabling or starting an application. Systemd seccomp (secure computing mode) denies `connect`, `sendto`, `sendmsg` and `sendmmsg`; an execution-start probe must observe the denial before the app starts. This blocks outbound AI (artificial intelligence), text-to-speech, email through Simple Mail Transfer Protocol (SMTP) or Resend, and feed fetching, including loopback mail relays and Domain Name System queries. Accepted health sockets still use ordinary reads/writes. The policy works with historical binaries and does not rely on a new application flag. Native syscall fixture tests include an unfiltered negative control; actual systemd enforcement remains a host check. Nginx stays bound to loopback, cloudflared stays disabled/stopped, and no production timer is enabled by rehearsal. After successful verification, rehearsal completion stops the target app and all rehearsal containers, clears both the `/run` check-mode drop-in and `/var/lib/finalfm-ops/local-deploy.env`, and retains the durable `rehearsed` receipt. The target stays stopped across reboot. Cutover preflight accepts this stopped retained rehearsal without check-mode files. After a failed or completed rehearsal, `python3 deployment/move_host.py rehearse --from primary --to ec2 --abort` clears the paired rehearsal state, including both check-mode files, while preserving data and leaving source service state unchanged. Cleanup accepts a stopped rehearsal target after reboot; a target actually running live is still refused. A rehearsal verifies data, namespace and local ingress; it cannot prove public routing, real provider/mail delivery, voice quality, device playback or production capacity.

After rehearsal succeeds, run the tunnel-to-tunnel cutover:

```sh
python3 deployment/move_host.py cutover --from primary --to ec2
```

Before source quiescence, cutover reads the application SQLite operation records through a read-only connection with a five-second query deadline and a bounded report of at most 20 identifiers, kinds and statuses. Open workflows (including pending, running, waiting and unknown nonterminal states), creator draft generation and station setup suggestions block the offline archive. Closed workflow statuses follow the application store; succeeded/failed authored operations do not block. Private inputs and results are not reported. A refusal prints the running operations and leaves source services unchanged. Clear the begun move receipts with `--abort`, then wait for operations to finish and retry, or explicitly use `cutover --from primary --to ec2 --allow-inflight`. The override permits interrupting paid work, which can require another charged attempt after resumption. This is a point-in-time check, not an admission pause or an exactly-once provider guarantee; avoid starting new production while draining for the move. Database inspection failure refuses quiescence.

Cutover closes traffic by stopping source Nginx, stops backup/health/S3 timers and triggered jobs, stops Rill and waits for its processes to exit, then stops the Temporal server/UI while retaining PostgreSQL for dumps. It persistently disables source startup before target start is authorized. The offline archive, transfer, secrets selection, SQLite/audio restore and both PostgreSQL restores all occur during downtime. The target's SQLite integrity, every table's row count/content digest, all recording files/bytes, namespace identity and archived open-workflow count are checked before app workers can advance state. The count is from restored visibility data before Temporal resumes scheduling; subsequent live counts can change normally. Target Temporal, Rill, Nginx, tunnel ingress and backup/health timers then start. The S3 timer retains its target enablement/active state; this procedure does not activate cloud recovery or refill allowances. Local Nginx `/health` uses `Host: your-domain.example`. The existing direct-loopback workflow health endpoint must report enabled, connected and polling.

After local verification, the old host's app, Temporal, Nginx, tunnel and timers are stopped and disabled again, leaving all its data untouched. Both hosts use the same remotely managed tunnel, token and existing `your-domain.example` hostname/DNS record; no DNS/dashboard change is required.

`--await-public` is the default, with a 600-second bound (`--public-timeout SECONDS`, at most 3600). A 200 response alone is insufficient: tunnel cutover also requires the expected health body and a `cf-ray` response header, proving Cloudflare is in the path. Once target local verification and persistent source retirement have both succeeded, public timeout leaves the target running and enabled, records target `complete_public_unverified` and source `retired`, prints the exact `--finalize` command again, and exits **3**. Other failures after that boundary also preserve the sole verified target; an unsuccessful receipt write is reported as unconfirmed. Public routing failure cannot justify stopping the only writer. `--no-await-public` explicitly skips this proof, exits zero and retains the same unverified target phase for later finalization. This phase blocks another move until finalized. Downtime includes archive, transfer, restore and startup; there is no measured host estimate yet. Successful reports record traffic-close time and each phase's duration, data parity and public verification. Commit a separate change setting `deployment/hosts.json` default to the new host after verified cutover.

Close an unverified move after public health is restored:

```sh
python3 deployment/move_host.py cutover --from primary --to ec2 --finalize
```

Install matching host tools on both hosts from this checkout before using the new option. Finalization requires paired cutover receipts with the same run, source/target identities and durable target start intent. It accepts target `failed_stopped` with `target_started: true`, `complete_public_unverified`, and already `complete` for an idempotent retry; the source must be `failed_stopped` or `retired`. It reads current service state: source app, Temporal, Nginx, any installed cloudflared and all timers must be stopped and persistently disabled (or masked), with no running Temporal server/UI or scheduled jobs. Stopped template slot units may report `UnitFileState=static`; this exception applies only to the blue/green application instances. The target app must be active and disabled/static, with reconciliation enabled for boot; target Temporal, Nginx and its tunnel connector must be active and persistently enabled, with the Temporal container running, no rehearsal check-mode files, healthy local Nginx and an enabled, connected, polling workflow worker. Public health must pass the tunnel target gate; `--no-await-public` is refused with `--finalize`.

Only after those checks does finalization update the source to `retired` and target to `complete`, in both the latest and per-run receipts, and print a summary. It never starts, stops, enables or disables services, restores data, selects secrets or runs providers. A failed check leaves the receipts unchanged. Lost responses during receipt updates can be retried with the same command; completed receipts are accepted after rechecking current health. A later move can then pass receipt admission. The source data remains stale; do not start it independently or replace the live target with it.

For later moves between tunnel hosts, such as moving to a new VM or EC2, retain the same remotely managed tunnel, token and existing `your-domain.example` hostname/DNS record. The new host runs cloudflared using the same selected token file. Cloudflare documents [replicas sharing one tunnel and its configuration](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/configure-tunnels/tunnel-availability/deploy-replicas/) and [traffic routing across available replicas](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/get-started/tunnel-useful-terms/#replica); either connected host may receive requests. Therefore this application's single-writer cutover must finish shutting down the old connector before starting the new one. There is no DNS/dashboard action for this direction, and the public gate runs automatically after local verification.

The coordinator's source quiescence stops `cloudflared.service` and persistently disables it before authorizing target start; retirement repeats fencing. To verify the old connector before any manual recovery start, on the old host run `sudo systemctl disable --now cloudflared.service`, wait for it to finish, then inspect `sudo systemctl show cloudflared.service --property=ActiveState --property=UnitFileState --property=MainPID`. Require `ActiveState=inactive`, `UnitFileState=disabled` and `MainPID=0`; `disable` alone does not stop a process. Confirm the old connector ID has no active connections in the tunnel dashboard and stop any separately launched replica too. Cloudflare's [shutdown behavior](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/configure-tunnels/run-parameters/#grace-period) stops accepting new requests and drains existing ones before exit. The ordered shutdown requirement follows from Rill's single-writer contract; shared tunnel credentials alone do not enforce it.

Inspect interruption state or abort before target start:

```sh
python3 deployment/move_host.py cutover --from primary --to ec2 --status
python3 deployment/move_host.py cutover --from primary --to ec2 --abort
```

Abort requires matching receipts (or a source-only `begun` receipt before target pairing), no target start intent on either host, and no running target app/Temporal. Source begin snapshots the current serving slot and immutable selection in the existing move receipt under `deploy.lock`. Abort takes the same lock and refuses before any service change or fence removal if that selection differs; a concurrent upgrade requires inspection rather than replaying the old application activity. Receipts created before the selection snapshot was introduced also refuse automatic source restoration. For an unchanged selection, abort keeps the target stopped, restores non-application enablement and active containers/Temporal, clears the source maintenance fence and restores the current application through the same reconciler under deployment exclusion. Saved application enablement/activity never chooses or starts a slot. Ingress starts after releasing the lock so its systemd reconciliation dependency can run, followed by previously active timers and source health verification. After target start intent but before confirmed target local verification and source retirement, a failure still attempts to stop and disable both hosts, including a lost start, verification or retirement reply. It prints confirmed versus unconfirmed stops, receipt locations and safe status commands. An unreachable host is explicitly unconfirmed; do not restart the other writer until the unreachable host is fenced. Abort is refused after start intent because target writes may already exist. For a target now verified live with the source fenced, use `--finalize`; otherwise follow deliberate recovery with retained target data/receipts. Never replace target writes with the stale source database. A crashed operator can leave only the target live; source persistent disablement prevents a second writer, and the interrupted receipts expose the unfinished move.

After a future move, retain the stopped source, pinned operator access and protected data until the new host's backups and daily listening have been reviewed. Deliberately remove it or retain it as stopped recovery infrastructure. Removal and data deletion are separate operator actions, never automatic cleanup by the move command. A reverse move requires the source still to exist, the same exact compatible archive on both hosts and a fresh current-data transfer.

## Verification and one target artifact

Run full checks before merging changes or promoting a release candidate. Use a separate checkout when running `make ci` alongside active frontend development so release bundling does not replace the assets served by your working tree:

```sh
npm ci
npm exec --workspace frontend -- playwright install chromium
make ci
```

`make ci` runs documentation, Go race/vet, deployment/recovery unit tests, collector tests and browser-shard coverage checks, builds one Linux archive with its TypeScript/frontend check, then runs Playwright against that bundled frontend with `FINALFM_E2E_BUILT=1`. Normal app pages reuse the release assets; component fixtures and tests that deliberately hold or replace source modules use development imports on the same server. Standalone `npm run test:e2e` retains ordinary development pages. Select installed Chromium through `PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH` when needed. Tests make no paid provider request. Local browser runs use up to four available CPU workers with no retries and automatic failure screenshots; full traces are an explicit diagnostic option (`--trace=retain-on-failure`). There is no repeated release build, isolated recovery smoke or final aggregation job in routine CI.

In GitHub Actions, [Pre-merge checks](../.github/workflows/verify.yml) runs on pushes to `main`, pull requests, and manual `workflow_dispatch`. The `release` job runs non-browser checks and uploads one archive, then four browser shards download its frontend and run in parallel. Workflow success requires all five jobs; an uploaded archive is insufficient if any browser shard fails. The local `deploy.py --github-revision` command requires the successful run for that PR's exact head and the same source tree as the selected main revision.

**Go 1.27.1** and **Node 22.23.2** are pinned in [build.env](../deployment/build.env). Native GCC/binutils, static libc development files, `pkg-config` and `libopus-dev` are required; hosted CI selects `gcc-13` on Ubuntu 24.04. The build refuses a missing static `libopus.a` before compiling. The single archive contains `finalfm`, `finalfm-access`, `web/`, `LICENSE`, `licenses/OFL.txt`, `release.json` and `FILES.sha256` (binary names stay `finalfm`/`finalfm-access` inside release tarballs for backward-compatible host systemd units; see [compatibility identifiers](branding.md#compatibility-identifiers)). The manifest records the tested commit, Git tree, full source digest, binaries, recording writer policy and toolchain, including the libopus version and static archive SHA-256; external `SHA256SUMS` identifies the archive. Opus is linked into the static binary, so no runtime encoder package or subprocess is required. Output is under ignored `.tools/release/`, with `artifact.path` selecting the successful build. Record the digest when promoting; different compiler images need not produce identical bytes.

### Opus recording rollout

This source tree has `const WriteOpusRecordings = true` in [audio.go](../internal/audio/audio.go). Release builds from this tree emit `recording_writer: "opus"` in `release.json`:

- **Writer policy:** New 24 kHz and 48 kHz recordings are encoded as 32 kbps mono VBR Opus inside MP4 containers (`audio/mp4`, metadata `"format":"opus"`). Other supported sample rates retain WAV, and existing legacy WAV recordings are never transcoded.
- **Reader and backup compatibility:** Current binaries read, serve, seek, and back up both legacy WAV and Opus MP4 recordings seamlessly.
- **Rollback floor:** Once any recording metadata contains `"format":"opus"`, you must not roll back to a historical pre-Opus binary that lacks Opus reader support — older binaries cannot locate Opus recordings and would attempt to re-synthesize speech. For a fresh deployment, stay on Opus-capable releases (`recording_writer: "opus"`). If you are upgrading a legacy WAV-only host from before dual-format Opus support existed, first deploy a dual-format WAV-writing bridge release (`WriteOpusRecordings = false`, `recording_writer: "wav"`) and retain it as the rollback target before deploying a `recording_writer: "opus"` artifact.
- **Smoke verification:** `make smoke` reads `recording_writer` from the candidate's `release.json` manifest and verifies the corresponding container format (including Opus codec entry, decoder config, and edit-list encoder-delay trimming when `recording_writer` is `"opus"`). Real-device playback checks (Safari, iOS, CarPlay seeking and boundary transitions) remain separate manual verification.

`make release-check` and `make smoke` remain optional maintenance tools. They are not part of routine pre-merge CI or deployment.

## Optional built-artifact smoke

`make smoke ARTIFACT=.tools/release/<candidate>.tar.gz` extracts and verifies the actual archive, serves its bundled frontend, starts its binary, explicitly publishes one fictional source-excerpt preview and verifies the stored segment's review label. It checks the pre-data-open production/local refusal, the packaged operator's create/code/revoke actions on a separate temporary database, readiness, capabilities, disabled news worker, unknown-publication 404, unvoiced-publication GET/HEAD 409 `audio_not_ready`, POST 503 `speech_unavailable`, absence of generated media and measured clean fixture shutdown. It then seeds the committed synthetic Opus tone and metadata before a separate startup, checking `audio/mp4`, the format-specific ETag, GET, HEAD, Range 206 and revalidation without speech generation. A transcript publication does not require audio. Fixture login codes are captured in memory and omitted from logs/results.

The smoke then rehearses **same-artifact recovery** on a separate invited-mode fixture database. The packaged operator creates temporary accounts; the application creates a manual, original-only station and publishes fictional creator scripts. Its existing speech adapter points only to a loopback PCM fixture with an explicit fixture model and synthetic key. The actual binary creates the canonical recording key and silent media: WAV for Release A, Opus MP4 for Release B, as declared by the artifact manifest. Opus checks inspect the codec entry, decoder configuration and exact 7,680-frame presentation at 24 kHz, including the edit list that trims encoder delay. A style revision remains unvoiced while preserving the earlier transcript, cast and recording; a private publication also has a cached recording. These generated recording keys, bytes and publication rows come from the binary.

The child holds the stable external lock and must exit cleanly before the existing backup/restore helpers run. The snapshot is restored into a provisioned empty directory; exact database facts and media hashes are checked before the **same extracted binary and provider configuration** restart with seed import disabled. Persisted sessions can read the original publication, pinned cast and identical media through GET, HEAD, byte ranges and ETag revalidation. Unauthenticated and already-revoked sessions are denied; an active non-owner cannot read private text or cached media. The unvoiced revision retains read-only 409 `audio_not_ready` responses. Persisted production Stop, a fixture that refuses further work, unchanged attempt totals and unchanged media files establish that these recovery reads do not regenerate audio.

The client, application and PCM fixture run together in a loopback-only network namespace. Child environments are explicit, with `.env` and the news worker disabled, temporary data and a fixture-only connector at `fixture.invalid`. The initial phase uses `preview`/`none` and trusted local access; the recovery phase uses `preview`, the loopback speech fixture and invited access. The namespace has no external interface; missing credentials alone are not treated as network isolation. No production data, real provider credentials or real dialogue/speech is used. Temporary data is removed; a fixture server log and `result.json` remain in ignored `.tools/smoke/`. Results retain artifact, publication/script revision, transcript/media digests and recording identity, never codes, session tokens or transcript text.

Invited fixture requests manually carry the issued Secure cookie over loopback HTTP and an exact synthetic HTTPS Origin. They check application authorization and cookie attributes, not browser Secure-cookie delivery over HTTPS. The recovery helpers exercise the stopped-child/data round trip, not `systemctl` or the full managed-host procedure. Older-binary rollback compatibility and real-host/device proof remain separate checks.

Linux needs `unshare`, `ip`, `flock` and permission to create a network namespace. The ordinary command uses a user namespace; on hosts that prohibit it, an operator can run this exact root network-namespace command from the repository:

```sh
sudo env -i PATH=/usr/sbin:/usr/bin:/sbin:/bin ./scripts/release-smoke.sh
```

This optional maintenance check can use that form. A denied namespace fails the check instead of silently running with network access. The fixture shutdown time is an observation of this smoke only; it is not an overall production shutdown bound while worker/provider jobs run. Go and browser fixtures provide separate recording-transport evidence.

## Managed-host layout

Blue and green application instances share one SQLite WAL database and audio tree behind the host's HTTPS reverse proxy. Keep immutable artifacts at `/srv/finalfm/releases/<digest>/`. Each `/srv/finalfm/selections/<id>/` contains `release` and `secrets` links plus value-free release/blob metadata. Slots pin complete selections, so draining and serving processes retain their own release/secrets pair.

The root-owned, atomically written `/srv/finalfm/live-slot` JSON is the sole serving authority. Its fields are `slot` (`blue`, `green`, or `null` for legacy), `selection` (the absolute immutable pair), `lease_ready` (native readiness classification), and `previous` (the retained selection and its readiness classification, or `null`). The previous descriptor is retained unchanged by rollback, so repeating `--restore-previous` cannot toggle back to the rejected release. Neither deployment receipts nor service enablement decide what should serve. Malformed state, including the superseded plain-text slot format, refuses; inspect it deliberately rather than inferring a selection from nginx or symlinks.

Reconciliation derives `/srv/finalfm/selected`, `current`, `previous-selection`, the live slot pin, the operator socket alias and `/etc/nginx/rill-upstream.conf` from that state. Existing pins protect running/draining selections; cleanup also retains the state's live and previous pairs even when projection links are missing. An uninitialized host starts no application. `--initialize-selection` establishes the first legacy JSON selection; reconciliation can also import a verified, already initialized immutable legacy pair once when state is absent; stopped fresh/move targets can publish their initial slot without starting services. Adoption of a running legacy host uses the verified serial promotion below.

Keep writable database/audio at the real directory `/var/lib/finalfm`; backups remain at `/var/backups/finalfm`. The dedicated `finalfm` service user owns the data directory. Deployment renders committed encrypted `deployment/runtime.sops.env` into a complete root-owned `/etc/finalfm/secrets/<id>/` directory (mode `0700`, ordinary files `0600`). Stable aliases preserve the existing `/etc/finalfm/` filenames for operator tools. Each slot's `EnvironmentFile` reads its pinned `secrets/runtime.env`, followed by its root-owned `/etc/finalfm/<slot>.env` port setting. Blue binds 8768 and green binds 8769, both on loopback. The optional [self-hosted Temporal password](../deployment/temporal/README.md) remains a separate file, `root:1000` mode `0440` under the same private parent; its value never enters the application environment. The S3 uploader pins the selected secrets directory before reading its explicit credentials and configuration.

Provider keys come only from the environment. Admin → AI edits names, endpoints, models and request limits, and shows **Set by deployment** or **Missing — add `NAME` to secrets**. Built-in names are `ANTHROPIC_API_KEY`, `OPENAI_API_KEY` and `GEMINI_API_KEY`; `GOOGLE_API_KEY` remains supported only in unmanaged environments, with its original precedence over `GEMINI_API_KEY`. Managed secrets allow only `GEMINI_API_KEY`. A custom provider entry uses `FINALFM_PROVIDER_KEY_` plus its ID uppercased with dashes replaced by underscores: `research-models` uses `FINALFM_PROVIDER_KEY_RESEARCH_MODELS`. Save its non-secret definition first, then add its displayed name to the encrypted file and deploy. Missing keys prevent selecting that provider for new work and prevent startup when an active operation already selects it. Startup checks saved operation overrides as well as defaults, without a provider request.

The sealed `provider_credentials` and old `provider_entries.ciphertext` values and revision rows are retired and remain untouched for additive-schema compatibility. The application neither decrypts nor writes them and no longer opens or needs `/var/lib/finalfm-secrets/provider-key`. Current provider entries already retain their non-secret endpoint in `definition_json`. A legacy compatible endpoint that existed only inside a sealed credential must be re-entered in Admin or `FINALFM_COMPATIBLE_BASE_URL`; its key must be re-entered in the encrypted deployment file. During the legacy rollback window, keep `/var/lib/finalfm-secrets/provider-key` at that exact path and keep the database-sealed provider keys valid. The previous binary prefers those sealed keys over environment keys; do not revoke them until that legacy release is retired. Database/audio recovery archives exclude both that file and the installed deployment secrets. Restoring a current release requires the encrypted file and its age key, or re-entered values.

Preserve the packaged public directory modes when extracting a release: directories and binaries use `0755`, other artifact files `0644`. Python's tar data filter ignores directory modes, so extraction under a private operator umask needs explicit directory normalization. Verify that the service user can read `web/index.html`, and check the HTML shell and a referenced script through the candidate service before promotion; a passing `/health` response does not establish frontend availability. Persistent data and credentials retain their private modes.

[finalfm@.service](../deployment/finalfm@.service) supplies instances `finalfm@blue.service` and `finalfm@green.service`, with [runtime.env.example](../deployment/runtime.env.example) as the nonsecret starting environment. Provision `/var/lib/finalfm-ops` as `root:finalfm`, mode `0750`, and `maintenance.lock` within it once as `root:finalfm`, mode `0660`, outside live data. The service can use the lock without being able to replace its inode. Do not replace or remove it. Both slots hold a shared lock for their full lifetimes; online backups also take a shared lock. Deliberate stopped-data restoration takes the exclusive lock throughout validation and directory replacement, preventing a service restart during restoration.

The template preserves the service user, hardening, `OOMScoreAdjust=-500` and `Restart=on-failure`. `flock --shared --nonblock --no-fork` executes the application as systemd's main process. `KillMode=mixed` sends SIGTERM to that application first and permits forced group cleanup at `TimeoutStopSec=13min`, leaving room for the 12-minute application drain and five-second receipt/usage cleanup. On SIGTERM the lease-enabled application stops background work, releases its SQLite leadership lease and drains in-flight HTTP requests. The successor takes over background work after release; requests may last approximately eleven minutes. `RuntimeDirectoryPreserve=yes` keeps the shared `/run/finalfm-operator` directory when either instance stops, preserving the sibling socket and stable operator alias. `/run` clears at reboot; the live slot's unprivileged `ExecStartPre` restores its operator alias using recorded live state. Starting the idle slot cannot repoint that alias.

The template binds the app to loopback and explicitly sets `-production -access-mode=invited -public-origin=${FINALFM_PUBLIC_ORIGIN}`. It defaults `FINALFM_REFRESH_INTERVAL` to `0`, disabling the background news worker; the protected environment file can later select an interval such as `2m`. Explicit acquisition and production operations remain separate. Persist Production Stop through the operator before starting the service, and retain preview/none provider defaults on a fresh database. Existing databases can contain model selections that override those defaults.

Admin → AI persists non-secret provider definitions and revision history. Built-in provider IDs and endpoint namespaces remain stable; provider edits never store keys. Startup never alters or backfills the existing credential tables. A rollback to an artifact without provider-entry support is suitable only before any entry or operation selection relies on it; otherwise retain a compatible artifact or use forward repair.

Provider requests share one in-process pacer per entry, endpoint and credential across text roles, models and speech. Set requests per minute in that provider's AI settings; blank means no fixed spacing. Values range from 0.01 to 60000, without a burst allowance. There is no Gemini pacing default or requests-per-minute environment configuration. Provider settings also control maximum attempts (1–10) and total retry/pacing wait (1–600 seconds); new presets default to three attempts and 60 seconds; unsaved built-in OpenAI/compatible entries retain one attempt and Gemini/Anthropic retain three. Operations may override attempts and request timeout (1–600 seconds). Changes apply to new jobs without restarting; admitted jobs retain their adapters and operation policies. Separate service processes do not share a quota counter.

HTTP 429 and 503 widen spacing and pause every caller sharing that credential, including when requests per minute is blank. A supplied `Retry-After` is honored; Gemini's bounded structured retry advice can extend it. Without advice, overload spacing starts at 30 seconds, grows to two minutes, and recovers toward the configured minimum after successful requests. Pacing and transport backoff share the provider's maximum wait and retain five seconds before the job deadline for useful work. A wait that cannot fit returns a transient deferral with retry advice, releases job admission and preserves the shared embargo. Listener writing and speech have priority for at most four consecutive starts while background work waits. A matching check after four foreground starts may wait up to five seconds for that fair turn, within the saved wait budget, even when source checks are minutes apart. Longer waits still defer without a provider attempt. Already dispatched requests are not interrupted. Optional judging defers a busy quota slot and releases its uncharged claim. Other matching quota conflicts record waiting without reserving or charging an attempt. New reports import before the bounded retry page; see [same-event matching](curation/matching.md) for time, scan and cooldown limits.

The obsolete `FINALFM_GEMINI_VOICE_SPACING` is ignored. Pacing comes only from the provider entry; configuration validation makes no provider request. All admin-saved endpoints use public HTTPS, socket-address checks and refused redirects unless the trusted server's private-endpoint allowance is enabled. Environment endpoints retain their previous behavior.

Deferred matching clears the retired fallback's current sources and reporting date while preserving its prior story versions and retirement marker. Rollback binary `1619e23` excludes source-less stories from selection and its seven-day matching window prevents normal reports from reviving the empty fallback. Compatibility fixtures exercise its unchanged source scoping, library/listening selection and exact preparation paths with the marker removed. This establishes the retirement representation's compatibility, not full release rollback proof. Startup makes no schema or existing-row migration.

The production guard checks authentication prerequisites before data initialization; it does not check all beta gates. Configure the proxy to preserve Host and serve the selected HTTPS origin; do not expose ports 8768 or 8769 directly. Forward API requests and recording ranges without caching private responses. The allowlisted origin must match the configured public origin. Invitation acceptance and email/password sign-in establish opaque Secure, HttpOnly, SameSite cookie sessions. Operator codes remain the bootstrap/recovery path.

Use the bundled provider-free operator command through the same stable shared lock. The lock spans the complete command and prevents an operator writer from starting during an exclusive backup/restore operation; it can coexist with the managed service during normal account administration:

```sh
sudo -u finalfm flock --shared --nonblock /var/lib/finalfm-ops/maintenance.lock \
  /srv/finalfm/current/finalfm-access -data /var/lib/finalfm -stop-production
sudo -u finalfm flock --shared --nonblock /var/lib/finalfm-ops/maintenance.lock \
  /srv/finalfm/current/finalfm-access -data /var/lib/finalfm -create-account <public-handle> -role admin
sudo -u finalfm flock --shared --nonblock /var/lib/finalfm-ops/maintenance.lock \
  /srv/finalfm/current/finalfm-access -data /var/lib/finalfm -issue-code <account-id> -code-ttl 30m
```

After the first administrator signs in, create beta accounts through **Admin → Accounts**. Each invitation provisions a pending email-bound account; acceptance sets its password and starts its assigned grant. The operator command accepts exactly one action. Issued codes appear once in stdout; keep them out of general logs and artifact diagnostics. Legacy owner mapping is explicit and requires separate verified ownership.

For email delivery, put the `FINALFM_SMTP_*` settings in `deployment/runtime.sops.env` with `sops deployment/runtime.sops.env`; deployment renders them into the service environment. Use the variables and TLS modes in the [account delivery contract](invited-access.md#email-delivery). Commit only the ciphertext. Config checks never send mail. Before inviting testers, verify one controlled invitation and password recovery through the configured sender and HTTPS origin. With SMTP unset, only deliberate administrator copy-link delivery is available.

The artifact's `-check-config` command validates configuration with `.env` disabled and providers explicitly chosen, without opening the data store or making provider calls. Keep the supplied preview/none environment until provider admission and spending controls pass their separate checks. Before external access, demonstrate two-account isolation, revoked cached-audio access and real target-device playback/wait/Resume/Stop. A root-served fixture check cannot establish those host/device facts. Host-move rehearsal remains a separate isolated recovery check; routine promotion starts the candidate against the shared live database.

## SSH operator API

The optional operator listener serves the existing API over a Linux Unix socket. The slot template uses `-operator-socket=/run/finalfm-operator/<slot>.sock`; the promoter maintains `/run/finalfm-operator/operator.sock` as a symlink to the live slot, so [rill-operator](../scripts/rill-operator) retains its existing path. The listener is disabled when the flag is omitted. No additional TCP port, browser login, bearer token or account is created. Socket connections carry the stable principal `operator-claude`, role `operator`, handle **Operator (Claude)**. The role name remains distinct for attribution, while the existing administrator checks grant it administrator-equivalent authority. Cookies, origin and CSRF checks are bypassed only for connections accepted by this listener; the TCP API retains invited authentication. Filesystem access to the socket is the credential.

Overlapping slots must bind different absolute `-operator-socket` paths in protected directories. The client defaults to `/run/finalfm-operator/operator.sock` and accepts `scripts/rill-operator --socket /run/rill-green/operator.sock GET /v1/admin/production`. The default client path may be a promoter-managed symlink to the active slot. Servers bind their concrete slot path, refuse existing live sockets and symlinks, and remove only their own socket inode on close. Application code does not create or switch the stable symlink. See [application overlap](blue-green-overlap.md) for readiness, leadership and drain contracts; deployment switching remains separate.

The socket is service-owned, group `rill-operator`, mode `0660`, explicitly applied despite `UMask=0077`. The service must belong to that group. The parent directory must already exist, belong to the service user and prohibit group/world writes. Ancestors must be real directories owned by the service or filesystem root, prohibit world writes except root-owned sticky directories, and allow group writes only to the service's primary group. Symlink components, unexpected owners, unsafe existing sockets and active sockets refuse startup before database initialization. Only a disconnected socket of the expected owner/group with no other-user permissions may be removed. A private staging directory protects creation until permissions are set; clean shutdown removes only the socket inode created by that listener.

Each socket request, including reads and refusals, produces an INFO-or-higher `http_request` log with `actor_id`, role, `peer_uid`, `peer_gid` and `peer_pid` from Linux `SO_PEERCRED`, alongside the existing request reference, method, registered route and status. Bodies, raw query strings and private content remain absent. Existing model/instruction, fuller-evidence, advertising, invitation, account and grant audits record `operator-claude`; other mutations, including feedback triage, use the request audit where no persisted administrator-actor field exists. Enabling socket authority creates no account/session records and requires no schema or startup-row changes.

The socket principal uses the same administrator authorization as invited administrators. There is no route allowlist: existing and future administrator routes share the same checks. This includes advertising settings and revision history, invitations and their delivery/reissue/revocation, account access and session revocation, password-reset issuance, grants, feedback reads/triage, insights, production controls, models/instructions, pricing, catalog sources/topics and station configuration. It also permits the existing administrator operations on creator drafts, publications, documents and production wherever the resource contract already permits administrator access. Version checks, publication immutability, production admission, payer attribution and owner capabilities still apply.

Resource access remains identical to the invited administrator contract: community stations can be read and edited, while another person's private station and owned source configuration/evidence remain unavailable. Global model compatibility and usage views have the same scope as for a browser administrator. Usage-limit metadata exposes each station's name, public owner handle and spending controls for administrator overrides; detailed private station production activity retains the existing anonymous aggregation. Neither view grants private content or Studio access. The synthetic operator identity never inherits a person's legacy listener ownership or heard coverage, including when reading transcripts or copying them into drafts. Owner-only creator token operations and requested draft generation retain their real-owner-account checks; administrator authority does not impersonate that owner. Operator-created stations retain `owner_id=system`, public visibility, catalog sources and automatic publication by default. They retain platform payer attribution and consume their station's usage limit; creation never refills existing limits or starts production.

Station `PATCH` covers name, description, publication mode, brief, writing instructions, player style and transition sound, using the existing `settings_version`; hosts/voices and selection settings retain their current versioned endpoints. `DELETE` is socket-only and requires a JSON `settings_version`. It removes a non-primary station from future discovery/production by storing a `deleted_at` tombstone in the existing JSON row. Rows, immutable publications, recordings and history are retained; access to a removed station becomes unavailable. The configured primary station cannot be removed (`409 primary_station_required`).

Personal identity/session operations remain denied with `403 operator_personal_route_denied`: all `/v1/auth/` routes (session inspection, code exchange, sign-in, sign-out, invitation acceptance and password forgot/reset), `/v1/me/` routes (own usage limit), and `/v1/listeners/` routes (preferences, ad policy, history, completions, audible sessions, personal insights, onboarding and listener-specific selection/preparation). The operator has no browser session, password, personal plan or listening history; these routes require a signed-in person. Administrative invitation and password-reset issuance remain available under `/v1/admin/`. Agent ingestion retains its separate station credential checks. Unknown routes and unsupported methods return the API's ordinary not-found/method response.

Source refresh and feed preview perform the existing bounded acquisition I/O when explicitly requested. Explicit generation endpoints retain the production controls and can call providers; ordinary configuration saves remain provider-free. Before outward actions such as sending invitations, activating real ads or raising budgets, The operator should explicitly confirm outward actions before enabling them.

### One-time owner installation

Install a verified application artifact supporting the operator socket. The slot template retains the old private state directory for compatible rollback artifacts; the current application uses only environment provider keys. The reviewed [bootstrap](#fresh-host-contract) provisions the operator group, membership, slot template and port files while leaving the running application untouched. Follow the [one-time slot transition](#one-time-slot-transition) before starting instances. After the transition, inspect the installed template and live alias:

```sh
command -v curl
curl --version
sudo systemd-analyze verify /etc/systemd/system/finalfm@.service
sudo stat -c '%U %G %a %n' /run/finalfm-operator /run/finalfm-operator/operator.sock
sudo readlink /run/finalfm-operator/operator.sock
```

The host needs `curl` **7.76 or later** (`--fail-with-body`). Reconnect `ubuntu` after the membership change; existing SSH shells do not acquire new supplementary groups. Expected directory ownership/mode is `finalfm:finalfm 755`; the live socket target is `finalfm:rill-operator 660`. `RuntimeDirectoryPreserve=yes`, `SupplementaryGroups=rill-operator`, explicit `ReadWritePaths` and the slot socket flag retain `ProtectSystem=strict`, the shared maintenance lock, invited mode and all existing hardening. The promoter switches the stable alias with traffic; the live unit restores it after reboot. Routine backups leave the instances running.

### CLI and revocation

On the development server, [rill-operator](../scripts/rill-operator) uses the same named target, identity, pinned host-key file and SSH options as [deploy.py](../deployment/deploy.py). Its existing `RILL_DEPLOY_*` configuration applies; no new secret is introduced.

```sh
scripts/rill-operator GET /v1/admin/pipeline
scripts/rill-operator POST /v1/sources < body.json
scripts/rill-operator GET '/v1/admin/pipeline?channel_id=ai-tech'
scripts/rill-operator DELETE /v1/channels/station-id < version.json
scripts/rill-operator sql < query.sql
```

Methods are `GET`, `POST`, `PUT`, `PATCH` and `DELETE`. Paths must be absolute `/v1/...` with letters, numbers, underscores and hyphens in each segment; optional query parameters require validated `key=value` pairs and percent encoding for other characters. For API requests, the remote command uses a fixed socket and curl argument shape, shell-quotes every validated argument, ignores curl configuration/proxy settings, passes the body exclusively on stdin, prints the response and exits nonzero on HTTP or SSH errors. It performs one request with no retry or redirect. Mutation bodies use the existing API contracts and expected saved versions. The `sql` mode accepts no other arguments and sends stdin through the same pinned SSH transport to exactly `sudo -n /srv/finalfm/ops/db-query.py`; SQL is never placed in the remote command. See [read-only database queries](#read-only-database-queries) for installation and bounds.

To revoke group access, the owner runs the following from a separate root/recovery session:

```sh
sudo gpasswd -d ubuntu rill-operator
sudo loginctl terminate-user ubuntu
live_service=$(python3 -c 'import sys; sys.path.insert(0, "/srv/finalfm/ops"); import slot_state; print(slot_state.live_service())')
sudo systemctl restart "$live_service"
```

Removing the pinned SSH key's authorized line also revokes future SSH access; the same termination/restart steps close existing `ubuntu` processes and socket connections. All keys/sessions sharing `ubuntu`, and every other member of `rill-operator`, have the same socket authority. Group removal or key removal alone does not invalidate existing processes' supplementary groups or an already connected request. An admitted mutation can finish before termination/restart; inspect its request reference before retrying. To disable the endpoint for everyone, remove only the socket flag from the installed unit, daemon-reload and restart; retain the runtime directory while its path remains in `ReadWritePaths`. Filesystem permissions are the credential; there is no separate token revocation service.

## Production provider configuration

Choose provider connections, models and limits in **Admin → AI → Providers**. Set or replace keys only with `sops deployment/runtime.sops.env`, commit the ciphertext and deploy, or run `python3 deployment/deploy.py --secrets-only` for the current release. The page reports **Set by deployment** or the exact missing variable. Provider-definition saves perform local validation and never submit or persist a key; model-list refresh is separate authenticated metadata access.

Deployment renders `/etc/finalfm/runtime.env` as root-owned mode `0600`, loaded by systemd. Replace `<static-ip>` with the selected HTTPS hostname or recovery IP in this configuration check, which selects Gemini locally without opening the database or calling a provider:

```sh
sudo systemd-run --quiet --unit=finalfm-config-check --collect --wait --pipe \
  -p User=finalfm -p Group=finalfm \
  -p EnvironmentFile=/etc/finalfm/runtime.env -p NoNewPrivileges=yes \
  /usr/bin/env FINALFM_TEXT_PROVIDER=gemini FINALFM_SPEECH_PROVIDER=gemini \
  /srv/finalfm/current/finalfm -env= -production -access-mode=invited \
  -public-origin='https://<static-ip>' -check-config
```

Use `--secrets-only` to load changed environment credentials through the same blue/green promotion, keeping the worker disabled and Production Stop set. Select the intended models through **Admin → AI → Operations**: persisted selections take precedence over environment defaults. Review any incompatible station voices before acknowledging a model change, then save supported voices through the station's host settings. The initial Gemini pairing is Mara/Sulafat and Jules/Puck. These saves do not rewrite historical casts or generate content.

Configure station and Shared weekly usage limits through **Admin → Usage limits**, retaining the existing concurrency values. An existing explicit-window policy continues unchanged until an administrator saves weekly limits; deployment must not migrate it implicitly. Keep Stop set until the deliberate generation check. These are operational estimated-spend limits, including retries, rather than subscription quotas or a hard currency ceiling. Separate local readiness, authenticated model-metadata access and actual generation evidence: a successful metadata read does not establish quota availability, billing readiness or voice quality. Verify saved selections and Stop after restart before enabling generation.

- [System settings](system-settings.md)
- [Provider configuration](providers.md)
- [Production controls](production-controls.md)

## Request diagnostics and host logs

`-production` writes JSON application logs to stderr with `severity`, `message` and `time`. The systemd service retains these through the host journal. API responses carry a fresh server-generated `X-Request-ID`; typed JSON errors carry the same `request_id`. The browser shows the reference on unexpected failures so an operator can locate the corresponding request without collecting the user's password, invitation token or transcript. When generated output is refused (malformed, cut off at the output token limit, over the turn or word budget, citing unknown sources or rejected by the checker), the request record adds a fixed `cause` naming the rule; raw provider errors and generated text are never logged. An unknown citation also names the input field holding the cited value (for example `story.id`), built only from the input's own field names, or says it appears nowhere in the input.

Request records contain method, registered route template, status, duration, response bytes and a typed error code where available. They omit raw paths/query strings, request bodies, cookies, authorization headers and caller-supplied references. Normal INFO logging retains mutations and failures; successful polling, health and media reads do not produce INFO access records. Source-worker failures use fixed codes. Protected pipeline records and account audit history remain separate operational data.

AWS log collection remains a deployment task. The [host operations guide](host-operations.md) supplies daily local backups, health observations and CloudWatch templates. The [S3 recovery guide](s3-backups.md) supplies the separate backup identity and verification procedure. Preserve the JSON journal records and verify cloud delivery using a sanitized request reference before invitations. The following Google Cloud configuration is retained as a provider-specific reference; it is not the current host collector.

### Google Cloud reference

[ops-agent.yaml](../deployment/ops-agent.yaml) supplies a Google Cloud host's collection pipeline: retain journal records from both slot units and the transitional legacy `finalfm.service`, parse the JSON `MESSAGE`, and map application severity, including `WARN` to Cloud Logging's `WARNING`. It disables duplicate collection through the built-in syslog pipeline; the agent's default host metrics are unchanged. This follows the [Ops Agent configuration contract](https://docs.cloud.google.com/monitoring/agent/ops-agent/configuration) and its [journal receiver](https://github.com/GoogleCloudPlatform/ops-agent/blob/master/confgenerator/logging_receivers.go).

On a Google Cloud VM, merge the template into `/etc/google-cloud-ops-agent/config.yaml`, preserving any deliberately configured host pipelines, then restart `google-cloud-ops-agent` and inspect its status. Restrict cloud log access to operators and set retention deliberately. Agent installation, IAM, cloud delivery and alerting require verification on that host. The app does not proxy cloud logs or store a second log archive.

For the host check, make one controlled failed API request through HTTPS, retain its `X-Request-ID` and find the matching `gce_instance` log by `jsonPayload.request_id`. Confirm its route template and severity, that the application record occurs once, and that query strings, invitation tokens, credentials and request bodies are absent. A locally parsed YAML file does not establish this delivery check. The journal remains the host's immediate diagnostic source if cloud collection fails.

- [Google Cloud structured logging](https://docs.cloud.google.com/logging/docs/structured-logging)
- [Ops Agent receivers and processors](https://docs.cloud.google.com/stackdriver/docs/solutions/agents/ops-agent/configuration)
- [Feedback and system insights](feedback-and-insights.md)

## Maintenance backup

Normal daily and pre-deploy backups keep both Nginx and the application running. The [scheduled runner](../deployment/scheduled_backup.py) serializes with deployment through `/var/lib/finalfm-ops/backup.lock`, resolves the live slot and takes the shared maintenance lock. Run the installed scheduled backup for the usual complete local archive and keep-three retention:

```sh
sudo /srv/finalfm/ops/scheduled_backup.py --keep 3
```

SQLite's online backup API includes committed WAL pages in a consistent snapshot database. Integrity and foreign keys are checked on the copy with `PRAGMA integrity_check` and `PRAGMA foreign_key_check`. Recovery manifests describe that copy and hash every retained payload; no before/after live-data comparison runs. The allowlist accepts only the database and audio tree; unexpected entries and symlinks refuse. Incomplete `.render-*` scratch files are omitted. Missing never-rendered recordings are normal. Pinned metadata with no `format` (or an empty format) requires `<key>.wav`; `"format":"opus"` requires `<key>.mp4`. Unknown formats and missing selected media fail validation even if the other format exists. Both files are preserved when present. S3 recording counts use metadata rather than WAV files; the manifest retains hashes/counts and the artifact/recovery point without transcript text or credentials.

Audio uses hard links on the same filesystem and copying across filesystems. [audio.go](../internal/audio/audio.go) publishes WAV or MP4 media before JSON metadata through `atomicFile`: a `.render-*` temporary file receives the bytes and is closed, then replaces the destination by rename. Existing published inodes are never edited in place. Linking those immutable inodes therefore preserves backup bytes even if a later publication replaces a pathname. Snapshot creation pins JSON metadata, then derives the required media extension from that captured copy, including media missed during directory enumeration. Backup code never changes ownership or permissions on a linked audio file.

The archive format remains `snapshot/`, the exact retained `release.tar.gz`, and, when installed, `temporal/` with `rill_temporal.dump`, `rill_temporal_visibility.dump`, `compose.yaml`, `images.json` and `FILES.sha256`. Both PostgreSQL custom dumps run while Rill serves requests. SQLite and PostgreSQL are independent online recovery points; effect receipts and stable operation identities govern recovery across the pair. Recovery can end expired or uncertain work rather than recreate it. Only a missing Temporal installation skips the dumps; an installed but broken configuration/database fails the backup without replacing its previous success. Password values are read from the mounted secret inside the container, never argv. `/var/lib/finalfm-ops/local-backup.json` retains the archive digest, recovery point, dump hashes and `stopped_seconds: 0`.

The [recovery tool](../deployment/recovery.py) can also create a SQLite/audio-only online snapshot with `backup --online`, an explicit service, the existing maintenance lock, a fresh destination and the artifact digest. This lower-level snapshot excludes the release archive and Temporal dumps. Its stopped backup mode remains available for deliberate quiesced recovery work, including the separate [Temporal recovery](../deployment/temporal/README.md#recovery-and-upgrades) procedure; it is not the daily or pre-deploy path.

The [S3 runner](../deployment/s3_backup.py) uploads that same archive and validates both dump/configuration hashes and set completeness before upload and after exact-version download. This does not activate S3 or establish a PostgreSQL restore. Older sets without Temporal remain readable but do not contain workflow history. Retain a separately quiesced pair before schema upgrades. The [operations update commands](../deployment/temporal/README.md#apply-the-operations-update-on-the-existing-host) install the root tools/units, two-GiB swapfile, swappiness 10, OOM priorities and private UI; `/health` remains liveness and the local-only `/health/workflows` supplies the existing health job with readiness aggregates. No Docker permission is granted to Rill.

Keep snapshots access-restricted: the database includes private content and session/account state. Copy a validated snapshot to an authorized off-host destination after choosing one; no remote backup transfer is configured here. Online backup does not pause, stop or restart an application unit. The [host operations guide](host-operations.md) owns timer installation and backup observations.

## Deliberate disaster restore

A restore replaces current data with a chosen recovery point and can lose subsequent writes. Record the incident, selected snapshot time, expected loss and operator authorization. Close ingress, stop the legacy unit and both slots, and confirm every unit is `inactive/dead`, with main/control PIDs zero and empty cgroups. Exclude unmanaged app, SQLite and recording writers. The recovery tool also inspects Linux `/proc` writable descriptors under data and refuses when it cannot inspect them; this is supplemental to stopping managed units and taking the exclusive maintenance lock. After storage loss, first provision a real empty data directory with the intended service ownership; it can be restored without an existing database. Validate the backup and artifact compatibility before starting any binary on it; application startup performs database/catalog initialization. The tool's integrity/content checks establish faithful copying, not cross-version application/access compatibility.

For a Temporal installation, pause the backup/health timers, stop Rill and await worker exit **before** stopping `rill-temporal.service` (which stops the UI, Temporal and PostgreSQL). Keep all of them stopped while restoring SQLite/audio and selecting its compatible Rill artifact. Extract the validated scheduled set into a new private directory such as `/var/backups/finalfm/restore-set/`; the SQLite snapshot is its `snapshot/` child and the Temporal files its `temporal/` child. Do not start workers against partially restored databases. Preserve the installed encrypted secret set separately; it is deliberately absent from the archive.

```sh
sudo systemctl stop finalfm-health.timer finalfm-backup.timer
sudo systemctl stop finalfm-health.service finalfm-backup.service
sudo systemctl stop nginx.service
sudo systemctl stop finalfm.service finalfm@blue.service finalfm@green.service
sudo systemctl stop rill-temporal.service
```

```sh
restore_service=$(python3 -c 'import sys; sys.path.insert(0, "/srv/finalfm/ops"); import slot_state; print(slot_state.live_service())')
sudo python3 deployment/recovery.py restore \
  --service "$restore_service" --data /var/lib/finalfm \
  --lock /var/lib/finalfm-ops/maintenance.lock \
  --snapshot /var/backups/finalfm/<selected-snapshot> \
  --accept-data-loss
```

The explicit flag distinguishes disaster recovery from deployment. Restore checks checksums/database facts, copies into a new sibling directory, validates it, preserves ownership and retains the old live directory as `finalfm.before-restore-<time>`. The stable lock stays outside both paths for the entire operation. It performs no automatic service restart and never deletes displaced data. Inspect the reported paths and recovery-point loss before restarting the allowed artifact. Confirm ownership, one known immutable transcript and, when present, one known historical recording using its authorized GET/HEAD route with matching original provider/cast identity. Verify a known unvoiced publication still reports `audio_not_ready`. Do not regenerate speech as a substitute for a missing historical-media check. Protect displaced data until the incident is resolved and retention is deliberate.

After SQLite/audio and the matching artifact are restored, restore **both** Temporal databases into fresh PostgreSQL storage. Check the set's checksums and pinned image/schema compatibility; preserve `NUM_HISTORY_SHARDS=128`, namespace `rill` and task queue `rill-workflows-v1`. The following runs in a trusted root shell on the chosen disaster-restore host, after the stop sequence above and explicit incident authorization. It preserves existing PostgreSQL data under a fresh fixed recovery name and refuses to overwrite an earlier recovery copy. After total storage loss, provision the empty PostgreSQL directory directly instead of moving an absent directory.

```sh
sudo -i
set -eu
cd /var/backups/finalfm/restore-set/temporal
sha256sum --check FILES.sha256
test ! -e /var/lib/finalfm-temporal/postgres.before-restore
mv /var/lib/finalfm-temporal/postgres /var/lib/finalfm-temporal/postgres.before-restore
install -d -o 999 -g 1000 -m 0700 /var/lib/finalfm-temporal/postgres
compose() { docker compose --env-file /etc/finalfm-temporal/compose.env -f /srv/finalfm-temporal/compose.yaml "$@"; }
compose up -d --wait --wait-timeout 120 postgres
for database in rill_temporal rill_temporal_visibility; do
  compose exec -T postgres createdb -U temporal "$database"
  compose exec -T postgres pg_restore -U temporal -d "$database" \
    --exit-on-error --no-owner --no-acl <"$database.dump"
done
systemctl start rill-temporal.service
compose run --rm --no-deps admin temporal --address temporal:7233 operator cluster health
compose run --rm --no-deps admin temporal --address temporal:7233 operator namespace describe --namespace rill
# Restoration is complete from here: re-enable the timers however the checks end.
trap 'systemctl start finalfm-backup.timer finalfm-health.timer' EXIT
live_service=$(python3 -c 'import sys; sys.path.insert(0, "/srv/finalfm/ops"); import slot_state; print(slot_state.live_service())')
live_port=$(python3 -c 'import sys; sys.path.insert(0, "/srv/finalfm/ops"); import slot_state; print(slot_state.live_port())')
systemctl reset-failed "$live_service"
systemctl start "$live_service" nginx.service
timeout 60 sh -c 'until curl --fail --silent "http://127.0.0.1:${1}/health/workflows" | grep -q "\"polling\":true"; do sleep 2; done' -- "$live_port"
exit
```

Do not run schema bootstrap over restored databases or copy a live PostgreSQL directory. The local socket trust is confined to this dedicated container; its role/password bootstrap uses the existing mounted password file. An isolated rehearsal uses a separate Compose project, empty data root and loopback API port with fixture providers disabled, never these live paths. If only a legacy SQLite set exists, reconstructing scheduling requires an explicitly bootstrapped compatible Temporal namespace; do not claim that set restores workflow history.

Rill's dispatcher re-submits saved nonterminal station operations every five seconds with the same stable Workflow IDs and deadlines. Temporal joins retained executions or reconstructs missing scheduling; Activities reuse the SQLite draft/review/publication/recording receipts. Progress can differ across the non-atomic pair; operations past the SQLite recovery point can be lost, and advanced Temporal outcomes need not recreate missing SQLite effects. Expired operations fail under the original deadline, and interrupted dispatched attempts remain uncertain rather than receiving automatic new charges. Verify retained immutable publications/audio and current production Stop/allowances before allowing new work. Rehearse a real dump restore and verify retained workflow history plus receipt reuse before declaring recovery complete.

## Compatible binary rollback and promotion

A compatible rollback starts the previous release/secrets pair recorded in `live-slot` in the idle slot, backs up current data online, verifies readiness and bytes, then uses the same switch, observation and drain flow as a new deployment:

```sh
sudo /srv/finalfm/ops/promote.py --restore-previous
```

Current SQLite/audio data remains in place. The command never invokes disaster restore, removes current rows or rewrites history to make an older release work. Keep `current` as the stable alias to `selected/release`; replacing it directly bypasses the complete release/secrets pairing. Success records `previous_restored`; retries first converge current truth and return successfully if the requested pair is already selected. A failed current readiness/byte check does not prevent an explicit rollback from verifying and promoting the retained target.

Concurrent slots require additive startup migrations and backward schema compatibility: additions must preserve the fields and behavior required by the preceding binary. Dropping or renaming live fields and incompatible data rewrites require a separate maintenance migration. Compatibility remains a release-review obligation. Routine promotion performs neither a database-copy rehearsal nor a before/after data-content comparison. Existing ownership/access, publication/recording, session and policy restrictions still govern the older binary. A pre-authentication binary cannot become a rollback target after invited use. A retained pre-lease selection is classified in state and requires a serial stop/start when restored; it cannot overlap another writer. This does not waive the older release’s data/access compatibility requirements. Unknown compatibility requires review or forward repair, never an older database restore.

Retain the previously allowed artifact and its checked manifest. Promotion evidence records application checks, the exact artifact checksum, configuration validation, the online backup, readiness and exact served-byte checks, routing observation and old-slot drain state. Real-device playback remains separate product validation.

## Encrypted deployment secrets

`deployment/runtime.sops.env` is the single editable configuration source for deployments. It is SOPS-encrypted dotenv committed to the repository; plaintext values never belong in another tracked file. .sops.yaml pins its age recipient. Install SOPS 3.8.1 and age 1.2.1 on the deployment machine. The private age key is outside the repository at `~/.config/finalfm-deploy/age.key`; tools use `SOPS_AGE_KEY_FILE` and default to that path. Back up this key in a password manager independently of the repository. SOPS editor use necessarily exposes plaintext to the chosen editor: use an editor configured without swap, recovery or backup files for this operation.

The managed host already uses the encrypted source and immutable release/secrets selector. Install reviewed host tools before promotion when their hashes change:

```sh
python3 deployment/deploy.py --host primary --install-host-tools
python3 deployment/deploy.py --host primary --install-host-tools --check
```

The [shared host-tool inventory](../deployment/host_tools.py) owns the same source-to-installed-name mapping as bootstrap, including operator wrappers and shared imports. Installation atomically replaces changed files as `root:root` mode `0755`, preserves prior bytes as `<name>.previous` and checks all installed hashes. `--check` reports hashes without replacing installed files. Application archives do not update privileged tools.

For configuration changes, edit the existing encrypted source, review its ciphertext and run the standard verified-artifact promotion or `--secrets-only` procedure below. Preserve Production Stop, funding, allowances and worker settings. Configuration preflight checks saved provider selections without provider or mail requests. The importer is only for a first import when no encrypted destination exists; it never exports database-sealed keys or administrator account files.

`sops deployment/runtime.sops.env` runs `sops deployment/runtime.sops.env` using `$EDITOR` and the configured age-key path. Save, close and review the ciphertext diff, then commit it before deployment. Deployment refuses an absent/untracked file, staged or unstaged modifications, unknown names, invalid formats or missing required names. Decryption uses captured `sops -d` output in memory; deploy and import neither write plaintext to development-machine disk nor put values in process arguments or output.

The complete allowlist is the small `SCHEMA` table in [secret_files.py](../deployment/secret_files.py):

| Names | Required | Rendered destination and validation |
| --- | --- | --- |
| `FINALFM_PUBLIC_ORIGIN`, `FINALFM_ALLOWED_ORIGINS` | Yes | `runtime.env`; exact HTTPS origin / comma-separated origins, without path or trailing slash. |
| `FINALFM_TEXT_PROVIDER`, `FINALFM_SPEECH_PROVIDER`, `FINALFM_REFRESH_INTERVAL` | Yes | `runtime.env`; provider IDs and nonnegative Go-style duration (`0` disables the worker). Persisted model settings can override defaults. |
| `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`, `FINALFM_COMPATIBLE_API_KEY` | When a selected operation uses that provider | `runtime.env`; nonempty single-line values. `GOOGLE_API_KEY` is rejected in managed secrets; import preserves its previously effective value under `GEMINI_API_KEY`. |
| `FINALFM_PROVIDER_KEY_<ID_UPPER_SNAKE>` | When a selected operation uses that entry | `runtime.env`; only exact names from current registered provider entries are allowed. Save a new definition in Admin before adding its key. |
| `FINALFM_TEXT_MODEL`, `FINALFM_SPEECH_MODEL` | No | `runtime.env`; nonempty single-line values. |
| `ANTHROPIC_BASE_URL`, `OPENAI_BASE_URL`, `GEMINI_BASE_URL`, `FINALFM_COMPATIBLE_BASE_URL` | No | `runtime.env`; HTTPS URLs, or HTTP only when `FINALFM_ALLOW_PRIVATE_COMPATIBLE_ENDPOINTS=true`. Origins always require HTTPS. |
| `FINALFM_ALLOW_PRIVATE_COMPATIBLE_ENDPOINTS` | No | `runtime.env`; `true` or `false`. |
| `FINALFM_SMTP_ADDR`, `FINALFM_SMTP_FROM` | Together if any SMTP name is present | `runtime.env`; address is `host:port` (port 1–65535); sender is also validated by the application. |
| `FINALFM_SMTP_USERNAME`, `FINALFM_SMTP_PASSWORD`, `FINALFM_SMTP_TLS` | No; username/password together when authenticating | `runtime.env`; TLS is `starttls` or `tls`. |
| `FINALFM_TEMPORAL_ENABLED`, `FINALFM_TEMPORAL_ADDRESS`, `FINALFM_TEMPORAL_NAMESPACE`, `FINALFM_TEMPORAL_TASK_QUEUE`, `FINALFM_TEMPORAL_TLS`, `FINALFM_TEMPORAL_API_KEY` | Address/namespace when enabled; otherwise optional | `runtime.env`; default off, bounded `host:port`, boolean flags. Remote services and API keys require TLS. This self-hosted deployment uses loopback without an API key. |
| `FINALFM_TEMPORAL_POSTGRES_PASSWORD` | Only when provisioning this host's private Temporal database | Separate `temporal-postgres-password` file; generated 32–128 character URL-safe token (`A–Z`, `a–z`, `0–9`, `_`, `-`), `root:1000` mode `0440` under the root-only secret directory. The pinned server template requires this safe alphabet. Existing three-file installations remain supported. |
| `CLOUDFLARE_TUNNEL_TOKEN` | Required for `cloudflare-tunnel` ingress; otherwise optional | Separate `cloudflared-token` file, root-owned `0600`, with `/etc/finalfm/cloudflared-token` selected alias; never in `runtime.env` or argv. |
| `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` | Together with all four S3 identifiers if any backup name is present | `aws-backup-credentials`, `[finalfm-backup]` profile. |
| `AWS_SESSION_TOKEN` | No | Optional session token in that same backup profile. |
| `FINALFM_BACKUP_S3_BUCKET`, `FINALFM_BACKUP_S3_REGION`, `FINALFM_BACKUP_S3_ACCOUNT_ID`, `FINALFM_BACKUP_S3_PRINCIPAL_ARN` | Together with backup keys | `backup-s3.json`: `bucket`, `region`, `expected_account_id`, `expected_principal_arn`; bucket/region syntax, 12-digit account and matching IAM-user ARN. |

All values are single-line, nonempty and bounded; omit unused optional names. Empty optional backup configuration removes the generated backup files; partial backup configuration is refused. Removing SMTP names disables delivery after successful promotion. Provider validation checks presence, not remote key validity or service availability. Configuration checks do not send mail or make paid provider calls.

Temporal's nonsecret Compose setting `FINALFM_TEMPORAL_POSTGRES_PASSWORD_FILE` points to `/etc/finalfm/temporal-postgres-password`; it is not an encrypted password value or an application credential. Follow the [self-hosted service guide](../deployment/temporal/README.md) for schema bootstrap, private file ownership, coordinated password rotation and paired SQLite/PostgreSQL recovery. Secret promotion alone does not change the PostgreSQL role password or recreate an existing bind mount.

To rotate any key, edit with `sops deployment/runtime.sops.env`, commit the ciphertext, then deploy a release or use `--secrets-only` below. Retain old provider credentials through controlled external checks and until every legacy rollback release that prefers them has been retired; preserve its server cipher file throughout that window. A successful local config check or application health response does not establish SMTP/S3 delivery or provider authorization.

If the age key is lost, restore its password-manager copy. Without any copy, generate a new age key in the protected deployment-key directory, replace the age recipient in `.sops.yaml`, and create a new encrypted file with all values re-entered. An accessible host can supply its installed values through a new import after the old ciphertext is moved aside; fresh provider keys can also be issued. The old ciphertext cannot be decrypted with a replacement key. Back up the replacement private key in the password manager and commit the replacement ciphertext and recipient together.

## Upload and promotion

The upload runs on the development machine, using the tested checkout whose tree matches the approved release:

```sh
python3 deployment/deploy.py "$(cat .tools/release/artifact.path)"
```

To reinstall secrets with the currently live release, without building or uploading an archive:

```sh
python3 deployment/deploy.py --secrets-only
```

The [deploy command](../deployment/deploy.py) uses the existing pinned operator identity under `~/.config/finalfm-deploy/ssh/`. `RILL_DEPLOY_KEY_PATH`, `RILL_DEPLOY_KNOWN_HOSTS_PATH` and `RILL_DEPLOY_USER` can select another reviewed identity. It validates committed ciphertext, decrypts in memory, verifies installed host-tool SHA-256 values, and obtains custom key names and saved text/speech/operation provider selections through the installed promoter's read-only SQLite path. It validates keys for the candidate environment defaults plus all saved selections before upload or candidate startup. The server's name-only comparison uses HMACs keyed by a random root-only installation key; plain hashes of values are never returned. Output lists only added, removed and changed names.

It creates a private mode `0700` `/tmp/rill-deploy.XXXXXX/` on the selected host, copies the release archive with SCP when required, and sends the rendered secrets payload on SSH stdin. It invokes the installed root promoter with paths, digests and ciphertext git blob ID, never a secret value in argv. The same SSH session traps exit to remove the upload directory, with a checked second cleanup attempt. Cleanup failure exits nonzero with a value-free message naming the leftover path. The promoter unlinks the payload immediately after opening it, before parsing, validation or lock acquisition, including when promotion fails. The server receives rendered secrets as well as the archive; it receives no age private key or repository.

The [promoter](../deployment/promote.py) verifies the archive and file checksums, normalizes public asset modes and retains the archive under `/srv/finalfm/artifacts/`. Release files install under `/srv/finalfm/releases/<digest>/`. Each immutable selection contains the release link, its private secrets link and value-free release/blob metadata. Candidate preparation pins a complete pair to the idle slot without changing the serving slot. Cleanup retains selected, previous and both pinned slot pairs; secrets never enter release archives.

Normal promotion requires the lease-enabled application contract: concurrent processes share SQLite safely, only the SQLite leadership-lease holder runs background workers, SIGTERM releases that lease and drains HTTP, and startup migrations remain additive and compatible with the preceding binary. Native `GET /health/ready` must return HTTP 200, exactly `Content-Type: application/json`, and the JSON object `{"status":"ready"}` with no additional fields; JSON whitespace is permitted. The response is bounded to 4,096 bytes. Drain returns 503. A 200 HTML shell, empty body, other content type, malformed JSON or other object proves no lease protocol. Such responses and 404 may establish legacy liveness only through `/health` returning `{"status":"ok"}`. Other readiness HTTP failures never fall back. Both the predecessor and candidate must have native readiness for an overlapping promotion, and observation rejects a loss of that protocol.

**Readiness and the background lease ship together.** Lease-protocol releases answer `/health/ready` with exactly `{"status":"ready"}` as `application/json` (`internal/api/readiness.go`); any other 200, such as a pre-lease release's HTML shell, is classified as legacy liveness and cannot qualify a binary for overlap.

The CLI holds `/var/lib/finalfm-ops/backup.lock` to serialize against backups. Serving mutations additionally hold `deploy.lock`. It provides mutual exclusion only. Its contents are never read or written as startup permission or recovery intent.

1. Run the same `reconcile()` used at boot and by explicit recovery. Verify the authoritative selection, disable independent slot boot links, start it if necessary, wait for readiness, derive and validate nginx configuration, reload a running nginx, and verify the responding upstream plus exact served bytes. Before pruning outside a promotion, require that proof and wait for old nginx workers to exit under the deploy lock. If either adjacent durable selection lacks lease readiness, serial recovery first stops non-live writers and confirms inactive/failed state with zero main and control PIDs before restarting the selected backend. A maintenance/move fence prevents application changes. Refuse reuse of any slot still running or draining.
2. Verify retained and candidate artifacts, installed units/drop-ins and enabled reconciler, immutable release/secrets layout, protected configuration and available backup space. Create `/var/backups/finalfm/before-deploy-<UTC timestamp>/` online through the [recovery helpers](../deployment/recovery.py). SQLite's online backup API copies committed WAL state; immutable audio is linked on the same filesystem and copied otherwise. Validate integrity, foreign keys, recording pairs and manifest; retain the newest three complete snapshots. The live backend and nginx continue serving during backup.
3. Prepare and pin the candidate's immutable selection. Keep application units disabled for boot, start the candidate explicitly, wait up to 90 seconds for readiness, and verify its exact HTML shell, entry script and running executable directly on its loopback port. A serial transition fully stops its predecessor before this start; legacy boot enablement is removed before any slotted state can be committed. Native readiness is required for new overlapping releases; adoption may retain the exact legacy binary with its non-overlap classification.
4. Atomically write `live-slot` with the candidate slot and selection, readiness classification and retained predecessor. **That write is the switch point.** Call reconcile to derive aliases and nginx's include from that file, run `nginx -t`, and reload nginx. A failed configuration test never reloads. A lost reload reply leaves the desired include intact; the next reconcile regenerates and reapplies it from truth. There is no independent old-upstream restoration. Verify through `http://127.0.0.1:80` with `Host: your-domain.example` that every health, shell, public-page and script response carries exactly `X-Rill-Upstream: 127.0.0.1:<live-slot-port>`, alongside the exact asset and executable checks. Within five seconds, require repeated complete checks to keep identifying the selected backend for at least 0.5 seconds, resetting that interval on any mismatch. This accommodates old/new accepting-worker overlap after reload. Then observe readiness for 30 seconds. Missing, wrong or ambiguous upstream identity refuses pruning even when both releases bundle identical assets.
5. A handled failure before commit reconciles the old truth. A handled failure after commit attempts the same verified promotion path with the predecessor selection. A process death runs no exception cleanup: the next boot, retry or explicit reconcile serves whichever complete state write won. A selected-release retry verifies that selection without reopening observation or choosing its exited predecessor. Receipts are diagnostic and cannot reverse a durable selection.
6. Persist delivery before draining. Release the promotion lock, then reconcile under deployment exclusion: prove the selected nginx receiver and wait up to 90 seconds for nginx workers in `shutting down` state to exit before requesting `systemctl stop --no-block` for non-live units. Inspect process titles through `ps`, scoped to the current `nginx.service` master PID; require at least one worker. Missing master/workers, inspection failure, unverified routing or a drain timeout preserves both running slots and reports the refusal for a later reconciliation retry. Request buffering remains enabled: an accepted body may still be buffered inside an old worker before it connects to the predecessor, so application HTTP shutdown alone cannot protect it. Waiting for that worker to exit also covers other outstanding old-worker requests. See nginx [request buffering](https://nginx.org/en/docs/http/ngx_http_proxy_module.html#proxy_request_buffering) and [reload lifecycle](https://nginx.org/en/docs/control.html#reconfiguration). `TimeoutStopSec=13min` allows 780 seconds, covering the application's 720-second drain and five-second cleanup. Blocking lifecycle commands and drain observation allow 795 seconds. Record `old_slot_stop_requested`, actual `old_slot_drained` and any timeout or reconciliation error. Another deployment refuses until its idle slot has fully exited. Nginx is never stopped by promotion, rollback, reconciliation or online backup; the predecessor stays available until all old workers have finished relaying requests.

At boot, [finalfm-reconcile.service](../deployment/finalfm-reconcile.service) runs `promote.py --reconcile`, exactly as online recovery does. It precedes nginx and the backup services; nginx requires it through [its drop-in](../deployment/nginx-reconcile.conf). Application units do not order after the reconciler, so it can synchronously start the selected application and verify readiness without an ordering deadlock. If nginx is inactive, reconcile writes and tests the derived include; nginx reads it when it starts afterward. No receiver has yet been observed, so reconciliation reports `pruning_deferred` and does not prune an already running standby. If nginx is active, the same function reloads, checks the responding upstream and exact served bytes, and waits for old workers before pruning. Its 15-minute unit deadline accommodates a serial cleanup plus readiness.

The application template has no `ExecCondition`, `[Install]` or `WantedBy` entry. Neither slot is enabled for boot. The enabled reconciler is the only boot-time slot starter: under the deploy lock it reads the live-slot record, honors the persistent maintenance/move fence, and starts exactly the selected application. Lock-file bytes grant no startup permission. Before adoption, legacy startup remains unchanged; reconciliation can import its existing immutable selection. Adoption disables legacy before publishing the first slotted state. Host-move cutover likewise leaves application boot links absent and enables the reconciler; its explicit sandboxed rehearsal startup keeps the persistent fence, so reboot cannot start a writer after the volatile sandbox disappears.

Reconciliation uses the shared overlap policy for both current and previous selections: if either is pre-lease, it fully stops other writers before restarting the selected backend. This serial exclusion is required before candidate startup and can interrupt service; it is separate from pruning a lease-enabled standby after a proven switch. The same policy covers activation and rollback. Native-to-native successors retain overlap even when a historical predecessor is pre-lease. A newly verified native classification is persisted before candidate startup. During a deployment, reconcile preserves lease-safe standby units; ordinary cleanup reacquires the deployment lock and observes the selected receiver and exited old workers.

The managed Nginx site uses `proxy_pass http://rill_app` with `proxy_hide_header X-Rill-Upstream` and `add_header X-Rill-Upstream $upstream_addr always`. Nginx supplies the actual [responding upstream address](https://nginx.org/en/docs/http/ngx_http_upstream_module.html#var_upstream_addr), including when an asynchronous reload still uses old workers; an application-supplied header is suppressed. A successful `nginx -t`, reload command, matching bundle or separately checked application PID does not substitute for this response evidence.

No phase journal, pending-adoption marker, overlap barrier or separate pre-lease digest list participates in recovery. Unique temporary names make interrupted symlink publication repeatable. A retry starts from current truth, repairs its projections and either returns for the already selected pair or performs a new promotion. Ordinary reboots still interrupt availability; cold-boot reconciliation is recovery, not continuous service.
No database-copy rehearsal, promotion check-mode drop-in, transient pre-deploy sandbox, stopped snapshot or before/after data-content comparison runs. The candidate starts against the shared live database. Host-move rehearsal retains its isolated outbound-denial sandbox and disabled workers because it validates a different recovery operation against historical binaries. No source pull or build runs on the target host.

`--secrets-only` performs this same flow with the current release and new secrets. The idle instance reads its new pinned environment; the old instance retains its original environment while draining. Connector token selection alone still does not restart cloudflared, and Temporal password selection alone does not rotate its database role or recreate existing mounts.

Protected `/var/lib/finalfm-ops/last-deploy.json` records delivery or refusal, selected/candidate slots, the retained artifact, snapshot path, readiness fallback and drain state. A refusal before starting a candidate records `refused_before_downtime`; a failure that leaves the successor selected records `failed_selected_release_retained`, with `rollback_reason` or `reconcile_reason` when applicable. If convergence cannot establish readiness and routing, non-live receivers are retained for inspection. `/var/lib/finalfm-ops/release-secrets.json` remains the stable selected metadata alias and records the release and committed ciphertext's `secrets_blob_id`. No receipt contains plaintext secrets or plaintext secret digests. The client prints the promoter's status and `PromotionRefused` reason without secret values.

### One-time slot transition

Install the matching reviewed host tools and run bootstrap before transition. Bootstrap installs the slot template without boot installation, enables the single boot reconciler, removes obsolete slot boot links without stopping applications, and provisions fixed port files and the managed Nginx include while preserving a serving legacy or slotted host. It does not pin application selections; an initial Nginx start can invoke reconciliation of an existing selection. Installing privileged tools alone does not provision those unit/configuration prerequisites.

```sh
python3 deployment/deploy.py --host primary --install-host-tools
python3 deployment/deploy.py --host primary --bootstrap-host --check
python3 deployment/deploy.py --host primary --bootstrap-host
```

The preferred path has one serial handoff directly from legacy `finalfm.service` on 8768 to the verified lease-enabled application in green on 8769:

```sh
python3 deployment/deploy.py --host primary "$(cat .tools/release/artifact.path)" --serial-upgrade
```

The pre-deploy backup remains online. After validating the candidate selection and slot prerequisites, the promoter stops the legacy process before starting green, preventing two pre-lease background workers. It disables legacy boot startup, starts the lease-enabled candidate on the unused port, waits for native readiness, verifies its bytes, switches Nginx and proves the responding upstream. The serial path requires native `/health/ready`; a 404 fallback cannot qualify the upgrade. Subsequent promotions alternate slots with overlapping HTTP service and background lease handoff. The previous selection retains its native-readiness classification in the same state file; restoring a pre-lease target is serial.

A separate current-release adoption is available on the host:

```sh
sudo /srv/finalfm/ops/promote.py --adopt-slots
```

Adoption is a promotion of the exact current release/secrets pair whose predecessor is `finalfm.service`. Its first invocation imports an existing immutable legacy `selected` pair when no JSON live-slot record exists; no separate initialization or reconciliation command is required. It fully stops and disables legacy, starts and verifies green without enabling it for boot, atomically publishes its serving selection and runs reconcile. The same deploy exclusion and persistent fence apply. Rerunning always reconciles before reporting `slots_already_adopted`, including when both backends were stopped by interrupted recovery. `/var/lib/finalfm-ops/slot-adoption.json` is only an outcome receipt. A legacy HTML 200 persists `lease_ready: false`; ordinary overlapping deployment refuses until a native-ready archive is installed with `--serial-upgrade`. Adoption followed by that upgrade creates two serial handoffs, so direct upgrade is preferable when the lease-enabled archive is ready.

The initial pre-lease handoff is not zero downtime. Nginx remains running, but its old upstream can be unavailable between predecessor shutdown and successor readiness/switch. The gap includes shutdown, startup, readiness and traffic switch; no 2–5-second duration has been measured. Readiness permits up to 90 seconds, and a slow shutdown, migration or failure can extend the gap. Serial upgrade records `stopped_seconds`; adoption's `startup_gap_seconds` also includes predecessor shutdown. These measurements cover one uninterrupted attempt, not elapsed downtime across a killed promoter. Blue cannot start on 8768 while legacy still owns that port. Until the lease-enabled application is live, stopping the old writer before starting another is required.

### Scope and rollback compatibility

Once the application contract and slot transition are in place, routine application and secrets deployments and daily backups preserve HTTP availability. Existing requests remain with the old Nginx workers and application until they drain. Host reboots, cloudflared restarts/token rotation, Temporal restarts, deliberate disaster restoration, host moves and the initial pre-lease handoff are outside this zero-downtime guarantee. Local fixture checks do not establish actual systemd drain, physical-device playback, provider/voice quality or production capacity. [Blue/green deployment verification](blue-green-deployment-verification.md) records the executable checks and their limits.

The public-page-compatible verifier compares `/sign-in` byte-for-byte with the packaged HTML shell, requires `/` to reference the same application entry script, and compares that script's exact bytes. Public HTML can include current recording content. These checks retain extensionless `/sign-in` support for existing artifacts.

For the [agent-session pilot](agent-stations.md), a pre-pilot binary is a rollback candidate only before any station opts in: all four pilot tables must be empty and no station may use `agent_session`. After opt-in, retain a compatible pilot-capable artifact or use a forward repair. Do not remove pilot records or restore an older snapshot to manufacture compatibility.

For the [creator pipeline foundation](creator-api.md), an older binary is a candidate only before any creator document, station credential or programming operation exists. All seven foundation tables must be empty, including revoked credentials, removed entries and exact-retry receipts. Existing drafts, publications and recording metadata must contain no live or frozen document references, copied reference audiences or draft external client identities. Review compatibility with those retained records before selecting an older artifact. After opt-in, use a foundation-compatible artifact or a forward repair; deleting records or restoring old data does not establish compatibility.

For the [editorial storylines](storylines.md), an artifact without storyline support is a rollback candidate only while `frame_targets`, `frame_current`, `frame_variants` and `frame_assessments` are empty. After any frame variant exists, the older artifact serves follow-up transcripts and audio to listeners lacking the required baseline and accepts completions without it. Use a storyline-compatible artifact or a forward repair. Never delete records or restore old data to manufacture compatibility.

## If a promotion leaves traffic closed

A normal candidate failure returns traffic to the previous serving slot and records `failed_previous_release_retained`. Inspect `/var/lib/finalfm-ops/last-deploy.json` before retrying. Check the recorded live slot against the upstream include, the stable operator alias and both instance states. A second deploy waits for the failed or old slot to finish draining. Preserve the candidate logs, receipt and online backup; do not restore a database as deployment rollback.

```sh
sudo cat /var/lib/finalfm-ops/last-deploy.json
sudo cat /srv/finalfm/live-slot /etc/nginx/rill-upstream.conf
sudo readlink /run/finalfm-operator/operator.sock
sudo systemctl show finalfm.service finalfm@blue.service finalfm@green.service \
  --property=ActiveState --property=SubState --property=MainPID --property=ControlPID
sudo journalctl -u finalfm@blue.service -u finalfm@green.service --since '15 minutes ago'
```

`failed_selected_release_retained` means the durable state still selects the successor after a failed operation. Inspect `reason`, `rollback_reason` and `reconcile_reason`. Preserve all processes whose route is uncertain. The state file decides the intended receiver; neither a stale upstream nor an old receipt overrides it. Do not change `current` or an upstream independently to bypass the pinned pair.

Retry the original operation, or explicitly converge the authoritative serving selection:

```sh
sudo /srv/finalfm/ops/promote.py --reconcile
sudo cat /var/lib/finalfm-ops/last-reconcile.json
```

Boot and online recovery run this same path and record `reconciled` only after selected-backend readiness and nginx configuration validation; a running nginx also receives exact-byte checks. Readiness/routing failure prevents ordinary non-live cleanup. A pre-lease selection requires stopping the replacement before restarting it. A persistent maintenance/move fence instead returns `maintenance_fenced`, leaving application units alone. Resume through the move tooling's deliberate cutover activation/abort flow; deleting a fence during an unfinished move is not recovery. Reconciliation retains live data and writes no handoff phase or deployment intent.
For a compatible retained previous pair, use `--restore-previous` as described above. If traffic was deliberately closed for a separate database incident, keep all managed and unmanaged writers stopped. The provider-free ownership handoff remains available:

```sh
sudo systemctl stop nginx.service
sudo systemctl stop finalfm.service finalfm@blue.service finalfm@green.service
sudo /srv/finalfm/ops/promote.py --handoff-database-ownership
```

The command serializes with backup/deployment, takes the exclusive maintenance lock, requires every application instance and Nginx stopped, and confirms writer exit. It validates the database and existing WAL/SHM sidecars as regular, unlinked files before restoring the database owner's ownership and preserving modes/contents. It deletes no live files and performs no data-content comparison. Any subsequent SQLite inspection or incident repair runs as `finalfm`, preserving the receipt and original online backup. Database repair and disaster restoration require their own incident authorization; an old binary or snapshot alone does not establish compatibility.

## Shared editorial export

The separately installed [editorial exporter](../deployment/export_editorial.py) supplies a filtered research copy. Its sudo grant alone does not grant live database access; the optional [database query command](#read-only-database-queries) has a separate grant. It accepts **no arguments or environment path overrides**, requires root, and reads the fixed `/var/lib/finalfm/finalfm.sqlite` location used by promotion/recovery through SQLite `mode=ro` and `query_only`. One WAL read transaction supplies a consistent snapshot; it permits concurrent writers, has a ten-second processing deadline and refuses non-WAL databases. It neither stops the service nor calls HTTP endpoints or providers. It writes filtered rows directly into a fresh database, without creating a whole-database disk copy.

The complete table allowlist is `sources`, `topics`, `articles`, `channels`, `topic_sources`, `source_reports`, `report_versions`, `report_topics`, `stories`, `story_versions`, `story_reports`, `story_topics`, `channel_topics`, `segments`, `station_publications`, `station_segment_coverage`, `shows`, `show_segments` and `channel_playout`. Table definitions and their primary/unique/foreign-key constraints are copied; standalone indexes, triggers and views are not. An unexpected column or missing allowlisted table requires review before exporting.

Only anonymous public RSS catalog sources with empty ownership, reports with empty relational and embedded acquisition scopes, and reported stories with catalog-only embedded evidence are included. Stations must be system-owned, public, automatic and use catalog sources; missing legacy owner/visibility/mode fields use the application's system/public/automatic/catalog defaults. Owner-created stations, including community stations, are excluded. Relationships require retained parents; historical report/story bodies, segment sources/memories, station settings and queue items must also reference only retained catalog evidence/stations. Segments require an explicit retained station and retained story version; creator publication associations additionally require public audience. Nonempty creator-document references and storyline groups are excluded. A public publication does not broaden access to an owner's acquired evidence. Credential-bearing URLs are excluded by local syntax checks; no URL is fetched.

There are no person-naming relational columns in the allowlist. JSON is projected onto reviewed editorial fields at every depth. Ownership/identity keys matching `email`, `password`, `token`, `secret`, `session`, `listener`, `owner`, `actor`, `account` or `credential` are removed case-insensitively, as are `author_handle`, `draft_id`, `external_id`, `request_id`, connector `permission_note`/`allowed_hosts`, connection `error` and unreviewed fields. Editorial prose and host names remain; this is not a prose anonymizer. The following tables are excluded entirely:

| Excluded tables | Reason |
| --- | --- |
| `accounts`, `account_actions`, `account_grants`, `account_grant_revisions`, `account_invitations`, `account_login_codes`, `account_password_resets`, `account_sessions`, `account_traffic_flags`, `audition_access` | People, credentials, access or account attribution. |
| `listener_activity`, `listener_completion_facts`, `listener_history`, `listener_player_styles`, `listener_preferences`, `listener_segment_time`, `listener_sessions`, `listener_tracking`, `onboarding_progress`, `feedback_reports` | Personal listening, preferences, saved choices or private feedback. |
| `creator_drafts`, `creator_draft_generations`, `creator_draft_operations`, `creator_publish_operations`, `creator_station_tokens`, `creator_story_documents`, `creator_story_document_revisions`, `creator_story_document_operations`, `reviewed_segments` | Private documents, drafts, unpublished scripts, credentials or retry receipts. |
| `agent_report_events`, `agent_station_batches`, `agent_station_integrations`, `agent_work_items`, `station_setup_suggestions` | Private agent/project content, credentials or owner setup inputs. |
| `usage_events`, `usage_settings`, `production_policy`, `system_settings`, `system_settings_revisions` | People-linked charges or non-editorial operator policy, including actor attribution. |
| `provider_credentials`, `provider_credentials_revisions` | Encrypted provider credentials and their private administrator audit history. |
| `fetch_runs`, `fetch_reports`, `pipeline_events`, `pipeline_checkpoints` | Operational diagnostics and snapshots outside the reviewed export scope. |
| `frame_targets`, `frame_current`, `frame_variants`, `frame_assessments`, `station_programming`, `station_programming_operations` | Storyline/programming state and receipts outside the reviewed scope/reference rules. |
| `transition_lines`, `transition_audio`, `catalog_meta`, `sqlite_sequence` | Segue caches, seed bookkeeping and internal counters are unnecessary for story selection. |
| `story_match_decisions`, `story_judgments` | AI matching decisions and per-station judgments can name private stations and owner-scoped reports; they stay excluded until the export can scope them. |
| `fuller_evidence_settings`, `fuller_evidence_settings_revisions` | Operator settings with actor ids, not editorial data. |

Every other table, including any future problem-report or advertising-identity table, is excluded by default. Success prints one JSON line containing `path`, `tables` (names mapped to row counts) and the actual `excluded_tables` list. Before group access is granted, the exporter checks the table allowlist, forbidden column names, JSON projection, integrity and foreign keys; failed checks remove the staged file. Missing/linked databases, unsafe export directories, duplicate timestamps, concurrent exports, low disk (less than twice database-plus-WAL bytes plus 512 MiB) and snapshot deadline overruns refuse with nonzero status. SQLite/OS error payloads are not printed.

The exporter creates `/var/lib/finalfm-export` as `0750 root:ubuntu` and each `editorial-<UTC timestamp>.sqlite` as `0640 root:ubuntu`, retaining the three newest exports. Existing directory ownership/mode must match. Staging files remain root-only until validation. Retention touches only regular, non-symlink files matching the timestamped export name; other files are preserved. This copy is for offline inspection, not restoration into the application.

The owner installs the reviewed exporter and its [shared database helpers](../deployment/operator_db.py) manually. From the host directory containing `export_editorial.py` and `operator_db.py`, with `/srv/finalfm/ops` already protected as for the promoter:

```sh
sudo install -o root -g root -m 0644 operator_db.py /srv/finalfm/ops/operator_db.py
sudo install -o root -g root -m 0755 export_editorial.py /srv/finalfm/ops/export-editorial.py
printf '%s\n' 'ubuntu ALL=(root) NOPASSWD: /srv/finalfm/ops/export-editorial.py ""' | sudo tee /etc/sudoers.d/finalfm-export >/dev/null
sudo chown root:root /etc/sudoers.d/finalfm-export
sudo chmod 0440 /etc/sudoers.d/finalfm-export
sudo visudo -cf /etc/sudoers.d/finalfm-export
sudo visudo -c
```

The sudoers `""` restricts the command to an empty argument list; the script also refuses arguments. This export grant adds no live database access, other operator scripts or arbitrary root commands. Claude can then run this through the existing pinned deploy SSH identity as `ubuntu`:

```sh
sudo -n /srv/finalfm/ops/export-editorial.py
```

Use the exact printed `path` for SCP from the development machine, substituting its timestamp and retaining the pinned identity/host-key settings from [deploy.py](../deployment/deploy.py):

```sh
scp -F /dev/null -i ~/.config/finalfm-deploy/ssh/rill-deploy-ed25519 \
  -o IdentitiesOnly=yes -o IdentityAgent=none -o ForwardAgent=no -o BatchMode=yes \
  -o StrictHostKeyChecking=yes -o UserKnownHostsFile=~/.config/finalfm-deploy/ssh/known_hosts \
  -o GlobalKnownHostsFile=/dev/null \
  'ubuntu@192.0.2.10:/var/lib/finalfm-export/editorial-<timestamp>.sqlite' ./
```

The [unit tests](../deployment/export_editorial_test.py) use the frozen `internal/store/testdata/player_styles_main.sql` Store.Open baseline plus the current additive `listener_player_styles` DDL, checking all current table names and allowlisted definitions against Go source. They exercise fictional public/private rows and protection-removal negative controls without opening production data. As documented in [source isolation](source-isolation.md#migration-and-limits), legacy evidence already imported without scope cannot be retrospectively attributed; empty scope remains catalog evidence. Host installation, sudoers validation and production export duration/size remain manual checks.

## Read-only database queries

The separately installed [query command](../deployment/db_query.py) reads the fixed live `/var/lib/finalfm/finalfm.sqlite` database using the exporter's [shared helpers](../deployment/operator_db.py). It accepts exactly one SQL read statement on stdin, no arguments and no environment path overrides, and requires root. Unlike the editorial export, this administrator query facility has no table or row redaction: authorized output can include private content and account data. Keep results in authorized private locations.

The connection uses SQLite `mode=ro`, `PRAGMA query_only=ON`, `PRAGMA trusted_schema=OFF` and a WAL read transaction. Non-WAL or missing/linked databases refuse. It never stops the service, starts an immediate/write transaction, requests a write lock or invokes HTTP/providers. Readers permit concurrent writers; the bounded snapshot can delay WAL reclamation while active.

Before preparing user SQL, SQLite's authorizer allows only `SQLITE_SELECT`, `SQLITE_READ`, `SQLITE_FUNCTION` and `SQLITE_RECURSIVE`; the `load_extension` function is explicitly denied. Every other action is denied, including DML, DDL, transaction control, `ATTACH`/`DETACH` and all user PRAGMAs (including reads). SQLite's single-statement execute API rejects multiple statements. The trusted connection setup runs before the authorizer; user SQL cannot change it. Extension loading is never enabled and no application/user-defined functions are registered.

Queries have a ten-second processing deadline enforced with a SQLite progress handler and return at most 1,000 rows. The installed process applies a 256 MiB address-space ceiling before reading stdin, retaining any stricter inherited limit. A progress callback cannot interrupt an individual built-in function immediately; the memory ceiling bounds large allocations, and this is a trusted operator facility rather than a general hosted SQL sandbox. One extra row establishes `truncated`; shorter results, including exactly 1,000 rows, return `false`. Success prints JSON with `columns`, `rows`, `truncated` and `elapsed_ms`. Binary cells use `{"base64":"…"}`; non-finite numeric results refuse rather than printing invalid JSON. Timeouts and invalid/denied SQL exit nonzero without partial rows or raw SQLite/OS error text. SQL and results are not written to the service audit log; SSH/sudo retains invocation attribution separately from API peer audits.

From the host directory containing the reviewed `db_query.py` and `operator_db.py`, with `/srv/finalfm/ops` owned by root and not writable by the deploy account:

```sh
sudo install -o root -g root -m 0644 operator_db.py /srv/finalfm/ops/operator_db.py
sudo install -o root -g root -m 0755 db_query.py /srv/finalfm/ops/db-query.py
printf '%s\n' 'ubuntu ALL=(root) NOPASSWD: /srv/finalfm/ops/db-query.py ""' | sudo tee /etc/sudoers.d/finalfm-db-query >/dev/null
sudo chown root:root /etc/sudoers.d/finalfm-db-query
sudo chmod 0440 /etc/sudoers.d/finalfm-db-query
sudo visudo -cf /etc/sudoers.d/finalfm-db-query
sudo visudo -c
```

The empty sudoers argument string pins the no-argument command; the script independently checks it. Install the helper beside both scripts before granting access. Retain it while either command uses it. No generic Python/root command, live database file permission or arbitrary path access is granted. From the development server:

```sh
scripts/rill-operator sql < query.sql
```

To revoke SQL access, remove `/etc/sudoers.d/finalfm-db-query`, run `sudo visudo -c`, and remove `/srv/finalfm/ops/db-query.py`. To revoke editorial export, remove `/etc/sudoers.d/finalfm-export`, run `sudo visudo -c`, and remove its installed script; existing exported copies remain readable until separately removed. Revocation prevents new invocations; an already running query can finish within its deadline. Removing the SSH key and terminating existing deploy-user processes as described above revokes the shared transport. These host installation/revocation steps are documented procedures, not evidence that this change is installed.

## Evidence status

The repository contains executable checks and templates. Local results should be recorded alongside the milestone after verification; merely adding the workflow does not prove a hosted CI run. Temporary recovery tests cover committed WAL, transcript/media preservation, unvoiced publications, tamper refusal, a competing service lock and lock continuity during replacement. Built-artifact smoke adds exact historical publication and playable fixture-WAV access after same-artifact recovery, including private/revoked authorization and no regeneration. Focused smoke fixtures cover fail-closed namespace checks, invited transport scope, sanitized failures and the exact PCM endpoint. Host observations separately establish systemd operation, trusted HTTPS and the measured recovery procedure. Power-loss durability, representative load and older-binary compatibility require their own evidence.
