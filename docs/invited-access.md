# Invited account access

Invited mode provides durable accounts, email/password access, revocable sessions and timed product grants for the Go/SQLite service. Account roles, product capabilities, resource permissions and usage limits are separate checks. Explicit trusted-local mode remains available for development.

## Startup

`-access-mode local` is the default trusted prototype mode. Existing `X-FinalFM-Listener`, `X-FinalFM-Admin` and audio `?listener=` conventions continue to work there; they are identifiers, not authentication. Use this mode for local fixtures and trusted LAN work.

Invited mode requires an exact HTTPS app origin and server-side sessions:

```sh
scripts/go.sh run ./cmd/rill -access-mode invited -public-origin https://radio.example -production
```

`-production` refuses local access before opening or changing the data directory. `-public-origin` cannot be used in local mode. A reverse proxy may terminate HTTPS; the backend does not trust forwarded headers to choose the allowed origin or relax cookie security. Bind the backend behind that proxy and keep the recording/data directory outside the static web root. The startup check validates the account prerequisites, not every remaining beta gate.

## Invitations and account continuity

An administrator invites an email address from **Admin → Accounts**. Issuing the invitation creates a pending account immediately. Acceptance sets the public handle and password, activates that same account, creates a browser session and starts the assigned complimentary grant. Ordinary sign-in uses email and password; there is no public registration endpoint.

Invitations assign Free, Creator or Studio access for a fixed duration. The default tier is Studio. Reissuing a pending invitation preserves its account and invalidates its previous token. Invitation expiry and revocation prevent acceptance. Active or suspended accounts cannot be replaced by inviting the same email again. A consumed invitation cannot create another account or restart its grant.

### Access requests

Signed-out visitors can select **Request access** on the sign-in screen, or use the card that closes the public landing page. Both use the same email form. Requesting access does not create an account or grant access. Valid addresses use the same normalization as invitations and always receive `202 {"status":"accepted"}`, including repeats, existing accounts, open invitations, honeypot submissions and rate-limited attempts. Invalid addresses return `400`; the public response never identifies known addresses.

A new request creates a pending row before any email is attempted. The requester receives a short receipt, and each active administrator with a valid email receives one notice containing the validated requester email and an **Admin → Accounts** link. Repeating a pending request preserves its identity and first-request time and updates its last-request time without another administrator notice. A pending account without an open invitation, including an expired or revoked invitation, follows this request flow; a later administrator invitation reuses that account. An active account creates no request and receives sign-in/password-recovery guidance instead. A suspended account or an address with an open invitation creates no request and sends no new email.

**Admin → Accounts → Access requests** lists at most the newest 100 pending email addresses and first/last request times, newest last-request first, with the total pending count. **Invite** uses ordinary invitation issuance with Studio, 30 complimentary days and a 168-hour acceptance deadline. Account creation, invitation issuance and the request's invitation link/decision metadata commit atomically. Configured delivery emails the invitation; otherwise the existing protected copy-link panel provides it. **Dismiss** records the administrator and decision time. Each request can transition once: repeating either decision or submitting a conflicting stale action returns `409` without another invitation or state change. A later request after dismissal creates a new pending record while retaining the earlier decision.

Access-request admission uses the existing peer/hashed-address limiter: 20 attempts per peer and five per normalized address in a one-hour window. A loopback socket peer may supply exactly one valid `X-Real-IP` from the local reverse proxy; otherwise admission uses the socket peer. `X-Forwarded-For` does not select the peer. Rejected attempts retain the generic acknowledgement and do not store another request or send email. A hidden `website` honeypot is excluded from keyboard and assistive-technology navigation; a nonempty value is acknowledged without storage or mail.

Every admitted submission writes exactly one durable submission-ledger row synchronously in the request transaction, before any address-dependent lookup or branch. Admitted means a valid normalized address has passed the peer/address limits with an empty honeypot. Each ledger entry records only the submission time and normalized-address hash; no email or account/request status is recorded in it. Accounting includes repeats, cooldowns, open or expired invitations, active or suspended accounts, dismissed requests, unavailable delivery, saturated workers and submissions above a site-wide cap.

Every site-wide storage or mail allowance is decided from that submission ledger alone. A rolling 24-hour limit permits the first 200 admitted submissions to create or update their own eligible request rows. Further submissions still add their ledger entry but create/update no request and send no requester or administrator mail, for every address state. Repeats consume the same allowance as unknown addresses. The request transaction prunes submission entries at or before the rolling 24-hour cutoff, the longest cap window; retained request rows and decision history are unaffected.

