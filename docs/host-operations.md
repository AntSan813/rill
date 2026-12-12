# Host backup and monitoring

The host runs daily local recovery archives and five-minute health observations. Private S3 recovery to `REPLACE_WITH_BACKUP_BUCKET` is being prepared before daily-listening activation; the local schedule remains active. CloudWatch delivery and alarm notifications remain separate work. Local success does not establish off-host recovery or alert delivery.

## Local recovery schedule

[scheduled_backup.py](../deployment/scheduled_backup.py) wraps the existing [recovery tool](../deployment/recovery.py). It requires the live application slot to be active, verifies that slot's pinned binary and retained CI archive, checks available space and serializes runner invocations with the deployment backup lock. It takes an online SQLite snapshot under a shared maintenance lock while the application keeps serving and writing. It never stops, starts or restarts an application unit. It does not change provider settings, Production Stop or account sessions.

SQLite's online backup API includes committed WAL pages in one consistent database copy, with a 60-second copy deadline. Integrity, foreign keys, dump digest and row counts are checked on that copy; no before/after comparison against the changing live database runs. Published audio is captured after the database copy, so the archive may contain additional recordings that completed after the database recovery point. Incomplete `.render-*` scratch files are omitted. Metadata is captured before requiring its selected media, avoiding a partial pair when a recording completes during directory enumeration. The pinned copy selects WAV for an absent/empty `format` or MP4 for `"format":"opus"`. Unknown formats and missing selected media refuse the backup; both media files are retained when present.

The [audio publisher](../internal/audio/audio.go) writes a new temporary inode and renames it into place, publishing WAV or MP4 before metadata; existing completed recordings are reused from cache. Neither recordings nor the legacy turn cache are edited in place. The snapshot therefore hard-links these files on the same filesystem, pinning their existing bytes even if a later publication replaces a pathname. A different backup filesystem uses file copies instead. Snapshot code never changes linked-file modes or ownership; the containing snapshot directory remains operator-only. File hashes and manifest validation apply to the captured files.

When Temporal is installed, preflight reads both database sizes with `pg_database_size` using the container's mounted password file and budgets space for the dumps plus their packed copy. After each dump it rechecks the 512 MiB reserve; before packing it budgets the actual snapshot, release and dump bytes with compression overhead. Insufficient space aborts the set, removes temporary files and preserves the previous archive and success receipt. SQLite and the PostgreSQL databases are independent online recovery points, rather than one distributed transaction. Durable application receipts govern restored effects.

Each archive contains `snapshot/` and the exact `release.tar.gz`. Retain the verified application archive at `/srv/finalfm/artifacts/<archive-sha256>.tar.gz` before enabling the schedule. This keeps the compatible binary available beyond CI artifact retention. The snapshot includes account and private publication data; archives and receipts remain operator-only. Runtime credentials are outside this backup.

The supplied timer runs daily at 07:00 UTC with up to five minutes of jitter and catches up after a missed run. The runner retains three `scheduled-*.tar.gz` archives. It preserves manually created backups, bootstrap snapshots and unrelated entries. The latest completed local receipt is `/var/lib/finalfm-ops/local-backup.json`.

Install the two Python helpers beside `recovery.py`, [slot_state.py](../deployment/slot_state.py) and [host_description.py](../deployment/host_description.py) in `/srv/finalfm/ops/`, owned by `root:root` with mode `0755`. The promoter also imports these shared helpers; install the reviewed set together whenever updating the promoter, backup runner or health checker. Install service and timer templates into `/etc/systemd/system/`. Hosts read their public origin from `/etc/finalfm/host.json` and the selected slot from `/srv/finalfm/live-slot`, retaining legacy-unit compatibility until slot adoption. Validate units and run one backup manually before starting the enabled backup and health timers after restoration.

```sh
sudo systemctl daemon-reload
sudo systemd-analyze verify /etc/systemd/system/finalfm-backup.service /etc/systemd/system/finalfm-backup.timer /etc/systemd/system/finalfm-health.service /etc/systemd/system/finalfm-health.timer
sudo systemctl start finalfm-backup.service
sudo systemctl enable --now finalfm-backup.timer finalfm-health.timer
```

An intentionally inactive service remains stopped. Snapshot failure, cancellation or archive failure leaves application lifecycle unchanged and preserves the previous success receipt. A changed live-slot or pinned release selection refuses a new success receipt. Deployment and backup share the backup lock; disaster restore requires an exclusive maintenance lock and checks that the legacy unit and both slot units have exited. The backup runner never restores or replaces live data. Receipts retain `stopped_seconds=0` and record `mode=online`.

