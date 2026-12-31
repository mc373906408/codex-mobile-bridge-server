# HTTPS deployment and recovery runbook

## Official purchase QR image

`GET /v1/sponsorship` returns `{ "image": "data:image/png;base64,..." }` with `Cache-Control: no-store`. It is public only in hosted mode at the official exact origin `https://bridge.apijr.xyz`; self-host and other hosted deployments return `404 sponsorship_unavailable`. The server reads the fixed embedded `internal/api/web/sponsorship.png`, which encodes the official Xianyu purchase link. Replace that asset and rebuild the server to update the purchase destination; a desktop release is not required. Verify the decoded link before deploying a replacement.

Deploy this endpoint before distributing desktops that fetch purchase images. Such desktops display a loading error against older servers and do not fall back to a bundled link. The image request does not require account login or service days, and it neither issues codes nor changes entitlements.

The official service was upgraded on 2026-11-11 to `cloud-console-20261111-597c8b8`, including migration 006, the refreshed console and this public image endpoint. Encrypted backup restoration and candidate/rollback migration rehearsals passed; existing account, entitlement and device data were preserved. The old binary rejects the new migration name, so rollback uses the prepared migration-compatible image rather than deleting migration history or restoring over newer writes. Deployment evidence and the corrected web-origin 401 probe are recorded in the [deployment note](../.agents/notes/implemented/process/2026-11-11-cloud-console-deployment.md).

## Administrator top-ups

Back up the database before upgrading as described below. Migration `006_admin_topups.sql` adds receipts. Migration `010_admin_topup_dates.sql` keeps existing receipts and requires exactly one of `days` and `target_date`. A rollback binary must also recognize migration 010. Only hosted administrators can top up verified, enabled, non-administrator accounts.

`POST /v1/admin/users/{id}/topups` takes a UUID `request_id`. `POST /v1/admin/users/topups` takes an ordered `targets` array of 1–500 unique accounts, each with a UUID `account_id` and a distinct UUID `request_id`. Both require the existing administrator and browser Origin/CSRF checks, accept an optional shared `note` (up to 1000 UTF-8 bytes) and require one of the following fields.

- `days` (integer 1–3650) extends each expiry from the later of its current value or the database clock.
- `target_date` (YYYY-MM-DD) extends earlier or missing expiries through 23:59:59 UTC+08:00 on that date. The cutoff must be in the future. Equal or later expiries produce a receipt with `skipped: true`.

The single response contains `account_id`, `request_id`, the selected field, `note`, `previous_expires_at`, `expires_at` and `created_at`. The batch response wraps receipts in `topups` in input order. The server locks accounts and checks eligibility before committing all receipts, changes and one `entitlement.topup` audit entry per changed account together. A failed batch rolls back in full.

Retries with the same administrator/request ID and payload return the original receipt without granting days again. Reusing that ID with different input returns a conflict. The browser keeps an unconfirmed operation in account-scoped session storage, offers an explicit check with the same request, and never automatically repeats a write. This is a manual service credit, not a payment or code-issuance endpoint.

These are operator instructions for an explicitly authorized deployment.
Code and isolated Go/PostgreSQL tests do not establish SMTP delivery or real-device
push acceptance. Actual checks and remaining release gates are recorded in
[implementation status](implementation-status.md).

Each administrator code-generation operation creates one redemption batch. An
account can redeem one code per batch; codes from other batches can extend its
service. A repeated request for the same already-used code returns its original
receipt. A second code from the same batch returns HTTP 409
`redemption_batch_already_used` without consuming that code. Batch IDs are included
in administrator results, lists and the CSV `batch_id` column.

`002_redemption_batches.sql` upgrades the deployed `001_current.sql` baseline.
Stop the old server before migrating: its generation code cannot supply the new
required batch ID. Existing generation transactions are grouped by their common
`created_at` value; existing redemptions count toward the limit, with entitlements,
digests and receipts preserved. If an account already has multiple receipts in
one historical batch, migration fails transactionally instead of dropping receipts
or reclaiming service. Check for this before deployment. This does not restore
support for the retired development schemas.

System responsibilities, permission flows and known gaps are recorded in the
[server architecture audit](../.agents/notes/implemented/architecture/2026-11-03-server-architecture-and-scope-audit.md).