The requester-mail gate permits the first 100 admitted submissions in a rolling hour. Administrator notices have a separate gate for the first 100 admitted submissions in a rolling hour, using the same ledger. The unit of each gate is submissions, including submissions that send no mail; the notice gate does not count actual recipient attempts. An eligible new request can notify each active administrator with a valid email. Multiple administrators therefore receive fanout for the same admitted submission. Neither receipt eligibility nor a new/existing request branch changes another address's allowance. Reaching an hourly mail gate still stores an otherwise eligible request within the daily limit.

Receipt and existing-access email attempts share a persistent 24-hour per-address cooldown, measured from the later of reservation or successful delivery. Only actual recipient attempts consume that cooldown; skipped or over-cap submissions do not extend it. Administrator notices do not consume a mailbox's requester-mail cooldown. Reservations precede sending and retain failed attempts across restarts. Recipient reservations and successful-send metadata cannot change the submission ledger or global admission decisions.

Access-request mail has two independent capacity slots. Every submission with configured delivery attempts the same slot admission before its address state is read. Each admitted job retains its slot for a fixed 10-second window, even when no mail is sent or delivery finishes early; that same deadline cancels the whole job, including administrator fanout. Cancellation cleanup can finish afterward and does not retain a slot. A saturated pool drops mail work before reading address state; the request transaction still records that submission and decides storage from the ledger. The HTTP response waits for durable accounting and request storage, without waiting for mail. Shutdown cancels the windows and waits for worker cleanup alongside password recovery, which retains its separate pool. Unavailable delivery, worker saturation or send failures preserve otherwise eligible request storage and the acknowledgement. An accepted response does not guarantee delivery. No email addresses, message bodies or tokens are logged.

The additive `access_requests` table retains normalized email, pending/invited/dismissed status, first/last request times, successful receipt time and decision administrator/time/invitation ID. A partial unique index permits only one pending request per email. The `submission` entries in `access_request_deliveries` form the common timestamp/hash ledger; their category and row ID are fixed bookkeeping metadata and their successful-send field remains empty. Receipt and administrator-notice entries in that table record hashed recipient identities with attempted/sent times. Only request transactions insert or prune submission entries; mail transactions prune only expired recipient reservations, retaining later successful-send cooldowns. Startup creates only the new tables and indexes and preserves existing account and publication rows.

Account identity, station ownership, drafts, publications, listening history and privacy survive grant expiry. Suspending an account blocks access and revokes its sessions and outstanding tokens while preserving its work. Resuming a previously active account allows a new sign-in; a never-activated account returns to pending and needs a reissued invitation. Neither operation restores old sessions or tokens.

## Product access

The pure `internal/plans` resolver receives the base tier, one optional complimentary grant and the current time. The effective tier is the higher of the base and active grant. Grant start is inclusive and expiry exclusive; grants do not stack. New invitation accounts have a Free base. Existing operator-created accounts retain Studio base access.

| Capability | Free | Creator | Studio |
| --- | --- | --- | --- |
| Listen to accessible published stations and read their stories | Yes | Yes | Yes |
| Read previously owned stations and saved work | Yes | Yes | Yes |
| Create stations, private stations and owned sources | — | Yes | Yes |
| Write/publish scripts and use host controls | — | Yes | Yes |
| Owner analytics and new owner-funded production | — | Yes | Yes |
| Ad-free entitlement | — | — | Yes |

This milestone establishes capability checks. It does not serve ads, sell subscriptions or establish the final tier quotas. Existing source limits and per-attempt production usage limits still apply. A Studio grant never gives an administrator role or access to someone else's private resources.

Server routes resolve current access rather than trusting the browser. Automatic acquisition and production also check the persisted owner's access; paid provider admission rechecks it inside the reservation transaction. Grant expiry stops unsupported new work without deleting saved material or making it public. Already available authorized publications and recordings remain readable. Administrators have explicit operational authority, but their role does not grant a background payer a plan it lacks.

## Operator bootstrap and recovery

The separate operator tool bootstraps administrator access and retains a local recovery path. It does not load `.env`, call providers, start news jobs, send invitations or offer public signup. Each invocation performs exactly one explicitly requested operation against the selected database:

```sh
scripts/go.sh run ./cmd/rill-access -data data -create-account public-handle
scripts/go.sh run ./cmd/rill-access -data data -create-account operator-handle -role admin
scripts/go.sh run ./cmd/rill-access -data data -issue-code account-ID -code-ttl 30m
scripts/go.sh run ./cmd/rill-access -data data -revoke-account account-ID
```

