# Private S3 recovery backups

The S3 copy uses the existing complete local recovery archive: the validated SQLite/audio snapshot and its exact application release. The daily local backup remains the recovery source; cloud success requires downloading and validating the exact S3 object version. Application runtime secrets and AWS credentials are outside these archives. This guide is a setup procedure, not evidence that a bucket, credential or cloud recovery has been verified.

Provision resources in a dedicated AWS account and record the 12-digit account ID before creating resources. Avoid ambient workstation AWS profiles; all credentialed backup commands run on the host through its explicit backup profile.

## Confirm the bucket in the AWS console

1. Open **S3 → General purpose buckets → `REPLACE_WITH_BACKUP_BUCKET`** in the dedicated AWS account. Confirm its Region is **US East (Ohio), `us-east-2`**, and record its owning 12-digit account ID. The current destination is this existing bucket; keep its location and pin that exact region in the backup configuration.
2. Keep **Object Ownership: Bucket owner enforced**, with ACLs disabled, and all four **Block Public Access** settings enabled.
3. Enable **Bucket Versioning**. Select **Server-side encryption with Amazon S3 managed keys (SSE-S3)**. Use S3 Standard storage; no archival transition or Object Lock is configured in this slice.
4. Confirm those settings under its **Properties** and **Permissions** tabs. It must be a general-purpose bucket dedicated to private recovery archives; no public policy or website is required. [AWS bucket settings](https://docs.aws.amazon.com/AmazonS3/latest/userguide/create-bucket-overview.html)

The required nonsecret identifiers are the bucket name, owning account ID and exact backup-user ARN. No access key or secret belongs in chat, a screenshot, the repository, a command argument or shell history.

## Set the deletion and recovery window

[backup-s3-lifecycle.json.example](../deployment/backup-s3-lifecycle.json.example) defines two prefix-scoped rules. In the bucket's **Management → Lifecycle rules**, create their equivalent:

| Rule | Scope and actions |
| --- | --- |
| `RillRecoveryCurrent14DaysNoncurrent7Days` | Prefix `recovery/`; expire current versions after 14 days; permanently delete noncurrent versions after 7 noncurrent days. Leave the optional number of newer versions to retain unset. |
| `RillRecoveryExpiredDeleteMarkers` | Prefix `recovery/`; remove expired object delete markers. This is a separate rule without a `Days` value. |

The first rule gives current archives a normal 14-day retrieval window. In a versioned bucket, expiration creates a delete marker and makes the archive noncurrent: an ordinary GET then cannot retrieve it. Its known version ID remains usable until the noncurrent version is permanently deleted, seven days after it became noncurrent. For an unchanged key, that is normally roughly 21 days from upload, with asynchronous lifecycle processing; it is not an exact deletion time or guaranteed retention period. Earlier replacement or administrator deletion starts the noncurrent clock earlier. Once S3 permanently removes that version, it cannot be recovered from S3. [AWS expiration behavior](https://docs.aws.amazon.com/AmazonS3/latest/userguide/lifecycle-expire-general-considerations.html)

Expired-marker cleanup removes only a marker whose underlying versions are gone. AWS requires it to be separate from a rule containing `Expiration.Days`. Lifecycle applies to existing and new matching objects, and operates even though the uploader has no delete permission. No Glacier or other storage-class transition is configured. Keep the local three-archive retention separately; neither window guarantees a successful backup every day. [AWS lifecycle examples](https://docs.aws.amazon.com/AmazonS3/latest/userguide/lifecycle-configuration-examples.html)

## Create one backup-only IAM identity

In **IAM → Users**, create `REPLACE_WITH_BACKUP_USER` with console access disabled. Create a customer-managed policy from [aws-backup-policy.json.example](../deployment/aws-backup-policy.json.example), replacing every account placeholder with the verified personal account ID. Its bucket ARNs already target `REPLACE_WITH_BACKUP_BUCKET`; its `aws:PrincipalArn` must match the user's actual ARN, including any IAM path. Attach this one policy directly to that user; give it no additional policies or group permissions. [AWS IAM user setup](https://docs.aws.amazon.com/IAM/latest/UserGuide/id_users_create.html)

The concrete resource ARNs are:

```text
arn:aws:s3:::REPLACE_WITH_BACKUP_BUCKET
arn:aws:s3:::REPLACE_WITH_BACKUP_BUCKET/recovery/*
```

| Permission | Purpose |
| --- | --- |
| `s3:ListBucket` on the exact bucket | Required for `HeadBucket`; also permits listing that dedicated bucket's object names. It cannot carry a `recovery/` prefix condition because `HeadBucket` has no prefix. |
| `s3:GetBucketPublicAccessBlock`, `s3:GetBucketOwnershipControls`, `s3:GetBucketVersioning`, `s3:GetEncryptionConfiguration`, `s3:GetBucketPolicyStatus` | Inspect the required private-bucket settings without changing them. |
| `s3:PutObject` on that bucket's `recovery/*` | Upload with AES256 encryption and the required conditional-create header. |
| `s3:GetObject`, `s3:GetObjectVersion` on `recovery/*` | Verify HEAD metadata and download an exact version, including a retained noncurrent version. |

The policy pins the resource account and exact principal ARN and permits only HTTPS. It grants no delete, bucket-modification, IAM, ACL, multipart, KMS or log-delivery actions. Bucket and object actions use distinct resource ARNs; `GetBucketEncryption` specifically needs the IAM action `s3:GetEncryptionConfiguration`. [AWS S3 permission mapping](https://docs.aws.amazon.com/AmazonS3/latest/userguide/using-with-s3-policy-actions.html), [HeadBucket requirements](https://docs.aws.amazon.com/AmazonS3/latest/API/API_HeadBucket.html)

The uploader additionally checks the exact STS account and principal before S3 access and supplies the expected bucket owner on every S3 request. `GetCallerIdentity` needs no permission grant, so the policy remains S3-only. [AWS caller identity](https://docs.aws.amazon.com/STS/latest/APIReference/API_GetCallerIdentity.html), [AWS resource-account conditions](https://docs.aws.amazon.com/AmazonS3/latest/userguide/amazon-s3-policy-keys.html)

Create one access key under the user's **Security credentials** tab for this host workload. The secret is shown only at creation. Enter both values through `sops deployment/runtime.sops.env`; retain any recovery copy only in the owner's secret manager. AWS recommends temporary role credentials where supported; this delivery uses the explicitly dedicated IAM user rather than broad account credentials. [AWS access-key handling](https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_access-keys.html)

## Install deployment-managed configuration and credentials

The [encrypted deployment file](deployment.md#encrypted-deployment-secrets) is the only editable source for runtime, SMTP, provider and backup secrets. On an existing host, run its one-time import before editing. Open it with `sops deployment/runtime.sops.env`, enter the dedicated AWS-account backup identity and bucket identifiers, commit the ciphertext, then deploy or run `python3 deployment/deploy.py --secrets-only`. No ambient workstation AWS CLI profile or SDK default credential chain is used.

Deployment renders `/etc/finalfm/backup-s3.json` with only `bucket`, `region`, `expected_account_id` and `expected_principal_arn`, and `/etc/finalfm/aws-backup-credentials` with the `[finalfm-backup]` profile. Both are root-owned mode `0600`. These generated files retain the uploader's current paths and identity checks; do not edit them independently. The bucket region must match the actual region (`us-east-2` for `REPLACE_WITH_BACKUP_BUCKET`). The schema names and all-or-none backup group are listed in the deployment guide.

Create or rotate the dedicated access key in the verified AWS account console, put the replacement values into `sops deployment/runtime.sops.env`, commit the ciphertext and use `--secrets-only`. Revoke the old AWS key after a successful controlled backup verification; a healthy application restart alone does not establish S3 access. The uploader uses only its explicit backup file/profile, without default profiles, ambient credentials, custom endpoints, proxies or instance-metadata fallback.

Back up `~/.config/finalfm-deploy/age.key` in a password manager independently of the repository. If it is lost, create a replacement age key, update `.sops.yaml` and re-enter all values into a newly encrypted file; ciphertext alone cannot recover them. Database/audio archives and S3 copies exclude the live secrets and age key. Existing installed values can be imported through the reviewed import procedure if the host remains available.

The uploader requires the official AWS CLI v2 at `/usr/local/bin/aws` on the dedicated host. Install or update it using the verified Linux installer and use the uploader's controlled environment rather than an operator's ambient AWS configuration. [AWS CLI installation](https://docs.aws.amazon.com/cli/latest/userguide/getting-started-install.html)

## Verification before scheduled cloud success

The uploader derives one exact key from the validated local receipt:

```text
recovery/<scheduled-archive-stem>-<archive-sha256>.tar.gz
```

It uses a single conditional `PutObject` with `If-None-Match: *`, AES256 and the archive's SHA-256 checksum. A timeout or lost PUT response fails that invocation without advancing the cloud receipt. The next invocation checks HEAD on the same deterministic key; an existing matching object is downloaded and verified instead of being overwritten. Conditional creation does not overwrite a present current object, but a delete marker permits a new current version; it is not Object Lock. [AWS conditional writes](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes.html), [policy enforcement](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes-enforce.html)

With the reviewed uploader installed, run this on the dedicated host:

```sh
sudo /usr/bin/python3 /srv/finalfm/ops/s3_backup.py
```

It reads the current `/var/lib/finalfm-ops/local-backup.json` and requires exact account/principal/owner checks, versioning enabled, all public blocks enabled, ACLs disabled, SSE-S3 and no public bucket policy. It uploads that validated local archive, downloads its exact S3 version, compares archive bytes/hash, validates the bundled release and snapshot, and checks SQLite integrity plus historical media hashes. Only that completed verification may write `/var/lib/finalfm-ops/cloud-backup.json`; do not fabricate a success receipt.

The receipt records the bucket, key, version ID, archive/artifact hashes and recovery point without credentials or private content. It explicitly records `application_restore_verified=false`: recurring byte/database/media validation does not establish that the application has restarted from the cloud copy. A failed cloud copy leaves the successful local archive and receipt intact and reports cloud failure.

For the separate initial application rehearsal, retrieve the recorded exact version into a new private operator directory:

```sh
sudo install -d -o root -g root -m 0700 /var/lib/finalfm-ops/cloud-recovery-rehearsal
sudo /usr/bin/python3 /srv/finalfm/ops/s3_backup.py \
  --download-to /var/lib/finalfm-ops/cloud-recovery-rehearsal/archive.tar.gz
```

`--download-to` validates the cloud receipt's exact version without changing its recovery point or starting an app. Restore into a private disposable data directory and use its bundled exact release for provider-free publication/session/cached-media readback. Use the host's current trusted HTTPS origin, not a historical address. Live data, release selection, Production Stop, usage limits and worker configuration remain untouched by this rehearsal.

After that initial cloud recovery proof, enable `finalfm-s3-backup.timer` and the required cloud-backup-age health check. The timer retries the latest completed local archive hourly at `*:15` UTC with up to two minutes of delay and missed-run catch-up; it does not create hourly snapshots. It shares `backup.lock` with local backup/retention. The existing local timer still makes one daily archive. Health must use the verified snapshot's recovery point rather than its most recent upload time. Notifications and centralized logs remain separate work.

S3 Standard storage, noncurrent copies and requests incur account charges. The lifecycle bounds ordinary storage duration, not cost or availability. Daily scheduling provides a target cadence; recovery uses the last verified snapshot rather than assuming the latest scheduled run succeeded.

- [Local backups and host health](host-operations.md)
- [Exact-artifact recovery](deployment.md)
