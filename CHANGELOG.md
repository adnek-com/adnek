# Changelog

All notable changes to adnek are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org)
as described in [deploy/README.md › Versioning](deploy/README.md#versioning). Before 1.0, any release may contain
breaking changes; they are listed under **Changed** or **Removed** with what to do.

## [Unreleased]

### Security

- Distributed password guessing: after 10 failed passwords for one account within 15 minutes, from any addresses,
  password sign-in and reset requests for that account need a proof of work (428 `pow_required` with a signed,
  single-use challenge that the browser solves on its own). There is no lockout; passkeys and SSO are unaffected.
- Tracking hosts must be proved with a DNS TXT record (`_adnek-challenge.<host>` = `adnek-verification=<token>`)
  before they are served; the first organization that verifies a host owns it. Existing hosts count as verified.
- The audit log is tamper-evident: each organization's events (and the instance's) form a SHA-256 hash chain written
  by the database; Settings › Audit log shows the integrity check, `GET …/audit-events/verify` returns it and
  `adnek audit verify [--org N]` checks every chain. Keep the printed chain heads outside the database.
- Every owner is emailed when the organization's raw data export destination is set up, changed or removed.
- Re-enabling a disabled service account needs a browser session with a fresh sign-in.
- Refunds need an ingest token: a refund without one gets 400 on `/api/event` and `POST /api/v1/ingest/events` (also
  with a publishable key), and no order is ever refunded beyond its unrefunded revenue.
- Brute-force limits for sign-in, second factor, step-up, password reset and invitations count each attempt before
  checking it, so parallel requests cannot pass them together.
- Tokens limited to some websites and apps (`site_ids`) can no longer change anything organization-wide (403
  `site_restricted`): members, invitations, settings, channels, all-sites segments, dashboards and calculated metrics.
- The organization's raw data export (`PUT`/`DELETE /api/v1/orgs/{id}/data-export`) needs a browser session with a
  fresh sign-in.
- MCP: `max_range_days` also bounds calls without `to`, `get_visit` and the compare period of `run_funnel`;
  `subscriptions/listen` checks its quota before authorizing URIs and counts as a call.
- Transitions apply the visitor-data rules to their filters like every other report (a `user_id` filter needs
  `visits:read` and is audited).
- Single sign-on links an existing account by email only when it has no second factor of its own and no other
  organization, or when that account is signed in; otherwise the sign-in asks to link from Account.
- Removing the last passkey or authenticator app lowers the sessions' assurance level at once; invitations of a
  disabled member can no longer be accepted; IdP-asserted MFA carries into OAuth grants.
- `POST /api/optin` needs `?site=` and an `Origin` of one of the site's hosts, so another website cannot clear a
  visitor's opt-out. `/matomo.php` and `/piwik.php` honour the opt-out cookie.
- URL rules whose regular expression compiles too large are refused.
- Public dashboard links exist only on dashboards shared with the organization and stop working when their creator
  loses access; addresses in notification recipients and the delivery log are masked without `members:read`.
- The realtime stream re-checks access before every update.
- Encrypted settings are bound to their owner and column (`adnek secrets rotate` re-seals older values). **Upgrade:**
  pods of the previous version cannot open values written in the new format, so finish the rollout quickly (or use a
  recreate strategy) and do not roll back past this version once TOTP, SSO, channel or export secrets were saved.
- The embedded NATS opens no network port; `/healthz` on tracking hosts reveals the instance only to a signed check;
  setup links live 24 hours and older ones are deleted.
- Recording uploads are rate-limited per client, and playback decompresses at most 128 MB per recording.

### Added

- `POST /api/v1/sites/{id}/tracking-host/verify`; the tracking setup returns `tracking_host_verified`,
  `record_name` and `record_value`, and Settings › Tracking shows the record to copy and a Verify button (pending
  hosts are re-checked in the background for 7 days; 10 lookups per organization per minute).
- Metric `adnek_audit_write_failures_total`.
### Changed

- While a tracking host is pending, the snippet, CSP, MCP endpoint and strict mode use the adnek host; saving a host
  another organization uses no longer returns 409 (Verify does, when the other organization verified it first). The
  operator statement for freeing a host starts with `SET adnek.org_id = '*'` (see docs/tracking/multi-domain.md).
- Overview, area reports, the visits log, funnels and goals start their first figures in the route loader, so a cold
  load fetches them alongside the session and site; writes in the members, tokens, security, SSO and organization
  settings refresh their lists through one mutation layer.
- Invalid queries answer **422** on every endpoint, transitions included (query and report endpoints used to answer
  400).
- `ADNEK_DB_READER_PASSWORD` is required in the compose files (Tier S included), Dokploy and the k3s/hardened
  ClickHouse manifests; it no longer falls back to the main database password. Add it to `.env` (or the Secret)
  before upgrading; ClickHouse reads it at the next start (see the deploy docs).
- ClickHouse migration 00046 drops the `sessions` compatibility table (renamed to `visits` in 0.0.2); SQL row
  policies on `adnek.sessions` can be removed.
- Google Play store notifications need the endpoint's service account; endpoints saved without one refuse every
  notification until it is set, and Settings › Store notifications warns about them.
- `ADNEK_EXPORT_ALLOWED_ENDPOINTS` (hosts) replaces `ADNEK_EXPORT_PRIVATE_ENDPOINTS`, which still works but is
  deprecated.
- Changing a service account's role or granting it visitor data needs a session with a fresh sign-in.
- Third-party images in the production deploy files are pinned by digest; releases are built only from tags on
  `main` and wait for the `release` environment's approval.
- MCP: rate limits answer 429 and network refusals 403 (both were 401); JSON-RPC batches are refused; non-tool errors
  carry JSON-RPC codes; tool calls have a 3-minute deadline.
- adnek.js grows to a 3744 B budget for the site id on opt-in/opt-out requests.

### Fixed

- The Overview shows Conversions once a goal exists; changing or revoking a token or connected app refreshes both
  your own and the organization's list.
- A panic in ingestion, a background job or an MCP tool no longer stops the process; after an outage the queue
  retries redelivered events in groups and stops together with the HTTP drain; dead letters stop replaying after
  three tries (`adnek dead-letters --show/--purge`, also inside the container with the embedded NATS).
- Groups in public dashboards, transitions, PDFs, alerts and scheduled reports show their members' data instead of
  zeros.
- Per-visit dimensions in visit filters and funnel breakdowns are refused with a clear error instead of failing.
- GDPR erasure also clears rollups; the GDPR export reads only the subject's time range; retention deletes every
  table of a site.
- One tenant's slow webhook no longer delays notifications for everyone; email subjects and report names cannot
  inject headers; CSV numbers are plain decimals.
- Session recordings no longer store query strings.
- Web: unsaved SSO settings survive a refresh of the same pane; dashboard edits are saved when you navigate away;
  Retry works for the realtime stream; dialogs return focus to their opener; a new release reloads stale pages once;
  confirmation before rotating a channel secret; faster first load (shell data prefetched, charts out of the
  sidebar bundle).

## [0.0.2] - 2026-12-16

**Highlights**

- **Apps next to websites**: active users (`dau`, `wau`, `mau`, `stickiness`), store notifications, the Play install
  referrer and updated app SDKs (0.1.1); the API and the UI speak of websites, apps and groups (`kind`).
- **Error tracking** for websites and backends (Behavior › Errors), with error groups, states and MCP tools.
- **Versioned ingest endpoint** `POST /api/v1/ingest/events` with ingest tokens and publishable keys.
- **Analyses**: Behavior › Paths (user flow), Heatmaps, session recordings, the Bots & AI traffic reports, server log
  import and Cloudflare Logpush, and the Experiments report over MCP.
- **Interface pass**: before the first website or app the settings, switcher and ⌘K show only what applies, with one
  shared empty state; one loading pattern, calmer motion, one focus ring for every field, and translated messages
  everywhere (details under Changed).
- **MCP server**: `/mcp`, `/mcp/readonly`, `/mcp/embed` and `adnek mcp --stdio`, with data classes, cost limits, audit
  of every call, approvals for changes, OAuth client credentials and ID-JAG for agents, Agent Skills in `skills/`.
- **Cross-site visitors and an automatic "All websites and apps" group**, replacing site groups.
- **Trash for websites and apps** (30 days, restore or delete permanently), also over MCP.
- **URL rewrite rules**, sticky properties and content groups, Google Consent Mode v2, refund webhooks.
- **Security**: analytics queries run as a read-only ClickHouse user with row policies, single-use ID-JAGs, tighter MCP
  classes, fresh sign-in for destructive changes, a complete audit of credentials.
- **Deployment**: Coolify guide verified on Coolify 4.7.10, GeoIP download no longer blocks the start, network policy
  on by default in the Helm chart, headless first website for GitOps installs.
- **Fixed**: passive events (time on page, product views, forms, media, exceptions) no longer open a visit; run
  `adnek repair-sessions` over closed days to remove the "0 s · 0 actions" visits an earlier release created.
- **Breaking, before you upgrade** (details under Changed, Removed and the upgrade notes), operators must:
- **Upgrade:** Set `ADNEK_POSTGRES_URL` and `ADNEK_CLICKHOUSE_URL` for the bare binary; `ADNEK_METRICS_ADDR` defaults to
    `127.0.0.1:9090`.
- **Upgrade:** Provide the read-only ClickHouse user (`ADNEK_CLICKHOUSE_READ_URL`, `deploy/compose/clickhouse-reader.xml`); adnek
    refuses to start without its row policies. Update adnek before the ClickHouse user file.
- **Upgrade:** Helm: `secrets.secretKey` is required, `example.com` hosts are refused, no credentials under `config`.
- **Upgrade:** API: `mcp_write_enabled` is replaced by `mcp_scope_ceiling`; rollups, `/api/v1/site-groups`, `profile`, `modules`
    and `ecommerce_enabled` are removed; agents' tokens work on MCP only; custom `srv_` properties need an ingest token.
- **Upgrade:** Tracker: call `adnek('consent', true)` on every page load while consent stands.

### Added