Account creation returns the opaque account/listener ID and public handle. Issuing a code returns its secret once in JSON stdout. Deliver it through the operator's chosen private channel; the app sends no message. Codes contain 256 random bits, expire after the specified 1-minute–24-hour lifetime, and can be exchanged once. Only SHA-256 code and session hashes are stored. Revoking the account rejects its existing sessions and unconsumed codes.

Sessions use a separate 256-bit opaque secret in a `__Host-finalfm-session` cookie with `Secure`, `HttpOnly`, `SameSite=Lax` and `Path=/`, without a Domain attribute. The default absolute lifetime is seven days. Session validity and account activity are read from SQLite on each API request. A code exchange and session insertion are atomic, so concurrent exchanges yield one session. Logging out revokes the current browser session; another device keeps its independent session. The session and code controls follow the [OWASP session guidance](https://cheatsheetseries.owasp.org/cheatsheets/Session_Management_Cheat_Sheet.html) and [one-use token guidance](https://cheatsheetseries.owasp.org/cheatsheets/Forgot_Password_Cheat_Sheet.html).

## Sign-in and recovery

Passwords use Argon2id with 19 MiB memory, two passes and one lane, following the [OWASP password-storage baseline](https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html). New passwords require 15–128 Unicode characters, at most 512 bytes, without character-class rules. Password work and attempts are bounded in the single server process. Limits use a hashed identifier and the socket peer, except for exactly one valid `X-Real-IP` supplied through a loopback connection from the local reverse proxy.

Password recovery uses an expiring, single-use token. A successful reset invalidates previous sessions and operator codes and requires a fresh sign-in. It leaves the account's role, plan and work intact. Public recovery responses do not reveal whether an address has an account. Email-less operator accounts retain operator-code recovery.

Invitation and recovery links carry their tokens in `/#invite=…` and `/#reset=…` fragments. The browser consumes and removes the fragment before normal app activity. Tokens are not placed in durable browser storage. Only hashes are stored in SQLite. Administrator copy-link actions return a secret once; list views and audit records never contain it.

## Email delivery

The server-side SMTP adapter requires verified TLS, using STARTTLS or implicit TLS. Set the SMTP variables below in the committed encrypted `deployment/runtime.sops.env`, opened with `sops deployment/runtime.sops.env`. Every deployment renders them into root-owned mode `0600` `/etc/finalfm/runtime.env`; do not hand-edit that generated file. Configuration is validated locally; startup and `-check-config` do not contact the mail service.

For an existing host, use the [one-time import and deployment procedure](deployment.md#encrypted-deployment-secrets) first. Rotate a sender credential, including a move to another SMTP service, with `sops deployment/runtime.sops.env`, commit the ciphertext, then run `python3 deployment/deploy.py --secrets-only`. This restarts the current release, checks health and restores its previous secrets if promotion fails. Confirm actual invitation and recovery delivery separately. Back up `~/.config/finalfm-deploy/age.key` in a password manager; losing it requires a replacement age key, an updated encryption recipient and re-entered values, as described in the deployment guide.

| Environment variable | Purpose |
| --- | --- |
| `FINALFM_SMTP_ADDR` | SMTP hostname and numeric port. |
| `FINALFM_SMTP_FROM` | Sender email address, optionally with a display name. |
| `FINALFM_SMTP_USERNAME` / `FINALFM_SMTP_PASSWORD` | Credentials, supplied together when authentication is required. |
| `FINALFM_SMTP_TLS` | `starttls` (default) or `tls`. |

Leaving all SMTP settings unset disables email delivery. Administrators can still deliberately copy an invitation or recovery link for private delivery, and access requests remain available and persisted. Public forgot-password requests return `503 recovery_unavailable` uniformly when no sender is configured. Configured public recovery and access-request mail use bounded background delivery; an accepted response does not guarantee mailbox delivery. Access-request messages are a receipt, an administrator notice or existing-access sign-in/recovery guidance. Transport errors are sanitized and messages, links and credentials are not written to application logs.

## Public HTTP contract

| Route | Behavior |
| --- | --- |
| `GET /v1/auth/session` | Discover access mode, authentication and `recovery_available`. Signed-in responses include `principal:{account_id,listener_id,role,handle}`, `expires_at` and resolved `access`. Always `Cache-Control: no-store`. |
| `POST /v1/auth/sign-in` | `{email,password}` returns a session and secure cookie; invalid credentials return a generic `401`. |
| `POST /v1/auth/access-requests` | `{email,website?}` requests invited access; valid emails receive generic `202 {status:"accepted"}`. `website` is the hidden honeypot. |
| `POST /v1/auth/invitations/accept` | `{token,handle,password}` atomically consumes the invitation, activates its account and starts its grant; returns a session. |
| `POST /v1/auth/password/forgot` | `{email}` returns generic `202 {status:"accepted"}` when delivery is configured. Never returns a link or token. |
| `POST /v1/auth/password/reset` | `{token,password}` consumes a recovery token, changes the password and revokes old access credentials. Requires a new sign-in. |
| `POST /v1/auth/exchange` | JSON `{code}` exchanges a valid one-use code and sets the secure cookie. Returns the signed-in session shape. |
| `POST /v1/auth/logout` | JSON `{}` revokes the browser session and expires its cookie. Returns the anonymous shape. |

## Administrator HTTP contract

These routes require an authenticated administrator role. Mutations use the current resource `revision` where indicated; stale revisions return `409`.

| Route | Behavior |
| --- | --- |
| `GET /v1/admin/accounts?q=` | Search accounts with status, resolved access and grant information; excludes secrets and hashes. |
| `GET /v1/admin/access-requests` | Return `{requests:[…],total:N}` with at most the newest 100 pending requests, ordered by latest request time descending, and the total pending count. Requests include email and first/last request times. |
| `POST /v1/admin/access-requests/{id}/invite` | `{}` issues and links a normal invitation with the form's defaults; emails when configured, otherwise returns its one-time copy link. Terminal requests return `409`. |
| `POST /v1/admin/access-requests/{id}/dismiss` | `{}` dismisses a pending request and records its decision. Terminal requests return `409`. |
| `GET /v1/admin/invitations` | List invitation status and assigned access without tokens. |
| `POST /v1/admin/invitations` | `{email,tier,duration_days,expires_in_hours,delivery}` creates/reuses a pending account. `delivery` is `copy` or `email`; only deliberate copy returns `acceptance_url`. |
| `POST /v1/admin/invitations/{id}/reissue` | `{revision,tier,duration_days,expires_in_hours,delivery}` replaces the token and assigned access on the same pending account. |
| `POST /v1/admin/invitations/{id}/revoke` | `{revision}` revokes an unconsumed invitation. |
| `POST /v1/admin/accounts/{id}/suspend` | `{revision}` suspends access and revokes current credentials. |
| `POST /v1/admin/accounts/{id}/resume` | `{revision}` restores a suspended account to active or pending according to its activation history. |
| `POST /v1/admin/accounts/{id}/sessions/revoke` | `{revision}` revokes sessions and operator codes without deleting the account. |
| `POST /v1/admin/accounts/{id}/password-reset` | `{revision,delivery}` issues recovery for an active email-bound account; only deliberate copy returns `reset_url`. |
| `PUT /v1/admin/accounts/{id}/grant` | `{revision,tier,duration_days}` assigns/replaces the active account's grant; revision `0` when none exists. |
| `POST /v1/admin/accounts/{id}/grant/extend` | `{revision,duration_days}` extends from the later of now or current expiry. |
| `POST /v1/admin/accounts/{id}/grant/revoke` | `{revision}` removes complimentary access without changing the base plan. |
| `GET /v1/admin/account-actions?account_id=` | Read bounded operational metadata: actor, account, action, time, result and revision. |
| `POST /v1/admin/accounts/{id}/revoke` | Retained operator compatibility route for suspension. |

All invited mutations, including sign-in and logout, require the exact configured `Origin`; missing, duplicate and other-origin values are rejected. Browser JSON mutations have that header, and the closed-beta operator can use the local tool. This is a deliberate same-origin cookie contract following [OWASP's origin-check guidance](https://cheatsheetseries.owasp.org/cheatsheets/Cross-Site_Request_Forgery_Prevention_Cheat_Sheet.html).

The static app shell, `/health`, `/ads.txt`, account-entry endpoints above and the explicit [public recorded-listening reads](public-listening.md#http-boundary) are accessible without an account. All other `/v1/` routes require a live account. The public content audience cannot be expanded by supplied identities. Invited requests ignore prototype listener/admin headers and the listener query parameter. The frontend uses `principal.listener_id` in listener URLs and same-origin cookies for native audio. Unauthenticated protected reads return `401 authentication_required`; hidden private resources return `404`; wrong listener paths, nonowner edits and admin operations return `403`.

## Frontend account boundary

The Studio app discovers `/v1/auth/session` before mounting its player or starting authenticated user API effects. Signed-out visitors can browse [public pages and cached recordings](public-listening.md). `/sign-in`, protected application links and invitation/recovery fragments open the account gate; invited users then see email sign-in, invitation acceptance or recovery according to their entry link. Operator codes remain a separate bootstrap option. A signed-in session shows the account handle, access and Sign out. Only an authoritative local response enables the browser listener ID and prototype Admin toggle. Invited requests omit both local actor headers and the audio listener query, use the authenticated listener ID, and keep API/media requests on the app's origin. Invited Admin controls are available only to a server-reported administrator; the server remains the authority for every operation.

Discovery failures, malformed sessions and expiry cannot silently enable local access. The app checks absolute session expiry and rediscovers access on grant expiry, focus, return to a visible tab and account notices from another tab. A plan change alone preserves the player and account identity. Logout immediately stops playback and pending preparation, then revokes the cookie session. A failed logout keeps the player closed and offers a revocation retry. A current-account `401` returns to sign-in. Each account change unmounts the old app and fences its API responses, preparation callbacks, preferences and listening retries; an old account's late `401` cannot sign out its successor. Pause, logout and canceled preparation do not become story completions.

Browser fixtures use fictional stories, silent WAV audio and a localhost fixture cookie. They do not verify the production `Secure` cookie over real HTTPS, actual mail delivery, physical iOS/Android playback, lock-screen/background/resume behavior or generated voice quality. Current results belong in the verification record; deployed checks remain beta release gates.

## Server authorization

- Station discovery and detail follow current ownership/sharing. Settings and voice auditions require the owner or an administrator. Account identifiers are omitted from invited station responses; `owned`, `can_edit` and `category` describe the caller's capability.
- Catalog edits, shared topic rules, global pipeline/fetch/report inspection, import/refresh, editorial flags, usage and pricing require an administrator. Owners can manage their own RSS configurations and topic connections; curation preview requires station edit access.
- Authenticated source selection combines safe catalog templates with the caller’s owned sources. Feed URLs and private connection details are visible only to their owner or an operator. Another account’s source names, configuration and unpublished acquired evidence are excluded. Public station projections omit owner source-selection details.
- Listener preferences, insights, history, sessions and completions require the authenticated listener path. A completion or activity update must reference a publication available to that account; a supplied station must match the segment's station.
- Nonadmin story library/detail uses evidence from authorized immutable published segments, including historical snapshots. It never substitutes current global story/report bodies or unpublished report versions. Admin inspection retains the existing global evidence view.
- Segment/show/bridge/segue metadata and audio preparation/GET/HEAD/range/conditional reads check current station access. An existing WAV/Opus recording or a guessed audition cache key grants no permission. The segment's immutable show association supplies station identity; ambiguous unpublished legacy recordings fail closed in invited mode. A segment explicitly published through another accessible station can reuse the same authorized recording.
- Private audition cache access is persisted for the requesting account and station, and rechecks current edit permission. Existing local-mode auditions are not automatically made available to invited accounts.
- Long rendering/production responses recheck the account session and station access before returning successful metadata. Shared requested work can finish into the cache; [production controls](production-controls.md) govern each actual provider dispatch and bound shared jobs.

Invited audio uses `private, no-cache, must-revalidate`, including HEAD, range and 304 responses, so subsequent server requests cannot bypass a revocation through a long-lived immutable browser cache. Already downloaded or buffered bytes cannot be recalled. Metadata/session responses are not stored.

## Conservative legacy migration

The account, code, session and audition-access tables are additive. Existing listener IDs, station owners, history, transcripts, casts and recording identities are unchanged. New accounts receive new opaque listener IDs and no old history by default. The operator may link a proven legacy identity only with:

```sh
scripts/go.sh run ./cmd/rill-access -data data -create-account public-handle -legacy-listener old-browser-ID -legacy-link-verified
```

One legacy listener can map to one account. Verification is an operator responsibility; the flag records an explicit mapping action, not proof gathered by the app. Unmapped private stations remain inaccessible to ordinary invited accounts. Historic data is never bulk-assigned to a default account. The fixture checks verify preservation, explicit mapping and duplicate-claim rejection. Rollback must preserve the authentication floor and current data; a pre-auth binary is not a compatible production rollback target.

## Acquisition and publication access

Owned RSS evidence is isolated by acquisition scope through report identity, story development and related context. Catalog and owned sources share the acquisition machinery while retaining separate mutable evidence. Publication access is deliberate: listeners can read and play the exact evidence/script/cast snapshot shared through an authorized station, without gaining access to the owner’s reusable connector configuration.

SMTP credentials, sender delivery checks, real HTTPS and device behavior remain deployment gates. Usage limits require explicit administrator configuration; provider invoice ceilings, advertising and commercial quotas are separate work. Devices keep independent playback while sharing account history; no takeover or playback handoff is imposed.

## References

- [Source ownership and isolation](source-isolation.md)
- [Production controls](production-controls.md)
- [Creator publication](creator-publication.md)
