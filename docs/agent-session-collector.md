# Private agent-session collector

The pilot follows one explicitly configured project and the Codex harness through a private station. The local collector prepares review candidates from selected JSONL files. A separate reviewed export selects and redacts the report fields permitted to leave the machine. Ingestion records reports without requesting dialogue or speech; existing station listening and production controls govern subsequent processing.

The collector uses Python's standard library on Linux. It installs no dependencies, discovers no sessions and installs no recurring task. Original logs remain local. This delivery provides a fixture-tested adapter and a manual review boundary; it does not establish fidelity against a permitted live session trace or measured usefulness.

## Owned private station and credential

Setup requires an authenticated owner session on the configured HTTPS origin and a plan that permits source configuration. Create a fresh owned private station for this pilot. Initial opt-in requires a manual, original-only station with no existing creator drafts or publications, preserving authored work in other stations. `POST /v1/channels` accepts:

```json
{
  "name": "Project work",
  "description": "Private selected project updates",
  "visibility": "private",
  "publication_mode": "manual",
  "source_mode": "original_only",
  "source_ids": [],
  "topic_ids": []
}
```

The returned station supplies its `id` and `settings_version`. Source configuration converts that empty station to private automatic agent-session production with empty RSS/topic selections. Published agent-session versions remain immutable. Agent-session stations retain private sharing and their configured project/harness.

| Owner-session request | Contract |
| --- | --- |
| `GET /v1/channels/{station}` | Read current `settings_version`. |
| `GET /v1/channels/{station}/agent-source` | Read current source revision; an unconfigured source is unavailable. |
| `PUT /v1/channels/{station}/agent-source` | `{ "revision": 0, "settings_version": N, "project_id": "finalfm", "harness": "codex", "enabled": true }` for initial setup of the empty private original-only station. Returns `{source, station}` with new revisions. Existing configuration requires its current source revision and the current station version. Project/harness remain fixed. |
| `POST /v1/channels/{station}/agent-source/credential` | `{ "revision": N }`; returns `{source, token}`. Plaintext token is returned once; rotation replaces the previous credential. |
| `POST /v1/channels/{station}/agent-source/revoke` | `{ "revision": N }`; clears the active credential and returns `{source}`. |

Management uses the owner's authenticated browser cookie and the exact configured mutation Origin. The dedicated bearer token authorizes only `POST /v1/channels/{station}/agent-reports`; it grants no session, report-reading, playback, configuration or production access.

The following optional setup snippet runs in the browser console on the station's HTTPS origin. Replace only the fresh station's ID and project ID. It configures that empty private original-only station and downloads the once-issued token without logging its value. Running it again rotates the credential.

```javascript
void (async () => {
  const stationID = "REPLACE_WITH_OWNED_PRIVATE_STATION_ID";
  const projectID = "finalfm";
  const base = `/v1/channels/${encodeURIComponent(stationID)}`;
  const request = async (path, method = "GET", body) => {
    const response = await fetch(path, {
      method,
      credentials: "same-origin",
      headers: body === undefined ? {} : {"Content-Type": "application/json"},
      body: body === undefined ? undefined : JSON.stringify(body)
    });
    if (!response.ok) throw new Error(`Private station setup failed (${response.status})`);
    return response.json();
  };
  const station = await request(base);
  if (station.visibility !== "private") throw new Error("Select an owned private station");
  const response = await fetch(`${base}/agent-source`, {credentials: "same-origin"});
  if (!response.ok && response.status !== 404) throw new Error("Cannot read source configuration");
  const previous = response.ok ? await response.json() : null;
  const configured = await request(`${base}/agent-source`, "PUT", {
    revision: previous?.revision ?? 0,
    settings_version: station.settings_version,
    project_id: projectID,
    harness: "codex",
    enabled: true
  });
  const issued = await request(`${base}/agent-source/credential`, "POST", {
    revision: configured.source.revision
  });
  const url = URL.createObjectURL(new Blob([issued.token + "\n"], {type: "text/plain"}));
  const link = document.createElement("a");
  link.href = url;
  link.download = "finalfm-agent-token";
  link.click();
  URL.revokeObjectURL(url);
})().catch(error => console.error(error.message));
```

Keep the downloaded credential in a local token file owned by the collector user, with mode `0600` or stricter. Use `data/agent-station/token` within this repository; `data/` is excluded from Git. The collector rejects symlinks and group/other access to a token file. An explicitly named environment variable is also supported. Only the issued `ffagent_` token shape is accepted before any transport, preventing a mistyped variable from sending an unrelated provider key. Token values are never command-line arguments or diagnostic output. Fetch the latest source revision before rotation, revocation or disablement; revision conflicts require a deliberate reload.