Commands in this document target **Linux with Docker Engine and Compose 2.24.4+**.
Docker, Nginx/ACME, filesystem mounts and recovery require a rehearsal on
the intended host. Do not apply these commands to an existing deployment without
an identified backup and an approved change window.

## 1. Prepare a fresh installation

Choose a stable lower-case DNS hostname, such as `relay.example.com`, whose
records point to this host. The example `.test` hostname is test data, not a
public certificate/deployment target. The origin has no path, user information,
query, fragment or redundant `:443`. Origin changes create a different client
credential scope; redirects must not carry account/device credentials elsewhere.

Nginx publishes TCP 443 by default. Self-hosted HTTP-01 adds TCP 80 for ACME
challenge files only; ordinary HTTP requests return 404 without reaching the app.
Official DNS-01 does not publish 80. A self-hosted instance can import a certificate
and omit 80. Follow the [TLS runbook](tls.md). Do not publish PostgreSQL or the
backend's plaintext port. The Compose database network is internal. Other local
container/host administrators remain trusted operators.

From a fresh checkout, initialize once:

```sh
python3 -B scripts/init_deployment.py --domain relay.example.com --admin-login admin
docker compose config --quiet
```

Provision the dedicated [internal VNTS certificate](vnt.md#部署) before starting
the stack. Only the VNTS container receives its key.

The helper creates `.env` and five `.local/secrets/` files, with no secret values
on stdout. It refuses existing targets and symlink escapes; it is not a rotation,
upgrade or recovery tool. It creates separate PostgreSQL administrator and
application passwords, the application's database URL, an encryption key and
the setup-only administrator password. A fresh
default installation uses `admin/admin`; those credentials cannot create normal
sessions or authorize management, devices or relay access before a password
change. There is no manual initialization code. Public default credentials can
be claimed by another visitor, so log in and change the password immediately
after deployment, or use the initializer's custom administrator username option
to generate a random initial password. The `bridge` database role owns its database
but is not a superuser and cannot create databases or roles.

The secret directory is `0700`; individual bind-mounted files are `0444` so the
distinct non-root container UIDs can read their explicitly granted files. Do not
make the parent directory public or assume Compose remaps file ownership. Check
effective ACLs on non-POSIX hosts; Python's Windows `chmod` is not a POSIX ACL
security guarantee. Keep `.env`, secrets, dumps and operator overlays out of Git,
container build contexts, chat and diagnostic reports. Disable shell tracing when
handling any credential.

The default edge subnet is `172.30.74.0/28` and Nginx's fixed address is
`172.30.74.2`. If it conflicts with a host/VPN network, configure
`BRIDGE_EDGE_SUBNET` and `BRIDGE_PROXY_IP` together before creation. Only that
exact Nginx `/32` is trusted for client-IP forwarding; do not replace it with a
wildcard or a broad private-network CIDR. Nginx passes through Host (including any
non-default port) and Origin, and replaces client-supplied forwarding identity.
Outside explicit loopback development, the backend rejects plaintext account,
web and relay requests unless the configured trusted proxy confirms HTTPS with
`X-Forwarded-Proto: https`. The backend's internal HTTP socket is never published;
only local, credential-free liveness/readiness probes may use plaintext HTTP.

## 2. Hosted and push opt-ins

Selfhost is independent: username login, administrator-created accounts and no
hosted service-day check. The minimal installation does not contact a hosted
licensing server. If SMTP is absent, do not promise email password recovery.

Both modes use the same independent administrator username login. Administrators
do not require an email address. The website is administrator-only; ordinary
users use client APIs. Hosted ordinary users still register with email, verify
ownership with six-digit email codes and pass server-controlled service-day
checks. Only password-reset links remain public security pages; neither email
verification nor password reset grants console login authority.

For a fresh hosted installation:

```sh
python3 -B scripts/init_deployment.py --domain relay.example.com --mode hosted
```

Before starting hosted mode, privately provision `.local/secrets/smtp_password`
and the public `SMTP_ADDRESS`, `SMTP_HOST`, `SMTP_FROM`, optional `SMTP_USER`, and
`SMTP_TLS` settings. Apply the explicit overlay for every subsequent Compose
operation on that stack:

```sh
docker compose -f compose.yaml -f deploy/compose.hosted.yaml config --quiet
docker compose -f compose.yaml -f deploy/compose.hosted.yaml up -d --build --wait
```

SMTP must use verified `starttls` or `implicit` TLS. Hosted startup fails when
SMTP configuration is missing; do not disable certificate verification or switch
production to selfhost to bypass this requirement. Actual verification-code/reset
mail delivery is a separate acceptance test.

### Email verification codes

Hosted registration verifies the email first, then accepts a new password.
Capabilities advertise `registration_flow: "email_code_password"`; updated clients
must refuse the old password-first flow rather than falling back silently.

1. `POST /v1/auth/registration-code` with only `login` queues an encrypted email
   containing a six-digit code. Its accepted receipt includes
   `verification_method: "code"`, `expires_in: 600` and `retry_after: 60`.
   Neither this step nor verification creates an account or stores a password.
2. `POST /v1/auth/registration-verify` with `login` and `code` verifies ownership. Codes
   are single-use, expire after ten minutes and allow at most five failed
   attempts. Success returns `verified: true`, a random `registration_token` and
   `expires_in: 600`, not login or device credentials.
3. `POST /v1/auth/register` with `login`, `registration_token` and `password`
   consumes the proof atomically and creates a verified ordinary account.
   It returns HTTP 201 with `registered: true`, without signing in or authorizing
   a phone. An eligible enabled registration campaign grants service days within
   this same transaction; otherwise the new account has no service expiry.
   Missing, expired, spent or differently
   scoped proof is rejected; the email must be verified again.

### Registration trial campaigns (hosted only)

Migration `005_registration_campaigns.sql` preserves accounts, redemption history
and existing service expiry. It creates one **draft** named “邮箱注册 7 天体验”,
with seven days and no end date or quota. Repeating migrations or restarting the
server does not recreate, enable or reset it. Upgrading does not start the offer.

In the administrator console, open **Registration campaigns** (注册活动):

1. Create or edit a draft name, days (1–3650), start time, optional end time and optional
   total places. Multiple drafts and future campaigns are allowed. A blank or past start means activation time; a blank end or quota means
   unlimited. Inputs and displayed dates use the browser timezone shown in the panel.
2. Save, then activate the saved rules. They become immutable. A future start shows
   Scheduled; the server uses its database UTC clock, including the start and
   excluding the end. An elapsed end date cannot be activated.
3. The next enabled campaign automatically replaces the previous one at its start
   time. Drafts do not interrupt a running campaign. The configured end date or
   quota can end it sooner. Cancelling a future campaign restores the previous
   campaign's original deadline; cancelling one that has started never resumes
   an ended predecessor. Ended campaigns cannot be resumed or edited.
4. Inspect recipient counts, total issued days, remaining places, end reason and
   paginated grant records. History contains the actual days, grant time and expiry
   for each account and cannot be edited or deleted.

Only new accounts **completing verified-email registration** during the eligible
period receive the gift, once per account across all periods. Requesting or verifying
a code reserves nothing; existing accounts receive no backfill. Registration,
the grant, counter, service expiry and audit commit or roll back together.
Expiry is the registration grant time plus `days × 24 hours`, not calendar midnights.
Stopping the campaign does not shorten any issued service; redemption continues
from the existing expiry (or the current database time if expired). The gift adds
no device, browser-access or notification permissions.

The same administrator authentication, Origin/CSRF and transactional permission
checks apply to these routes:

| Method | Route | Purpose |
| --- | --- | --- |
| GET / POST | `/v1/admin/registration-campaigns` | Paginated history / create draft (days default to 7) |
| PATCH | `/v1/admin/registration-campaigns/{id}` | Replace the draft's editable rule fields |
| POST | `/v1/admin/registration-campaigns/{id}/activate` | Activate saved rules; JSON body `{}` |
| POST | `/v1/admin/registration-campaigns/{id}/stop` | End permanently; JSON body `{}` |
| GET | `/v1/admin/registration-campaigns/{id}/grants` | Paginated recipients |

Draft request fields are `name`, `days`, `starts_at`, `ends_at`, `max_grants`;
optional values are null, timestamps are RFC 3339 with an offset. PATCH sends the
complete rule set. Lists accept the existing `limit`/`cursor` scheme and return
`campaigns` or `grants` with `next_cursor`; cursors cannot cross campaigns. Lists
derive `status` (`draft`, `scheduled`, `running`, `ended`) from the database clock;
the stored lifecycle `state` may remain enabled until a write settles expiry or
replacement. `effective_ends_at` is the earlier of the configured deadline and the
next enabled start; `scheduled_end_reason` identifies expiry or replacement.
Migration `009_registration_campaign_schedule.sql` replaces the single-open index
with unique enabled start times and a shared schedule view, retaining existing
campaigns and grants. Reads and registration use the same schedule without a
background timer. Repeated activation/stop does not duplicate transitions or audit.
State conflicts return HTTP 409 with `registration_campaign_start_conflict` or
`registration_campaign_locked`; invalid rules return HTTP 400
`invalid_registration_campaign`. Selfhost hides the section and returns HTTP 404
`registration_campaigns_disabled` for authenticated administrator calls.

There are no client advertisements, claim buttons, backfill endpoints or marketing
emails. Registration response and service entitlement APIs remain unchanged.
Enabling a production campaign and deploying an upgrade are separate operator actions.

### Verification resend and recovery

Resend uses `registration-code` again, with persistent rate limits: a sixty-second
email cooldown and at most three attempts
per email/hour, with additional IP limits. Resending invalidates the previous code
and any password-stage proof, and cancels stale queued or leased mail. Proof stays
only in client memory, is bound to the exact server origin and email, and cannot
be replayed. An unknown completion outcome requires checking login/password
recovery, not automatically resubmitting registration.

Accepted signup/resend receipts do not disclose account existence or confirm
delivery. Code rows contain challenge/server/email-scoped HMAC digests, not plaintext
or an unkeyed digest of a guessable six-digit value; proof rows contain token
digests only. Existing accounts, including unverified or disabled records, are never overwritten.
SMTP subjects and bodies use MIME encoding for Chinese/English content.

Verification links, `POST /v1/auth/verify`, `GET /verify`, and the old
`/v1/auth/verification` and `/v1/auth/verify-code` endpoints are removed.
Registration never precreates an account or activates a previously stored password.
The old account-bound verification-code table and its mail path are absent from
the current schema. There is no verification-link or old-account activation fallback.
Password recovery still uses `/reset#token=...` and `/v1/auth/reset` separately.

The desktop code-entry flow uses the three current registration endpoints.
This source change performs no real email delivery or deployment.

Remote push is disabled by default in both modes. Add a private operator overlay
only after consent, server identity, client signing and device acceptance are
approved. Provision secrets privately and use file mounts:

| Server configuration | Meaning |
| --- | --- |
| `UMENG_APP_KEY`, `UMENG_APP_MASTER_SECRET_FILE`, `UMENG_PRODUCTION` | Matching Android app; **server HTTP signing** secret |
| `APNS_TEAM_ID`, `APNS_KEY_ID`, `APNS_TOPIC`, `APNS_PRIVATE_KEY_FILE`, `APNS_SANDBOX` | Matching Apple team/key/app topic and environment |

Never use the Android Message Secret as a server signing secret. It belongs only
to the opt-in Android build; App Master Secret and APNs private keys must never
enter a client artifact. Supply each provider's complete configuration together.
Keep providers disabled during an unapproved recovery or smoke test. A successful
provider HTTP response is not evidence of notification display, correct preview,
tap routing or receipt persistence on a device.

## 3. Start and observe

### Same-account discovery and desktop permission

`GET /v1/mobile/bindings` lists the account's `gateways` separately from existing
`bindings`. Enrollment and reads do not create bindings. An authenticated phone
can `POST /v1/mobile/pair` for the selected gateway and its public key. Requests
are pending for ten minutes and concurrent requests for the same pair reuse one
binding. The gateway locally verifies a QR scan over Noise before confirming via
its existing access endpoint. `confirm_pairing` is required for pending bindings.

An explicitly selected `replace_binding_id` must belong to the same account and
gateway. Approval, revocation, push-job cancellation and their audit records
commit together. The old relay closes after commit. Reversible changes to an
already approved binding continue to use the existing access switch.

Upgrade the server, mobile, and desktop gateway/controller in one maintenance
window. Capabilities report `pairing_method: desktop_qr_v1`,
`device_discovery: account_directory_v2`, and `binding_access: desktop_switch_v1`.
Back up the database and preserve the old executable/image before applying
`007_explicit_pairing.sql` to a supported current schema. The migration preserves
approved bindings and revokes only old never-approved pending/disabled rows.
Do not reset the database or phones. Verify the new capabilities, prior approved
reconnect and a synthetic first pairing before enabling production traffic.
The old executable rejects the new migration history; rolling back the image
alone is not a database rollback. Keep a verified backup and define a maintenance
window before migrating.

An authenticated phone can withdraw its push endpoint after a binding is closed,
the desktop logs out or service days expire. The server checks the caller and
binding ownership, sets consent/enabled false and cancels queued/leased jobs.
Enabling push continues to require active access, valid sessions and entitlement.

After preparing the first certificate, start the ordinary selfhost stack. Include
`-f compose.yaml -f deploy/compose.acme-http.yaml` in every Compose operation if
using HTTP-01, or omit that overlay for imported certificates:

```sh
docker compose run --rm --no-deps https nginx -t
docker compose up -d --build --wait
docker compose exec -T server /bridge-server healthcheck
docker compose ps
```

The backend is non-root, read-only, drops capabilities and has bounded container
logs. It migrates before accepting HTTP traffic. Its healthcheck probes database
readiness locally, with the exact public Host and no authority headers. HTTPS
Nginx waits for that healthcheck and reads the verified certificate prepared by
the deployment helper. External `/readyz`, certificate/hostname validity and WebSocket upgrade
must also be tested from an authorized client; local readiness does not test TLS.

Open `/admin` on the configured HTTPS origin. For a new default installation,
enter `admin/admin` to go directly to the mandatory password-change page. No
manual initialization code or email address is required. The resulting ten-minute setup cookie or
API setup token can only change administrator credentials, not access account or
management APIs. Set a different password (12 to 256 bytes); optionally change
the username, then sign in again. All setup sessions are invalidated on success.
The page defaults to Chinese; `?lang=en` selects English and stores a language
preference. Ordinary users cannot create or reuse website sessions, including
pre-upgrade website cookies; their client bearer login remains independent.

The public `/` homepage and authenticated `/admin` console use separate layouts.
The console uses the available screen width, a dedicated navigation rail and
responsive data tables; it is not a small panel inside the homepage. Runtime
metrics describe server-wide live connections. Search the Accounts list by login
or account ID, then select **Manage devices and sessions** for the target user.
The device and session sections display that selected account explicitly and show
its desktops, phone installations, bindings and login sessions. Administrators can
revoke each resource; they cannot approve a device or recover its encryption keys.
Target account and resource ownership are checked together, and revoking a device
also revokes its bindings and cancels queued/leased notifications. Session or
resource revocation closes the corresponding online connections after commit.

User search runs on the server. All console lists use **Load more** with stable
cursors (50 rows by default, at most 200 per request), including devices, bindings,
sessions, codes, redemptions and audit. Query/cursor scope is bound to the selected
account and search; an old response cannot replace a newly selected account.
Only these administrator GET lists accept query parameters; ordinary client APIs
and WebSockets continue to reject query credentials or arbitrary query strings.

The administrator resource APIs are `/v1/admin/users/{account}/devices?role=gateway`
or `role=mobile`, `/bindings`, and `/sessions`. DELETE targets the same account's
`/gateways/{id}`, `/installations/{id}`, `/bindings/{id}` or `/sessions/{id}`.
Web writes require same-origin CSRF. Ordinary self-service routes retain their
own-account boundary, and mutations recheck the administrator's current role and
session before changing another account.

Audit rows retain actor, affected account, device/session, target and before/after
state for enrollment, discovery, access switches, revocations, session lifecycle,
notification consent and administrative changes. Auditing shares the mutation's
transaction: failure rolls back the change. No-op directory reads and unchanged
endpoint registration do not append events. Credentials, keys, email bodies and
conversation content are never audit fields; identity UUIDs survive deletion for
traceability. Cleanup failures emit a structured error and retry next minute.
Hosted administrators can generate and manage codes in a separate console
section. Each batch supports 1-100 codes and 1-3650 service days per code. New
codes use 16 Base32 characters (`A-Z`, `2-7`), encoding 10 independent bytes from
`crypto/rand` without truncation, UUID metadata, timestamps or a fixed prefix.
This provides 80 bits of randomness, not the 128-bit format of a standard UUID.
Shorter codes are a usability choice, not stronger than the previous 192-bit
codes. Existing 39-character codes and their SHA-256 digests remain redeemable;
no database migration or code replacement is required. Redemption remains
authenticated, single-use and rate-limited to 10 requests/account/hour and
40 requests/IP/hour. Hosted `/v1/capabilities` reports
`redemption_code_length: 16`; selfhost reports zero and keeps redemption disabled. The
server returns plaintext only at generation. The console displays each actual
redemption code with a copy button, and also shows the current batch in the
paged record list. Record IDs are separate, collapsed metadata and cannot be
redeemed. Only the latest batch stays in page memory; leaving, signing out or
generating another batch clears its plaintext. Save the private CSV before then.
If automatic download is blocked, use the visible download link for that batch.
Earlier records clearly explain that their plaintext was not retained; copy the
original CSV's `code` column, not its `id` column. The list API returns metadata
only; used/revoked codes cannot be exported again. Unused codes can be revoked,
and client redemption history is read-only. After an uncertain network failure,
inspect the metadata list before resubmitting to avoid unintentionally generating
another batch. The console still has no personal-entitlement or redemption form.
Desktop client redemption remains available through bearer-authenticated
`/v1/account/redeem`; website cookies are rejected. Privileged code
generation/revocation APIs are not available to ordinary clients. Selfhost has no
official service-day code issuance. No mobile purchase/redemption UI is introduced
by this update.

Bootstrap settings do not reset an existing administrator or create another one
when the login changes. Existing email-named administrators remain compatible.
Existing initialization-code files and variables are no longer required or read.
Do not rerun the initializer over existing secrets when upgrading.
Use authenticated administration for account
creation, reset/disable, device revocation and hosted code/audit management; do
not use QR/account membership as desktop approval. Do not expose credentials in
URLs, command arguments, screenshots or shared logs.

An operator who explicitly needs to reset the sole administrator can run:

```sh
docker compose run --rm --no-deps server reset-admin
```

Use all overlays belonging to that installation. This local-only command restores
`admin/admin` in setup-only state, and revokes old login sessions and mail tokens.
Account ID, entitlement, device rows, approved bindings and public keys are
retained. Clients must authenticate and reenroll with their existing local keys.
The command refuses zero or multiple administrators; there is no HTTP reset route.

Plan upgrades with a verified backup. Record source revision and image digests,
build the intended version, and check migration compatibility in an isolated
restore before restarting production. `migrate` has no mail/push worker, but does
require normal configuration and applies database changes. There is no automated
destructive downgrade or general data-key rotation procedure. Never use
`docker compose down --volumes` against a retained deployment.

**Existing selfhost:** Keep the project name, PostgreSQL volume, `data_key`, private
overlays and exact existing origins. Translate the prior proxy's host ports into
`BRIDGE_HTTPS_PORT` and, when used, `BRIDGE_WEB_HTTPS_PORT`; set `BRIDGE_ORIGIN`
explicitly for a non-default port. Keep an alternate Web hostname with
`BRIDGE_WEB_DOMAIN` and its `BRIDGE_WEB_ORIGIN`. If a private overlay publishes
another administrative port, retain that port on Nginx's container port 443 and
set `BRIDGE_ADMIN_DOMAIN` and `BRIDGE_ADMIN_ORIGIN`. Provision the [internal VNTS](vnt.md)
certificate, drop the old P2P overlays and remove native 11010 publication after
the new transport passes acceptance. Prepare or import all
active hostnames' certificates before replacing the ingress. Use the new Compose
files without old proxy mounts or renewal jobs; do not rerun the initializer.
Verify the same HTTPS URLs and an existing pairing before ending maintenance.

## Always-on service logs

All Nginx virtual hosts emit JSON access records to stdout, including rejected
requests, administrative routes and static pages. Records include request ID,
client IP, path without query parameters, status, byte counts, TLS/HTTP details,
upstream timings and validated transport role/scope. Authorization headers,
cookies and request/response bodies are not part of this format. Nginx overwrites
`X-Request-ID`; the Go transport handler accepts it only from a configured trusted
proxy and emits matching admission, registration, forwarding and close stages.
WebSocket access records appear when the connection closes; stage logs appear
as the handshake progresses. TLS failures before an HTTP request use error logs.

Install the collector on the Linux Docker host, using the existing Compose
project name (shown by `docker compose ls`). It requires Python 3 and Docker CLI
access. This installation does not recreate application containers:

```sh
sudo install -d -m 0755 /usr/local/lib/codex-mobile-bridge
sudo install -m 0755 scripts/collect_service_logs.py /usr/local/lib/codex-mobile-bridge/collect_service_logs.py
sudo install -m 0644 deploy/systemd/bridge-service-logs@.service /etc/systemd/system/
sudo install -d -m 0700 /var/log/codex-mobile-bridge
sudo systemctl daemon-reload
project=bridge # Replace with this installation's existing Compose project name.
sudo systemctl enable --now "bridge-service-logs@$project.service"
sudo systemctl status "bridge-service-logs@$project.service"
```

The collector follows `https`, `server`, `vnts` and `database`, reconnecting by
Compose container name after replacement. JSONL files under
`/var/log/codex-mobile-bridge/<project>/` contain source time, service, abbreviated
container ID and the log record. The directory is mode 0700 and files are 0600.
Records older than seven days are discarded; segments rotate hourly or at 16 MB,
and idle pruning runs every ten seconds. Age and size limits apply together:
oldest segments are removed as soon as either limit requires it. Segment deletion
can remove newer records in the same segment slightly early.

The shared budget is **5,000,000,000 bytes (decimal 5 GB)**, reserving 128 MB for
the four existing Docker `json-file` buffers (each `max-size: 10m`, `max-file: 3`)
and 64 KiB for cursor metadata. The archive uses the remaining space. Retain these
Docker limits; if changing them or adding services, update the reservation too.
The seven-day limit applies to the archive. Docker's short source buffers rotate
by size and can contain older records during quiet periods; those records are
not reimported into the archive. Other host services and backups are outside
this project's log budget.

Persisted cursors resume buffered records without normal-restart duplicates.
Recovery is limited by Docker's remaining buffer: extended collector downtime or
deleting a source container can lose unread records. Power loss between append
and checkpoint can replay a record. Source lines over 128 KiB are omitted with
a collector diagnostic. Monitor service failures with
`journalctl -u "bridge-service-logs@$project.service"`; automatic restart alone is
not an external alert. Query credentials and common credential fields in existing
error messages are redacted during archival.

For connection investigations, search the exact binding UUID in server archives
and correlate its `request_id` with HTTPS archives. A website and a native phone
use separate transport scopes; another binding's HTTP 403 is not evidence about
the target phone. The collector and transport tests, deployment evidence and
remaining device limits are in the [logging note](../.agents/notes/implemented/bug-fix/2026-12-12-cloud-access-logs-and-mobile-connection-diagnostics.md).

### User-submitted iOS connection diagnostics

An authenticated phone may submit a report to `POST /v1/mobile/diagnostics` after
the user confirms the destination. This HTTPS request works independently of
the desktop transport. The endpoint accepts 1–768 events, at most 128 KiB of JSON,
and permits six attempts per mobile device and 24 per client IP in ten minutes.
The server logs only typed version, timing and milestone fields from the report.
They share the existing archive budget and expiry. A receipt acknowledges
acceptance into the log stream. The collector can still miss a record during
an outage. There is no public download endpoint.

Given a 16-character hexadecimal receipt from the user, read only its matching
records on the server. Run this as the archive owner with `project` set as above.

```sh
python3 - "$project" "$receipt" <<'PY'
import json, pathlib, re, sys
project, receipt = sys.argv[1:]
if not re.fullmatch('[0-9a-f]{16}', receipt):
    raise SystemExit('Invalid receipt')
root = pathlib.Path('/var/log/codex-mobile-bridge') / project
parts = {}
total = None
for file in root.glob('server-*.jsonl'):
    with file.open() as stream:
        for line in stream:
            if 'mobile_diagnostics receipt=' + receipt + ' ' not in line:
                continue
            record = json.loads(line)['record']
            prefix, body = record.split(' report=', 1)
            number, count = map(int, prefix.split(' part=')[1].split('/'))
            if total not in (None, count) or parts.get(number, body) != body:
                raise SystemExit('Inconsistent report')
            total, parts[number] = count, body
if not total or sorted(parts) != list(range(1, total + 1)):
    raise SystemExit('Missing report or incomplete archive')
report = json.loads(parts[1])
report['events'] = [e for n in sorted(parts) for e in json.loads(parts[n])['events']]
print(json.dumps(report))
PY
```

## 4. Backup

A PostgreSQL dump is sensitive: it includes account/password hashes, entitlement,
device/session metadata and durable notification/mail state. Some fields depend
on `BRIDGE_DATA_KEY`; possession of a dump does not replace that key. Encrypt
backups at rest, restrict access, define retention/RPO/RTO and maintain an
off-host copy. Back up the original data key **separately** in a recoverable secret
store, with its version and database-backup association. Loss of that key makes
encrypted state unrecoverable. Do not regenerate it for a restored database.

On the correctly identified stack, an application-role logical backup is:

```sh
backup=".local/backups/$(date -u +%Y%m%dT%H%M%SZ)"
umask 077
mkdir -p "$backup"
docker compose exec -T database sh -c 'PGPASSWORD="$(cat /run/secrets/database_password)" exec pg_dump -h 127.0.0.1 -U bridge -d bridge --format=custom --no-owner --no-acl' > "$backup/bridge.dump"
test -s "$backup/bridge.dump"
```

Use the hosted/other overlays when they belong to that stack. For the official
cutover, pipe the dump directly to the operator's approved encryption tool without
writing a plaintext dump. Record a checksum, source revision, PostgreSQL version
and UTC time, and verify the encrypted backup by decrypting only into
`pg_restore --list` and the isolated restore below. Do not copy a live PostgreSQL data directory as a substitute
for a consistent database backup. Preserve the public configuration, relevant
secret-store material and TLS operational state according to the host's backup
policy. None of these backup/recovery commands has been rehearsed here.

## 5. Isolated recovery drill

1. Identify an empty recovery host/Compose project and the intended backup.
   Confirm it is not the production volume or project. Keep backend, HTTPS,
   vendor push and real SMTP workers stopped; publish no recovery ports.
2. Restore the public configuration and matching private secret material. Keep
   the **original** data key. A restored origin/account/device identity is not a
   new installation; do not run the initializer over restored files or silently
   replace their identity. If database credentials change, provision the matching
   role password and `DATABASE_URL_FILE` together through the secret workflow.
3. Start only `database` in the empty recovery project. Its initialization creates
   the non-superuser application role and empty `bridge` database. Confirm the
   dump target is empty; do not clean/drop a populated database to force success.
4. Restore with the matching PostgreSQL client, stopping on any error:

   ```sh
   docker compose exec -T database sh -c 'PGPASSWORD="$(cat /run/secrets/database_password)" exec pg_restore -h 127.0.0.1 -U bridge -d bridge --exit-on-error --single-transaction --no-owner --no-acl' < .local/backups/SELECTED_BACKUP/bridge.dump
   docker compose run --rm server migrate
   ```

5. Validate row/entitlement totals, password login, encrypted-state access, revoked
   sessions/devices, pairing ownership, expired work and notification-ID/receipt
   continuity using synthetic credentials. An empty schema/migration pass does
   not prove a real encrypted-data recovery.
6. For a hosted backend drill, use an approved isolated TLS SMTP sink. Starting a
   restored backend with real SMTP can resume queued mail. Rehearse database
   failure/restart, origin/TLS, direct-to-push transition and no unknown-write
   replay; keep vendor credentials absent until live device tests are authorized.
7. Record measured recovery time and the acceptance results. Production cutover,
   DNS changes, reinstating live providers and any cleanup require a separate
   approval. Recovery and load acceptance remain unverified release gates.

对上述 Nginx 一次性检查命令，`run --rm` 仅适用于 HTTPS 服务尚未运行的阶段。服务已经运行时，在相同 Compose overlay 上使用 `exec -T https nginx -t`，避免第二个容器与当前代理争用固定地址。