To rehearse recovery, extract the trusted archive into a private disposable directory, compare `release.tar.gz` with the recorded artifact digest, and validate `snapshot/backup.json` using the existing recovery procedure. Restore into a disposable data directory first. Historical-media verification uses actual saved recordings, not regenerated speech. An initial archive without recordings cannot establish that media check.

## Health observations

[health_check.py](../deployment/health_check.py) checks the configured HTTPS origin with certificate verification, disk free space and recovery-point ages. It emits one bounded `OpsHealthy` metric in the `FinalFM/Beta` namespace, with `Service=finalfm-beta`, plus diagnostic fields. It makes no provider calls and sends no email.

| Check | Unhealthy condition |
| --- | --- |
| HTTPS | TLS validation, connection or `/health` response fails. |
| Certificate | The served certificate has 48 hours or less remaining, or expiry could not be verified. |
| Storage | Less than 15% of the data filesystem is free. |
| Local backup | The receipt/archive is missing, invalid, future-dated or more than 36 hours old. |
| Cloud backup, when required | A verified cloud receipt is missing, invalid, future-dated or more than 36 hours old. |

Until the initial S3 recovery rehearsal passes, the beta service retains `--defer-cloud-backup`: observations report `cloud_backup_required=false`, retain the actual cloud receipt age or unknown value, and evaluate HTTPS, certificate, disk and local-backup health. Remove this flag after cloud recovery is verified, preserving the current `https://your-domain.example` origin. The default command requires cloud proof; a missing or stale receipt then fails health. Deferral never writes a cloud success receipt or establishes cloud recovery.

Cloud verification uses `/var/lib/finalfm-ops/cloud-backup.json` with the validated recovery point. Do not create a success receipt manually. Local timers cannot detect loss of their own host; an external alarm must treat missing heartbeat data as a failure. Alarm routing and deliberate failure/recovery delivery remain deployment checks.

## AWS resources

Use the private S3 recovery guide for the selected `REPLACE_WITH_BACKUP_BUCKET` bucket, dedicated `REPLACE_WITH_BACKUP_USER` IAM user, isolated host credential file, lifecycle rules and exact-version recovery rehearsal. This backup identity has no CloudWatch permissions.

Create resources in a dedicated AWS account rather than reusing ambient workstation AWS CLI profiles. No cloud resource is created by the supplied templates.

Log collection is a separate deployment task:

1. Create CloudWatch log groups `/finalfm/beta/app` and `/finalfm/beta/health` in the dedicated account and region, with an initial 14-day retention period.
2. Provision a separate logging identity and policy limited to those groups. The older [combined operations policy](../deployment/aws-ops-policy.json.example) is a reference template; do not attach its S3 permissions to the logging identity or use its credential profile for the new backup job.
3. Enter logging credentials directly in root-owned `/etc/finalfm/aws-credentials`, mode `0600`, under the explicit `[finalfm-ops]` profile. Verify the caller's account and principal before agent startup; never fall back to default or ambient credentials.
4. Configure the official CloudWatch agent with [the journal template](../deployment/cloudwatch-agent.json.example) and [the explicit credential file](../deployment/cloudwatch-common-config.toml.example). Collect only the named app, backup and health units. Verify a sanitized app request reference in CloudWatch and confirm that the health event becomes the expected metric before enabling an alarm.

The cloud templates are preparation, not proof of installed collection. Verified S3 recovery, log delivery and notification routing remain separate completion checks. Configure the heartbeat alarm to breach below 1 over three five-minute observations and treat missing data as breaching; verify both the alarm and recovery notification at the intended destination.

Log groups and retention are configured in the console before agent startup. The agent template deliberately omits retention changes: the current upstream log-target implementation creates a stream directly and only inspects group retention when a retention value is configured. Validate these operations against the installed agent version before widening the policy; the template does not grant account-wide log discovery or group creation.

## References

- [Private S3 recovery backups](s3-backups.md)
- [Main deployment and disaster-recovery procedure](deployment.md)
- [Backup service](../deployment/finalfm-backup.service)
- [Backup timer](../deployment/finalfm-backup.timer)
- [Health service](../deployment/finalfm-health.service)
- [Health timer](../deployment/finalfm-health.timer)
- [AWS S3 bucket creation](https://docs.aws.amazon.com/AmazonS3/latest/userguide/create-bucket-overview.html)
- [CloudWatch journal collection](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/CloudWatch-Agent-Configuration-File-Details.html)
- [CloudWatch agent with explicit host credentials](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/install-CloudWatch-Agent-on-premise.html)
- [CloudWatch embedded metric format](https://docs.aws.amazon.com/AmazonCloudWatch/latest/monitoring/CloudWatch_Embedded_Metric_Format.html)
- [CloudWatch agent log-target implementation](https://github.com/aws/amazon-cloudwatch-agent/blob/main/plugins/outputs/cloudwatchlogs/internal/pusher/target.go)