- **Active users for apps** ([docs/tracking/mobile-apps.md](docs/tracking/mobile-apps.md#what-apps-show)): the
  metrics `dau`, `wau`, `mau` (distinct visitors with an action on the day, in the trailing 7 and 30 days; the windows
  reach before the period) and `stickiness` (DAU / MAU) in the catalog, REST and MCP `query`, computed from one
  ClickHouse state per day merged over the windows. A row of several days shows the average of its days. They combine
  with each other, filters and the intervals day, week and month. App › Versions shows them as key figures with a
  trend.
- **Store notifications** ([docs/tracking/mobile-apps.md](docs/tracking/mobile-apps.md#store-notifications)): App
  Store Server Notifications V2 (signature checked up to Apple Root CA - G3) and Google Play real-time developer
  notifications (Pub/Sub push, Google's OIDC token checked) become subscription events, per app under Settings ›
  Tracking › Stores with a secret URL per store (`/api/v1/sites/{id}/store-endpoints`, audited). Each notification
  counts once; App Store events carry price, currency and `appAccountToken` as user id; Play notifications carry no
  amounts (Postgres migration 00124).
- **Play install referrer**: `app_install` takes the campaign of `props.install_referrer` (sent by the Android SDK from
  Google Play's install referrer) when its URL has none; Play's organic default counts as no campaign.
- **URL rewrite rules** (Settings › Privacy › URL rewriting, [docs/privacy-and-compliance.md](docs/privacy-and-compliance.md#privacy-defaults)):
  up to 20 ordered rules per website or app, each an RE2 regular expression and a replacement (`^/workouts/\d+` →
  `/workouts/:id`), applied by the collector to page URLs (and so paths), referrers and link targets before storage,
  after the removed query parameters, so ids and names in paths never reach ClickHouse. The editor previews an example
  URL live. REST: `url_rules` on `GET`/`PATCH /api/v1/sites/{id}/privacy`; MCP `update_privacy` appends rules after a
  confirmation (T1, less detail stored) and refuses removing, editing or reordering them (only a person can, in the web
  UI); `get_site_state` lists them. Postgres migration 00125.
- **Sticky properties and content groups** ([docs/tracking/README.md](docs/tracking/README.md#sticky-properties-and-content-groups)):
  `adnek('set', props, { scope: 'visit' | 'page' })` (npm: `set()`) merges props into every later request of the page,
  pageviews included; page scope ends when the URL changes, `null` clears a prop, a request's own props win. The prop
  `group` with page scope is a content group: Pages › Content groups breaks pageviews and visitors down by it.
  `adnek.js` grows by about 80 bytes gzipped (budget 3712 B).
- **Google Consent Mode v2** ([docs/tracking/consent-managers.md](docs/tracking/consent-managers.md#google-consent-mode-v2)):
  `data-consent-mode="gcm"` (npm: `consentMode: 'gcm'`) makes the tracker follow `analytics_storage` of
  `gtag('consent', 'update', …)` in the `dataLayer`, before and after it loaded; `default` is ignored. It loads
  `adnek-ext.js` (budget 3840 B).
- **Charts, exports and the chart app over MCP** ([docs/mcp.md](docs/mcp.md#charts-and-exports)):
  `render_chart` draws a query on the server as a PNG and an SVG (line, area, bar, stacked bar, pie, donut, table, key
  figures; light or dark) in the web UI's chart style, with the query's permissions, restrictions and audit; it is
  available to embed profiles too (Postgres migration 00122). `export_report` returns a query as CSV or Excel, or a
  site's PDF report, inside the tool result (never a link or an email); clients with the MCP Tasks extension get a task
  (`tasks/get`, `tasks/cancel`), others a `report_id` for `get_export`, both bound to the credential for 30 minutes.
  Hosts that support MCP Apps show `render_chart` and `query` results in the interactive chart app `ui://adnek/chart`
  (strict CSP, no network access; refreshes through the host's MCP connection).
- **MCP resource subscriptions** ([docs/mcp.md](docs/mcp.md)).
  Clients on MCP 2026-07-28 can open a `subscriptions/listen` stream for `adnek://org/state`, `adnek://sites/{id}/state`
  and `adnek://catalog` and get `notifications/resources/updated` when an audited change of settings, configuration,
  members or the MCP policy happens on any replica (shared over NATS, `adnek.state.<org>.<site>`), or when a site's
  tracking health changes (checked once a minute). Every URI is authorized and audited like a read; the stream ends
  when the token is revoked or expires, the agent is suspended, MCP is turned off or after 30 idle minutes; at most 20
  subscriptions per connection and server process. API and MCP pods now connect to `ADNEK_NATS_URL` for it.
- **Agent Skills** in [skills/](skills/): `integrate-adnek`, `weekly-review` and `investigate-drop` as skill folders for
  agents that load skills from disk, also served on `/mcp` over the Skills extension (`skills/list`, `skills/get`,
  `skill://` resources).
- **`invite_member` over MCP**, the one IAM write: it only asks. Always an approval (T2, also for agents with direct
  writes); needs the new permission `members:invite` (owners and admins, included in `members:manage`, grantable to
  OAuth clients of `/mcp`) and the MCP policy tick *Invite members* (off by default); the role is at most admin and at
  most the requester's and approver's. The approver needs `members:manage` and a fresh sign-in; adnek then invites in
  their name and emails the invitation, never earlier; the client never sees the link. Offered only when the server
  sends email.
- **Data collection, alerts and site deletion over MCP** ([docs/ai-agents.md](docs/ai-agents.md#data-collection-over-mcp)).
  New MCP tools, each through its REST endpoint with `dry_run`, `client_ref` and its tier: `update_privacy` (tightening
  that only stores less T1; tightening that drops events, such as excluded IPs or user agents, removed allowed hosts,
  consent required, Do Not Track respected or events without a key refused, changes data collection and is T2;
  shortening the retention T2; loosening and very broad exclusions such as `0.0.0.0/0` or `Mozilla` refused with a
  link to Settings › Privacy; every privacy field is classified), `update_tracking_config` (tracking host, strict mode,
  heatmap sample: T2), `request_ingest_token` (T2: the approver, owner or admin with a fresh sign-in, gets a service
  token with only `ingest:write` on one site, on the organization's ingest service account, created once as
  *Server-side tracking* with the role Member and Site admin on each token's site and recognized by a mark, not by its
  name, and sees the secret once in adnek; the client, `get_approval` and the audit
  log only see its id and the variable name `ADNEK_INGEST_TOKEN`; never inside a plan or proposal) and `delete_site`
  (T2, `sites:delete`: to the trash). Alerts, scheduled reports and event webhooks: `list_notification_targets`,
  `save_alert`, `delete_alert`, `save_scheduled_report`, `delete_scheduled_report`, `save_webhook`, `delete_webhook`
  and `send_test_notification`, all T2 (`alerts:write`, `openWorldHint: true` for the ones that send) and only to
  existing, verified destinations: members with a verified address who can read the site, and notification channels
  a person verified ([docs/ai-agents.md](docs/ai-agents.md#alerts-and-webhooks-over-mcp)). `apply_config_plan` takes
  these changes too (then T2), except `request_ingest_token`. The MCP scope ceiling has a new area *Delete websites*
  (`sites:delete`, off by default), and OAuth connections of `/mcp` can be granted `sites:delete`. What an alert,
  report or webhook sends must be data the connection may read (its denied data classes apply, checked again on
  approval); `list_notification_targets` shows masked emails and names only with `members:read`; the approval page
  names every destination (channels by name, kind and host) and the whole alert rule, resolved with the rights of the
  person looking at it (members by name and email with `members:read`), while the tool result, `get_approval` and the
  stored approval keep the requester's masked diff, which names each recipient by `before_refs`/`after_refs`
  (`member:<id>`, `channel:<id>`; a webhook's `channel` is a list of one); a test send's outcome keeps no
  recipient address, in `get_approval` or the stored approval. `apply_config_plan` and `propose` say `openWorldHint:
  true`.
- **Trash for websites and apps**: `POST /api/v1/sites/{id}/trash` (`confirm_name`; a browser session or an approved
  `delete_site`, never an API token alone) hides a site everywhere: lists, reports, exports, MCP, groups; the collector
  drops its events, ingest token requests, recordings, bot requests and server logs with reason `site_deleted` (`202`)
  without reloading its sites for each one, and its alerts are not evaluated. The GDPR tools still reach a site in the
  trash, so an erasure is complete and a restore cannot bring the data back. Owners and admins restore it within 30
  days under Settings › Organization › General (`GET /api/v1/orgs/{org_id}/trash`,
  `POST /api/v1/orgs/{org_id}/trash/{id}/restore`, browser session); then the worker deletes it with all its data.
  Audited as `site.trashed`, `site.restored` and, for the final deletion, `site.deleted` by the system (`"via": "trash"`).
  `DELETE /api/v1/sites/{id}` still deletes at once (browser session, fresh sign-in).
- **Verified notification channels**: a successful *Send test* from a browser session sets the channel's `verified_at`
  (shown in Settings › Organization › Notification channels); changing its URL clears it. The test writes only
  `verified_at`, and only while the URL is still the tested one, so a change made during the test stays.
- **The approval page shows an ingest token once** after approving `request_ingest_token`, with a copy button and the
  `.env` line; approvals carry `step_up` (deletions and secrets need a fresh sign-in).
- **Cost budgets and per-query limits over MCP** ([docs/mcp.md](docs/mcp.md)):
  a token or OAuth connection can carry `limits.read_bytes_per_day`, the bytes its tool calls' ClickHouse queries may
  read per day (the `read_bytes` of `mcp.tool_called`); once used up, tool calls other than `get_access` are refused
  with the time to wait, and `get_access` lists the bytes read. The token dialog sets it in GiB. Every ClickHouse query
  of an MCP tool call now runs with `max_execution_time` = `ADNEK_MCP_QUERY_TIMEOUT` (default 20 s) and
  `max_bytes_to_read` = `ADNEK_MCP_MAX_BYTES_PER_QUERY` (default 10 GiB); a query over either fails with a message that
  asks to narrow the period, sites or filters. The REST API and the web UI are unchanged.
- **OAuth client credentials for agents** ([docs/ai-agents.md](docs/ai-agents.md#oauth-client-credentials-for-headless-agents)):
  a headless agent can get an OAuth client (`adkc_…` client ID) instead of a bearer token, created in *Connect an
  agent* (*Sign-in*) or with `"oauth_client"` on `POST /api/v1/orgs/{org_id}/service-accounts/{id}/tokens` (Postgres
  migration 00119). It authenticates at `/oauth/token` with `grant_type=client_credentials` by `private_key_jwt`
  against public keys you register, or a client secret shown once, and gets 15-minute access tokens for `/mcp` or
  `/mcp/readonly` only. They act exactly as the agent's tokens (role, scopes, sites, restrictions, supervision,
  allowed networks) and stop on the next call when the client is revoked, its agent suspended or disabled, or its
  credential rotated (*Rotate credential of …* in AI access, `POST …/tokens/{token_id}/rotate`). Needs
  `ADNEK_SECRET_KEY`. Audited as `token.created`, `token.client_rotated` and `oauth.client_credentials`.
- **Enterprise-Managed Authorization (ID-JAG)** ([docs/ai-agents.md](docs/ai-agents.md#enterprise-managed-authorization-id-jag)):
  an owner can let the organization's OIDC identity provider issue identity assertion grants (*Accept identity
  assertion grants* in Single sign-on, `id_jag_enabled` on `PUT /api/v1/orgs/{org_id}/sso`, fresh sign-in, audited as
  `sso.id_jag_changed`). A client that authenticates with `private_key_jwt` exchanges an ID-JAG with
  `grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer` for an `/mcp` access token of the linked member, with the
  scopes their role and the MCP ceiling allow and no consent screen; audited as `oauth.id_jag_exchanged` and
  `oauth.id_jag_refused`. Client ID Metadata Document clients may now authenticate with `private_key_jwt` (inline
  `jwks`), and the authorization server metadata lists the new grant types, authentication methods, signing
  algorithms and the `id-jag` grant profile.
- **Embed adnek in your app** ([docs/mcp-embed.md](docs/mcp-embed.md)): the users of your
  app chat with their own data through your app's language model. Owners and admins define **embed profiles**
  (Settings › Security › AI access; `GET`/`POST /api/v1/orgs/{org_id}/embed-profiles`, `PATCH …/{id}`, fresh sign-in;
  Postgres migration 00116): websites and apps, a trusted filter dimension (`props.srv_<key>` or
  `visit_props.srv_<key>`), the tools `query`, `get_timeseries` and `get_anomalies`, aggregates and optionally commerce
  data (never visitor data or error texts), a token lifetime of 15 minutes by default (at most 60) and calls per minute
  per subject. A service token with the new permission `embed:mint` (service tokens only) mints a signed token
  (`adke_…`) per chat session with `POST /api/v1/embed-tokens {profile_id, subject}`; only the subject is chosen, the
  rest comes from the profile. The new MCP endpoint `/mcp/embed` accepts only these tokens and pins every query,
  comparison and anomaly baseline to the subject; disabling the profile or revoking the minting token stops its tokens
  at once. Audited as `embed_profile.created`, `embed_profile.changed`, `embed_token.minted` and `mcp.tool_called` with
  a keyed hash of the subject. Saving a profile whose `srv_` property has events from before this release (which a
  browser may have sent; also from its first day, while older servers may still run) answers `legacy_data: "found"`, a
  check that fails or times out `legacy_data: "unknown"`, and the dialog warns in both cases. AI access shows each
  profile's last use. The minting token's own MCP restrictions (denied classes, longest period,
  toolsets) narrow its embed tokens, and websites and apps in the trash drop out of them (all in the trash: minting
  `409`, calls `401`). Embed tokens the key in
  `ADNEK_SECRET_KEY_PREVIOUS` signed before the rotation keep working until they expire (at most 60 minutes), so chat
  sessions survive a key rotation; the rotation time is when a server first ran with the new key (Postgres 00121, not
  moved by restarts) or `ADNEK_SECRET_KEY_PREVIOUS_UNTIL`.
- **MCP resources** ([docs/mcp.md](docs/mcp.md)):
  `adnek://org/state`, `adnek://sites/{id}/state` and `adnek://catalog` mirror `get_org_state`, `get_site_state` and
  `get_catalog`, with the same permissions, connection restrictions and `mcp.tool_called` entries (target type
  `mcp_resource`), `cacheScope: "private"` and a `ttlMs` of 60 seconds (catalog 5 minutes). On `/mcp`, `/mcp/readonly`
  and stdio, not on `/mcp/embed`. Tool and resource lists are marked `cacheScope: "private"` as well.
- **`run_saved_report`** (MCP): runs a saved Explorer report (id from `list_reports`) for a period with the caller's own
  access (sites, data classes, longest period), paged like `query`
  ([docs/mcp.md](docs/mcp.md)).
- **SDK versions**: every event stores the tracker or SDK that sent it as `<name>/<version>` (ClickHouse migration
  00033, column `sdk`): the browser tracker now sends `sdk` (`web/<version>`, about 10–30 B more per request; the
  `adnek.js` budget is 3632 B; `@adnek/errors` reports through it), `@adnek/node` sends `node/<version>`, app SDKs
  their `app.sdk` (`flutter/0.1.1`), backends may send `sdk` on
  `POST /api/v1/ingest/events`. Only values of that form are kept (at most 32 characters, the version starting with a
  digit); others are dropped and the event kept, where an over-long `app.sdk` used to reject the event. The MCP tool
  `verify_install` lists the versions seen (`sdk_versions`), the dimension `sdk` breaks reports down by them (an SDKs
  card on App › Versions), and the raw events API and the data export carry it
  ([docs/tracking/server-side.md](docs/tracking/server-side.md)). The Matomo endpoint sends no version.
- **Cost and agent in `mcp.tool_called`**: each entry holds `read_rows` and `read_bytes` (what ClickHouse read for the
  call's report queries) and, for an agent service account, `agent_id` and `agent_group`
  ([docs/mcp.md](docs/mcp.md)).
- **Configure adnek over MCP** ([docs/ai-agents.md](docs/ai-agents.md#configure-adnek-from-claude-code)). New MCP
  tools, each through its REST endpoint with `dry_run`, `client_ref` and its tier: `delete_segment`, `save_dashboard`,
  `delete_dashboard`, `save_report`, `delete_report` (private T0, shared T1, deleting T1); `save_funnel`,
  `save_calculated_metric` (T1) and `delete_funnel`, `delete_calculated_metric` (T2); `save_custom_dimension`,
  `set_site_search`, `update_site` (name, domain, time zone, currency; excluded query parameters can only be added) and
  `create_publishable_key` (T1), `revoke_publishable_key` (T2), all `sites:manage`. `apply_config_plan` plans up to 20
  of these changes at once, shows one diff and needs one confirmation (or one approval if a change is T2); the changes
  run in order and the result lists each as done, failed or not run. `query` pages results with a signed `next_cursor`
  (1000 rows per page, up to 10,000 per query) instead of stopping at 1000 rows. `list_members` (email addresses
  masked) and `list_audit_events` (no client addresses) read the organization state when its MCP policy includes
  `members:read` and `audit:read`. `set_error_group_state` now runs through its REST endpoint too (T0, with `dry_run`
  and `client_ref`; its result is the common write result). Settings › Security › AI access lets owners turn
  *Skip confirmations* on and off per agent; service accounts list `write_without_confirmation`.
- **MCP changes with confirmations and approvals** ([docs/ai-agents.md](docs/ai-agents.md#how-changes-are-released)).
  New MCP tools `save_segment`, `save_goal`, `delete_goal`, `create_site`, `propose` and `get_approval`; with
  `create_annotation` they run through the REST endpoints inside the server (same permission checks and audit entries,
  marked `"via": "mcp"`), take only their own arguments, `dry_run` (adnek's diff, no change) and `client_ref`
  (idempotent per credential). Each is released by its tier: T0 runs, T1 needs a confirmation (`confirm_token`, or a
  form in clients with MCP 2026-07-28 elicitation), T2 a person's approval in adnek at `/approve/<id>`, which runs the
  change with the rights of both the approver and the requesting connection (deletions need a fresh sign-in).
  `write_mode` `propose` now turns confirmations into approvals. Agents file proposals (text, evidence, optional
  changes) with `propose`. Approvals and proposals are listed under Settings › API & apps › Approvals (yours) and
  Settings › Security › AI access (the organization's), with Approve and Deny; API `/api/v1/me/approvals`,
  `/api/v1/orgs/{org_id}/approvals`, `/api/v1/approvals/{id}` (`/approve`, `/deny`). Service accounts can skip
  confirmations (owners only: `PUT /api/v1/orgs/{org_id}/service-accounts/{id}/write-without-confirmation`).
  OAuth connections of `/mcp` can now be granted `sites:create`, `sites:manage`, `alerts:write`, `members:read` and
  `audit:read` (unticked at consent, within the organization's MCP scope ceiling). Audit: `approval.requested`,
  `approval.granted`, `approval.denied`, `approval.expired`. Postgres migrations 00111–00113.
- **MCP data classes and restrictions** ([docs/mcp.md](docs/mcp.md)).
  Every metric and dimension now has a `class` in the catalog (`aggregate`, `visitor`, `commerce` for orders, revenue,
  refunds, products and subscriptions, `error_text` for error messages, stack traces, error types and routes). The new
  organization policy *Keep from AI clients* (`mcp_deny_classes`, Postgres migration 00107; owners, with a fresh
  sign-in) keeps classes out of every MCP connection: their tools are hidden and refused, `query` and the analyses
  refuse their metrics and dimensions, `get_catalog` leaves them out. Tokens and OAuth connections take MCP
  restrictions (Postgres migration 00108): `toolsets`, `deny_classes`, `write_mode` (`read` hides write tools;
  `propose`, the default for agent service accounts, and `direct` take effect with MCP approvals and behave like
  `direct` until then), `max_range_days` and call `limits` per minute, day and writes per hour. Set them in the token
  dialog (*MCP restrictions*) or with `restrictions` on token creation, change them with the new
  `PATCH /api/v1/me/tokens/{id}`, `PATCH /api/v1/orgs/{org_id}/service-accounts/{id}/tokens/{token_id}` and
  `PATCH /api/v1/me/oauth-grants/{id}`; the OAuth consent screen offers the toolsets.
  Classes and restrictions apply over MCP only; data access through REST and the web UI is unchanged.
- **`/mcp/readonly`**: the MCP endpoint for agents that should only read. Same tokens and OAuth connections as `/mcp`,
  but only read tools are listed and callable, whatever the credential allows. OAuth clients connect to it directly:
  it has its own protected resource metadata, and `resource` `/mcp/readonly` is accepted and bound to the `/mcp`
  audience.
- **MCP state, digest and install tools** ([docs/mcp.md](docs/mcp.md)):
  `get_access` (your role, scopes, sites, the MCP policy, the tools you can call and your call limits with their
  current use), `get_org_state` (members per role and MCP tool calls per credential type as counts, tracking health
  and configuration counts for up to 200 websites and apps), `get_site_state` (one site's settings, privacy settings
  read only, health, configuration and links to its settings pages, which open with that site selected:
  `/settings/{pane}?site={id}`), `get_digest` (what changed since a day for up to 50 websites and apps: key figures,
  unusual days, new error groups, new top pages and referrers as rank and hash; several sites at once within
  `ADNEK_QUERY_CONCURRENCY_PER_ORG`),
  `get_tracking_setup` (snippet and install steps per platform, consent notes, publishable keys by name only) and
  `verify_install` (did the integration's events arrive: counts, marker and expected events, drops by reason, hints).
  All read-only; the digest and install check return counts and codes, never visitor text. Four MCP prompts:
  `integrate_tracker`, `weekly_review`, `investigate_drop`, `setup_goals_from_site`. With them Claude Code can add
  adnek to a project and check the result in a loop.
- **Connect an agent and AI access** ([docs/ai-agents.md](docs/ai-agents.md#connect-an-agent)):
  Settings › Security › AI access lists every member's connected apps and every agent with supervisor, group, expiry,
  last use and activity (`mcp.tool_called`), with Edit restrictions, Disconnect, Revoke and **Revoke all AI access** (fresh sign-in,
  audited as `ai_access.revoked_all`). *Connect an agent* creates a service account of kind `agent` and a read-only
  token for selected sites (endpoint `/mcp/readonly` or `/mcp` with `write_mode` `propose`, data classes, call
  budgets) and shows the MCP URL, the token once and configuration for Claude Code, HTTP clients and stdio. Agents ([docs/sso-and-users.md](docs/sso-and-users.md#agents)) have a role of at most Analyst, a supervisor
  whose role covers theirs, an optional group and allowed networks (`allowed_cidrs`, enforced on every token use), and
  tokens of at most 90 days; *never expires* chosen by an owner or admin per agent, marked with a
  permanent warning. New endpoints: `GET`/`DELETE /api/v1/orgs/{org_id}/oauth-grants[/{id}]`,
  `POST /api/v1/orgs/{org_id}/ai-access/revoke-all`; the audit log filters by `grant_id`. Postgres migration 00109.
- **Agents without a supervisor are suspended; edit an agent** ([docs/sso-and-users.md](docs/sso-and-users.md#agents)): when an
  agent's supervisor is removed, disabled, deleted or given a role that no longer covers the agent's, the agent's tokens
  are refused (REST: `403 agent_unsupervised`; `/mcp` and stdio: invalid token) until an owner or admin assigns a new
  supervisor. AI access shows *Suspended – no supervisor* with *Assign a supervisor…*, and *Edit…* changes an agent's
  supervisor, group and allowed networks (fresh sign-in, same rules as creating; `PATCH
  /api/v1/orgs/{org_id}/service-accounts/{id}` with `supervisor_user_id`, `group`, `allowed_cidrs`). Removing a member
  lists the agents they supervised (`unsupervised_agents`) and the dialog offers to hand them to another member first;
  service accounts list `unsupervised`. Audited as `service_account.suspended` (reason `member_removed`,
  `member_disabled`, `member_role_changed`) and `service_account.resumed`.
- **Audit log for configuration changes**: creating, changing and deleting goals, funnels, segments, calculated
  metrics and dashboards (also duplicating one) is now audited (`goal.*`, `funnel.*`, `segment.*`,
  `calculated_metric.*`, `dashboard.*` with `created`, `updated`, `deleted`), with the object's name, whether through
  the web UI, the REST API or a token. Custom dimensions, saved reports, annotations, alerts, scheduled reports,
  webhooks and site settings were already audited.
- **MCP audit of every tool call** ([docs/mcp.md](docs/mcp.md)):
  each call, reads included, writes one `mcp.tool_called` audit entry with the tool, credential, OAuth client, sites,
  outcome (`success`, `denied`, `failure`), data class, result rows, duration, a keyed hash of the arguments and, for
  write tools, the arguments with free text redacted. Calls refused with `insufficient_scope` are logged as `denied`.
  MCP requests now carry a request id (`X-Request-Id`, kept from a proxy when well-formed) on all their audit entries,
  over HTTP and stdio, plus the client's address and user agent family. The audit log lists the entries under the new
  category *AI tool calls (MCP)*. Every call is one row: expect the audit log to grow with agent use.
- **MCP tool annotations**: every tool now sets `openWorldHint: false` (none reaches outside adnek); read tools stay
  `readOnlyHint` and `idempotentHint`, the two write tools `destructiveHint: false`. All tools are defined in one
  registry (permission, data class, tier, toolset, annotations, untrusted result fields) that drives registration,
  `tools/list` filtering, the scope step-up and tests.
- **App network type**: app events take `app.network_type` (`wifi`, `cellular`, `ethernet`, `other`, `offline`;
  other values are rejected like a bad `device_type`), stored per event (ClickHouse migration 00032) and reported as
  the event-level dimension `network_type`: a Networks card on App › Versions, in the raw events API and the data
  export. Sent by the Android, iOS and React Native SDKs (not Flutter yet). The "Feature × SDK" table in
  [docs/tracking/mobile-apps.md](docs/tracking/mobile-apps.md) lists which SDK has which method.
- **MCP read parity and deterministic insights** ([docs/mcp.md](docs/mcp.md)).
  New read tools mirror the REST reads of the web UI with the same access checks: `list_visits`, `get_visit`,
  `get_visitor_profile` (visitor or user id; `visits:read`, also in the MCP scope ceiling, and the visitor log, audited
  as `visits.read`), `list_dashboards`, `list_alerts`, `list_scheduled_reports` (without recipients or channels),
  `list_orders` and `get_subscriptions`. Insight tools compute statistics, no language model: `get_timeseries` (with
  the previous period or year), `get_anomalies` (the median and MAD band of unusual alerts, per day), `get_forecast`
  (linear trend plus day-of-week effect, 95% interval), `explain_change` (contribution analysis over dimensions, with
  the annotations of the period) and `suggest_goals`. A test maps every REST read endpoint the web UI calls to an MCP
  tool or to an explicit exclusion list with its reason (IAM, credentials, security and privacy settings stay UI only).
- **`adnek mcp --stdio`**: the MCP tools on stdin/stdout for local AI clients. Database access comes from the usual
  `ADNEK_*` settings; the caller is the personal or service token in `ADNEK_TOKEN`, checked on every request with its
  scopes, role, policies and audit (database access alone grants nothing).
- **Error tracking** for websites and backends ([docs/tracking/errors.md](docs/tracking/errors.md)), feature
  *Errors* (on in the *Web app or SaaS* preset), shown under Behavior › Errors: `data-errors="true"` (with
  `data-release`, `data-env`) or npm `init({ errors: true })` reports uncaught errors and unhandled rejections,
  `adnek('exception', error, {handled, props})` / `captureException` caught ones; noise from extensions and third
  parties is filtered in the browser, each error once and at most 10 per page load, sent after the first pageview.
  Browser capture is the separate script `adnek-errors.js` (about 1 KB gzip, loaded from next to the tracker only with
  `data-errors`; `/a-errors.js` on tracking hosts, proxies add `<name>-errors.js` → `/adnek-errors.js`); `adnek.js`
  keeps an early buffer and the loader (+110 B gzip, budget 3600 B).
  Packages `@adnek/errors` (React error boundary, Vue plugin, SvelteKit hook, Angular `ErrorHandler`) and
  `@adnek/node` (`createAdnek`: Express, Fastify, uncaught exceptions), Go, Python and PHP files in
  `packages/snippets/`. Grouping version 2 parses browser, Node.js, Go, Python, PHP, Java (Android included) and .NET
  stacks, ignores line numbers and build hashes, groups minified and anonymous frames coarser and network and
  chunk-load errors together; other app stack formats group as before. Groups have states (open, resolved in a
  release, ignored, regressed). New: `release`, `env` and `route` exception fields, dimensions `exception_source`,
  `exception_release`, `exception_env`, `exception_route`, metric `exception_visitors`, alert condition
  `new_error_group` and an "Error spike" preset, webhook kind `error_group` (`error_group.new`,
  `error_group.regressed`), REST `…/error-groups` and `…/error-groups/{fingerprint}/state`, MCP `list_error_groups`
  and `set_error_group_state`. Errors are passive; website and backend errors never start a visit (without one they
  are stored visitless: in the error figures, not in traffic figures). Query strings are removed from every URL in an
  error; per-website limit `ADNEK_EXCEPTION_RATE` / `ADNEK_EXCEPTION_BURST` (drop reason `exception_rate`).
  Migrations: Postgres `00101_error_groups`, ClickHouse `00030_passive_exceptions` (`visits_mv`: exceptions are no
  actions, visitless ones get no visit row) and `00031_stack_release` (stack samples per release, with the visitor for GDPR erasure).
- **Versioned ingest endpoint** `POST /api/v1/ingest/events` ([docs/tracking/server-side.md](docs/tracking/server-side.md)),
  the same handler as `/api/event`. It takes an **ingest token** (`adks_…` with `ingest:write`, `Authorization:
  Bearer`; may set the visitor's `ip`, `ua`, `dnt` and `route`, skips the host check, own limit `ADNEK_INGEST_RATE` /
  `ADNEK_INGEST_BURST`), a **publishable key** (`adkw_…`, per website or app, in the body `key` or `?key=` on both
  endpoints, optional allowed origins, revocable; REST `…/sites/{id}/keys`, audited) or nothing. The per-website
  setting *Accept events without a key* (`accept_without_key`, default on) drops anonymous events when off (session
  recording uploads to `/api/rec` too; the recorder keeps the `?key=` of `data-api`). New drop
  reasons `no_key` and `key_origin`. An invalid or personal token is a `401` for the request; an unknown, revoked or
  foreign key, or a website the token does not cover, a `400` for that event. Migration: Postgres `00100_site_keys`.
- Behavior › Paths (user flow): the page or screen sequences of the visits in a period as a Sankey, from the entry
  page, from a chosen page or backwards to one, 2-10 steps, the top five pages per step with the rest folded into
  *Others*, drop-off per step and page, a table view; filters apply. `POST /api/v1/sites/{id}/paths` and the MCP tool
  `get_paths` (`stats:read`; websites and apps, aggregates only) ([Paths](docs/tracking/README.md#paths)).
- Attribution: the models **Time decay** (a visit's share halves every `half_life_days`, 1-90, default 7; 1, 3, 7, 14
  or 30 days in the goal's attribution bar, in the URL as `half_life`) and **Last touch** (the converting visit, named
  for comparison with other tools), in REST, MCP and the UI.
- MCP tool `get_experiments`: the Experiments report (A/B variants of one goal with uplift and z-test) for AI clients
  (`stats:read`; websites and apps).
- Heatmaps ([docs/tracking/heatmaps.md](docs/tracking/heatmaps.md)): the feature **Heatmaps** (off by default) with a
  per-website sample of page loads (`heatmap_sample`, default 10 %). Sampled page loads fetch `adnek-hm.js` (about
  2 KB gzip; `/adnek-hm.js`, `/a-hm.js`) and record clicks by stable CSS selector, mouse move cells and scroll reach,
  per device class by viewport width, without any visitor, visit or user id (new event type `heatmap`, stored in the
  ClickHouse table `heatmaps`, removed by retention and site deletion). Behavior › Heatmaps draws them on the live page
  in a frame (the page must allow framing by the adnek origin), with the most-clicked elements and the scroll reach as
  tables; REST `getHeatmap` and MCP `get_heatmap`. In consent mode required and with the Strict EU preset heatmap data
  needs consent. `adnek.js` grows by about 90 B gzip (budget 3520 B with forms, media and recordings). The UI's CSP allows `frame-src https:`.
  Migrations (additive): Postgres `00087_heatmaps`, ClickHouse `00022_heatmaps`. Proxies that serve the tracker under
  another name also proxy `<name>-hm.js` → `/adnek-hm.js` for heatmaps.
- Bots and AI traffic ([docs/tracking/bots-and-ai.md](docs/tracking/bots-and-ai.md)): bot requests are kept as bot
  hits (bot name, category, host, path, status, source; no IP or user agent) instead of only being dropped. The
  **Bots** report (categories, sources, top bots and pages, trend; `GET /api/v1/sites/{id}/bots`, MCP `get_bots`) and
  the **AI traffic** report (AI assistant referrals, signed AI agent visits, AI fetches such as ChatGPT-User, AI
  crawlers such as GPTBot; `GET /api/v1/sites/{id}/ai-traffic`, MCP `get_ai_traffic`) are in the new **Bots & AI**
  group of every website. Visits of AI agents that sign their requests (`Signature-Agent`) are marked in `ai_agent`.
  ClickHouse migration `00023_bot_hits`.
- Server log import ([docs/tracking/server-logs.md](docs/tracking/server-logs.md)): `adnek import-logs` and
  `POST /api/v1/ingest/logs` (token with `ingest:write`) read nginx and Apache logs (combined, common,
  vhost_combined or a custom format string) and CloudFront standard logs; bots become bot hits, people pageviews with
  the log's own time; a re-import adds nothing. Cloudflare Logpush (HTTP destination) and a Worker send to
  `POST /api/v1/ingest/cloudflare` ([docs/tracking/cloudflare.md](docs/tracking/cloudflare.md)). The Helm Ingress
  routes both paths to the collector.

- Form and media analytics ([docs/tracking/forms-and-media.md](docs/tracking/forms-and-media.md)), two optional
  features (off by default) that add `data-forms` / `data-media` to the snippet and load the tracker extension.
  Forms: views, starts, submissions and abandons per form, and per field the time, hesitation before typing,
  refocuses, corrections, invalid reports and the field where visitors give up; field values are never read,
  `data-adnek-ignore` leaves forms and fields out. Media: HTML5 video and audio, YouTube and Vimeo embeds (through
  their `postMessage` interfaces, no extra script): impressions, plays, progress at 25/50/75/100 %, time watched.
  Reports Behavior › Forms and Behavior › Media, `GET /api/v1/sites/{id}/forms` and `…/media`, MCP tools
  `get_forms` and `get_media`. The new event types `form` and `media` never count as actions, so visit counts and
  bounce rates stay as they were. Tracker: `adnek.js` 3.35 KB gzipped (+28 B), `adnek-ext.js` 3.6 KB (+2.2 KB, loaded
  only for Web Vitals, content tracking, forms or media). Migrations (additive): Postgres `00088_feature_forms_media`,
  ClickHouse `00024_form_media_passive`.
- Session recordings ([docs/tracking/recordings.md](docs/tracking/recordings.md)): the website feature **Recordings**
  adds `data-recordings` to the snippet; after `adnek('consent', true)` the tracker loads `adnek-rec.js` (rrweb), which
  records a sampled share of consented tabs (Settings › Privacy › Session recordings, default 10 %) with every input
  value and, by default, all page text masked (`data-adnek-mask`, `data-adnek-block`). Never in consent mode
  cookieless and never with Do Not Track or GPC. Uploads go to `POST /api/rec` (`/r` on tracking hosts) and are stored
  in an S3-compatible bucket (`ADNEK_RECORDINGS_S3_*`) or in ClickHouse, capped per recording and per website and day
  (`ADNEK_RECORDINGS_MAX_MB`, `ADNEK_RECORDINGS_SITE_DAY_MB`) and kept `ADNEK_RECORDINGS_RETENTION_DAYS` (30); GDPR
  erasure and site deletion delete them. **Behavior › Recordings** lists them with their visits (filters, segments,
  minimum length and pages) and plays them (skip inactivity, speed, page timeline); visits link to their recordings.
  REST `listRecordings`, `getRecording` (`visits:read`), MCP `list_recordings` (metadata only). Migrations: Postgres
  `00089_recordings`, ClickHouse `00025_recording_chunks`.
- Mobile and desktop app analytics ([docs/tracking/mobile-apps.md](docs/tracking/mobile-apps.md)): the site kind
  **App** (app ids as domain) with the App module; the collector accepts `app://` screen URLs, client timestamps up to
  24 hours old (`ts`, corrected for device clock skew with `sent`), the app context (`app`), per-launch visitor ids
  and the event types `app_install`, `app_update` and `exception` (stack traces scrubbed of e-mail and IP addresses and long numbers). New dimensions `app_version`,
  `app_build`, `platform`, `exception_type`, `exception_fingerprint`; metrics `installs`, `updates`, `exceptions`,
  `crashes`, `crash_free_visits`, `crash_free_visitors`; `GET /api/v1/sites/{id}/exceptions/{fingerprint}` and the
  MCP tool `get_exception`; for app sites `createSite` and the tracking setup return the Flutter setup (`snippet_kind`).
  The Flutter SDK is `adnek_flutter` (a git dependency until it is published on pub.dev). Migrations (additive, run
  on start or by the Helm migration job): Postgres `00050_app_profile` (profile `app`, module `app`), ClickHouse
  `00011_apps` (app columns on events and sessions, table `app_exception_stacks`).
- Tracking: an optional client event id `eid` per event makes retries idempotent; a `400` for a batch lists every
  invalid event (`invalid: [{index, detail}]`); app installs get their own rate bucket behind shared addresses; the
  compatible endpoint honours `cdt` within the last 24 hours.
- Goals and funnel steps on event properties: an event goal or event step can require up to 5 property conditions
  (`eq`, `neq`, `contains`, `starts_with`, e.g. `subscription_started` where `plan` is `pro`); goals and steps of the
  new type `path_matches` match a path pattern with `*`; an event goal can take its revenue from the event's `value`
  (`value_mode: "event"`). All evaluated at query time, so they apply to past data; webhooks for `goal.reached` follow
  the same rules ([Tracking › Goals and funnel steps](docs/tracking/README.md#goals-and-funnel-steps-on-events-and-properties)).
  PostgreSQL migration 00060.
- Numeric custom properties: the metrics `sum:props.<key>` and `avg:props.<key>` in queries and the Explorer.
- Calculated metrics per organization: the ratio or difference of two metrics, formatted as a number, percent or
  amount, queried as `calc:<id>` in the API, the Explorer (managed there under "Calculated…") and dashboard widgets.
  REST `…/orgs/{id}/calculated-metrics`, `GET /api/v1/catalog?org_id=` and MCP `get_catalog` list them
  ([API](docs/api.md)).
- Property discovery: `GET /api/v1/sites/{id}/event-props` and the MCP tool `list_event_props` list the custom
  property keys of the last 30 days; an event's detail page shows them as breakdown tabs, and the Explorer and the
  custom dimension form suggest them.
- Alert "Tracking stops" (`condition: tracking_stopped`): one message when a website or app has sent no event for
  1–72 hours (default 6) and one when events arrive again, checked every 5 minutes, never before the first event.
- Alert "A number looks unusual" (`condition: unusual`) for any alert metric: the value is compared with the same
  weekday (and hour) of the last 4–8 weeks (median ± sensitivity × scaled MAD, with a minimum change so small
  websites don't flap); messages and webhooks show the expected range next to the actual value
  ([API › Alert conditions](docs/alerts-and-webhooks.md#alert-conditions)). PostgreSQL migration 00061.

- Rolling builds: every push to `main` publishes `ghcr.io/adnek-com/adnek:latest` and the chart version
  `0.0.0-latest`, every push to `develop` publishes `:develop` and `0.0.0-develop`
  ([deploy/README.md](deploy/README.md#rolling-builds-latest-and-develop)).
- Funnels on groups: a funnel of a group is an ordinary funnel (`/api/v1/sites/{group}/funnels…`, MCP `list_funnels`,
  `run_funnel`) whose steps may name a member (`site_id`; goal steps must); steps on different members need
  `across_visits` and count people joined by cross-site visitors. Funnel time limits go up to 30 days.
  Viewing needs `stats:read`, editing `funnels:write` on every member.
- **Recognize visitors across websites and apps** (cross-site visitors): one organization setting with the mechanisms
  cookieless, consented and user ids, changed by the owner with step-up and the confirmation that all websites and
  apps belong to one data controller (`PATCH /api/v1/orgs/{id}` `cross_site_visitors`, `controller_confirmed`; audited
  `cross_site.changed`), and an include switch per website and app (`cross_site`, default on). CNIL exemption and
  Strict EU websites and apps stay paused ([Privacy and compliance](docs/privacy-and-compliance.md#5-recognize-visitors-across-websites-and-apps)).
- **All websites and apps**: an organization with two or more websites and apps has an automatic group (`all: true`)
  of all of them (created with the second, migration `00071_all_group_lazy`), resolved at query time, listed for
  people who can read every one of them.
- `GET /api/v1/journeys?site_id=<group>` and the MCP tool `get_journeys`: people across a group's members, flows
  between them and assisted conversions. A group's features can be changed (`PATCH /api/v1/sites/{id}` `features`);
  new groups start with funnels, behavior, internal search and insights.
- adnek reads the container memory limit (cgroup v2 or v1) at start and sets the Go soft memory limit to 90 % of it
  unless `GOMEMLIMIT` is set, so the GC runs harder instead of the pod being OOM-killed; the values are logged once
  ([Configuration › Memory](docs/configuration.md#memory)).
- `adnek_collector_dropped_total{reason="user_id_no_key"}` counts user ids the collector drops because
  `ADNEK_SECRET_KEY` is not set (the events are kept).
- Tracker URL controls: `data-spa-query="ignore [key …]"` (query-only SPA changes are no pageview, except for the
  listed keys), `data-exclude="/admin/* …"` (nothing is sent from matching paths) and virtual pageviews
  `adnek('pageview', { url, title, props })` for masked URLs and pageview properties
  ([Tracking › Single-page apps](docs/tracking/README.md#single-page-apps)).
- `data-domains="example.com"`: links to the website's own domains and their subdomains are no outlinks (separate
  from cross-domain linking).
- Opt-out on the tracking host: `adnek('optout')` / `adnek('optin')` call `POST /api/optout` / `/api/optin`, which
  set or delete the tracking host's cookie `adnek_ignore` (13 months); the collector drops every event that carries
  it (`adnek_collector_dropped_total{reason="optout"}`), so an opt-out holds on every subdomain that tracks through
  the host. `GET /api/optout` gives the widget its state. Tracking hosts serve the new paths.
- `data-cookie-domain="example.com"`: after consent the consent id `adnek_vid` is a first-party cookie on that domain
  (SameSite=Lax, Secure, 393 days), shared by sibling subdomains
  ([Multi-domain › Sibling subdomains](docs/tracking/multi-domain.md#sibling-subdomains-one-brand-several-hosts)).
- `data-hints="true"` turns on the high-entropy client hints (OS version, Android model); `adnek('getVisitorId', cb)`
  returns the consent id (or nothing).
- Consent given during a visit keeps the visit: the collector passes the request's cookieless id along with
  consented events, and the worker continues the open cookieless visit under the consent id, with its campaign
  (`session.Store.Adopt`).
- [Data inventory](docs/privacy/data-inventory.md): device access per mode, every stored field, and the legal basis
  commonly relied on per mode.
- Referral exclusions per website (Settings › Privacy, `referral_exclusions`, Postgres migration 00049): hosts such as
  `checkout.stripe.com` or `accounts.google.com` whose visits count as direct.
- Drop diagnostics: the collector counts dropped events per website and reason for the last hour (no IP, user agent
  or URL; shared through Valkey when configured). Settings › Tracking › Status and the first-run card show them with
  what to do ("9 × Do Not Track or Global Privacy Control"); API `GET /api/v1/sites/{id}/drops`.
- Debug mode: `data-debug="true"` or `?adnek_debug=1` on a page logs each event's fate to the browser console
  (adnek-ext.js); requests with `adnek_debug=1` get `X-Adnek-Drop: <reason>` for their own events only.
- The empty User IDs report names the missing precondition ("Keep user IDs" off, no `ADNEK_SECRET_KEY`, user ids
  sent without consent); the SaaS profile names the three preconditions.
- Bot filtering with a maintained list: the collector recognises bots by the community list crawler-user-agents
  (MIT, about 1,500 patterns, embedded and updated with releases, `make bots`) plus the earlier rules, in a few
  microseconds per request. Settings › Tracking › Status shows the dropped bots per website by kind (search engines,
  AI crawlers and agents, link previews, monitors, scripts and headless browsers, other crawlers, no user agent);
  the drop reasons are `bot_<kind>` there and in `X-Adnek-Drop`, while `adnek_collector_dropped_total` keeps
  `reason="bot"` ([Tracking › Bot filtering](docs/tracking/README.md#bot-filtering)).
- Visit dimension "Suspected bot" (`visit_bot`): visits with 3 or more actions within 1 second, computed at query
  time; filter on `not suspected` to leave them out.
- Scroll depth: with the Behavior feature (the snippet's heartbeat) the tracker sends the deepest scroll position of
  each page (percent of the page height) with its engagement reports, read from the layout only, nothing stored. New
  metric `avg_scroll_depth` (Pages › Paths and Titles) and visit dimension `scroll_depth` (deepest scroll per visit in
  buckets, Behavior › Engagement). No migration: it is the prop `scroll` of `page_engagement` events
  ([Tracking › Tracking extensions](docs/tracking/README.md#tracking-extensions)).
- Neutral tracker paths for ad-blocker resilience: every host also serves `/a.js`, `/a-ext.js`, `/e`, `/optout` and
  `/optin` as `/adnek.js`, `/adnek-ext.js`, `/api/event`, `/api/optout` and `/api/optin`, and the snippet of a website
  with a tracking domain uses `/a.js` with `data-api="https://<host>/e"`. The Helm ingress routes them on tracking
  hosts; the docs recommend neutral tracking host names (`m.example.com`, not `analytics.`)
  ([First-party serving › Neutral paths](docs/tracking/first-party.md#neutral-paths)).
- npm package `@adnek/tracker` (not published yet): the tracker as an ES module with TypeScript types, `init({ site,
  api, ... })` and typed `event`, `pageview`, `order`, `consent`, `optout`, `getVisitorId`, `setUserId` and the other
  commands; the snippet stays the default ([tracker/README.md](tracker/README.md), example `examples/react`).
- Retention cohorts (Behavior › Retention): people grouped by the day, week or month of their first visit, goal or
  custom event, and per later period the share and number who came back (any visit, a goal or an event), as a shaded
  cohort table with an average row. People are consented visitor ids or user ids; cookieless ids rotate daily and are
  left out, and an empty table says how many cookieless visitors there were. Groups join people only when the
  organization recognizes that kind of id across its websites and apps. `POST /api/v1/sites/{id}/retention` and the
  read-only MCP tool `get_retention` (`stats:read`, aggregates only)
  ([Tracking › Retention cohorts](docs/tracking/README.md#retention-cohorts)). No migration.
- User profiles: every visit of one user id from all devices, opened from the User IDs report (row menu › User
  profile); `GET /api/v1/sites/{id}/users/{user_id}`, `visits:read` and the visitor log switch, audited like visitor
  profiles. The visit dimension `signed_in` (yes/no) and the filter shortcut **Logged-in users only**.
- Raw data export ([docs/data-export.md](docs/data-export.md)): once a day the worker writes every website's and app's
  events and visits of the previous UTC day to the organization's S3-compatible bucket as
  `<prefix>/site=<id>/date=YYYY-MM-DD/events.ndjson.gz` and `visits.ndjson.gz` (NDJSON only: no Parquet writer
  without a heavy dependency). Set up under Settings › Organization › Data export (owners and admins) with the
  latest file and error per website or app; the secret access key is sealed with `ADNEK_SECRET_KEY` and re-sealed by
  `adnek secrets rotate`; uploads are signed with SigV4 (stdlib) and go through the egress guard
  (`ADNEK_EXPORT_PRIVATE_ENDPOINTS` for an in-cluster MinIO); a written day is never rewritten, a failed one retried
  hourly for seven days. `visitor_id` and `user_id` only with **Include visitor IDs**, for websites and apps whose
  visitor log is on. REST `GET`/`PUT`/`DELETE /api/v1/orgs/{org_id}/data-export` (`org:manage`, audited as
  `data_export.saved` and `data_export.deleted`). PostgreSQL migration `00086_data_export` (additive).
- Raw events API: `GET /api/v1/sites/{id}/events` pages the stored events of a website or app (up to 31 days, 10,000
  per page, cursor on time and event id, JSON or NDJSON), `visits:read` and the visitor log switch, every page audited
  as `visits.read`.
- Attribution across visits ([tracking › Attribution across visits](docs/tracking/README.md#attribution-across-visits)):
  a goal's Channels and Entry pages credit the visits before a conversion with the models **Last non-direct**
  (default), First touch, Linear, Position-based (40/20/40) or Converting visit, over 30 or 90 days (in the URL as
  `model` and `lookback`). People are joined by user ID or consented visitor ID; cookieless visitor IDs rotate daily,
  so those conversions keep the converting visit, and the report says how many conversions were credited across
  visits. While filters are set the breakdowns stay visit-level. Query time, no new storage: REST
  `POST /api/v1/sites/{id}/attribution` (conversions, one goal with its revenue, or orders; up to 92 days), MCP
  `get_attribution`.
- Custom channels ([tracking › Custom channels](docs/tracking/README.md#custom-channels)): ordered organization rules
  (up to 50, each 1-5 conditions on UTM source, medium or campaign, referrer host or the built-in channel; is, is not,
  contains, starts with, ends with; case-insensitive) name a visit's channel in the new dimension `custom_channel`,
  applied at query time to the whole history; the built-in `channel` is unchanged. Edited under Settings ›
  Organization › General › Custom channels (owners and admins), reported under Sources › Custom channels, usable in
  filters, funnel breakdowns and attribution. REST `GET`/`PUT /api/v1/orgs/{id}/channel-rules` (`org:read` /
  `org:manage`, audited as `channel_rules.changed`); `GET /api/v1/catalog?org_id=` and MCP `get_catalog` list the
  rules under `custom_channel`. PostgreSQL migration `00084_channel_rules` (additive).

- Orders in other currencies ([tracking › Currencies](docs/tracking/README.md#currencies-and-conversion)): any
  currency with an ECB euro reference rate is accepted (was `400`) and converted by the worker to the website's or
  app's currency with the rate of the order's day, or the last one before it; amounts and item prices are rounded to
  4 decimals. Events keep the amount and currency as sent and the rate (ClickHouse `original_revenue`,
  `original_currency`, `fx_rate`); the Orders log shows them ("Sent as"). The binary embeds the ECB rates of the 90
  days before its release; the worker downloads the daily file once per working day (one pod, advisory lock, through
  the outbound guard, at most 256 KiB) into PostgreSQL (`fx_rates`). New setting `ADNEK_FX_RATES_URL` (`off`: no
  download). Exchange rate data: source European Central Bank, reproduction permitted with attribution
  (`internal/fx/data/LICENSE`, listed in the third-party licences); `make fx` refreshes the embedded file.
- Refunds ([tracking › Refunds](docs/tracking/README.md#refunds)): event type `refund` with `order_id`, the refunded
  amount in `revenue` (0 = the whole order), optional `currency` and `props.refund_id`, sent from the shop backend.
  The worker books it with the order's time, visit and visitor and a negative revenue, so `revenue`,
  `average_order_value` and `revenue_per_visit` are net of refunds on the order's day and channel, without a new
  visit or action. One refund per order and refund id; refunds of unknown orders and resends are dropped
  (`adnek_ingest_refunds_dropped_total`). New metrics `refunds` and `refunded_revenue`; the Orders log
  (`GET /api/v1/sites/{id}/orders`) gains `refunded`, `original_currency` and `original_revenue`.
- Subscriptions ([tracking › Subscriptions](docs/tracking/subscriptions.md)): a documented event convention
  (`subscription_started`, `trial_started`, `trial_converted`, `subscription_renewed`, `subscription_cancelled`,
  `subscription_refunded` with the props `plan`, `interval`, `amount`, `currency`; amounts converted like orders) and
  the report Conversions › Subscriptions behind the new feature `subscriptions`: new subscriptions, trial-to-paid
  rate, MRR estimate and churned subscriptions with their change, then per plan with trials, active subscriptions and
  revenue. REST `GET /api/v1/sites/{id}/subscriptions` (`stats:read`). PostgreSQL migrations `00082_fx_rates`,
  `00083_feature_subscriptions`; ClickHouse `00020_currency_conversion` (additive), `00021_refund_visits` (the visit
  rows count refunds in revenue and not as actions; rows written before are unchanged).

- Experiments ([tracking › Experiments](docs/tracking/README.md#experiments)): a documented convention, the variant a
  visitor sees as the property `exp_<name>` on a pageview or event, and the report Conversions › Experiments (listed
  once a website or app has a goal): per experiment the visits, visitors, conversions and conversion rate of a chosen
  goal per variant, the uplift against the control and a two-sided two-proportion z-test that says *Not significant
  yet* or *Too little data* (below 100 visits or 5 conversions) instead of guessing. Through the semantic layer
  (`visit_props.exp_<name>` with the goal's conversions); REST `POST /api/v1/sites/{id}/experiments` (`stats:read`).
  No feature switch and no migration.
- Setup checklist (Settings › Tracking › Setup checklist): the domains covered, internal hosts, tracking host, consent
  mode and shared consent cookie, whether user IDs can be kept (switch, `ADNEK_SECRET_KEY`, consent), the hosts that
  sent events in the last 30 days (allowed hosts without events are flagged) and the events dropped in the last hour,
  each linked to the pane that sets it; on a group its members' tracking status and the organization's cross-site
  visitors setting. *Add website* asks "Part of a larger website?" and opens the checklist after adding.
- Over a multi-day range a line under the key figures explains that a visitor without consent counts once per day,
  with the share of visits that had consent (hidden when all had it); apps say that every launch counts as a new
  visitor.
- **Refund webhooks**: event webhook kind `refund` posts `refund.created` once per booked refund (order and refund id)
  with `"refund": {"order_id", "refund_id", "amount"}` ([docs/alerts-and-webhooks.md](docs/alerts-and-webhooks.md#event-webhooks-goals-orders-refunds-and-errors)).
  Settings › Site › Webhooks now also lists refunds and error groups (the `error_group` kind was not selectable in the
  REST API or the UI before). Migration: Postgres `00102_refund_webhooks`.
- **Headless first website** for GitOps installs ([docs/install/gitops.md](docs/install/gitops.md#first-administrator-and-website-without-kubectl-exec)):
  `ADNEK_BOOTSTRAP_SITE_DOMAIN` with `_NAME`, `_TRACKING_HOST`, `_ALLOWED_HOSTS`, `_TIMEZONE` and `_CURRENCY` creates
  the first website at start, after the headless administrator, while the instance's one organization has no website
  or app (none in the trash either; without any organization one named `ADNEK_ADMIN_ORG` is created). Replicas
  starting together create it once (Postgres advisory lock); later changes in the UI stick, the variables only seed.
  Invalid values stop the start with the variable's name. Audited as `site.created` by `ADNEK_BOOTSTRAP_SITE_DOMAIN`.
- **Chart:** `serviceAccount.name` (an existing ServiceAccount for the Deployments and the migration Job; its token
  stays unmounted) and `initContainers` per component, under `all` and under `migrations`. Init containers without a
  `securityContext` get the chart's restricted one, a partial one is completed from it, so pods stay
  `restricted`-ready.

### Changed

- **Interface**: with no website or app the settings hide the website section, scheduled reports, alert channels and
  (below two) cross-site recognition, and every such pane shows one empty state with Add website and Add app; the
  switcher and ⌘K offer only the add actions. Create dialogs open from an empty list (Create token did nothing).
  Fields share one thin focus ring; menus, popovers, selects and tooltips grow from their trigger and animate out,
  ⌘K opens without animation, skeletons no longer pulse, and the Realtime page shows one state when nobody is
  there. KPI tiles keep one value baseline and show no delta row without a comparison, breakdown cards size to
  their rows, report tabs scroll in one row on phones, and a tiny real share reads "< 0.1%" instead of "0%". Page
  titles are not repeated by the first tab, empty and error titles have no trailing period, ledes and hints that only
  repeated a label are gone, and toasts and labels built in code are translated. The app onboarding links each SDK
  on GitHub. Shared Switch, Textarea and Avatar components replace hand-rolled copies.
- **UI host hygiene** ([docs/operations.md](docs/operations.md#security-headers)): `/robots.txt` disallows all and the UI
  sends `X-Robots-Tag: noindex, nofollow`; unknown `/.well-known/` paths, `/metrics`, `/debug`, `/internal` and file-like
  paths without a built file are a 404 instead of the app; `/.well-known/security.txt` is served (RFC 9116).

- **Coolify** ([docs/install/coolify.md](docs/install/coolify.md)), verified on a real Coolify 4.7.10 server:
  - Analytics queries run as the read-only ClickHouse user with row policies; Coolify writes its definition from the
    compose file (`SERVICE_HEX_64_READER`), and adnek refuses to start without the policies.
  - First administrator without a shell: set `ADNEK_ADMIN_EMAIL`, sign in with the generated
    `SERVICE_PASSWORD_64_ADMIN`. Coolify hides tokens in its log viewer, so the logged setup URL is not usable there.
  - The image defaults to the `develop` channel with `pull_policy: always`: **Redeploy** pulls the newest build.
  - Memory limits per container (`ADNEK_MEMORY_LIMIT`, `POSTGRES_MEMORY_LIMIT`, `CLICKHOUSE_MEMORY_LIMIT`).
  - Backup commands find Coolify 4.7's timestamped container names; the guide recommends Git-based deploys and an
    own Docker network (Destination).
  - **Upgrade note:** an existing Coolify resource gets `SERVICE_HEX_64_READER` and `SERVICE_PASSWORD_64_ADMIN` on the
    next save or deploy; ClickHouse restarts once to load the reader user.
- `ADNEK_ADMIN_PASSWORD` without `ADNEK_ADMIN_EMAIL` is ignored instead of stopping the start.
- **Deleting a website, app or group in the web UI moves it to the trash**, like `delete_site` over MCP
  ([docs/ai-agents.md](docs/ai-agents.md#data-collection-over-mcp)): tracking stops at once (events are dropped
  with reason `site_deleted`), and owners and admins restore it within 30 days under Settings › Organization › General.
  The trash there has a new **Delete permanently** (typed name, sign-in at most 10 minutes old, audited as
  `site.deleted`). `DELETE /api/v1/sites/{id}` now also takes a site in the trash, and still deletes a site that is not
  in the trash at once.
- **API**: `all` on websites, apps and groups is always present (`false` for every site but the automatic group), and
  `enabled` of `PUT …/service-accounts/{id}/write-without-confirmation` is required instead of defaulting to `false`
  when omitted.
- **Server properties** (breaking for custom properties whose key starts with `srv_`): only events sent with an ingest
  token may carry them, as embed profiles filter on them; `POST /api/v1/ingest/events` answers `400` for them with a
  publishable key or without a credential, and the other tracking endpoints drop them
  ([docs/tracking/server-side.md](docs/tracking/server-side.md#credentials)). Rename such keys.
- **Agents are Viewer or Analyst**: the API no longer creates or changes an agent service account to the Member role
  (`422`), as the wizard and the docs already said; an agent's websites and apps come from its token's `site_ids`.
  Existing Member agents keep working until their role is changed.
- **Agents use MCP only** (breaking for anyone who used an agent's token on the REST API): tokens of agent service
  accounts are refused on `/api/v1` with `403 agent_mcp_only`; connect the agent to `/mcp` or `/mcp/readonly`. On REST
  their token skipped every MCP control (the organization's MCP policy and ceiling, data classes, the token's
  restrictions). Agent tokens also take only scopes within the MCP ceiling's areas (`422` for e.g. `shares:manage` or
  `ingest:write`). A token used from outside an agent's allowed networks now answers `403 network_not_allowed` instead
  of `401` and no longer counts as an invalid token for rate limiting.
- **"Never expires" for agents is the owner's or admin's choice**: owners and admins may give an agent a token that
  never expires (fresh sign-in, audited, permanent warning on AI access) whatever the organization's
  `allow_non_expiring_tokens`, which keeps governing the other service tokens.
- **Revoke all AI access takes MCP connections and agent tokens only**: OAuth connections to the REST API, personal
  tokens and other service tokens stay; the confirmation says so.
- **`max_range_days` covers what a result shows** ([docs/mcp.md](docs/mcp.md)):
  the period and the comparison period are each held to it, as before, and now also with the days a result shows
  outside them (`get_attribution`'s `lookback_days`, `get_journeys`' `window_days`, `get_retention`'s follow-up
  periods). Baselines no longer count: `get_anomalies` and `get_forecast` work under short limits (`get_forecast`
  leaves out `history_total` then). `verify_install` and the health counts of `get_org_state` and `get_site_state`
  are cut to the limit and say so (a hint, `counts_from`), as are the fixed lookbacks of `get_visitor_profile` (366
  days), `get_exception` and `list_error_groups` (90 days), which say so in `note`.
- **`mcp.tool_called` records the data classes a call read** in `classes` (the tool's own and those of the metrics and
  dimensions its queries used, also the filters, breakdowns, steps and events of `run_funnel`, `get_paths` and
  `get_retention`, and commerce for subscription events) instead of the tool's class in `class`. Requests refused because the organization has
  turned MCP off are now audited (`denied`, `reason` `mcp_off`, once a minute per credential).
- **`get_access` is offered in every toolset** and checks `org:read` when called. A suspended agent's token gets
  `403` `agent_unsupervised` on `/mcp` and the same error from `adnek mcp --stdio` instead of an invalid-token answer.
  `get_org_state` reads the configuration counts of all websites and apps in one query.
- **Agents without a supervisor stop working**: an agent service account with no supervisor, for example one created
  with adnek 0.0.1, is now suspended; assign a supervisor under Settings › Security › AI access to let it work again.
  `allowed_cidrs: []` on creation now means any network (it used to reject every address).
- **GeoIP no longer blocks the start.** New `ADNEK_GEOIP_URL`: the worker downloads the database into
  `ADNEK_GEOIP_PATH` in the background, enriches without geo until it is there, retries a failed download hourly and
  switches to the next month's file on the 2nd or 3rd of the month without a restart (`docs/configuration.md` "GeoIP").
  `adnek geoip download` dates its file the first of its month, so a fallback to last month's file is replaced within
  days.
- **Docker Compose: no more `geoip` job before adnek starts.** The compose files (VPS override, Coolify, Dokploy)
  dropped the one-shot `geoip` service that held up the start when the download failed; they set `ADNEK_GEOIP_URL`
  and keep the database in the `adnek-data` volume (`ADNEK_GEOIP_PATH`, default `/data/dbip-city-lite.mmdb`). The
  monthly `run --rm geoip` cron job is no longer needed. `ADNEK_GEOIP_URL` is now ignored while `ADNEK_GEOIP_PATH`
  is empty (it used to refuse the start), so `ADNEK_GEOIP_PATH=` still turns geo off.
  **Upgrade note (compose):** pull the new compose file and run `docker compose … up -d --remove-orphans` (removes
  the old `geoip` container); remove your geoip cron job. adnek downloads the database once more (about 130 MB) and
  reports have no location for the first minutes. The old volume is no longer used: `docker volume rm adnek_geoip`
  (Coolify and Dokploy: the volume ending in `_geoip`). If you pointed `ADNEK_GEOIP_PATH` at your own file in that
  volume (MaxMind), mount it yourself and set `ADNEK_GEOIP_URL` to an empty value in your override.
- **API: `false` and `0` are no longer left out** of funnels (`strict_order`, `window_seconds`), saved Explorer
  reports (`sort_desc`, `compare`) and invitation site grants (`visitor_data`); requests may still omit them.
- **Deleting a website, app or group needs a browser session with a fresh sign-in** (breaking for API users).
  `DELETE /api/v1/sites/{id}` is now a sensitive operation like deleting the organization: API tokens and OAuth
  clients get `403 session_required` even with `sites:delete`, and a session whose sign-in is older than 10 minutes
  gets `401 reauth_required` (the web UI asks you to confirm it's you). What to do: delete sites in the web UI
  (Settings › Site › General) instead of with a token.
- **App SDKs 0.1.1**: the Flutter setup code (after Add app, `snippet` in the API) and the install lines in
  [docs/tracking/mobile-apps.md](docs/tracking/mobile-apps.md) pin the `v0.1.1` tags. 0.1.1 brings `setDimension`,
  `webViewUrl`, the network type, `trackException` on iOS (`trackError` stays as a deprecated alias), the consent and
  opt-out getters on Android and, with NetInfo, the send when the network returns on React Native.
- **Matomo-compatible endpoint: `cdt` older than 24 hours is dropped.** A request whose `cdt` lies more than 24 hours
  back is now dropped (reason `stale`, still `202`) instead of being stored at the time it arrives. This affects
  replays of web server logs with Matomo's `import_logs.py`, which sends each line's time as `cdt`: only lines of the
  last 24 hours are stored (before, older lines were counted at the import time, on the wrong day). Older logs cannot
  be imported ([compatibility](docs/tracking/compatibility.md)).
- **Terminology (0.1.0):** a site is a website, an app or a group, and the API says so. Site objects (REST
  `GET /api/v1/sites`, `getSite`, MCP `list_sites`) carry `kind` (`website`, `app`, `group`) instead of `profile` and
  `rollup`, `features` instead of `modules` and `ecommerce_enabled`, and for groups `site_ids` instead of
  `rollup_site_ids`. The feature `search` is now `internal_search`. What to do: read `kind` and `features`; scripts
  that send `"search"` in a feature list keep working.
- `POST /api/v1/sites` takes `kind` (default `website`) and `preset` (`blog`, `shop`, `saas`, `landing`; websites
  only), which seeds the features once and is not stored. A group is `{"kind": "group", "name", "site_ids"}`, and
  `PATCH /api/v1/sites/{id}` with `site_ids` changes its members. `profile` is still accepted on create (website =
  `kind: website` with `preset: blog`, app = `kind: app`). `POST /api/v1/auth/setup` takes `preset` for the first website.
- Channels: `website` is now `other_websites` and `own_network` is now `own_websites`, in reports, filters, the
  realtime feed and the visits log. Saved segments, alerts, dashboard share links and saved reports are rewritten
  (PostgreSQL migration 00063); filters that still send the old values are accepted and rewritten. Visits stored before
  the upgrade keep `website` in ClickHouse and are reported as `other_websites`. What to do: update your own scripts
  that filter or group by these values.
- `GET /api/v1/site-network` is now `GET /api/v1/own-website-traffic` (same parameters and response). The MCP tool
  `get_site_network` is now `get_own_website_traffic`. What to do: change the path or tool name.
- The CLI's `adnek sites list` shows a `kind` column.
- Migrations: PostgreSQL `00062_site_kind_features` adds `sites.kind` and `sites.features` (roll-ups become groups,
  the app profile becomes `app`, every other profile `website`) and renames `site_rollups` to `group_sites`.
  PostgreSQL `00063_channel_values` rewrites saved filters. ClickHouse `00012_visits` renames the table `sessions` to
  `visits` (view `visits_mv`). All keep existing data. Pods of the previous release keep working during a rolling
  update: a trigger keeps the old columns `profile`, `rollup` and `modules` in step, `site_rollups` stays as a view and
  `sessions` as a read-only `Merge` table. During the rollout, data retention, GDPR erasure and site deletion fail on
  old pods until those pods are replaced (the jobs retry). The next release drops these leftovers.
- **Site groups are replaced by cross-site visitors and groups** (PostgreSQL migration `00070_cross_site_visitors`,
  keeps existing data): an organization with exactly one site group takes over its mechanisms and confirmation, and
  only its members stay included; an organization with several site groups starts with the setting off and gets the
  audit entry `cross_site.migration_needs_review` per site group (sharing is never widened). Site groups with saved
  cross-site funnels become groups with the same name and members, their funnels ordinary funnels of those groups
  (across visits, the window in seconds, path prefixes as `path_starts_with`). Organizations with two or more websites
  and apps get their automatic group. Shared cookieless ids and user-id pseudonyms are now keyed by the
  organization, so ids of included sites start a new series at the upgrade (stored data keeps its ids); the GDPR
  user-id search tries the site, organization and every former site-group pseudonym. During the rolling update the old tables stay read-only, so creating or
  changing site groups on old pods fails; the next release drops them. What to do: owners of organizations with
  several site groups review Settings › Organization › Privacy.

- More user agents are dropped as bots: HTTP libraries such as `Go-http-client`, `okhttp`, `axios`, `node-fetch`
  and `Apache-HttpClient`, AI agents, monitors and many crawlers that the old rules missed. Server-side senders must
  forward the visitor's user agent.
- The README and contributor docs state the tracker size as about 3.1 KB gzip (budget 3.125 KB), not "under 3 KB".

- The image tag `latest` follows the `main` branch; releases no longer move it (before 1.0 they never did). Pin a
  version for production.
- **Breaking:** `ADNEK_POSTGRES_URL` and `ADNEK_CLICKHOUSE_URL` have no built-in default any more
  (`adnek:adnek@localhost`); adnek refuses to start when a role that needs them runs without them. The compose files
  and the Helm chart already set both; set them wherever you run the bare binary. `make dev-api`, `make migrate` and
  `make bootstrap` fall back to the `make deps-up` databases.
- **Breaking:** `ADNEK_METRICS_ADDR` defaults to `127.0.0.1:9090` instead of `:9090`. The compose files (Caddy's
  on-demand TLS check) and the Helm chart set `:9090`; set it yourself where Prometheus or another container reads
  `/metrics` or `/internal/tls-allowed` from outside the process.
- **Helm:** the NetworkPolicy is on by default, and an empty `networkPolicy.metricsFrom` now admits nobody to the
  metrics port (it admitted everybody). With `serviceMonitor.enabled`, set `metricsFrom` to Prometheus' namespace (the
  chart refuses to render otherwise), or set `networkPolicy.enabled=false`.
- `ADNEK_QUERY_CONCURRENCY_TOTAL` (default `32`) caps the analytics queries of one process across all organizations,
  on top of `ADNEK_QUERY_CONCURRENCY_PER_ORG`. Realtime snapshots now run under the same memory caps as every other
  report query.
- Rolling builds (`latest`, `develop`): the charts pin the image by digest (`image.digest`), and every build also
  gets an immutable chart version `0.0.0-<channel>.<run>.g<commit>` for GitOps pinning. Builds stay at least 30 days
  (and the 20 newest older ones) instead of only the 5 newest, and an image a remaining per-build chart pins is never
  deleted. [Rolling builds](deploy/README.md#rolling-builds-latest-and-develop) has the cosign verify command.
- `ADNEK_SESSION_MAX_BYTES` defaults to 25 % of the container memory limit (256 MiB when none is found, as before);
  an explicit value still wins. `0` now means this default instead of an unbounded store.
- Without `ADNEK_SECRET_KEY`, adnek logs one warning at start listing every feature that is off (user ids, single
  sign-on, notification channels, TOTP, passkeys, stable visit links and audit id hashes) instead of several scattered
  messages.
- **Tracker, breaking:** call `adnek('consent', true)` on every page load while consent stands (consent tools report
  the stored choice on each load). The tracker reads the stored consent id only after this call; a page that does
  not call it counts cookieless, and `data-require-consent` pages wait for it.
- **Tracker:** opt-outs stored by earlier versions in `localStorage` (`adnek_ignore`) are no longer read; visitors
  who opted out before must opt out again (the new opt-out is a cookie of the tracking host).
- The SPA pageview waits one task after `pushState` / `replaceState` / `popstate`, so the router's new
  `document.title` is sent and a redirect in the same task makes one pageview.
- The tracker's fetch fallback sends credentials like `sendBeacon` (the opt-out cookie must reach the collector).
  The shipped Caddy configuration removes every other cookie on tracking hosts.
- The `adnek.js` size budget is 3.125 KB gzip (was 2.75 KB) for the device-access rules, the tracking-host opt-out,
  the cookie domain and the URL controls; the script is about 3.1 KB gzip.
- UI copy no longer says that no consent banner is needed: "Cookieless by default. Check with your data protection
  officer whether your setup needs consent."
- No self-referrals: a referrer on the website's registrable domain (sibling subdomains such as `www`, `app`,
  `timer`), its tracking host or its allowed hosts makes a new visit direct, with no referrer stored. Referrers of
  another website of the organization keep the `own_network` channel. Applies to new visits.
- One snippet source: `GET /api/v1/sites/{id}` returns `snippet`, built in Go with the consent mode
  (`data-require-consent`/`data-cookieless`), modules, `data-domains`, `data-cookie-domain` and `data-cross-domain`.
  Tracking & snippets, the first-run card, ⌘K, the setup wizard, `createSite`, the tracking-host check and
  `adnek bootstrap` all show this one snippet (before, three of them dropped the consent attributes).
- The consent calls in Tracking & snippets say to pass `adnek('consent', true)` on every page load while consent
  stands.
- The tracker loads its extension from next to its own URL, `<name>-ext.js` for `<name>.js` (was always
  `adnek-ext.js`). Proxies that serve the script under another name and use Web Vitals, content tracking or
  cross-domain linking proxy `<name>-ext.js` → `/adnek-ext.js`. The `adnek.js` size budget is 3.25 KB gzip (was
  3.125 KB) for scroll depth and the npm package's options; the script is about 3.2 KB gzip.
- Copy the snippet again on websites with a tracking domain to switch to the neutral paths; the old one keeps working.

- `revenue` (and with it `average_order_value`, `revenue_per_visit` and the Sales figures) is net of refunds. Roll out
  the workers before the collectors: a worker of the previous release writes an order in another currency
  unconverted and a refund as a visit.
- Breakdowns by `page`, `url`, `title` or `page_status` list only rows with a pageview in the range. Events,
  engagement pings or errors on a page or title no pageview had showed as rows with 0 pageviews (e.g. Pages › Titles).
  Under a filter on rows without pageviews (exceptions, custom events) the rows stay as before.
- App crash stacks keep the values of Dart's `isolate_dso_base:`, `vm_dso_base:`, `isolate_instructions:` and
  `vm_instructions:` header lines when they are all digits (were replaced by `<num>`).
- Web UI: the summary of Settings › Privacy and the tracking domain example are German in the German UI; on phones
  the settings head keeps the page name and its tabs scroll sideways, and the date picker fits above the tab bar;
  "Ctrl S"/"⌘S" hints no longer show on touch screens; a KPI tile's "–" change is no extra tab stop.

### Removed

- `mcp_write_enabled` on `GET`/`PUT /api/v1/orgs/{org_id}/policies` and the **Allow MCP write tools** switch,
  replaced by the MCP scope ceiling (see Security). What to do: send `mcp_scope_ceiling` instead
  (`["stats:read", "config:write"]` for the old `true`); a `PUT` that still sends `mcp_write_enabled` is rejected.
- `POST /api/v1/rollups` and `PATCH /api/v1/rollups/{id}`. What to do: create a group with
  `POST /api/v1/sites {"kind": "group", …}` and change it with `PATCH /api/v1/sites/{id}`.
- The organization's default site type (`default_site_profile` on organizations, in `updateOrg` and in
  `GET /api/v1/me`) and the site's site type (`profile` on `PATCH /api/v1/sites/{id}`). What to do: drop the
  fields. The kind is fixed at creation, and a website's preset only seeds its features.
- `ecommerce_enabled` and `modules` on sites. What to do: use `features` (e.g. add or remove `ecommerce`).
- `/api/v1/site-groups` and everything under it (journeys, cross-site funnels) and the MCP tools `list_site_groups`,
  `get_group_journeys`, `list_group_funnels` and `run_group_funnel`. What to do: use `cross_site_visitors` on the
  organization and `cross_site` on websites and apps, `GET /api/v1/journeys?site_id=<group>` (MCP `get_journeys`), and
  the funnels of a group (`/api/v1/sites/{group}/funnels`, MCP `list_funnels` and `run_funnel`).

### Security

- **MCP: data collection and outbound classes tightened** ([docs/ai-agents.md](docs/ai-agents.md#data-collection-over-mcp)).
  `update_site` now needs a person's approval (T2) for a new domain or app id, which decides which events are
  accepted, and for a currency without an ECB rate, which rejects amounts sent in other currencies; other site settings
  stay T1. A `goal` event webhook counts as visitor data (each `goal.reached` carries one visit's channel, referrer,
  UTM parameters, country, device and page) and as commerce data when a goal it covers has a value, when it is saved,
  approved and test-sent. The annotation author in `list_annotations` and `explain_change` is marked as untrusted text
  and an email address in it is masked, as in `list_members`.
- **ID-JAGs are single use**: `/oauth/token` remembers each identity assertion grant's issuer and `jti` until it expires
  (shared through Valkey across replicas) and refuses a second exchange with `invalid_grant`, audited as
  `oauth.id_jag_refused` with reason `replay`.
- **Embed tokens refuse `visitor_type` and `visit_number`** on `/mcp/embed`: both count a visitor's earlier visits for
  every subject, so they could tell whether the visitor came for another customer.
- **ClickHouse row policies** ([docs/configuration.md](docs/configuration.md#row-policies)): the read user of
  `ADNEK_CLICKHOUSE_READ_URL` now sees only the organization, the authorized websites and apps and the embed subject
  each query names in custom settings (`SQL_adnek_*`), a second line of defense behind adnek's own filters; a query
  that names no organization reads nothing, and adnek refuses to send one. `deploy/compose/clickhouse-reader.xml`
  defines the policies (SQL for other setups in the docs); the user of `ADNEK_CLICKHOUSE_URL` keeps no policies, so
  inserts, migrations, rollups, deletions and exports are unaffected. At start the api and mcp roles check the policies
  (ClickHouse migration 00034, table `row_policy_probe`), then every table with an `org_id` (one row at most each, so a
  policy missing on one table or a permissive extra one is found), and warn when they are not in place, naming the
  tables; `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true` (set by the production compose file) makes that a failed start.
  The policies need ClickHouse 24.10 or later.
- **Embed tokens: visits shared by two subjects** ([docs/mcp-embed.md](docs/mcp-embed.md)).
  A visit whose actions carried two values of a profile's filter property (two customers behind one address and
  browser, or backend events without `ip` and `ua`, which all got the backend's own address as visitor) showed one
  subject the other's actions (`visit_props.srv_…`) and visit details such as country, channel and entry page (both
  dimensions), in reports and breakdowns by the property. An embed token's queries now leave such a visit out entirely
  (found by its id at the organization's level, also under the ClickHouse row policies, which hide the other subject's
  events) and read only actions without the property or with the subject's value; analyses other than `Engine.Run`
  refuse a row filter. The collector gives an ingest-token event with `srv_` properties but without both `ip` and `ua` a visitor of
  its own, derived from its `srv_` values and the day, so backend events of different subjects never share a visit.
- **Older agent tokens propose.** Agent tokens created before MCP restrictions existed stored no `write_mode` and acted
  as `direct`: their T1 changes asked for a confirmation, which an autonomous agent can give itself. They now propose
  like every agent token without a write mode (T1 becomes a T2 approval): adnek applies the default when it reads the
  token, and Postgres 00115 stores it. A `write_mode` set explicitly, also `direct`, is kept. *Skip confirmations…* on
  Settings › Security › AI access says that it only affects tokens on *Make changes* (`direct`)
  ([docs/ai-agents.md](docs/ai-agents.md#how-changes-are-released)).
- **Row-level security roles on managed Postgres (CloudNativePG).** With `CREATEROLE` on PostgreSQL 16+ the first
  migration failed (`must be able to SET ROLE "adnek_system"`, migration 00044): such roles are granted to their
  creator without SET. Every `adnek migrate` now sets the roles up idempotently before and after the migrations:
  creates them when it may, adds SET, grants table rights and hands the pre-org functions to `adnek_system`, also for
  roles created by an operator after the first install (CloudNativePG `managed.roles`,
  `docs/install/kubernetes-helm.md`). The app switches to `adnek_app` only when it may SET it; the startup warning
  also reports functions not owned by `adnek_system`.
- **OAuth connections last at most 30 days** (was 90; MCP concept decision 8): the consent screen offers 1 or 30
  days, and every refresh chain ends 30 days after the consent. Connected apps sign in again monthly. A consent given
  for `/mcp/readonly` is stored read-only (`write_mode` `read`), so its token cannot write through `/mcp` either.
- **Fresh sign-in for more credential changes**: changing a connected app's restrictions and any change of an agent
  service account (name, role, visitor data, enabling it; disabling it excepted) need a fresh sign-in; the restrictions
  change is now audited in the connection's organization.
- **The MCP scope ceiling takes its areas only**: `mcp_scope_ceiling` accepts `stats:read`, `visits:read`,
  `config:write`, `sites:create`, `sites:manage`, `alerts:write`, `members:read` and `audit:read`; anything else answers
  `422`, and migration 00114 removes other permissions from stored ceilings.
- **Complete audit of credentials and agent suspensions**: `token.created` holds the token's expiry, sites and MCP
  restrictions; agents suspended or resumed by a member change (also an SSO group mapping, and in every organization a
  disabled member supervises agents in) are audited once each, in the agent's organization, and resuming is audited as
  `service_account.resumed`.
- **MCP data classes no longer leak through other tools.** With commerce data denied (organization policy *Keep from
  AI clients* or a connection's `deny_classes`), `get_attribution` refused nothing and returned revenue for
  `conversion` `orders` and goal values, and the visit tools (`list_visits`, `get_visit`, `get_visitor_profile`,
  `list_recordings`) showed orders, order and goal revenue and ecommerce actions; now `orders` is refused, goal
  conversions come without revenue and the visit tools leave them out. With error texts denied, an exception's message,
  route, release and environment were still readable as `props.message`, `props.route`, `props.release`, `props.env`
  (and `visit_props.*`) and as exceptions in `get_visit`; these properties, `exception_release` and `exception_env` are
  now class `error_text`, `list_event_props` leaves them out and `get_visit` drops exceptions. Filters of `list_visits`,
  `list_recordings` and `list_error_groups` are held to the denied classes, and `event_name` filters that select
  subscription events are refused without commerce (breakdowns leave them out), as are `run_funnel` funnels with a step
  on one (the error names the step)
  ([docs/mcp.md](docs/mcp.md)).
- **Every tool result's visitor text is cleaned**: control, bidi and zero-width characters are removed and long values
  cut centrally for every field a tool marks untrusted; `get_attribution` returned its credited values uncleaned.
  `verify_install` reports app and SDK versions only in plain form (a number with at most a pre-release label),
  others as `other`.
- **MCP call limits are exact under concurrency**: parallel calls could pass a `per_min`, `per_day` or
  `writes_per_hour` budget together, and lowering a limit reset its count; a call refused by one budget no longer uses
  up another.
- **The organization's MCP policy now binds every credential, not only OAuth connections.** Personal and service
  tokens on `/mcp` and `adnek mcp --stdio` (now audited with the credential type `stdio`) are refused while
  **Allow MCP connections** (`mcp_enabled`) is off (`403` on `/mcp`; stdio does not start), and every MCP tool call
  needs its permission in the new MCP scope ceiling (`mcp_scope_ceiling`, Settings › Security › Security policies ›
  AI and MCP: Reports, Visitor data, Configuration, Set up websites, Alerts & webhooks, Organization state). Before,
  a token with `visits:read` got visitor-level data over MCP whatever the organization had decided, and the
  documented visitor-data switch for OAuth did not exist. The ceiling defaults to `[stats:read]`; PostgreSQL migration
  00103 gives organizations that had MCP write tools on `[stats:read, config:write]`, so their writes keep working.
  Changing `mcp_enabled` or the ceiling needs an owner (`security:manage`) with a fresh sign-in.
  **Upgrade note (breaking):** personal or service tokens and stdio setups that read visitor-level data over MCP
  (`list_visits`, `get_visit`, `get_visitor_profile`, `list_recordings`, visitor-level dimensions in `query`) now
  get a policy error. What to do: an owner ticks **Visitor data** under AI and MCP (API: add `visits:read` to
  `mcp_scope_ceiling`). The REST API is not affected
  ([API and MCP](docs/mcp.md)).
- **MCP `list_custom_dimensions` had no permission**: it was listed to every caller and an OAuth token without
  `stats:read` got no `insufficient_scope` step-up. It now needs `stats:read` like the other read tools; a test keeps
  every tool's permission complete.
- **MCP visitor-data tools were hidden from organization roles**: `list_visits`, `get_visit`, `get_visitor_profile`
  and `list_recordings` were left out of `tools/list` for tokens whose `visits:read` comes from an organization role,
  although calling them worked. A tool is now listed when the caller holds its permission on at least one website or
  app of the organization (`visits:read` needs one with the visitor log on).
- **MCP results of `get_attribution` and `list_event_props`** now mark their visitor-sent values (attributed channel,
  source or campaign values; custom property keys) as untrusted data like the other tools; a test checks every string
  field of every tool's result.
- PostgreSQL row-level security now fails closed: every request runs scoped to the one organization it is
  authorized on, and a query without that scope sees no tenant rows (it saw every row before). Lookups that run before
  the organization is known (credentials, invitation and share links, a site's organization, SSO sign-in) go
  through narrow database functions; background jobs and admin commands work across organizations. It also covers
  connected OAuth apps and their authorization codes, the queue of deleted sites and per-organization session
  activity. This closes the 0.0.1
  limitation for browser sessions on site routes. adnek logs a warning at startup when row-level security is
  not fully enforced, e.g. a superuser without the `adnek_app` role
  ([Operations › Security checklist](docs/operations.md#security-checklist)).
- Sign-in and abuse limits (failed passwords, second factor, reset and verification mails, invalid bearer tokens,
  invitations, OAuth client registration, client metadata fetches, public dashboards, organization creation) and the
  collector rate limit are shared across replicas in Valkey when `ADNEK_VALKEY_URL` is set, so N api pods no longer
  allow N times the attempts. If Valkey is unreachable they fall back to per-process counts and log a warning
  ([Configuration › Abuse limits](docs/configuration.md#abuse-limits)).
- Failed passwords lock an account only for the client address they came from (5 per account and address in
  15 minutes; 30 per address still apply), so nobody can keep an owner out of their account, or out of step-up, by
  sending wrong passwords from elsewhere.
- The account owner is emailed after 10 failed passwords in an hour, and when the second factor locks a sign-in out
  after a correct password.
- A GDPR search by user id also finds data hashed under a site group that has since been emptied or deleted.
- Inviting someone as owner, or resending an owner invitation, now needs a browser session with a fresh
  confirmation, like promoting a member to owner. API tokens with `members:manage` get `403 session_required`, so a
  leaked token can no longer plant an owner that outlives its revocation.
- The MCP tools `query` and `run_funnel` now write a `visits.read` audit entry when they group or filter by a
  visitor-level dimension, as the REST API already did.
- Creating a personal or service token with `"site_ids": []` is now `422`; before, the empty list was stored as
  "all sites".
- An IdP account already linked to an adnek user signs in only while that user's email domain is still verified by
  the organization; links no longer outlive a removed domain or a switch to another IdP.
- Public dashboards (share links) can no longer starve an organization's query limit: all links of an organization
  share one query slot of their own, concurrent requests for one link build it once, and an answer with busy widgets
  is reused for 10 seconds instead of being rebuilt by every request.
- Analytics queries can run as a read-only ClickHouse user (`ADNEK_CLICKHOUSE_READ_URL`) whose settings profile caps
  execution time, memory, result rows and concurrent queries. Docker Compose creates and uses it by default
  (`deploy/compose/clickhouse-reader.xml`, optional `ADNEK_DB_READER_PASSWORD`; run `docker compose up -d` to pick it
  up); for Helm set `secrets.clickhouseReadURL` after creating the user
  ([Configuration › Read-only ClickHouse user](docs/configuration.md#read-only-clickhouse-user)).
- `/metrics` and `/internal/tls-allowed` listen on loopback unless configured otherwise (see Changed).
- Orders are deduplicated per site, order id **and visitor**: anybody could send upcoming order ids first and so
  suppress the real orders (and their `order.created` webhooks). A reloaded thank-you page still counts once; the
  same id from another visitor is kept as another order (its items share the item rows of that order id).
- Event webhooks: one webhook gets at most `ADNEK_WEBHOOK_MAX_PER_HOUR` deliveries (default 500) in any hour; further
  events are dropped, counted (`adnek_notify_event_deliveries_dropped_total`) and shown as one failed row per hour in
  the delivery log. The notifications job reads the outbox round robin across organizations and sends up to 2 posts
  per organization at once, so one flooded or slow endpoint no longer stalls everyone else. Teams cards escape
  Markdown in visitor-supplied values. The docs now say that goal and order payloads come from browsers and must
  not be used to fulfil orders ([Event webhooks](docs/alerts-and-webhooks.md#event-webhooks-goals-orders-refunds-and-errors)).
- Redirects after sign-in (`/login?redirect=`, SSO `return_to`) refuse control characters, backslashes and encoded
  slashes, so `/%09/evil.example` can no longer send users to another site.
- Outbound requests through the SSRF guard (webhooks, client metadata, SSO discovery, JWKS and SAML metadata) read at
  most 1 MiB of a response; SSO error messages no longer repeat what the identity provider answered.
  `ADNEK_SSO_PRIVATE_ISSUERS=true` opens private networks only: loopback, link-local and cloud metadata addresses
  stay blocked (an IdP on `localhost` needs a non-loopback address now).
- URL parameters whose name looks like a credential (containing `token`, `secret`, `password`, `passwd`, `jwt`,
  `signature`, `auth`, `session`, `sessid` or ending in `_key`) are stripped as well, and content tracking targets
  and pieces are stripped like page URLs.
- The tracker sends the user id (`setUserId`) only with consent; with `data-cookieless` or before consent it stays in
  the browser.

### Privacy

- Without consent the tracker reads and stores nothing on the device: no `localStorage`, no cookie, no screen size,
  no `navigator.language`, no client hints (default mode before `adnek('consent', true)`, and always with
  `data-cookieless`). The collector takes the language of such events from the `Accept-Language` header; the screen
  dimension stays empty for cookieless visits. High-entropy client hints need `data-hints="true"` and consent.
- In require-consent mode engaged-time reports are not held while waiting for consent, so they no longer fill the
  30-event queue and push out real events.
- Docs: `sendBeacon` sends the tracking host's cookies (the docs said it sends none); props may carry a pseudonymous
  customer key on consented events, never e-mail addresses or names.

### Fixed

- **Visits of "0 s · 0 actions"** ([docs/tracking/README.md](docs/tracking/README.md#visits-log-and-visitor-profiles)):
  passive events no longer start a visit. A time-on-page report, product view, content impression, form or media
  event sent after the visit ended (a tab left open past the timeout) opened a visit of its own, which inflated
  visits and the bounce rate. Now they join the open visit only; without one, time-on-page reports are dropped and the
  others count in their reports without a visit (ClickHouse migration 00035). Run `adnek repair-sessions` over closed
  days to remove the visits an earlier release opened this way.
- **Helm:** with `networkPolicy.egress.enabled`, api and mcp pods may now reach NATS; they connect to it for MCP
  resource subscriptions and failed to start without the rule. The `networkPolicy.egress.extra` workaround can go.
- **Dokploy and k3s:** analytics queries run as the read-only ClickHouse user `adnek_reader` with row policies, like
  Docker Compose and Coolify ([docs/configuration.md](docs/configuration.md#read-only-clickhouse-user)). Dokploy
  carries it inline under `configs:` (Docker Compose 2.23.1 or later; optional `ADNEK_DB_READER_PASSWORD`) and passes
  `ADNEK_ADMIN_EMAIL`, `ADNEK_ADMIN_PASSWORD` and `ADNEK_ADMIN_ORG`. On k3s the Secret `adnek-db` gets
  `clickhouse-reader-password` and the ConfigMap `clickhouse-reader` holds the user; existing installs keep starting
  without them ([docs/install/k3s.md](docs/install/k3s.md#4-secrets)).
- `adnek --help` lists `adnek mcp --stdio` on its own line instead of inside the `serve` line.
- The `422` for an invalid `mcp_scope_ceiling` lists all allowed permissions, including `sites:delete` and
  `members:invite`.
- A worker shut down while it was creating its queue consumer no longer exits with `create consumer …: context
  canceled`.
- **MCP parity across /mcp, /mcp/readonly, /mcp/embed and stdio** ([docs/mcp.md](docs/mcp.md)):
  export tasks work over `adnek mcp --stdio` (`tasks/get` and `tasks/cancel` were refused as unauthenticated); what belongs to a
  token (approvals, the limit of open approvals, `confirm_token`, `client_ref`, query cursors, export handles) is the same
  over stdio and HTTP; one server process shares its subscriptions limit and, without `ADNEK_SECRET_KEY`, its signing key
  across `/mcp` and `/mcp/readonly`, so a cursor or export handle of one works on the other; a tool that `tools/list` does
  not show is refused when called on every endpoint (`/mcp/embed` now also leaves out tools the minting token's role or
  the MCP policy rule out); `resources/list` names the `skill://` files. The audit now records `tasks/get` and
  `tasks/cancel` (target type `mcp_task`), refusals of a suspended agent's token (`reason` `agent_unsupervised`, once a
  minute per credential like `mcp_off`, also over stdio) and subscription streams ended by their periodic check
  (`details.ended`); the health checks of a stream run within the per-query limits.
- **MCP cost limits cover every read** ([docs/mcp.md](docs/mcp.md)):
  resource reads (`adnek://…`) now run within `ADNEK_MCP_MAX_BYTES_PER_QUERY` and `ADNEK_MCP_QUERY_TIMEOUT` and count
  against `read_bytes_per_day` like tool calls; embed tokens draw from their minting service token's
  `read_bytes_per_day` (all its chat sessions together); a single-row query stopped at a per-query bound now says what
  to narrow instead of returning ClickHouse's error. `export_report` keeps at most 4 files per connection and 16 per
  organization in a server process, and a full cache only replaces the caller's own finished files, so one connection
  can no longer push out another tenant's file (which then had to be made, and paid for, again). The docs now say that
  the read budget can be exceeded by what the calls already running when it runs out read.
- **Identity assertion grants (ID-JAG) and single sign-on**
  ([docs/ai-agents.md](docs/ai-agents.md#enterprise-managed-authorization-id-jag)): an exchange now counts as an SSO
  sign-in of the member, so organizations that require SSO no longer cut off ID-JAG connections after 7 days while the
  identity provider keeps issuing assertions. The ID-JAG's `amr` / `acr` count as two-step verification under the
  connection's two-step setting, as for a browser sign-in (*require* refuses an ID-JAG without them; Postgres migration
  00123). Refusals after the ID-JAG is verified are audited as `oauth.id_jag_refused` (they were recorded as
  `oauth.id_jag_exchanged` with outcome denied), with the reason, and failed client authentication on this grant is
  audited too (rate-limited, never the assertion).
- **The real reason on the consent screen and in ID-JAG refusals**: an organization that requires two-step verification
  or single sign-on is shown as such (`mfa_required`, `sso_required`) instead of "your role can't connect apps".
- **MCP diffs show embedded fields**: the approval page and `dry_run` now list an alert's rule (metric, condition,
  threshold) and a funnel's steps; they were left out of the diff before.
- **Scheduled-report approvals** check `alerts:write` on every site of the report, as the endpoint does, instead of
  on the organization: a member who manages some sites can approve their own reports.
- **`get_catalog` over MCP** checks `stats:read` itself: a token without it (an ingest-only token, say) could call it
  although `tools/list` did not offer it.
- **MCP approvals run what is true when they are approved**
  ([docs/ai-agents.md](docs/ai-agents.md#how-changes-are-released)). Approving plans every
  change again, as the approver and the requesting connection: a change that would now change something other than
  the diff shown, because its object was changed or removed since (an excluded query parameter added, a goal or a site
  search list edited), runs nothing and closes the approval with the new status `stale` (`409 stale`; audited as
  `approval.stale`), so an approved `update_site` can no longer remove an excluded query parameter someone added in the
  meantime; `update_site` also always sends the current list plus the added parameters. A connection whose
  restrictions now rule the change out (`write_mode` `read`, toolsets, data classes) is refused (`403`), a suspended
  agent answers `409 agent_unsupervised`. The changes run to the end even if the browser goes away, and the result (and
  `get_approval`'s new `items`, which replace `results`) lists each change as done, failed or not run; a change of two
  requests that fails part-way says what ran (`partly done`). The approval page's heading names only the kind and
  number of changes, never a name the client chose.
- **MCP changes are checked before they are shown**: every planned request is validated against its endpoint's schema
  at planning time, so `dry_run`, confirmations, approvals and proposals refuse a malformed change at once.
- **MCP write details**: changing a shared segment without `visibility` keeps it shared (it made it private) and the
  segment must be on the site named; `writes_per_hour` counts changes that run or wait for an approval, a plan or
  proposal by its changes (dry runs and confirmation round trips no longer count); `get_access` reports the tiers your
  calls run at (`write_mode` `propose`: T2, write without confirmation: T0); `apply_config_plan` is offered to anyone
  who may make one of its changes (a tracking-only plan with `sites:manage` works), an OAuth step-up asks for the
  scopes of the plan's changes, and a plan that stops part-way is audited as a failure.
- **AI access › Edit restrictions on an agent no longer overwrites settings unseen.** It started from the first token's
  restrictions and saved them to every token one after another, so differing settings were lost and a failure midway
  left a mix. Tokens with the same restrictions are still edited together, a partial failure names the tokens not
  saved and *Try again* saves only those; tokens with different restrictions are edited one at a time. The *MCP
  restricted* mark now shows when any of the agent's tokens is restricted.
- **Concurrent `adnek migrate` runs no longer fail with "tuple concurrently updated".** Two callers on one database
  (pods starting at once) could run the row-level security role setup next to the other's migrations; its grants on
  every table and a migration's `ALTER TABLE` then collided. One advisory lock now covers the role setup and the
  migrations. Databases of several installs on one Postgres server share the roles; creating them at the same time is
  retried.
- **Heatmaps, forms, media and recordings can be switched on again.** Postgres migration 00101 (error tracking)
  rebuilt the site feature checks without them, so saving a site with one of them failed. Migration 00110 restores
  the full list; a test now fails whenever the database checks and the features in the code disagree.
- **One current page for every request of the tracker.** After a virtual pageview (`adnek('pageview', {url,
  title})`) or an automatic SPA pageview, events, engaged time, errors, form and media events, heatmap batches and
  recording uploads carry that pageview's URL and title until the next one. They used to take `location.href` and
  `document.title` at the moment they were sent, so a masked URL or title showed up unmasked (or as a generic tab
  title) on every request but the pageview, and heatmap batches were filed under the real URL. `adnek.js` grows by
  up to 16 B (budget 3648 B, was 3632 B); `adnek-hm.js` and `adnek-rec.js` read the page through the new command
  `adnek('getPage', fn)` ([docs/tracking/README.md](docs/tracking/README.md#manual-pageviews)).
- **A refused site change is a 422 with the reason, not a 500.** When the database refuses a value the code accepts
  (a check constraint, as with the features above), `PATCH /api/v1/sites/{id}` and `POST /api/v1/sites` answer `422`
  naming the check and asking whether all migrations are applied, instead of `500 site operation failed`.
- **422 answers carry the reason in `detail`.** Schema validation answered `detail: "validation failed"` with the
  reasons only in `errors[]`, so the web UI (which shows `detail`) said nothing useful. The reasons now follow in
  `detail` (`validation failed: body: expected required property metrics to be present`); `errors[]` is unchanged.
- **Recordings on cookieless websites say why nothing is recorded.** The Recordings switch could be turned on for a
  website in consent mode *Cookieless only*, which then silently recorded nothing: recordings need consent, and that
  mode ignores it. Settings › Features and the empty Recordings page now say so and point to the consent mode
  ([docs/tracking/recordings.md](docs/tracking/recordings.md#when-nothing-is-recorded)).
- **`data-release` and `data-env` are read from the tracker's own tag.** `adnek-errors.js` (and `adnek-ext.js`,
  `adnek-hm.js`, `adnek-rec.js`) took the attributes from the first `script[data-site]` of the page, so a release set
  on the adnek tag was lost whenever another script with `data-site` (another vendor's snippet, a loader) came first.
  They now find the tag they were loaded for by its `src`; the first `script[data-site]` remains the fallback. Budgets:
  `adnek-errors.js` 1088 B, `adnek-ext.js` 3712 B, `adnek-hm.js` 2240 B (+64 B each).

### Upgrade notes (migrations)

For installations that follow `develop` (rolling builds); the migrations run on start or in the migration hook as
usual, nothing to do by hand.

- **Postgres 00125** (`url_rules`): adds `sites.url_rules` (jsonb, default `[]`, at most 20 entries); no data is
  touched. Pods of the previous version ignore it and store URLs unrewritten until they are replaced. The down
  migration drops the column.
- **Postgres 00123** (`oauth_grant_aal_from_idp`): adds `oauth_grants.aal_from_idp` (default false); no data is
  touched. Pods of the previous version ignore it (an ID-JAG token then counts as two-step verified only when the member
  has a second factor in adnek). The down migration drops the column.
- **Postgres 00121** (`embed_key_rotation_last_used`): adds the table `secret_keys` (when a server first ran with each
  secret key, by a keyed fingerprint: the rotation time of embed tokens) and the nullable column
  `embed_profiles.last_used_at`; no data is touched.
- **Postgres 00120** (`ingest_service_account`): adds `service_accounts.ingest_tokens` with a unique index (one marked
  account per organization), marks the oldest *Server-side tracking* account that an approved `request_ingest_token`
  created in each organization, and gives it Site admin on the websites and apps of its unrevoked tokens. Its role
  stays Admin: lower it to Member under Settings › Organization › Service accounts if it holds only ingest tokens, they
  keep working. The down migration drops the column and the index (the site grants stay).
- **Postgres 00119** (`agent_oauth_clients`): adds the nullable columns `api_tokens.oauth_client_id` (unique) and
  `api_tokens.client_jwks`, `sso_connections.id_jag_enabled` (default off) and two pre-org lookups
  (`adnek_token_client_org`, `adnek_id_jag_connections`); no data is touched. Pods of the previous version ignore the
  columns, offer no `client_credentials` or jwt-bearer grant and keep refusing a client ID as a bearer token. The down
  migration drops the columns and functions (agents' OAuth clients become unusable tokens; revoke them first).
- **Postgres 00118** (`site_trash_channel_verified`): adds the nullable columns `sites.deleted_at` (the trash) and
  `notification_channels.verified_at`, and makes the pre-org lookup `adnek_sites_by_ids` skip trashed sites; no data is
  touched. Existing channels start unverified: send a test from Settings › Organization › Notification channels to let
  AI clients (MCP) use one; people's alerts, reports and webhooks are not affected. While pods of the previous version
  still run, they list a site trashed on a new pod until they are replaced. The down migration deletes the sites that
  are in the trash (their events follow through the deletion queue) and drops both columns.
- **ClickHouse 00034** (`row_policy_probe`): adds the one-row table `row_policy_probe` that tells adnek whether the
  read user's row policies are in place. The down migration drops it.
- **Read user with row policies.** Update adnek before the ClickHouse user file: a release before this one sends no
  tenant settings, so under the new policies its reports would show no data. Docker Compose: after the update,
  `dc restart clickhouse` (a running container keeps the old `clickhouse-reader.xml`) and `dc up -d --wait`; the
  production compose file now sets `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true`, so adnek does not start until ClickHouse
  has the policies. `deploy/k8s/hardened/clickhouse.yaml`: replace the ConfigMap `clickhouse-reader` from the new
  `deploy/compose/clickhouse-reader.xml`, apply the manifest (its `config.d` now sets `custom_settings_prefixes` `SQL_`
  explicitly), restart the StatefulSet's pod, then set `ADNEK_CLICKHOUSE_REQUIRE_ROW_POLICIES=true` for adnek. Read
  users created with SQL: run the `CREATE ROW POLICY` statements of
  [docs/configuration.md](docs/configuration.md#row-policies) and restart the api and mcp pods. Tools that read
  ClickHouse directly as that user must now name the organization (`SETTINGS SQL_adnek_org = '<id>'`).
- **Postgres 00117** (`approval_stale`): only replaces the `pending_approvals_status_check` constraint to allow the
  status `stale`. The down migration marks stale approvals denied.
- **Postgres 00116** (`embed_profiles`): adds the table `embed_profiles` (with row-level security), no data is touched.
  The down migration drops it.
- **Postgres 00115** (`agent_tokens_propose`): sets `write_mode` `propose` in `api_tokens.restrictions` of agent
  service accounts' tokens that have no write mode (see Security). The down migration does nothing.
- **Postgres 00114** (`mcp_ceiling_areas`): removes permissions outside the MCP ceiling's areas from
  `org_policies.mcp_scope_ceiling` (only possible through the API before), which can only narrow what runs over MCP. The
  down migration does nothing.
- **Postgres 00110** (`site_features_check`): only replaces the `sites_features_check` and `sites_modules_check`
  constraints, no data is touched and it takes a moment. Afterwards Heatmaps, Forms, Media and Recordings can be
  switched on under *Settings › Features* (or `PATCH /api/v1/sites/{id}` with `features`). Sites that had none of them
  are unchanged; nothing was lost, the features had simply been refused. Rolling back below 00110 switches the four
  features off on every site (a down migration that restores the faulty 00101 list).

### Upgrade notes (chart)

Check these before the next `helm upgrade`; the first four can stop a render that worked before.

- **`secrets.secretKey` is required** when the chart creates the Secret (no `existingSecret`). Without
  `ADNEK_SECRET_KEY` the collector drops every user ID, and SSO, notification channels, authenticator apps, passkeys
  and visit links after a restart do not work. Generate one with `openssl rand -base64 32`, or set
  `secrets.allowMissingSecretKey: true` to keep running without it (the install notes list what is off).
- **`example.com` is refused**: the render fails while `config.ADNEK_BASE_URL` or, with the Ingress on, `ingress.host`
  still contains `example.com`. Set your own names (`allowExampleHosts: true` exists for tests only). The install
  notes warn when `ingress.host` differs from the host of `ADNEK_BASE_URL`.
- **No credentials under `config`**: the schema rejects `ADNEK_SECRET_KEY`, `ADNEK_SECRET_KEY_PREVIOUS`,
  `ADNEK_PSEUDONYM_KEY`, `ADNEK_*PASSWORD`, `ADNEK_POSTGRES_URL`, `ADNEK_CLICKHOUSE_URL`, `ADNEK_CLICKHOUSE_READ_URL`,
  `ADNEK_NATS_URL` and `ADNEK_VALKEY_URL` there (they ended up in a plaintext ConfigMap). Move them under `secrets` or
  into your `existingSecret`; the `*_FILE` variants are still allowed.
- **`secrets.create: false` needs `secrets.existingSecret`**; the error lists the keys that Secret must have.
- The chart-made Secret and the migration hook Secret moved to `templates/secret.yaml` behind `secrets.create`
  (default `true`, so nothing changes for quick starts). Production with `existingSecret`: set `secrets.create: false`;
  a vendored chart can drop `templates/secret.yaml`, the only template with `kind: Secret`. A chart-made Secret no
  longer carries empty `ADNEK_NATS_URL`/`ADNEK_VALKEY_URL` keys.
- Pods now get a soft pod anti-affinity per component (`podAntiAffinity: soft`, replicas preferably on different
  nodes) and a `checksum/secret` annotation, so the first upgrade rolls every pod once. `podAntiAffinity: hard`
  requires one node per replica (and a spare node for rolling updates); `""` turns it off. An `affinity` that has
  its own `podAntiAffinity` wins over the preset.
- `Chart.yaml` in the repository now says `version: 0.0.0-develop`, `appVersion: develop`: a chart vendored from a
  checkout defaults to the rolling `:develop` image. Published charts are unchanged (release and channel workflows
  set the versions); pin `image.tag` or `image.digest` when you vendor from git.
- New values (all optional): `image.digest` (`sha256:…`; renders `repository:tag@digest`, or `repository@digest`
  with an empty tag); `global` (accepted and ignored, for shared GitOps values); `podLabels`,
  `deploymentAnnotations`, `priorityClassName`, `revisionHistoryLimit` (default 10), `extraEnvFrom`; per component
  (`components.<name>` or `all`) `nodeSelector`, `tolerations`, `affinity` (replace the global ones when set) and
  `podAntiAffinity`; for the migration Job `migrations.podLabels`, `podAnnotations`, `ttlSecondsAfterFinished`,
  `volumes`, `volumeMounts`, `affinity`.
- Connection URLs from other Secrets: `secrets.postgresURLFrom`, `clickhouseURLFrom`, `clickhouseReadURLFrom`,
  `natsURLFrom`, `valkeyURLFrom` (`{ name, key }`) override the combined Secret in every Deployment and in the
  migration Job, e.g. CloudNativePG's `{ name: <cluster>-app, key: uri }`. For `sslmode=verify-full`, mount the CA
  Secret through `migrations.volumes` and the component volumes (example in `values.yaml`).
- `secrets.rolloutChecksum`: the chart cannot see changes to an `existingSecret`; bump this string to roll the pods,
  or use Stakater Reloader through `deploymentAnnotations`.
- With `config.ADNEK_TRUSTED_PROXIES` set and `networkPolicy.enabled: false`, the install notes warn that any pod
  in the trusted range can forge `X-Forwarded-For`.
- `config.ADNEK_SESSION_MAX_BYTES` is no longer set by the chart (it was `268435456`, which turned off the automatic
  size): the in-memory session store now takes 25 % of the worker's memory limit. Set it under `config` or
  `components.worker.env` to keep the old fixed 256 MiB.
- `networkPolicy.egress` (off by default): Egress rules per component, only what its roles use (DNS, Postgres,
  ClickHouse, NATS, Valkey with overridable `to` peers and ports, public internet on 443/465/587 for api and mcp,
  `extra`), plus a NetworkPolicy for the migration Job ordered before it. Needed in namespaces with default-deny
  egress; table in `docs/install/kubernetes-helm.md` "Network traffic".
- `migrations.hook: helm | argocd | none` (default `helm`, unchanged). `argocd` runs the Job as an Argo CD Sync hook
  in wave `-1` and puts the chart-made Secret in wave `-2`; `none` renders a plain Job named after its spec hash
  (`docs/install/gitops.md`). The migration hook Secret is now rendered only with `helm`.
- `geoip.download.enabled`: every pod with the worker role gets an emptyDir and `ADNEK_GEOIP_URL` +
  `ADNEK_GEOIP_PATH`; the worker downloads DB-IP City Lite in the background and refreshes it monthly (needs HTTPS
  egress to `download.db-ip.com`; CC BY 4.0 attribution required). Since 2026-12-14 there is no init container any
  more: the pod starts at once, also while the download fails, and needs no monthly restart.
  `geoip.download.resources` is accepted but unused.
- `prometheusRule`: opt-in alerts `targetDown`, `noEvents` (`minutes`), `dropRatio` (`ratio`), `queryRejections`
  (`threshold`) and `orgMismatch`.
- The rolling channel charts now set `image.tag` to the build tag next to `image.digest`, so pods show
  `repository:<branch>-<sha7>@sha256:…` instead of `repository@sha256:…`.

- **2026-12-14 (develop, for GitOps installs):** the `checksum/secret` pod annotation is now computed from the
  `secrets` values instead of rendering `templates/secret.yaml`, so a vendored chart without that file renders (it
  failed with `no template "adnek/templates/secret.yaml"`); the value changes once, so the first sync rolls the pods.
  With `geoip.download.enabled` the init container is gone (above). CloudNativePG: declare `adnek_app` and
  `adnek_system` as managed roles with the app user as member; the next migration Job finishes the setup and the
  startup warning about row-level security goes away. No new migration.
- **2026-12-15 (develop):** new optional values `serviceAccount.name`, `all.initContainers`,
  `components.<name>.initContainers` and `migrations.initContainers`; nothing changes in a render until you set them
  (the defaults render the same manifests as before). `serviceAccount.name` must name a ServiceAccount that exists in
  the namespace; the chart creates none. An init container needs `name` and `image`; a vendored chart that kept its
  own patch for init containers or `serviceAccountName` can drop it. Optional config keys
  `ADNEK_BOOTSTRAP_SITE_*` (first website without exec) go under `config` like `ADNEK_ADMIN_EMAIL`. No new migration.

### Documentation

- **First-party proxies** ([docs/tracking/first-party.md](docs/tracking/first-party.md)): the nginx, Caddy, Traefik and
  Cloudflare Worker snippets also proxy the tracker's extensions (`s-ext.js`, `s-hm.js`, `s-rec.js`, `s-errors.js`),
  without which Web Vitals, content tracking, consent mode and the other extensions failed silently behind a proxy;
  the Worker forwards the `Sec-CH-UA*` client hints.
- New [GitOps guide](docs/install/gitops.md) (Argo CD and Flux): sync waves and retries, why the migration hook runs
  as PreSync on every sync and how to avoid the first-sync deadlock, the keys of the Secret, what the `lookup` checks
  skip, protecting databases from deletion, and the first administrator without `kubectl exec`.
- ClickHouse on a hardened cluster: new [`deploy/k8s/hardened/clickhouse.yaml`](deploy/k8s/hardened/clickhouse.yaml)
  (Pod Security `restricted`, read-only root filesystem, small-node tuning, PVC kept on delete, S3 backups with the
  credentials in the server's environment), and the options PVC, managed ClickHouse over TLS (`?secure=true`, the
  grants adnek needs) and object storage (not tested yet) in the Helm guide. The ClickHouse and Postgres pods of
  `deploy/k8s/k3s/deps.yaml`, the k3s backup CronJob, the operator example and the documented ClickHouse backup
  CronJob now pass `restricted` too (existing k3s installs: re-apply `deps.yaml` and `backup.yaml`; the pods restart
  as the users they already ran as).
- Topologies and real cost in the Helm guide, with a new `ci/ha-small-values.yaml` (`mode: all`, 2 replicas,
  external NATS and Valkey); resource requests in `deploy/k8s/examples/nats-values.yaml`; NATS on ephemeral storage
  and its trade-off.
- One sizing table ([Installing › Sizing](docs/install/README.md#sizing)); the other guides link to it.
- Client addresses behind a cloud load balancer (PROXY protocol, Traefik `proxyProtocol.trustedIPs`); trusting the pod
  network is documented as safe only together with `networkPolicy.ingressFrom`; Traefik's namespace is no longer
  assumed to be `kube-system`.
- One list of what is off without `ADNEK_SECRET_KEY` ([Configuration](docs/configuration.md#without-a-secret-key)):
  user ids dropped, SSO, notification channels, TOTP, passkeys, visit links after a restart. API tokens never
  depended on it.
- The Kubernetes restore no longer scales every Deployment to 2 (it restores the previous replica counts); the k3s
  guide installs Helm; Valkey is documented as one primary Service (Sentinel not verified); one set of example host
  names across the install guides; stale version notes fixed (`:0.1` does not exist, `latest` is the rolling `main`
  build, 0.0.1 is published).
- New [Consent managers](docs/tracking/consent-managers.md) page: callbacks that pass the analytics choice of
  Usercentrics, Cookiebot, OneTrust, Klaro, consentmanager.net and Borlabs Cookie to `adnek('consent', …)` on accept,
  on withdrawal and on every page load, a `dataLayer` hook that follows Google Consent Mode v2 `analytics_storage`
  updates, which consent mode fits, and how to check the result.
- New [BI tools](docs/bi-tools.md) page: Grafana (ClickHouse data source, or Infinity over the CSV query export),
  Metabase (ClickHouse with the read-only user) and Looker Studio (a Google Sheet filled from the query API by Apps
  Script), direct read-only ClickHouse access with per-organization row policies, and a dashboard token with
  `stats:read`. The Helm guide notes that the worker needs egress to a data export bucket.
- Doc drifts fixed: the funnel `across_visits` description (REST API) says the cookieless id rotates at local
  midnight, not UTC; event `value` versus goal revenue is explicit (`value_mode`); the React section has a typed
  `window.adnek` with `consent` and `setConsent` and notes `data-spa-query="ignore"` for routers that write the query
  with `replaceState`.
- [Privacy templates](docs/privacy/templates.md) (needs legal review): privacy notice wording per tracking mode
  (cookieless, with consent, with user IDs), an Art. 30 record-of-processing entry, a processor (DPA) checklist for
  hosting adnek for others, and how to answer data-subject requests across several websites and apps.
- ClickHouse: managed or self-hosted over TLS (`secure=true`, a private CA via `SSL_CERT_FILE`) is covered by an
  integration test; the CI job `helm-install` applies the hardened ClickHouse manifest in a kind namespace that
  enforces Pod Security `restricted` (`deploy/k8s/ci-hardened.sh`). The Kubernetes guide explains the AWS SDK checksum
  headers some S3-compatible stores (e.g. Hetzner Object Storage) reject, and `AWS_REQUEST_CHECKSUM_CALCULATION` /
  `AWS_RESPONSE_CHECKSUM_VALIDATION=when_required` for backup tools such as CloudNativePG's Barman Cloud plugin.
- The CI sizing examples (`ci/small-values.yaml`, `ci/medium-values.yaml`, `ci/large-values.yaml`) now name the tiers
  of the one [sizing table](docs/install/README.md#sizing): S up to ~50M events a month on one server, M ~50M-500M,
  L beyond.

## [0.0.1] - 2026-12-12

The first public release of adnek: open-source, privacy-first web analytics you run yourself, licensed under the GNU Affero General Public License v3.0 (`AGPL-3.0-only`). It is an early release for testing and feedback;
expect rough edges, and read the known limitations below before you put production traffic on it.

### Added

**Tracking**

- `adnek.js`, a cookieless tracker under 3 KB gzip: page views including single-page apps, custom events with
  properties and a value, outlinks, downloads, 404 pages, opt-out, engaged time and a heartbeat, User-Agent Client
  Hints. An optional `adnek-ext.js` adds Web Vitals, content tracking and cross-domain linking.
- Collector endpoint `POST /api/event` for websites, apps and server-side tracking (batches of up to 50 events).
- A compatibility tracking endpoint, so many existing tracking snippets and SDKs can send data to adnek without code
  changes (page views, events, site search, goals, ecommerce, custom dimensions, content tracking, bulk requests).
- Ecommerce (product views, carts, orders with items), site search, custom dimensions, manual goals and user IDs.
- First-party tracking hosts per site (`analytics.example.org`), with a DNS/TLS check and automatic certificates in
  the Docker Compose setup.

**Reports**

- Overview, pages (entry, exit, titles, 404s), channels including an AI assistants channel, referrers, campaigns
  (UTM and other common campaign parameters), locations with maps, devices, events, engagement, Web Vitals, site search, content.
- Goals and funnels, both retroactive over all stored data; transitions; ecommerce sales, products and orders.
- Visits log and visitor profile (behind a separate visitor-data permission), realtime view.
- Segments, comparison with the previous period, the previous year or any custom range, an Explorer for ad-hoc
  breakdowns, insights (movers and shakers), annotations.
- Custom dashboards with public, embeddable share links; roll-ups over several sites; an "All sites" overview;
  site groups for visitor journeys across several sites of one controller (opt-in).
- Exports to CSV, TSV, Excel and PDF; scheduled email reports; threshold alerts.
- Daily rollups keep reports fast on large sites; results are identical to the live path.
- User interface, emails, PDFs and API error messages in English and German.

**Privacy**

- Cookieless by default: a daily-rotating salted hash instead of a stored visitor id; IP addresses anonymised or not
  stored; Do Not Track and Global Privacy Control honoured; sensitive URL parameters stripped; bot filter.
- Consent mode per site (optional, cookieless only, required) and compliance presets (Standard, CNIL exemption,
  Strict EU); configurable retention with a daily delete job.
- GDPR tools: find, export and delete a person's data, every step audited.

**Integrations, API and MCP**

- REST API `/api/v1` with an OpenAPI 3.1 description (`/api/docs`); one semantic layer serves the UI, the API and MCP,
  so every number is computed the same way everywhere.
- MCP server at `/mcp` (Streamable HTTP) with 17 tools for AI assistants such as Claude and ChatGPT; read-only unless
  an owner allows the one write tool. OAuth 2.1 sign-in for MCP clients, with consent screen and revocation.
- Webhooks for goal conversions and orders; Slack, Microsoft Teams and signed generic webhooks for alerts and reports.
- Command-line client in the `adnek` binary: `login`, `sites`, `query`, `export`, `goals`, `annotate`, `realtime`.

**Administration and single sign-on**

- Organizations, sites, members with roles and per-site grants, invitations, service accounts, API tokens with
  scopes, expiry and site restrictions.
- Sign-in with password, authenticator app or passkey; organization-wide two-step requirement; step-up confirmation
  for sensitive actions; session management.
- Single sign-on per organization with OpenID Connect or SAML 2.0: verified email domains, accounts created on first
  sign-in, group-to-role mapping, "require single sign-on" with owners as break-glass.
- Audit log with retention, CSV export and an instance-wide view for instance admins.
- Per-site feature modules and profiles (website, shop, SaaS, landing pages) keep the navigation to what a site uses.

**Operations**

- One binary with roles (collector, worker, api, mcp, web), configured only through `ADNEK_*` environment variables;
  PostgreSQL for metadata, ClickHouse for events, NATS JetStream as the queue (embedded for single-server installs).
- Container image `ghcr.io/adnek-com/adnek` for `linux/amd64` and `linux/arm64`, signed with cosign, with SBOM and
  provenance attestations; standalone binaries for Linux, macOS and Windows.
- Docker Compose setup for one server, with Caddy for automatic HTTPS, GeoIP download and ClickHouse backups.
- Helm chart `oci://ghcr.io/adnek-com/charts/adnek` for Kubernetes (including k3s): everything in one pod for small
  clusters, or the roles split with autoscaling, disruption budgets, topology spread and optional NetworkPolicies.
- Automatic forward-only database migrations; health and readiness endpoints; Prometheus metrics with example alerts.
- Security headers, rate and resource limits, an SSRF guard for outgoing requests, encrypted secrets with key
  rotation, PostgreSQL row-level security as a second line of tenant isolation.

### Known limitations

- **Pre-1.0.** Any 0.0.x release may change the API, configuration or Helm values in incompatible ways; read the
  changelog before every upgrade. Database migrations only go forward: to go back, restore the backup you took before
  upgrading.
- Performance was measured on a developer laptop (also with the CPU and memory limits of the documented server sizes),
  not yet on production-size hardware.
- The Helm chart was tested on kind clusters (roles split with CloudNativePG, NATS and Valkey, and everything in one
  pod). Not yet verified on a cluster: NetworkPolicy enforcement, replicated ClickHouse, TLS on the Ingress.
- PostgreSQL row-level security does not yet cover browser sessions on site routes, and sign-in rate limits are
  counted per process, not across pods.
- No importers yet: historical data from other analytics tools cannot be brought into adnek.
- Cross-site funnels for site groups are available through the API only.
- User interface languages: English and German.

[Unreleased]: https://github.com/adnek-com/adnek/compare/v0.0.2...HEAD
[0.0.2]: https://github.com/adnek-com/adnek/compare/v0.0.1...v0.0.2
[0.0.1]: https://github.com/adnek-com/adnek/releases/tag/v0.0.1