## Local configuration

Create a private local directory and a configuration file such as `data/agent-station/config.json`:

```sh
install -d -m 700 data/agent-station
chmod 600 data/agent-station/token
```

```json
{
  "project_id": "finalfm",
  "project_cwd": "/path/to/your/project",
  "harness": "codex",
  "station_id": "REPLACE_WITH_OWNED_PRIVATE_STATION_ID",
  "api_origin": "https://REPLACE_WITH_EXACT_FINALFM_ORIGIN",
  "checks": [
    {
      "command": ["scripts/go.sh", "test", "./..."],
      "check": "scripts/go.sh test ./...",
      "scope": "Local Go suite only; deployment and generated voice remain unverified."
    }
  ]
}
```

`project_id` must match the server configuration. `project_cwd` is the exact absolute path recorded by the selected session; it is used locally and is excluded from the transmitted body. `api_origin` accepts one HTTPS origin without a path, credentials, query or fragment. Delivery uses only its exact station ingestion route and follows no redirects, proxy environment settings or browser credentials.

`checks` is optional. An observed check requires an exact configured command argument list, the configured cwd, one unambiguous call/result pair and an integer final exit code. Include any shell wrapper present in the selected format's command array. The displayed `check` and `scope` contain reviewed, bounded repository-relative descriptions. Command stdout, environment, raw arguments and unrelated tool output are not automatically exported. A successful process exit supports only the stated check, not overall feature completion or deployed behavior.

Work-item identity requires a supplied mapping or individual review. An optional `data/agent-station/work-items.json` can use:

```json
{
  "default": {
    "work_item_id": "invitation-accounts",
    "work_item_title": "Invitation accounts"
  },
  "by_event": {
    "REPLACE_WITH_PREPARED_EVENT_ID": {
      "work_item_id": "recovery",
      "work_item_title": "Account recovery"
    }
  }
}
```

A default is an explicit assertion that all otherwise unmapped selected events belong to that work item. Mixed or ambiguous sessions require per-event mappings or review. The same stable work-item ID connects sessions and later batches to one evolving story. Titles, session names and prose are not used to infer feature identity. Mapping supplies no development ID or material status.

## Prepare, review, export and deliver

Select each permitted session file explicitly. The following template uses a path supplied by the operator; it does not discover files:

```sh
python3 scripts/agent-station/collector.py \
  --config data/agent-station/config.json \
  --state data/agent-station/state.json \
  prepare \
  --session "$SELECTED_CODEX_JSONL" \
  --mapping data/agent-station/work-items.json \
  --review data/agent-station/review-001.json
```

Preparation writes only local data. Add further explicit `--session` arguments for later selected sessions in the same configured project. Each run uses a new review filename and includes pending candidates from earlier scans. It preserves review-file edits and does not overwrite an existing output.

Review that file before export:

- Select the reports permitted to leave the machine; remove unselected entries from `reports`.
- Redact `summary` and `excerpt`, preserving their accurate meaning and claim attribution. Supply each selected report's stable `work_item_id` and title.
- Every prepared report defaults to `material: false` and an empty `development_id`. Set `material: true` only for a reviewed meaningful development and assign its stable development ID. A repeated status update stays non-material or reuses the prior development ID.
- Classify the reviewed `kind` and `status`. Assistant completion prose remains `agent_claim` and may be `agent_reported_complete`; it cannot become an observed check. Preserve both paired check references and the narrow check scope.
- Put permanently omitted candidate IDs in `discarded_event_ids` to retire them locally. Unselected candidates otherwise remain available for later review.
- Set the local envelope's `reviewed` flag to `true` only after inspecting the selected transmitted representation.

Unknown fields and manufactured check evidence are rejected. Export guards common local absolute paths and enforces the API bounds, but human redaction establishes which text may leave the machine. It does not automatically prove the absence of embedded secrets.

Freeze the selected representation locally:

```sh
python3 scripts/agent-station/collector.py \
  --config data/agent-station/config.json \
  --state data/agent-station/state.json \
  export \
  --review data/agent-station/review-001.json \
  --out data/agent-station/batch-001.json
```

The command prints the exact file's SHA-256 and report count. Export makes no network request. Inspect the frozen file and use its digest for the deliberate delivery command:

```sh
python3 scripts/agent-station/collector.py \
  --config data/agent-station/config.json \
  --state data/agent-station/state.json \
  deliver \
  --export data/agent-station/batch-001.json \
  --reviewed-sha256 "$REVIEWED_BATCH_SHA256" \
  --token-file data/agent-station/token
```

`--token-env FINALFM_AGENT_INGESTION_TOKEN` selects that explicitly supplied environment variable instead of a file. Delivery reads no ambient account/provider credentials. On a timeout, unavailable server, invalid receipt or unsuccessful HTTP response, preserve the file and repeat the same delivery command. Do not reserialize it, change `collected_at` or replace its request ID for a retry. A body change with the same request ID is rejected by the server. A changed immutable event requires a new correction event rather than rewriting the earlier report.

The delivery checkpoint advances only after the receipt matches station, project, harness, request ID, SHA-256 of the exact transport bytes and the exact submitted event set with valid server payload fingerprints. Those server fingerprints are opaque; the collector does not duplicate server normalization. A failed or mismatched receipt keeps pending reports and the frozen body available. Local command locking prevents concurrent checkpoint changes.

An explicitly reviewed empty `reports: []` batch is a quiet collection heartbeat. It creates no story or airtime. It carries a fresh acquisition observation; a retry of an older body cannot refresh source health. After more than two hours without fresh collection and receipt, the station reports a collection gap rather than claiming no progress. Roughly hourly preparation remains a manual candidate cadence here; unattended delivery and recurring-task installation require separate trace review and authorization.

## Adapter and checkpoint contract

The adapter supports the narrow rollout families `session_meta`, `turn_context`, `event_msg.agent_message`, and paired `event_msg.exec_command_begin` / `event_msg.exec_command_end`. `session_meta` pins its session ID and project cwd; a different session or turn cwd is rejected. Assistant messages are claims regardless of completion wording. Unsupported records, response-item duplicates, unconfigured commands and ambiguous/orphan check results create no observed-check candidates and are counted as ignored. The installed Codex 0.160.0 serializer names corroborate these record families; a full stable rollout schema was not available from the installed package.

Event IDs derive from project, harness, session ID and record byte offset. Evidence locators are opaque `session:<id>/event:<id>/record:<number>` references; they contain no filesystem path. Complete-line cursors are persisted with a hash of the entire checkpointed prefix. Incomplete trailing lines wait for completion; truncation or prefix rewrites fail without advancing. The same event in a copied file keeps its ID, while changed evidence under that ID is rejected. Preparation checkpoints durable local candidates separately from confirmed server delivery.

Each selected file is limited to 64 MiB and each record to 256 KiB. Up to sixteen explicit inputs and 512 pending candidates are supported. Assistant updates above 16,000 characters are ignored with a count; selected excerpts must be reviewed to the API's 4,000-character bound. Local state is limited to 16 MiB. Each export contains at most 32 reports and 256 KiB. IDs use the API's 1–160 ASCII identity characters; title, actor, summary and excerpt limits are 200, 120, 1,500 and 4,000 characters. Evidence contains 1–8 references, check descriptions at most 500 characters, and scope at most 1,000. API receipt-time bounds additionally reject reports older than ninety days or more than five minutes ahead of collection/receipt.

## Fictional fixtures and verification

The committed fixtures contain wholly fictional, sanitized session records. They are not live traces, provider-reviewed dialogue or audio. A local preparation walkthrough uses:

```sh
python3 scripts/agent-station/collector.py \
  --config scripts/agent-station/fixtures/config.json \
  --state data/agent-station/fixture-state.json \
  prepare \
  --session scripts/agent-station/fixtures/session-a.jsonl \
  --mapping scripts/agent-station/fixtures/work-items.json \
  --collected-at 2026-10-06T12:00:00Z \
  --review data/agent-station/fixture-review.json

python3 -m unittest discover -s scripts/agent-station -p 'test_*.py'
```

The fixtures cover persistent work-item identity, repeated updates, claims without receipts, exact observed success/failure, cursor continuation, copied-file identity, rewrite rejection, source redaction and exact-body receipt/retry handling. The shared [reviewed batch fixture](../scripts/agent-station/fixtures/reviewed-batch.json) pins the collector's complete transport representation for backend compatibility checks. No live harness material, recurring job or provider call is needed for these checks.

## References

- [API](api.md)
- [Source isolation](source-isolation.md)
- [Finite listening](finite-listening.md)
- [Production controls](production-controls.md)
- [Collector](../scripts/agent-station/collector.py)
- [Fictional session fixture](../scripts/agent-station/fixtures/session-a.jsonl)
