# API, MCP, CLI and webhooks

Everything the UI shows comes from one semantic layer (metrics, dimensions, filters, access rules), and the same layer
answers the REST API, the MCP server for AI clients and the `adnek` command-line client. A metric means the same thing
everywhere.

A visit, with all its actions, belongs to the period in which it starts. So visitors, visits or revenue are one number
whether you ask for them alone, next to bounce rate or as the totals row of a breakdown by channel, country or any
other visit attribute (a visitor in two channels appears in both rows, but once in the total). Breakdowns by an
action attribute (page, URL, title, host, event name, custom property) count the actions inside the period instead,
and their totals cover the visitors with such an action ("Total with a pageview").

`https://analytics.example.com` stands for your adnek instance (`ADNEK_BASE_URL`) throughout.

## REST API

- **Reference:** the OpenAPI 3.1 spec is generated from the code; every instance serves interactive docs at
  `/api/docs`, and `adnek openapi` prints the spec ([`api/openapi.json`](../api/openapi.json) in the repository).
- **Conventions:** JSON, `snake_case`, [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details for errors.
  Versioned under `/api/v1`; breaking changes only in a new version, announced with `Deprecation`/`Sunset` headers.
- **Authentication:** `Authorization: Bearer <token>` with a personal token (`adkp_…`) or a service token
  (`adks_…`). Tokens are bound to one organization, optionally to sites (`site_ids`; omit it for all sites, an empty
  list is `422`), carry scopes (`sites:read`, `stats:read`,
  `visits:read` for visitor-level data, `config:write`, `ingest:write`, …) and expire (90 days by default). The
  effective rights are the token's scopes intersected with its owner's current role, on every request. Create them
  under Settings › You › API tokens, Settings › Organization › Service accounts or with `adnek token create`
  ([Users, roles and SSO](sso-and-users.md#api-tokens-and-ai-clients)).
- **Errors:** `401` for a missing or invalid credential, `404` for unknown resources and resources of other
  organizations alike, `403` with a problem `type` (`forbidden`, `insufficient_scope`, `mfa_required`,
  `visitor_data`, …), `429` with `Retry-After` when the per-organization query limit is reached, `422` when the
  request is refused, with the reason in `detail` (for schema validation the per-field reasons from `errors[]`, e.g.
  `validation failed: body: expected required property metrics to be present`).

Main endpoints (the OpenAPI spec has the complete list):

| Area | Endpoints |
|---|---|
| Query | `POST /api/v1/query` (metrics, dimensions, filters, period, `interval` for time series, comparison period), `POST /api/v1/query/export` (CSV, TSV, Excel) |
| Catalog | `GET /api/v1/catalog`: every metric and dimension with its definition; `?org_id=` adds that organization's calculated metrics as `calculated` and lists its custom channel rules in the details of `custom_channel` |
| Calculated metrics | `GET` and `POST /api/v1/orgs/{id}/calculated-metrics`, `PATCH` and `DELETE …/{metricId}`: a name, two metric ids and `op` `ratio` (a ÷ b, empty where b is 0) or `difference` (a − b), `format` `number`, `percent` (a ratio × 100) or `currency`. Query them as `calc:<id>` like any metric (both operands are computed in the same query; a visit-level operand makes the query visit-level). Listing needs `org:read`, writing `goals:write` for the organization |
| Attribution | `POST /api/v1/sites/{id}/attribution`: conversions of a period (`conversion` `conversions`, `goal:<id>` or `orders`) credited to the visits before them by `dimension` (`channel`, `custom_channel`, `referrer_host`, `utm_*`, `entry_page`, …) under `model` `last_non_direct` (default), `first_touch`, `linear`, `position_based`, `time_decay` (`half_life_days`, default 7), `last_touch` or `visit`, `lookback_days` 30 or 90; people are joined by user ID or consented visitor ID, cookieless conversions keep the converting visit (`identified`, `multi_visit`); up to 92 days ([tracking](tracking/README.md#attribution-across-visits)) |
| Experiments | `POST /api/v1/sites/{id}/experiments`: per experiment (the property `exp_<name>`, its value the variant) the visits, visitors, conversions and conversion rate of one goal (`goal_id`) per variant, the uplift against the control and a two-sided two-proportion z-test (`status` `significant`, `not_significant` or `insufficient_data` below 100 visits or 5 conversions); websites and apps only ([tracking](tracking/README.md#experiments)) |
| Paths | `POST /api/v1/sites/{id}/paths`: the page (screen) paths of the visits starting in a period, from the entry page, from `start_page` or backwards from `end_page`; `steps` 2-10, the top `nodes` pages per step (default 5) and one other node, `links` between the steps and `drop_off` per node; websites and apps only, up to 92 days ([tracking](tracking/README.md#paths)) |
| Custom channels | `GET` and `PUT /api/v1/orgs/{id}/channel-rules`: the organization's ordered rules (name, 1-5 conditions on `utm_source`, `utm_medium`, `utm_campaign`, `referrer_host` or `channel`; `eq`, `neq`, `contains`, `starts_with`, `ends_with`), queried as the dimension `custom_channel`. Reading needs `org:read`, writing `org:manage`; audited as `channel_rules.changed` ([tracking](tracking/README.md#custom-channels)) |
| Properties | `GET /api/v1/sites/{id}/event-props[?event=<name>]`: custom property keys of the last 30 days, most used first (top 50); numeric ones work as the metrics `sum:props.<key>` and `avg:props.<key>` ([tracking](tracking/README.md#custom-events-values-and-properties)) |
| Real time | `GET /api/v1/sites/{id}/realtime` (snapshot), `GET /api/v1/sites/{id}/live` (Server-Sent Events) |
| Errors | `GET /api/v1/sites/{id}/error-groups?from=&to=&source=&state=&release=&env=&filter=&segment_id=&limit=`: the exception groups with exceptions in the period (days in the site's time zone, default the last 30, at most 3660), most events first, with type, latest message, `source`, `events`, `unhandled`, `visitors`, `first_seen`/`last_seen`, `first_release`/`last_release` (last 90 days), `state` (`open`, `regressed`, `resolved`, `ignored`; ignored groups only with `state=ignored` or `all`) and `resolved_in_release`; `filter` (segment syntax, as on `GET …/visits`) and `segment_id` narrow the exceptions counted; `GET /api/v1/sites/{id}/exceptions/{fingerprint}`: one group with its latest stack trace, release, environment, route and state; `PUT …/error-groups/{fingerprint}/state` `{state, resolved_in_release?, ignored_until?, ignore_count?, note?}` (needs `config:write`, the role permission `annotations:write`): resolve a group (it shows as `regressed` once an exception of the resolving release, of a release first seen afterwards or without a release comes in) or ignore it (forever, until a time or for n more events) ([error tracking](tracking/errors.md#alerts-webhooks-api-and-mcp), [mobile apps](tracking/mobile-apps.md)) |
| Ecommerce and subscriptions | `GET /api/v1/sites/{id}/orders`: the orders log (amounts in the site currency, refunded amount, the original currency and amount of converted orders); `GET /api/v1/sites/{id}/subscriptions`: the Subscriptions report of a period, in total and per plan ([subscriptions](tracking/subscriptions.md)) |
| Bots and AI traffic | `GET /api/v1/sites/{id}/bots?from=…&to=…[&category=…&bot=…]`: bot hits per category and source, top bots and pages, per day ([bots](tracking/bots-and-ai.md#bots)); `GET /api/v1/sites/{id}/ai-traffic?from=…&to=…`: AI assistant referrals, signed AI agent visits, AI fetches and AI crawlers ([AI traffic](tracking/bots-and-ai.md#ai-traffic)) |
| Forms and media | `GET /api/v1/sites/{id}/forms`: per form views, starters, start rate, submissions, abandons, conversion rate and time to submit; with `form=<name>` that form and its per-field funnel (reached, drop-offs, time, hesitation, refocuses, corrections, invalid). `GET /api/v1/sites/{id}/media`: per video or audio impressions, plays, play rate, plays reaching 25/50/75 %, completions, time watched ([forms and media](tracking/forms-and-media.md)) |
| Visits | `GET /api/v1/sites/{id}/visits`, `…/visits/{visit_id}`, `…/visitors/{visitor_id}` (needs `visits:read`) |
| Session recordings | `GET /api/v1/sites/{id}/recordings`, `…/recordings/{recording_id}` (metadata, needs `visits:read`; the recorded events only to the web UI's session, [details](tracking/recordings.md)) |
| Raw data | `GET /api/v1/sites/{id}/events`: the stored events of a website or app, oldest first, up to 10,000 per page with a cursor, as JSON or NDJSON (needs `visits:read`, every page audited); `GET`, `PUT`, `DELETE /api/v1/orgs/{org_id}/data-export`: the bucket of the daily raw data export (`org:manage`; [data export](data-export.md)) |
| Websites and apps | A site is a website, an app or a group of them (the website or app is addressed by `site_id`). `GET /api/v1/sites` lists them with `kind` (`website`, `app`, `group`), `features` (`ecommerce`, `subscriptions`, `funnels`, `behavior`, `performance`, `errors`, `internal_search`, `content`, `forms`, `media`, `heatmaps`, `insights`, `app`, `recordings`) and, for groups, `site_ids`; an organization with two or more websites and apps has the automatic group **All websites and apps** (`all: true`, created with the second, members resolved at query time, listed only for callers who can read every website and app; it cannot be renamed, given members or deleted). Websites and apps carry `cross_site` (included in cross-site visitors, default `true`). `POST /api/v1/sites` takes `kind` (default `website`), `name`, `domain` (an app id for apps), `timezone`, `currency`, `preset` (`blog`, `shop`, `saas`, `landing`; websites only, seeds the features once and is not stored), `features`, and for a group `site_ids` (2-100 websites and apps; `stats:read` on each). `PATCH` (a group also takes `features`; a website or app `cross_site`) and `DELETE /api/v1/sites/{id}` (browser session with step-up only, like deleting the organization; API tokens and OAuth clients get `403 session_required`). `GET /api/v1/own-website-traffic?site_ids=…&from=…&to=…`: visits and conversions between own websites, outlink clicks |
| Configuration | goals (with property conditions, `value_mode` and `path_matches`, [details](tracking/README.md#goals-and-funnel-steps-on-events-and-properties)), funnels (incl. `…/funnels/{id}/run`), segments, dashboards, annotations, alerts, scheduled reports, webhooks |
| Groups | Funnels of a group are ordinary funnels on its site id (`/api/v1/sites/{group}/funnels…`): a step may carry `site_id` (a member; goal steps must), steps on different members need `mode: across_visits`, which counts people joined by cross-site visitors (with the setting off, each member's visitors separately). `GET /api/v1/journeys?site_id=<group>&from=…&to=…[&timezone=…&window_days=…]`: people across the members, flows between them and assisted conversions (`cross_site`, `estimated`). Viewing needs `stats:read` on every member, editing funnels `funnels:write` on every member; partial access is `403` |
| Cross-site visitors | `GET /api/v1/orgs/{org_id}` returns `cross_site_visitors` (`cookieless`, `consented`, `user_ids`), `controller_confirmed_at`, `controller_confirmed_by` and `cross_site_paused` (included websites and apps paused by the CNIL exemption or Strict EU preset). `PATCH /api/v1/orgs/{org_id}` with `cross_site_visitors` changes it: owner only, session with step-up; turning a mechanism on needs `controller_confirmed: true`; audited as `cross_site.changed` ([privacy](privacy-and-compliance.md)) |
| Privacy | `POST /api/v1/sites/{id}/gdpr/search`, `…/gdpr/export`, `…/gdpr/delete` ([GDPR tools](privacy-and-compliance.md#4-gdpr-tools-data-subject-requests)) |
| Tracking | `POST /api/event` (public, [server-side tracking](tracking/server-side.md)); `POST /api/v1/ingest/logs` (server access logs, [log import](tracking/server-logs.md)) and `POST /api/v1/ingest/cloudflare` ([Cloudflare](tracking/cloudflare.md)), both with a token holding `ingest:write`; `GET /api/v1/sites/{id}` carries the website's `snippet`; `GET /api/v1/sites/{id}/drops`: events dropped in the last hour by reason ([troubleshooting](tracking/README.md#troubleshooting)) |

Example:

```sh
curl -s https://analytics.example.com/api/v1/query \
  -H "Authorization: Bearer $ADNEK_TOKEN" -H 'Content-Type: application/json' \
  -d '{"site_ids":[1],"from":"2026-12-01","to":"2026-12-31","metrics":["visitors","pageviews"],"dimensions":["page"]}'
```

## MCP: connect Claude, ChatGPT and other AI clients

adnek serves an MCP server (Streamable HTTP, stateless) at `https://analytics.example.com/mcp`, answered by the same
semantic layer as the UI. Tools (a test keeps this list in step with the code):

- state and overview (codes, counts and settings; never secrets, never other people): `get_access` (your role,
  token scopes and MCP restrictions, the organization's MCP policy, the sites you see with your permissions on each, the tools you can call
  and the ones a token with more scopes could call, and your call limits with the calls counted in their current
  window; call it first; it is offered whatever toolsets a connection is limited to), `get_org_state` (members per role as counts, the organization's MCP tool calls per
  credential type in the last 24 hours and 7 days from the audit log, and per website and app, up to 200 (`truncated`
  says when there are more), a link to its reports and the tracking health: last event, visits, pageviews and events
  in the last 24 hours and 7 days, events dropped in the last hour by reason; and how many goals, funnels, segments,
  dashboards, alerts and webhooks it has), `get_site_state` (one site's settings, its privacy settings read only,
  tracking health, its configuration by id and name, publishable keys by name and last four characters, and links to
  its settings pages that open with this site selected (`?site=`); changes stay in the UI) and `get_digest` (what
  changed since a day across up to 50 websites and apps: key figures against the period before, unusual days, new or
  returning error groups by fingerprint, pages and referrers that entered the top 10 as a rank and a hash, never
  their text). The overviews work on several sites at once, at most `ADNEK_QUERY_CONCURRENCY_PER_ORG`, and their
  queries count against that limit like any other. Off by default (their permissions are outside the default MCP
  policy, see below): `list_members` (members with role, site roles, two-factor status, join and last sign-in; email
  addresses masked as `a***@example.com`; `members:read`) and `list_audit_events` (the audit log, newest first, 100 per
  page with `next_cursor`, filtered by `action` (an id or prefix), `credential_type` and `credential_id`, actor, site,
  outcome and `since`/`until`; never client addresses or user agents, email addresses masked, network lists left out;
  `audit:read`);
- tracking integration: `get_tracking_setup` (snippet, endpoint and install steps for `html`, `npm`
  (`@adnek/tracker`), `nextjs`, `react`, `vue`, `flutter`, `android`, `ios` or `react_native`, consent notes and the
  publishable keys by name; it never creates or shows a key) and `verify_install` (counts since a time, whether a
  marker event and the expected events arrived, platforms and app versions of apps, the tracker and SDK versions that
  sent events (`sdk_versions`, e.g. `web/0.0.2`, `flutter/0.1.1`), drops by reason and hints; no
  visitor text: versions count only in plain form, a number with at most a pre-release label such as `-rc.1` or
  `-develop-abc1234`, anything else as `other`). Both need `sites:read`;
- read-only: `list_sites`, `get_catalog` (also the organization's calculated metrics, `calc:<id>`, and its custom channel rules), `query`
  (pages of up to 1000 rows: a result with more carries `next_cursor`; repeat the call with the same arguments plus
  `cursor`, up to 10,000 rows of one query; the cursor is signed and works only for the same credential and arguments),
  `get_realtime`, `get_transitions`, `get_exception`, `list_error_groups` (error groups of a period with state and releases; `filters` and `segment_id` as in `query`), `list_goals`, `list_custom_dimensions`, `list_event_props` (custom property
  keys of the last 30 days), `list_funnels`, `run_funnel`, `list_segments`, `list_reports`, `run_saved_report` (runs a
  saved Explorer report for a period with your own access, paged like `query`; a pinned period of the report is not
  applied), `list_annotations` (the author's email address masked, as in `list_members`; also in `explain_change`),
  `get_insights`, `get_own_website_traffic` (traffic between own websites), `get_journeys` (people across a group's websites and
  apps; `list_funnels` and `run_funnel` also take a group's site id), `get_attribution` (conversions credited across visits), `get_retention` (retention cohorts of consented visitors or
  user IDs, aggregates only), `get_paths` (page paths step by step), `get_experiments` (A/B variants of one goal),
  `get_heatmap` (most-clicked elements and scroll reach of a page, [heatmaps](tracking/heatmaps.md)), `get_bots`
  (crawlers and other bots by category, bot and page), `get_ai_traffic` (AI referrals, agents, fetches and crawlers), `get_forms` and `get_media` (form and media analytics),
  `list_recordings` (metadata of [session recordings](tracking/recordings.md) with their visits, never the recording
  itself; needs `visits:read`, also in the organization's MCP policy, see below), `list_visits`,
  `get_visit` and `get_visitor_profile` (the visits log, one visit with its actions, a visitor or user profile; the same
  `visits:read`, visitor-log and MCP policy rules, every call audited), `list_dashboards` (dashboards with their
  widget queries), `list_alerts` and `list_scheduled_reports` (without recipients or channels), `list_orders`
  (ecommerce orders), `get_subscriptions` (the subscriptions report). A `query`,
  `run_funnel`, `get_paths` or `get_experiments` call that
  groups or filters by a visitor-level dimension (needs `visits:read`) is audited as `visits.read`, as in REST;
- deterministic insights (statistics over the same queries, no language model; your AI client writes the narrative):
  `get_timeseries` (a metric over time with its previous period or the year before, aligned bucket by bucket),
  `get_anomalies` (days outside the range expected from the same weekday of the last weeks, the method of
  [unusual alerts](#alert-conditions)), `get_forecast` (linear trend plus day-of-week effect with a 95% interval),
  `explain_change` (which channels, pages, countries and other dimension values account for a change, and the
  annotations of the period) and `suggest_goals` (goal candidates from confirmation pages, custom events, forms and
  contact links, minus existing goals). Cohorts and paths are `get_retention` and `get_paths`;
- charts and files (see [Charts, exports and the chart app](#charts-exports-and-the-chart-app)): `render_chart` (a
  query drawn by adnek as a PNG image and an SVG), `export_report` (a query as CSV or Excel, or a site's PDF report,
  returned in the result) and `get_export` (fetches an export that was still being made);
- changes, each with `dry_run` and `client_ref` and released by its tier (see
  [Changes over MCP](#changes-over-mcp-tiers-approvals-and-proposals)): `create_annotation` (T0; shared notes need
  `annotations:write` or `config:write`); `save_segment` and `delete_segment`, `save_dashboard` and
  `delete_dashboard`, `save_report` and `delete_report` (saved Explorer reports): a private one T0, a shared one T1
  (`segments:write`, `dashboards:write`), deleting T1; `save_goal` and `delete_goal`, `save_funnel` and
  `delete_funnel`, `save_calculated_metric` and `delete_calculated_metric`: T1, deleting T2 until they have a soft
  delete (`goals:write`, `funnels:write`); `save_custom_dimension`, `set_site_search` and `update_site` (name, domain,
  time zone, currency and excluded query parameters, which it can only add to: it sends the current list plus the new
  ones, never fewer; not the tracking host or custom JavaScript): T1, `sites:manage` (a new domain or app id, or a
  currency without an ECB rate, is T2, see [Data collection over MCP](#data-collection-over-mcp)); `create_publishable_key` (T1; the result holds the key, `adkw_…`, which is public by
  design) and `revoke_publishable_key` (T2), `sites:manage`; `create_site` (T1; `sites:create`; pass a `client_ref` so
  a retry never adds a site twice); and `apply_config_plan` (several of these changes in one step, see below; offered
  when you may make any of them). Changing a segment without `visibility` keeps its visibility;
- data collection (`sites:manage`, see [Data collection over MCP](#data-collection-over-mcp)): `update_privacy` (tightening
  T1, shortening the retention T2, loosening refused), `update_tracking_config` (tracking host, strict mode, heatmap
  sample: T2), `request_ingest_token` (T2; the secret appears only on adnek's approval page) and `delete_site` (T2,
  `sites:delete`: to the trash, restorable for 30 days);
- alerts, scheduled reports and webhooks (`alerts:write`, T2, only to existing, verified destinations, see
  [Alerts and webhooks over MCP](#alerts-and-webhooks-over-mcp)): `list_notification_targets`, `save_alert` and
  `delete_alert`, `save_scheduled_report` and `delete_scheduled_report`, `save_webhook` and `delete_webhook`,
  `send_test_notification`;
- agent results: `propose` (T0: a proposal for the people in charge, optionally with changes), `get_approval` (the
  status of an approval or proposal of this connection) and `set_error_group_state` (T0: resolve, ignore or reopen an
  error group; `annotations:write` or `config:write`). Changes are listed and callable only while the organization's
  MCP policy includes their permission (see below); by default MCP is read-only for everyone.

**Organization MCP policy.** Two settings bound every MCP connection of an organization, whatever its credential
(OAuth connection, personal or service token, local stdio): Settings › Security › Security policies › AI and MCP, API
`GET`/`PUT /api/v1/orgs/{org_id}/policies`. Changing them needs `security:manage` (owners) in a browser session with a
fresh sign-in, and is audited as `policy.changed`.

- **Allow MCP connections** (`mcp_enabled`, default on). Off, `/mcp` answers personal and service tokens with `403`
  and OAuth tokens with `401`, and `adnek mcp --stdio` does not start.
- **What AI clients may do** (`mcp_scope_ceiling`, a list of permissions, hierarchy-aware like token scopes). Each
  tick in the UI adds permissions: Reports `stats:read` (the default), Visitor data `visits:read`, Configuration
  `config:write` (goals, funnels, segments, dashboards, annotations, error group states), Set up websites
  `sites:create` and `sites:manage`, Delete websites `sites:delete`, Alerts & webhooks `alerts:write`, Organization
  state `members:read` and `audit:read`, Invite members `members:invite` (`create_site` uses `sites:create`, the site,
  privacy and tracking settings `sites:manage`, `delete_site` `sites:delete`, the alert, report and webhook tools
  `alerts:write`, `list_members` and `list_audit_events` the organization state, `invite_member` `members:invite`). A tool
  whose permission the ceiling does not cover is not listed and answers a policy error; the OAuth consent screen offers
  only scopes inside it. OAuth connections of `/mcp` can be granted `sites:create`, `sites:manage`, `sites:delete`, `alerts:write`,
  `members:read`, `members:invite` and `audit:read` (never for `/api/v1`); the consent screen leaves them unticked, so a client usually
  gets them by a step-up when it first calls such a tool. The ceiling only narrows: the role and the token's scopes
  still apply. It takes these ten permissions only; any other answers `422`. A `PUT` without `mcp_scope_ceiling`
  leaves it unchanged.
- **Keep from AI clients** (`mcp_deny_classes`, default none): data classes no MCP connection may read, see *Data
  classes* below. The UI offers Commerce data (`commerce`) and Error texts (`error_text`); visitor data is the
  ceiling's tick (the API also takes `visitor`). A `PUT` without `mcp_deny_classes` leaves it unchanged.

**Data classes.** Every metric and dimension of the catalog (`get_catalog`, `GET /api/v1/catalog`) has a `class`, and
every tool reads one: `aggregate` (counts, rates and breakdowns), `visitor` (single visits, visitor profiles,
recordings, the dimension `user_id`), `commerce` (the ecommerce metrics such as `revenue`, `orders`, `refunds`,
`average_order_value` and goal revenue, the product dimensions, the tools `list_orders` and `get_subscriptions`) and
`error_text` (error messages and stack traces: `get_exception`, `list_error_groups`, `set_error_group_state`, the
dimensions `exception_type`, `exception_route`, `exception_release` and `exception_env`, and the exception's properties
`props.message`, `props.route`, `props.release` and `props.env`, also as `visit_props.<key>`; error counts stay
`aggregate`). A class denied by the organization or by the token or connection (below) hides the tools of that class
and refuses them with an explanation; `query`, the insight tools and the other analyses refuse metrics and dimensions
of the class, also inside a calculated metric and in the filters of `list_visits`, `list_recordings` and
`list_error_groups`, and `get_catalog` and `list_event_props` leave them out. The tools of other classes leave out
what a denied class covers: without `commerce`, `get_attribution` refuses `conversion` `orders` and reports goal
conversions without revenue, the visit tools (`list_visits`, `get_visit`, `get_visitor_profile`, `list_recordings`)
show no orders, order or goal revenue and no ecommerce actions, and a filter on `event_name` (or a
`get_retention` entry or return event, or a `run_funnel` step: the error names it) that selects a subscription event is refused while `event_name` breakdowns leave them out; without `error_text`, `get_visit` leaves
out the visit's exceptions. Other custom properties and the metrics `sum:props.<key>` and `avg:props.<key>` are
`aggregate`: adnek cannot tell what a site puts into its own properties. Classes restrict MCP only: the REST API and
the web UI are unchanged.

**Restrictions per token or connection.** A personal or service token and an OAuth connection can be narrowed further
for MCP; restrictions never widen the role, the scopes or the organization's policy:

| Field | Effect over MCP |
|---|---|
| `toolsets` | only tools of these toolsets are listed and callable: `reporting`, `insights`, `state`, `config`, `tracking` (incl. `create_site`), `agent` (annotations, error triage, `propose`, `get_approval`); empty = all |
| `deny_classes` | data classes this credential cannot read, on top of the organization's: `visitor`, `commerce`, `error_text` |
| `write_mode` | `read`: no write tools at all. `propose`: every change that needs a confirmation (T1) needs an approval in adnek instead (T2). `direct`: T1 changes run after a confirmation. Empty: `propose` for tokens of `agent` service accounts, `direct` otherwise (OAuth connections act for a person) |
| `max_range_days` | longest period one call may ask for: `from`/`to` and, separately, `compare_from`/`compare_to` of any tool, and `since`/`until` of `list_audit_events` (without `since` it starts at most `max_range_days` before `until`). Days outside the period that the result shows count with it (`get_attribution`'s `lookback_days`, `get_journeys`' `window_days`, `get_retention`'s follow-up periods); baselines that only feed a figure do not (the weeks before each day in `get_anomalies` and `get_digest`, the history of `get_forecast`, which then leaves out `history_total`). Fixed windows are cut to the limit and say so: `verify_install` counts from a later time (`counted_from`, a hint), the health counts of `get_org_state` and `get_site_state` start at `counts_from`, and `get_visitor_profile` (366 days), `get_exception` and `list_error_groups` (90 days before the end) read only the last `max_range_days` days, with a `note` |
| `limits` | `per_min`, `per_day` (tool calls) and `writes_per_hour` (changes that run or wait for an approval: a plan or proposal counts each of its changes; `dry_run` and the call that asks for a confirmation do not count) of this credential; a call over a budget is refused with the time to wait. `read_bytes_per_day` is a cost budget (see below) |

Set them when creating a token (`restrictions` in `POST /api/v1/me/tokens` or
`POST /api/v1/orgs/{org_id}/service-accounts/{id}/tokens`, or *MCP restrictions* in the token dialog) and replace them
with `PATCH /api/v1/me/tokens/{id}` or `PATCH /api/v1/orgs/{org_id}/service-accounts/{id}/tokens/{token_id}`
(`{"restrictions": {...}}`, the complete new set; both need a fresh sign-in) and, for your OAuth connections,
`PATCH /api/v1/me/oauth-grants/{id}`. The OAuth consent screen offers the toolsets. Changes are audited
(`token.restrictions_changed`, `oauth.restrictions_changed`) and apply from the next request. A changed limit keeps the
calls already counted in its window. Limits are counted
per credential across `/mcp`, `/mcp/readonly` and stdio; with Valkey (`ADNEK_VALKEY_URL`) all replicas share the
counts, without it each process counts on its own. `get_access` shows each of your limits with the calls counted in
its current window.

**Cost budget.** `limits.read_bytes_per_day` caps the bytes the ClickHouse queries of a credential's tool calls,
resource reads and exports read in 24 hours (uncompressed, as ClickHouse counts them: the `read_bytes` of the
`mcp.tool_called` entries). The window starts with the first counted call. Each call adds what it read once it ends,
failed calls included; once the budget is used up, every further tool call except `get_access` and every resource read
is refused with the time until the window ends. The check runs when a call starts, so every call already running when
the budget runs out finishes: the budget can be exceeded by what the calls in flight at that moment read, at most
`ADNEK_MCP_MAX_BYTES_PER_QUERY` per query of each. `get_access` lists it with the bytes read (`limit`
`read_bytes_per_day`). The token dialog sets it in GiB. Like the call limits it is counted per credential, across
replicas with Valkey; the embed tokens a service token mints draw from that token's budget.

**Limits per query.** Every ClickHouse query of an MCP tool call or resource read, on every MCP endpoint, runs with
`max_execution_time` = `ADNEK_MCP_QUERY_TIMEOUT` (default 20 s, never above `ADNEK_QUERY_TIMEOUT`) and
`max_bytes_to_read` = `ADNEK_MCP_MAX_BYTES_PER_QUERY` (default 10 GiB). A query over either bound fails with a message
that asks the client to narrow the period, the sites or the filters. The REST API and the web UI are unchanged.

**Read-only endpoint.** `https://analytics.example.com/mcp/readonly` takes the same tokens and OAuth connections as
`/mcp` (same audience) but lists and runs only read tools (`readOnlyHint: true`): it sets `write_mode` to `read`
whatever the credential allows. Point autonomous agents that should only report at it. OAuth clients discover it like
`/mcp`: its protected resource metadata (`/.well-known/oauth-protected-resource/mcp/readonly`) names
`https://analytics.example.com/mcp/readonly`, which the authorization server accepts as `resource` and binds to the
`/mcp` audience, so the connection works on both endpoints. A connection authorized for `/mcp/readonly` is stored with
`write_mode` `read`, so it stays read-only on `/mcp` too. OAuth connections last at most 30 days (1 or 30 days on the
consent screen); after that the app signs in again.

Every tool carries MCP annotations for your client's display: read tools `readOnlyHint: true` and `idempotentHint:
true`; the changes `readOnlyHint: false`, with `destructiveHint: false` for those that only add (`create_annotation`,
`create_site`, `create_publishable_key`, `request_ingest_token`, `propose`, `set_error_group_state`) and `true` for those
that may overwrite or delete (the `save_…` and `delete_…` tools, `set_site_search`, `update_site`, `update_privacy`,
`update_tracking_config`, `revoke_publishable_key`, `send_test_notification`, `apply_config_plan`), `idempotentHint: true`
for the deletions and for those that set a whole value (`set_site_search`, `update_site`, `update_privacy`,
`update_tracking_config`, `set_error_group_state`). `openWorldHint` is `true` for the tools that send to destinations
outside adnek (`save_alert`, `save_scheduled_report`, `save_webhook`, `send_test_notification`, all T2) and for the two
whose changes may be such a tool (`apply_config_plan`, `propose`), `false` for every other tool. They are hints only: adnek enforces permissions and policies on the server whatever the client shows.

**Audit.** Every tool call, reads included, writes one `mcp.tool_called` entry to the organization's audit log
(Settings › Organization › Audit log): the tool (target), the credential, OAuth client and actor, the website(s) of the
call, the outcome (`success`; `denied` for a missing scope, role, site access or policy; `failure` for invalid
arguments and errors), the client's address and user agent family, and a request id (the `X-Request-Id` response
header; a well-formed `X-Request-Id` from your proxy is kept, at most 64 letters, digits, `-`, `_` and `.`). Its
details hold `args_hash` (a keyed hash of the arguments, so equal calls can be matched without storing filter
values), `classes` (the kinds of data the call read: the tool's own and those of the metrics and dimensions its queries
used, filters, funnel steps and retention events included, with `commerce` for subscription events; of `aggregate`,
`visitor`, `commerce` and `error_text`), `site_ids`,
`rows` (the size of the result), `duration_ms` and the call's cost: `read_rows` and `read_bytes`, the rows and
uncompressed bytes ClickHouse read for the call's report queries, summed from its progress reports (0 for tools that
run none; the cached last-event times of the state tools are not counted). Calls of an agent service account also hold
`agent_id` and `agent_group` (empty without a group). Write tools also log their arguments with free text (`note`,
`description`, a proposal's `rationale` and `evidence`) replaced by `[redacted]`. Calls refused with
`insufficient_scope` are logged as `denied`. Visitor-level reads still add their `visits.read` entry, and changes the
entry of the REST endpoint they ran through (`annotation.created`, `goal.created`, `site.created`, `error_group.state_set`, …,
with `"via": "mcp"`), with the same request id. `tasks/get` and `tasks/cancel` of an export task are logged too
(target type `mcp_task`, target the method, tool `export_report`; another connection's or an expired task as
`denied`). Requests refused before any tool runs are logged as `denied` with a `reason`: `mcp_off` (the
organization has turned MCP off) or `agent_unsupervised` (a suspended agent's token), at most once a minute per
credential and reason, whichever endpoint or stdio it tried, so a client retrying in a loop does not fill the log. Each entry is one row in the audit
log, so an agent that makes many calls fills it accordingly; it
follows the audit log's normal retention.

The MCP server accepts two kinds of credentials:

- **OAuth 2.1** (clients with MCP authorization support, e.g. Claude and ChatGPT connectors): enter only the URL
  `https://analytics.example.com/mcp`. The client discovers adnek's authorization server from the `401` answer,
  registers itself (client metadata document, or dynamic registration while `ADNEK_OAUTH_DCR=true`), and opens
  adnek in your browser, where you pick the organization, the permissions (read-only `stats:read` by default), the
  sites and how long the connection lasts. Revoke it any time under Settings › Connected apps. OAuth runs only when
  `ADNEK_BASE_URL` is `https://…` (or `http://localhost`), and an org owner can turn MCP off per organization. Roles and
  scopes: [Users, roles and SSO](sso-and-users.md#api-tokens-and-ai-clients).
- **API token** in the `Authorization: Bearer` header, for clients that take a static header, scripts and agents.

Create a read-only token (a service account with `stats:read`, expiring after 90 days by default):

```sh
docker compose exec adnek /adnek token create --org-id 1 --name "Claude" --scopes stats:read
```

The token (`adks_…`) is shown once. `--expires 30d|never` changes the lifetime, `--site-ids 1,2` restricts it to
some sites. Older `adk_…` tokens keep working until v1.0. Use your own personal or service-account token in the
examples below wherever they say `adks_...`.

**Claude Code**

```sh
claude mcp add --transport http adnek https://analytics.example.com/mcp \
  --header "Authorization: Bearer adks_..."
```

**Integrate adnek with Claude Code.** With adnek connected as above (a token with `stats:read`, or OAuth), ask
Claude Code in your project to "integrate adnek tracking", or run the prompt `integrate_tracker`. It calls
`get_tracking_setup` for your website or app and platform, adds the snippet or SDK to the code, runs the project, sends
one test event with a unique name and calls `verify_install` with that name as `marker`:

```json
{"site_id": 1, "marker": "adnek_install_check_7f3a", "expect_events": ["signup"]}
```

The answer says whether events arrive (`receiving`, counts since `counted_from`), `marker_seen`, a count per expected
event, and for events the collector dropped the reason with a hint (for example `host`: add the development host such
as `localhost` under Settings › Privacy › Allowed hosts; `consent`: wire the consent call into your banner). Claude Code
fixes and checks again. The website or app must exist first, and privacy settings and publishable keys are changed by
a person in adnek: the tools link the settings pages (`settings_url`).

**Prompts.** The server offers four prompts your client may show as commands: `integrate_tracker` (above),
`weekly_review` (`get_digest`, then explain what moved), `investigate_drop` (tracking health first, then unusual days,
`explain_change` and annotations) and `setup_goals_from_site` (`suggest_goals` against the existing goals; a person
creates the goals).

**Skills.** adnek's workflows also ship as [Agent Skills](../skills/), one folder with a `SKILL.md` each:
[`integrate-adnek`](../skills/integrate-adnek/SKILL.md) (find or add the site, `get_tracking_setup`, `verify_install`,
then goals with `apply_config_plan`), [`weekly-review`](../skills/weekly-review/SKILL.md) and
[`investigate-drop`](../skills/investigate-drop/SKILL.md). Copy a folder into your agent's skills directory (for Claude
Code `.claude/skills/`), or let the client load them from adnek: `/mcp` and `/mcp/readonly` serve them over the Skills
extension (`io.modelcontextprotocol/skills`, declared in `server/discover`): `skills/list` lists each skill with its
frontmatter and a manifest (URI, SHA-256 digest and size of each file), `skills/get` returns one by URI, and
`resources/list` lists each file as `skill://<name>/SKILL.md` and `resources/read` returns it, for every connection. Skills only describe tool calls; each tool still checks
the connection's permissions. `adnek mcp --stdio` does not declare the extension: load the folders from disk there.

**Resources.** Clients that attach context (rather than call tools) can read the state as MCP resources:

| Resource | Content | Same as | Fresh for |
|---|---|---|---|
| `adnek://org/state` | Organization overview (JSON) | `get_org_state` | 60 s |
| `adnek://sites/{id}/state` (template; `id` from `list_sites`) | One website, app or group; names written by members inside the marked untrusted-data block | `get_site_state` | 60 s |
| `adnek://catalog` | Metrics and dimensions of the organization (JSON) | `get_catalog` | 5 min |

A resource is read exactly like its tool: the same permission (the role, the token's scopes, the organization's MCP
policy), the same restrictions of the connection (toolsets, denied data classes, call limits, daily read budget, longest
period), the same limits per query and one
`mcp.tool_called` audit entry per read, with target type `mcp_resource` and the URI. `resources/list` shows only what
the connection may read; an OAuth client without the scope gets the same `insufficient_scope` step-up as for the tool.
Every read carries `cacheScope: "private"` (only this connection's client may cache it) and `ttlMs` (the "fresh for"
above); lists of tools and resources are private too, as they depend on the connection. `/mcp`, `/mcp/readonly` and
`adnek mcp --stdio` offer them, `/mcp/embed` does not.

**Change notifications.** Instead of reading again after `ttlMs`, a client on protocol `2026-07-28` can open a
`subscriptions/listen` stream with the resource URIs it wants to follow:

```json
{"jsonrpc": "2.0", "id": 7, "method": "subscriptions/listen",
 "params": {"notifications": {"resourceSubscriptions": ["adnek://org/state", "adnek://sites/1/state"]}}}
```

The answer is a long-lived response stream (Server-Sent Events on the `POST`): first
`notifications/subscriptions/acknowledged`, then `notifications/resources/updated` with the URI whenever that state
changes, each tagged with the subscription id; read the resource again to get the new state. adnek authorizes every URI
exactly like a read of it (permission, restrictions, the exact website or app) and writes one `mcp.tool_called` entry
per URI with `details.subscribe`; one URI the connection may not read refuses the whole request. A stream that its
periodic check ends (see below) adds one `denied` entry per URI with `details.ended` and the reason. What counts as a
change: an audited change of a site's settings, keys, privacy or tracking settings, of goals, funnels, segments,
dashboards, calculated metrics, custom dimensions, channel rules, alerts or webhooks, of members or the MCP policy
(`adnek://catalog` only for calculated metrics, channel rules, custom dimensions and goals), on any replica; and a change
of a site's tracking health (status `receiving`/`quiet`/`no_data`, or events dropped in the last hour starting or
stopping), checked once a minute. Changes within two seconds arrive as one notification per URI. Limits:

- at most 20 subscribed URIs per connection on each server process, across `/mcp`, `/mcp/readonly` and stdio (a stream
  without any counts as one);
- every minute the stream checks the connection again: a revoked or expired token, a suspended agent, MCP turned
  off, or a URI the connection may no longer read ends the stream; so do 30 minutes without a notification. adnek ends
  it with the listen request's result (a graceful close): open a new stream, with a fresh token if it expired;
- `resources/subscribe` of earlier protocol versions is refused: a stateless server has no session to notify;
- tool, prompt and resource lists never change while adnek runs, so `toolsListChanged`, `promptsListChanged` and
  `resourcesListChanged` are not acknowledged.

The stream sends a keep-alive comment every 30 seconds. Behind a proxy, allow idle reads longer than that and do not
buffer `text/event-stream` responses: the Caddy configuration of the compose deployment sets no write or idle timeout,
and the Helm chart recommends `nginx.ingress.kubernetes.io/proxy-read-timeout: "660"` (both already hold for the live
view's stream). Several replicas share changes over NATS (`adnek.state.<org>.<site>`, core NATS, no stored messages):
API and MCP pods connect to `ADNEK_NATS_URL` for it; without NATS a process notifies only of its own changes.

**Claude Desktop** (`claude_desktop_config.json`; Desktop launches local commands, `mcp-remote` bridges to HTTP):

```json
{
  "mcpServers": {
    "adnek": {
      "command": "npx",
      "args": ["-y", "mcp-remote", "https://analytics.example.com/mcp", "--header", "Authorization: Bearer ${ADNEK_TOKEN}"],
      "env": { "ADNEK_TOKEN": "adks_..." }
    }
  }
}
```

**Cursor, VS Code, Windsurf and other clients with HTTP + headers** (`mcp.json`):

```json
{
  "mcpServers": {
    "adnek": {
      "url": "https://analytics.example.com/mcp",
      "headers": { "Authorization": "Bearer adks_..." }
    }
  }
}
```

**ChatGPT / OpenAI.** ChatGPT's connector UI accepts OAuth or no authentication: add the URL and sign in to adnek
when asked (OAuth, see above). The OpenAI Responses API works with a token:

```json
{
  "model": "gpt-5",
  "tools": [{
    "type": "mcp",
    "server_label": "adnek",
    "server_url": "https://analytics.example.com/mcp",
    "headers": { "Authorization": "Bearer adks_..." },
    "require_approval": "never"
  }],
  "input": "Which channels brought the most visitors to site 1 last week?"
}
```

Quick check from a shell (`initialize` must answer 200; 401 means a wrong or missing token):

```sh
curl -s https://analytics.example.com/mcp -H "Authorization: Bearer adks_..." \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}'
```

**Local stdio mode.** On a machine with access to adnek's databases (the server itself, or a container of the same
image), `adnek mcp --stdio` serves the same tools on stdin/stdout for clients that launch a local command. It reads
the usual `ADNEK_*` database settings and needs `ADNEK_TOKEN`, a personal or service token: database access alone
grants nothing, the token is checked on every request and its scopes, role, site restriction, organization policies
(the MCP policy included), expiry and audit apply exactly as over HTTP; the audit log names the credential type
`stdio`. What belongs to the token is the same over stdio and HTTP: an approval filed over stdio can be read with
`get_approval` over HTTP (and counts towards the same limit of open approvals), a `confirm_token` or `client_ref`
works on either. Export tasks (`tasks/get`, `tasks/cancel`) work over stdio too. It runs no migrations or background
jobs and logs to stderr.

```json
{
  "mcpServers": {
    "adnek": {
      "command": "docker",
      "args": ["compose", "exec", "-T", "-e", "ADNEK_TOKEN", "adnek", "/adnek", "mcp", "--stdio"],
      "env": { "ADNEK_TOKEN": "adks_..." }
    }
  }
}
```

### Charts, exports and the chart app

**Charts.** `render_chart` takes the arguments of `query` plus `type` (`line`, `area`, `bar`, `stacked_bar`, `pie`,
`donut`, `table` or `kpi`), `width` and `height` in pixels (240-1600 × 120-1200; default 800 × 400, key figures 160
high), `theme` (`light` or `dark`), an optional `title` and `format` (`png`, `svg` or `both`, the default). adnek draws
the chart itself, in the colours, font (Geist) and layout of its web charts: the PNG comes as image content, the SVG as
text, and `structuredContent.data` holds the rows drawn (at most 500; `truncated` says when the query had more). A time
series (`interval`) suits line, area and bars; with one dimension each value is a series (the 7 largest plus *Other*),
and a comparison period (`compare_from`, `compare_to`) is drawn dashed. A breakdown suits bars, pie, donut and table;
`kpi` shows each metric's total with its change against the comparison period. The query runs exactly as `query` runs
it: the same permission, sites, data classes, longest period, visitor-level rule and audit. Labels from visitor data
(page titles, referrers) are drawn as plain text, cleaned of control characters and shortened; the SVG and the data are
inside the marked untrusted-data block.

```json
{"site_ids": [1], "from": "2026-03-01", "to": "2026-03-31", "metrics": ["visitors"], "interval": "day", "type": "line"}
```

**Exports.** `export_report` returns a file in the tool result, as an embedded resource (`blob`, base64) with its name,
MIME type and size: never a link and never an email, so nothing leaves adnek except to the client that asked. Formats:

- `csv` and `xlsx`: the table of one query (the arguments of `query`, without a comparison period), at most 10,000
  rows (`truncated` when cut), a header row of display names, text cells that start with `=`, `+`, `-` or `@` prefixed
  with `'` (as the web UI's downloads);
- `pdf`: the print report of one website, app or group (`title` and `blocks`, as `POST /api/v1/sites/{id}/report.pdf`:
  `kpis`, `chart` and `top` blocks compared with the previous period or `compare_from`/`compare_to`; aggregate data
  only). Each of its queries runs with the connection's restrictions.

A file is at most 8 MB. adnek makes it in the background. A client that declares the MCP **Tasks** extension
(`io.modelcontextprotocol/tasks` in the request's client capabilities) gets a task (`resultType: "task"`, `taskId`,
`ttlMs`, `pollIntervalMs`), polls `tasks/get` until the status is `completed` (the result is what the tool call returns:
the file, or the tool error) and may stop it with `tasks/cancel`. Any other client gets `report_id` with `status`
`working` (a small file usually comes right away with `completed`) and calls `get_export` with it after
`poll_interval_ms`. Task ids and report ids are signed and work only for the credential that asked, for 30 minutes
(`expires_at`); for anyone else they read as not found. The file is made with the rights of that credential at the time, its queries within the connection's query limits and daily read budget,
and both the call and the finished file are audited (`mcp.tool_called`, with the rows and the cost of the file's
queries). With several replicas a poll that reaches another replica makes the file again there, and a cancel reaches
only the replica that received it. Each server process keeps at most 4 files per connection, 16 per organization and
64 in all; when one of these is full, a new export replaces the oldest finished file of the same connection (or
organization), never another's, and is refused with "exports in progress" while all of them are still being made.

```json
{"format": "xlsx", "site_ids": [1], "from": "2026-03-01", "to": "2026-03-31", "metrics": ["visitors", "pageviews"], "dimensions": ["page"]}
```

**The chart app (MCP Apps).** Hosts that support MCP Apps (extension `io.modelcontextprotocol/ui`, for example Claude
and VS Code) show `render_chart` and `query` results as an interactive chart: both tools link the app resource
`ui://adnek/chart` (`_meta.ui.resourceUri`, MIME type `text/html;profile=mcp-app`). The app shows the result as a line,
area, bar or pie chart, a table or key figures, with values on hover, and *Refresh* runs `query` again through the host,
so every call goes through your connection with its permissions, restrictions and audit. It is one page with its script
and styles inline: its Content Security Policy allows only them (by hash) and no network access, it loads nothing from
elsewhere, and it shows every value from adnek as text. The resource is listed and readable only for connections that
may use `render_chart`, private to the connection (`cacheScope: "private"`); `/mcp/embed` does not offer it.

### Changes over MCP: tiers, approvals and proposals

A change over MCP runs through the same `/api/v1` endpoint as in the web UI, inside the server and as the caller: the
role, the token's scopes, the organization's MCP policy and every check of the endpoint apply, and the endpoint's
audit entry is written. Each tool takes only its own arguments (`create_site` cannot set a tracking host or make a
group, for example); anything else is refused. How a call is released is its **tier**:

| Tier | For | What happens |
|---|---|---|
| T0 | notes, private items (segments, dashboards, saved reports), proposals, error group states | runs at once |
| T1 | reversible changes inside adnek (`save_goal`, `save_funnel`, `save_calculated_metric`, a shared segment, dashboard or saved report and deleting one, the site settings, tightening privacy with `update_privacy` where it only stores less, `create_publishable_key`, `create_site`) | the first call answers `status: confirmation_required` with a `summary`, adnek's `diff` and a `confirm_token` (valid 10 minutes, for exactly this credential, tool and arguments, once). Ask the user, then repeat the call with `confirm_token`. Clients that support form elicitation (MCP 2026-07-28, multi-round-trip requests) show the confirmation in their own UI instead |
| T2 | deletions without a soft delete (`delete_goal`, `delete_funnel`, `delete_calculated_metric`), `revoke_publishable_key`, `delete_site` (to the trash), everything that can send data out (alerts, scheduled reports, webhooks and their test sends), changes of data collection (`update_tracking_config`, privacy tightening that drops events, shortening the retention, a site's domain or app id), secrets (`request_ingest_token`), invitations (`invite_member`), and every T1 change of a connection with `write_mode` `propose` | the call answers `status: approval_pending` with `approval_id` and `approval_url`: a person approves it in adnek. Poll `get_approval` |
| T3 | everything without a tool (IAM, security policies, credentials, loosening privacy, new notification channels and recipients, share links, restoring from the trash) | only in the web UI; tools link the page (`settings_url`) |

T1 is an operating brake, not a security boundary: a service account with **write without confirmation** skips it
(Settings › Security › AI access › *Skip confirmations…* on an agent, which then shows *Skips confirmations*; API
`PUT /api/v1/orgs/{org_id}/service-accounts/{id}/write-without-confirmation` with `{"enabled": true}`; owners only,
with a fresh sign-in, audited as `service_account.write_without_confirmation`; the service account's
`write_without_confirmation` field shows it). It never skips T2, and `write_mode` `propose` still turns T1 into T2,
so it only affects tokens with `write_mode` `direct` (*Make changes*): agent tokens propose unless set otherwise,
and the dialog says so when none of the agent's tokens is direct.

`get_access` lists the tiers your calls run at (`tiers`): with `write_mode` `propose` T1 shows as T2, with write
without confirmation as T0.

Every change is checked against the request schema of its endpoint when it is planned (types, required fields,
allowed values, lengths), so `dry_run`, a confirmation or an approval never show a change the endpoint would refuse as
malformed. What only the endpoint itself checks when it runs, such as a goal name that already exists on the site or
a funnel step pointing to a deleted goal, can still fail then.

Every change takes two more arguments:

- `dry_run: true` returns the tier, a `summary` and adnek's `diff` (`action` create, update, delete or send, `object`,
  `label`, and `fields` with `before` and `after`) without changing anything;
- `client_ref` (1-200 characters) is an idempotency key per credential: a repeated call with the same `client_ref`
  returns the first result (`replayed: true`) instead of changing anything again; the same `client_ref` with other
  arguments is refused. References are kept for 7 days.

**Plans.** `apply_config_plan` takes `plan`, a list of 1-20 calls of the configuration and tracking changes above
(`{"tool": "save_goal", "arguments": {...}}`; also the data collection, trash, alert, report and webhook tools, which
make the plan T2; not `create_annotation`, `propose`, `request_ingest_token` or another plan). adnek plans every
call first (arguments, permissions, adnek's diff) and refuses the whole plan if one cannot be made, so nothing runs
half-planned; `dry_run` returns the diff of each change in `changes`. The plan is released once, at the highest tier
of its changes: one confirmation for a plan of T0 and T1 changes, one approval covering all changes if one of them is
T2 (or the connection proposes). The changes then run in order, each through its own endpoint; the REST API has no
transactions across endpoints, so if one fails the ones before it stay and the ones after it do not run: the result
has `status: failed`, says which change failed and why in `summary`, and lists each change in `items` as `done`
(with its result), `failed` (with the error) or `not_run`. With a `client_ref`, repeating a failed plan returns that
report instead of running the first changes again; send a new plan with the remaining changes. A change made of two
requests (`update_site` with settings and excluded query parameters) that fails after the first says so (`partly
done: …`). The plan's tool is offered to anyone who may make one of its changes (for example only the site and
tracking settings); an OAuth connection that lacks a change's scope is asked for the scopes of the plan's changes.

**Approvals.** The approval page `https://analytics.example.com/approve/<id>` is adnek's own: the link carries no
credential and no personal data, the person signs in as usual, and only the person the approval waits for can decide:
the user of an OAuth connection or personal token, or for a service account its supervisor or an owner. The page shows
adnek's diff of each change and the client's text in a separate box marked as written by the AI; its heading names
only the kind of change and the number of changes, never a name the client chose. Recipients of alerts, reports and
webhooks are named with the rights of the person looking at the page, not the requester's
([Alerts and webhooks over MCP](#alerts-and-webhooks-over-mcp)). **Approve** first plans every change
again, with the rights of both the approver and the requesting connection as they are now: a change either of them may
not make, or one the connection's restrictions now rule out (`write_mode` `read`, toolsets, data classes, also of what an
alert, report or webhook sends), is refused
(`403`, the approval stays open); a suspended agent answers `409 agent_unsupervised`, a revoked connection `409
requester_gone`. If a change would now change something other than its diff, because what it changes was changed or
removed since it was requested (an excluded query parameter added, a goal edited in the UI, a channel that is no
longer verified, a website moved to the trash), nothing runs: the answer
is `409 stale` and the approval is closed with status `stale`, so the connection can look at the current state and
ask again. Otherwise the changes run at once, to the end even if the browser goes away, and the result lists each
change as `done` (with the endpoint's answer), `failed` (with the error) or `not_run`, as `get_approval` shows them
in `items`; a test send keeps of each delivery only `kind`, `status` and `error`, never the recipient. A change of a
scheduled report needs its permission on every site of the report, as the endpoint checks it. Deletions and secrets (an ingest token) need a sign-in within the last 10 minutes (the approval's
`step_up`). Open approvals expire after
10 minutes for people in a chat (OAuth, personal tokens), 24 hours for service accounts and 7 days for proposals; a
connection may have 10 open at a time. Your open approvals are listed under Settings › API & apps › Approvals, every
open approval of the organization under Settings › Security › AI access (owners and admins). Audit: `approval.requested`,
`approval.granted` (with the outcome), `approval.denied`, `approval.expired`, `approval.stale`. API: `GET /api/v1/me/approvals`,
`GET /api/v1/orgs/{org_id}/approvals` (`tokens:manage`; `?all=true` includes decided ones),
`GET /api/v1/approvals/{id}`, `POST /api/v1/approvals/{id}/approve` and `/deny` (browser session only).

**Proposals.** `propose` files a proposal in the inbox of the people in charge: a `title`, a `rationale` (plain text;
links are not clickable) and `evidence` (up to 20 references to tool calls or queries the agent ran, with a note), and
optionally `changes`: up to 20 calls of the change tools above, with their arguments. adnek plans each change at once
(arguments, permissions, diff) and refuses the proposal if one cannot be made; approving the proposal runs them like
an approval. Recommendations outside adnek, such as budgets or prices, belong in the text.

```json
{"title": "Track trial signups", "rationale": "38% of trials start on /pricing; no goal measures it.",
 "evidence": [{"tool": "query", "args": {"metrics": ["visits"], "dimensions": ["entry_page"]}, "note": "last 30 days"}],
 "changes": [{"tool": "save_goal", "arguments": {"site_id": 1, "name": "Trial signup", "match_type": "event_name", "match_value": "trial_start"}}]}
```

### Configure adnek from Claude Code

A developer can add a website and set it up from the coding agent that builds the integration. In the organization's
MCP policy, tick Configuration and Set up websites (Settings › Security › Security policies › AI and MCP), then
connect Claude Code to `https://analytics.example.com/mcp` (OAuth; it asks for the scopes on first use) or with a
personal token over stdio. A session typically runs:

1. `get_access`: what the connection may do and at which tier.
2. `create_site` with a `client_ref` (T1: Claude Code shows the confirmation, or asks you and repeats the call with
   `confirm_token`); the result holds the new site id and its snippet.
3. `get_tracking_setup` for the platform (e.g. `nextjs`): Claude Code adds the snippet or SDK to the code base and
   sends a test event; `verify_install` with that marker confirms events arrive, or explains drops.
4. `suggest_goals` once data comes in, then `apply_config_plan` with `dry_run: true` to show you one diff of all
   changes, for example:

   ```json
   {"plan": [
     {"tool": "save_goal", "arguments": {"site_id": 12, "name": "Signup", "match_type": "event_name", "match_value": "signup"}},
     {"tool": "save_funnel", "arguments": {"site_id": 12, "name": "Pricing to signup", "steps": [
       {"type": "path_equals", "value": "/pricing"}, {"type": "event_name", "value": "signup"}]}},
     {"tool": "save_custom_dimension", "arguments": {"site_id": 12, "name": "Plan", "key": "plan", "scope": "visit"}},
     {"tool": "set_site_search", "arguments": {"site_id": 12, "params": ["q"]}},
     {"tool": "create_publishable_key", "arguments": {"site_id": 12, "name": "Web snippet", "allowed_origins": ["https://www.example.com"]}}
   ], "dry_run": true}
   ```

   The same call without `dry_run` (and a `client_ref`) needs one confirmation for the whole plan; a plan with a
   deletion waits for one approval in adnek instead.
5. Server-side tracking (a backend that sends events to `POST /api/v1/ingest/events`): `request_ingest_token` with the
   site. You approve it in adnek with a fresh sign-in; the approval page shows the token once, and you copy it into
   the project's `.env` as `ADNEK_INGEST_TOKEN` yourself. Claude Code never sees the secret: its result and
   `get_approval` hold only the token id and the variable name, so it writes code that reads `ADNEK_INGEST_TOKEN` from
   the environment.
6. Privacy: Claude Code reads the settings with `get_site_state` and tightens them with `update_privacy` (for example
   more `excluded_query_params` or a coarser `location_detail`; T1, one confirmation). A tightening that drops events,
   such as `consent_mode` `required` to match the consent banner it wired or an excluded IP range, changes data
   collection and waits for your approval (T2), as does shortening the retention; loosening anything is refused with a
   link to Settings › Privacy, where only a person can do it.

Every change shows up in the audit log with `"via": "mcp"`, and Settings › Security › AI access lists the connection
with its activity. Loosening privacy settings, new notification channels, share links, IAM and credentials stay in
the web UI.

### Data collection over MCP

`update_privacy` changes a site's privacy settings and its two privacy switches (`sites:manage`). Every field is
classified by what the change does; a call is released at the strictest tier of its fields, and refused if one of them
loosens privacy (only a person can do that, in the web UI; the error names the page). A tightening that only stores
less is T1. A tightening that drops events changes data collection, so a person approves it in adnek (T2, no fresh
sign-in needed), like shortening the retention:

| Field | Tightens | Loosens (refused) |
|---|---|---|
| `retention_months` | shorter: **T2**, older events are deleted (0 = forever counts as longest) | longer, or forever |
| `store_ip_none` | on (T1) | off |
| `respect_dnt` | on: **T2**, requests with Do Not Track or Global Privacy Control are dropped | off |
| `excluded_query_params`, `referral_exclusions` | entries added (the complete new list; T1) | an entry removed |
| `url_rules` | rules appended at the end (the complete new list; T1) | a rule removed, edited, reordered or inserted before another |
| `excluded_ips`, `excluded_user_agents` | entries added: **T2**, their requests are dropped | an entry removed |
| `allowed_hosts` | a host removed: **T2**, its events are dropped | a host added |
| `consent_mode` | `optional` to `cookieless` (T1); to `required` from either: **T2**, visits without consent are dropped | to `optional`, or `required` to `cookieless` |
| `location_detail` | coarser (city, region, country; T1) | finer |
| `recording_sample_rate` | lower (0 counts as the default, 10; T1) | higher |
| `accept_without_key` | off: **T2**, events without a publishable key or ingest token are dropped | on |
| `cross_domain_linking`, `user_id_enabled`, `recording_unmask_text`, `visitor_log_enabled`, `cross_site` | off (T1) | on |

Very broad exclusions are refused like a loosening, with the link to Settings › Privacy: IP ranges wider than `/8`
(IPv4) or `/32` (IPv6), `0.0.0.0/0` and `::/0` included, and user agent patterns shorter than 4 characters or found in
the user agent of an ordinary browser (such as `Mozilla`, `Chrome` or `Safari`). Entries that were already in the list
stay as they are.

`preset` applies a compliance preset first, field by field under the same rules. A connection with `write_mode`
`propose` asks for an approval instead of a confirmation, as for every T1 change.

`update_tracking_config` changes how a website collects data: its first-party tracking host (`""` removes it and strict
mode), strict mode and the heatmap sample. It is T2: a person approves it in adnek. adnek has no custom JavaScript
setting.

`update_site` is T1 except where it changes data collection, which is T2: a new domain (an app's app id) decides
which events are accepted (pages on other hosts are dropped), and a currency without an ECB reference rate, before or
after, makes amounts sent in another currency rejected. The same domain in another spelling (`https://Shop.Example/`)
is no change. Name, time zone, a switch between ECB currencies and added excluded query parameters stay T1;
`set_site_search` and `save_custom_dimension` change only how stored data is read and stay T1.

`request_ingest_token` asks for a server-side tracking token: a service token with only `ingest:write` on one website
or app (`site_id`, optional `name`), for [`POST /api/v1/ingest/events`](tracking/server-side.md#credentials). It is
always its own call (never in `apply_config_plan` or `propose`) and T2. The person who approves it needs
`service_accounts:manage` (owners and admins) and a sign-in within the last 10 minutes; approving creates the token on
the organization's ingest service account and shows the secret once in the answer of the approval, with a copy button.
That account is created on the first approval as *Server-side tracking* (*Server-side tracking (MCP)* if a service
account of that name exists), with the role Member and Site admin on each website or app it got a token for, the
lowest roles that can send events; the token itself can only send events. adnek recognizes the account by a mark, not
its name, so renaming it is fine; if a person disables it, approvals fail until it is enabled again, and if a person
deletes it, the next approval creates a new one. adnek keeps no copy:
the tool's result, `get_approval`, the approval page after a reload and the audit log (`token.created` with `"via":
"approval"`) hold only the token id, its service account and the variable name `ADNEK_INGEST_TOKEN`. Revoke it under
Settings › Organization › Service accounts.

`delete_site` moves a website, app or group to the trash (T2, `sites:delete`, the approver signs in again). In the trash
it is hidden from every list, report, export and MCP tool, and a group leaves it out. Everything sent to it is accepted
and dropped with reason `site_deleted` (`202`; tracker events, ingest tokens, recordings, bot requests and server logs,
whose answer counts the lines under `skipped.site_deleted`), so a restored site was never told off; its alerts are not
evaluated. The [GDPR tools](privacy-and-compliance.md#4-gdpr-tools-data-subject-requests) still reach it, so an
erasure is complete and a restore cannot bring erased data back. Owners and admins see the trash under Settings ›
Organization › General and restore a site there within 30 days (`GET /api/v1/orgs/{org_id}/trash`,
`POST /api/v1/orgs/{org_id}/trash/{id}/restore`, browser session); a collector in another process accepts its events
again with its next site refresh (`ADNEK_SITE_REFRESH_INTERVAL`). After 30 days the worker deletes it and all its data
for good, audited as `site.deleted` by the system (`"via": "trash"`). The domain stays taken while the site is in the
trash. Deleting a site in its settings in the web UI moves it to the trash too (`POST /api/v1/sites/{id}/trash` with
`confirm_name`, from a browser session or an approved `delete_site`, never with an API token alone). In the trash,
owners and admins can also delete a site permanently at once: they type its name and sign in again if their sign-in
is older than 10 minutes; this is `DELETE /api/v1/sites/{id}`, audited as `site.deleted`. For API compatibility,
`DELETE /api/v1/sites/{id}` also deletes a site that is not in the trash at once, without the trash: browser session
with a fresh sign-in only, the same rules. `delete_goal`, `delete_funnel` and
`delete_calculated_metric` stay T2: they have no trash yet.

### Alerts and webhooks over MCP

Alerts, scheduled reports and event webhooks send data out of adnek, so every change to them, and every test send, is
T2 (a person approves it in adnek, `alerts:write`), and they may only send to destinations that already exist and are
verified. `list_notification_targets` lists them for a site:

- **members**: active members of the organization with a verified email address who can read the website (every site of
  a scheduled report); adnek checks them again when it sends. A test of a scheduled report goes to the approver's own
  address;
- **notification channels** (Slack, Teams, signed webhooks): a channel is verified once a person sent a successful
  test to it from adnek (Settings › Organization › Notification channels › Send test; `verified_at` on the channel).
  A test with an API token sends but does not verify. Changing its URL clears it until the next successful test, also
  while a test of the old URL is still on its way.

`list_notification_targets` shows members by user id and masked email (`a***@example.com`); their names only to a
connection that may read the members (`members:read`, as `list_members`). A change or test that names, or keeps, an
unverified member or channel is refused before it is filed, with the settings page to fix it. New channels, other
recipients and share links have no tool; a person adds them in the web UI. `save_alert`, `save_scheduled_report` and
`save_webhook` create one (without `id`) or change one (`id`; omitted recipients and channels stay), `delete_alert`,
`delete_scheduled_report` and `delete_webhook` delete one, and `send_test_notification` (`kind` `alert`, `webhook` or
`scheduled_report`) sends a test.

What they send must be data the connection may read itself: the organization's and the connection's denied data
classes apply. With `commerce` denied, alerts and report sections on revenue, orders or other commerce metrics and
webhooks for `order` or `refund` are refused; with `error_text` denied, `new_error_group` alerts and `error_group`
webhooks; with `visitor` denied, visitor-level dimensions and `goal` webhooks (each `goal.reached` carries one visit's
channel, referrer, UTM parameters, country, device and page). A `goal` webhook also sends commerce data when a goal it
covers (`goal_ids`, or every goal of the site) has a value. Approving and test sends check this again. adnek's diff
names every destination as the requesting connection may see it: members as on `list_notification_targets`, channels
by name, kind and host; each such field also lists, item by item, whom it names (`before_refs`, `after_refs`:
`member:<user id>`, `channel:<id>`). The approval page names them again with the rights of the person looking at it,
when it loads: members by name and full email address if that person may read the members (`members:read`), else
masked as in the diff, and channels by name, kind and host. Those names are only in the answer of
`GET /api/v1/approvals/{id}`, `/approve` and `/deny` (`resolved`, browser session only); the tool result,
`get_approval` and the stored approval keep the requester's diff. The page shows the whole rule of an alert.
`get_approval` reports a test send's deliveries with `kind`, `status` and `error` only.

### Inviting members over MCP

Member and access management stays in the web UI, with one exception: `invite_member` asks for someone to be invited
(`email`, `role`, optional `sites` with a site role each). It never invites by itself:

- it is always T2, also for a connection with `write_mode` `direct` or `write_without_confirmation`: an agent or a
  person in a chat can only ask. It is not a step of `apply_config_plan` or a change of `propose`;
- it needs `members:invite` (owners and admins; `members:manage` includes it) and the organization's MCP policy tick
  Invite members, off by default. The server must send email (SMTP), else the tool is not offered;
- the role is at most `admin` and at most the role of the one who asks and of the one who approves, so never `owner` or
  `billing`;
- the approval page shows adnek's own diff (address, role, site roles). The person who approves needs `members:manage`,
  a browser session and a fresh sign-in; adnek then invites in their name and emails the invitation, never earlier.
  The requesting client never sees the invitation link: `get_approval` reports the invitation id, address, role and
  expiry. The invitation counts towards the 50 invitations per organization per day and is audited as
  `invitation.created` with `details.via` `mcp_approval`.

There is no tool to change roles, remove members, or create service accounts or tokens.

### Connecting autonomous agents

For an agent that runs on its own (a scheduled digest, a monitoring bot, one agent of a group such as Paperclip), use
**Settings › Security › AI access › Connect an agent** instead of a personal token. It creates one service account of
kind `agent` per agent ([agent accounts](sso-and-users.md#agents)) and a read-only token (`stats:read`, plus
`visits:read` only if you tick visitor-level data and the MCP policy allows it). **Agents use MCP only:** their tokens
work on `/mcp`, `/mcp/readonly` and stdio, where the organization's MCP policy, data classes and the token's
restrictions apply; the REST API refuses them with `403` and problem type `agent_mcp_only`. Their scopes are limited to
the areas of the MCP ceiling (`stats:read`, `visits:read`, `config:write`, `sites:create`, `sites:manage`,
`alerts:write`, `members:read`, `audit:read` and what they include); anything else, such as `shares:manage` or
`ingest:write`, answers `422`.

1. **Agent:** name, an optional group label (`paperclip`; agents of one group are listed together), the role (Viewer or
   Analyst) and a supervisor, the member who answers for the agent. Only members whose own role covers the agent's are
   offered.
2. **Access:** the endpoint, `/mcp/readonly` (recommended, `write_mode` `read`) or `/mcp` with `write_mode`
   `propose`; the websites and apps it may read (selected by default); the data classes: visitor-level data (off by
   default), commerce data and error texts (on; off adds them to `deny_classes`); optional calls per minute and per
   day (restrictions per token, above); optional allowed networks; and the lifetime: 30 or 90 days. **Never expires** is
   offered to owners and admins for each agent, whatever the organization's policy on non-expiring service tokens
   (which still applies to other service tokens); AI access then marks the agent with a permanent warning. Creating
   it needs a fresh sign-in and is audited (`token.created` with `never_expires`, `expires_at`, the scopes, sites and
   restrictions).
3. **Result:** the MCP URL and the token, shown once, with configuration for Claude Code, other HTTP clients and stdio.
   The snippets read the token from the `ADNEK_TOKEN` environment variable, so it never sits in a config file.

**Settings › Security › AI access** (owners and admins) lists every member's connected apps (OAuth grants: app, person,
access, last use) and every agent (group, supervisor, expiry, last use), with their activity from the audit log
(`mcp.tool_called`; per app or agent via *Show activity*). *Edit restrictions* replaces the MCP restrictions of an
agent's tokens (fresh sign-in) or of one of your own connected apps (others' connections can only be disconnected).
Tokens of an agent with the same restrictions are edited together, and tokens a save missed are named and retried
alone; tokens with different restrictions are edited one at a time.
*Disconnect* and *Revoke* stop one credential on its next request; **Revoke all AI access** (fresh sign-in)
disconnects every app connected to `/mcp` and revokes every agent token at once, audited as `ai_access.revoked_all`.
The agents stay and can get new tokens. Personal tokens, other service tokens (also those with MCP restrictions) and
apps connected to the REST API stay; revoke them one by one. Changing the restrictions of one of your own connected
apps needs a fresh sign-in, as loosening them widens what the app may do. API: `GET /api/v1/orgs/{org_id}/oauth-grants`,
`DELETE /api/v1/orgs/{org_id}/oauth-grants/{id}` (`tokens:manage`), `POST /api/v1/orgs/{org_id}/ai-access/revoke-all`
(`tokens:manage` and `service_accounts:manage`, session only), and `grant_id` on the audit log.

*Edit…* on an agent changes its supervisor, group and allowed networks (fresh sign-in; `PATCH
/api/v1/orgs/{org_id}/service-accounts/{id}` with `supervisor_user_id`, `group`, `allowed_cidrs`, where `[]` allows any
network). Every other change of an agent (name, role, visitor data, enabling it) needs a fresh sign-in too; disabling
it does not. A token used from outside the agent's allowed networks is refused with `403` and problem type
`network_not_allowed` (it does not count as an invalid token for rate limiting). An agent whose supervisor left the organization, was disabled or no longer holds the agent's role is
**suspended** ([details](sso-and-users.md#agents)): AI access shows *Suspended – no supervisor* and the list endpoint
`unsupervised: true`; its token is refused over REST with `403` and problem type `agent_unsupervised`, on `/mcp` with
`403` and a body starting `agent_unsupervised:`, and by `adnek mcp --stdio` with that error, until an owner or admin
assigns a supervisor with *Assign a supervisor…*. A suspended token does not count as a wrong guess towards the limit
of invalid tokens per address.

#### OAuth client credentials for headless agents

Instead of a long-lived token, an agent can get an **OAuth client** (the MCP extension *OAuth Client Credentials*):
choose *Sign-in* › *OAuth client with a public key* (recommended) or *OAuth client with a secret* in step 2 of *Connect
an agent*. The client has exactly what a token of the agent would have (scopes, websites and apps, restrictions,
lifetime, allowed networks, supervision), but it is never sent to `/mcp` itself. The agent asks the token endpoint for an
access token that lasts 15 minutes and asks again when it gets `401`:

```sh
curl https://analytics.example.com/oauth/token \
  -u "adkc_…:$ADNEK_CLIENT_SECRET" \
  -d grant_type=client_credentials \
  -d resource=https://analytics.example.com/mcp
```

- **Client authentication:** `private_key_jwt` (RFC 7523: `client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer`
  and a `client_assertion` signed with the agent's private key; `iss` and `sub` are the client ID, `aud` is the issuer
  `https://analytics.example.com` (not the token endpoint), `exp` at most one hour ahead, and a `jti` that is never
  reused) against the public keys you registered (a JWK Set of RSA ≥ 2048 bits, EC P-256/P-384 or Ed25519 keys; adnek
  stores no private key), or the client secret by HTTP Basic (`client_secret_basic`) or in the body
  (`client_secret_post`). The secret is shown once.
- **Resource:** `/mcp` (default) or `/mcp/readonly` (the token then gets `write_mode` `read` on both endpoints). The REST
  API is refused with `invalid_target`, and an agent token presented there gets `401`: agents use MCP only.
- **Scope:** optional, may narrow the client's scopes (`invalid_scope` beyond them).
- **Errors:** a wrong secret or assertion, or a revoked or expired client, answer `401 invalid_client`; a suspended
  agent, a request from outside its allowed networks or an organization with MCP turned off answer `400
  unauthorized_client`.
- The tokens are signed, not stored, and need `ADNEK_SECRET_KEY` (without it the server does not offer the grant).
  Every use checks the client as it is now, so revoking it, disabling or suspending the agent, a change of its
  restrictions or allowed networks, and *Rotate credential* (a new secret or new public keys; the client ID stays)
  take effect on the next call, also for tokens already issued.
- In AI access, agents with a client show *OAuth client*; *Rotate credential of …* and *Revoke…* manage it. API: `POST
  /api/v1/orgs/{org_id}/service-accounts/{id}/tokens` with `"oauth_client": {}` (secret) or `"oauth_client": {"jwks":
  {…}}`, which answers `client_id` and `client_secret` instead of `token`; `POST
  …/tokens/{token_id}/rotate` with `{}` or `{"jwks": {…}}` (both session only, fresh sign-in). The token list shows the
  client by its `oauth_client_id` and `client_auth`. Audit: `token.created`, `token.client_rotated` and
  `oauth.client_credentials` (each token issued or refused, with the client ID and the reason).

#### Enterprise-managed authorization (ID-JAG)

Organizations that sign in with an OIDC identity provider can let it decide which AI clients its members use with
adnek (the MCP extension *Enterprise-Managed Authorization*): with *Accept identity assertion grants* on the
organization's [single sign-on connection](sso-and-users.md#single-sign-on-oidc-and-saml), a client exchanges the
member's sign-in at the identity provider for an Identity Assertion JWT Authorization Grant (ID-JAG, RFC 8693 token
exchange with audience `https://analytics.example.com`) and presents it at adnek's token endpoint:

```
POST /oauth/token
grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer&assertion=<ID-JAG>
  &client_id=<client>&client_assertion_type=…&client_assertion=<private_key_jwt>
```

adnek checks the ID-JAG's `typ` (`oauth-id-jag+jwt`), that its issuer is the identity provider of a connection with the
setting on, its signature against that provider's published keys, `aud` (adnek's issuer), `exp` (at most one hour ahead),
`iat`, `jti`, that `client_id` is the client that authenticates, and the `resource` (`/mcp` or `/mcp/readonly`; never
the REST API). Each ID-JAG is exchanged once: its issuer and `jti` are remembered until it expires, and a second
exchange answers `invalid_grant`. The subject must be linked to a member by an earlier single sign-on; no account is created. The access
token (1 hour, no refresh token: the client asks the identity provider for a new ID-JAG) acts as that member with the
scopes of the ID-JAG that the member's role holds and the organization's MCP scope ceiling covers, as on the consent
screen. There is no consent screen. The connection appears under Connected apps and AI access like any other and can be
disconnected there; removing the member ends it. The client must authenticate: a client metadata document with
`"token_endpoint_auth_method": "private_key_jwt"` and its public keys inline in `jwks` (public clients get `401
invalid_client`).

Two-step verification and single sign-on: the ID-JAG's `amr` and `acr` claims count as for a browser sign-in through
the connection (its *two-step verification* setting): with evidence of a second factor at the identity provider, or with
*trust*, the token counts as two-step verified in this organization, so *Require two-step verification* is met without
a second factor in adnek; with *require*, an ID-JAG without that evidence is refused. Every exchange counts as a single
sign-on of the member to the organization, so where single sign-on is required the member's MCP connections keep working
while the identity provider keeps issuing ID-JAGs (the 7 days count from the last sign-in or exchange).

Refusals answer `invalid_grant` (the ID-JAG), `invalid_target`, `invalid_scope` or `access_denied` (not a member, or
the organization does not allow it; the description names why: `role`, `mfa_required`, `mcp_disabled`,
`client_not_allowed` or `no_scopes`) and are audited as `oauth.id_jag_refused` with the reason; so are failed client
authentications on this grant (`invalid_client`, at most 5 entries per minute and address, never the assertion). Issued
tokens are audited as `oauth.id_jag_exchanged`, with the assurance level the identity provider vouched for.

The authorization server metadata (`/.well-known/oauth-authorization-server`) lists `client_credentials` and
`urn:ietf:params:oauth:grant-type:jwt-bearer` in `grant_types_supported` when they are available,
`private_key_jwt`, `client_secret_basic` and `client_secret_post` in `token_endpoint_auth_methods_supported` with the
signing algorithms, and `urn:ietf:params:oauth:grant-profile:id-jag` in `authorization_grant_profiles_supported`
(never which identity providers are trusted).

### Embed adnek in your app

The users of your own app can chat with *their* data, for example a merchant of your shop platform asking about their
shop, through the language model your app already uses. adnek never sees your users: your backend asks adnek for a
short-lived **embed token** (`adke_…`) per chat session, and your app's model calls `https://analytics.example.com/mcp/embed`
with it. Every query of that token is filtered to one value of one dimension, the **subject** (for example your
customer id), on the server, whatever the model asks for.

1. **Send the subject from your backend.** The filter works on a *trusted dimension*: a custom property whose key
   starts with `srv_` (`srv_customer_id`). adnek accepts these only on events sent to
   `POST /api/v1/ingest/events` with an ingest token, a service token with `ingest:write`
   ([server-side tracking](tracking/server-side.md#credentials)); the browser tracker, apps with a publishable key and
   every other tracking endpoint cannot set them (`400` on `/api/v1/ingest/events`, dropped elsewhere), so a visitor can
   never claim someone else's subject. Send the visitor's `ip` and `ua` along, so the event joins their visit:

   ```sh
   curl https://analytics.example.com/api/v1/ingest/events \
     -H "Authorization: Bearer $ADNEK_INGEST_TOKEN" -H 'Content-Type: application/json' \
     -d '{"site":1,"type":"event","name":"report_viewed","url":"https://app.example.com/reports",
          "ip":"203.0.113.7","ua":"Mozilla/5.0 …","props":{"srv_customer_id":"c-42"}}'
   ```

   The profile filters on `props.srv_customer_id` (the actions that carry the property, and the visits that contain
   one) or on `visit_props.srv_customer_id` (whole visits: every action of a visit in which your backend sent it).

   > **One subject per visit.** A visit in which actions carry two different values of the property (two of your
   > customers behind one address and browser, or backend events that share a visitor) belongs to neither: an embed
   > token's queries leave it out completely, so no subject ever sees another one's actions or visit details such as
   > country or entry page. An event with `srv_` properties but without both `ip` and `ua` (a backend job, not a
   > visitor's request) gets a visitor of its own, derived from its `srv_` values and the day instead of your backend's
   > address, so your customers' backend events never share a visit. Send `ip` and `ua` whenever the event belongs to a
   > visitor's request; without them it does not join the visitor's browser visit.

   Events stored before your adnek version accepted `srv_` properties only from backends (or on the day after that
   upgrade, while older servers may still have run) may carry browser-sent ones: when you save a profile whose property
   has such events, adnek warns you (`legacy_data: "found"` in the answer); when it cannot check in time it warns too
   (`legacy_data: "unknown"`). Filter on a key you start sending now, or make sure the older data came from your
   backend.
2. **Create an embed profile** (Settings › Security › AI access › *New embed profile*; owners and admins, with a fresh
   sign-in): a name, the websites and apps (1-100), the filter dimension (`props.srv_…` or `visit_props.srv_…`; anything
   else is refused), the tools (`query`, `get_timeseries`, `get_anomalies`, `render_chart`; `compare` is `query` with
   `compare_from` and `compare_to`), the data classes (aggregates always, commerce data such as revenue and orders optionally; visitor data
   and error texts never), the token lifetime (default 15 minutes, at most 60) and the calls per minute per subject
   (default 20). AI access lists each profile with its last use (to the minute). API: `GET` and `POST /api/v1/orgs/{org_id}/embed-profiles`, `PATCH …/{id}` (`ai:configure`; every change
   in a browser session with a fresh sign-in, except `{"enabled": false}`), audited as `embed_profile.created` and
   `embed_profile.changed`.
3. **Create a service token with `embed:mint`** for your backend (Settings › Organization › Service accounts; the
   account's role must cover the profile's websites and apps). Only service tokens can hold it: personal tokens, OAuth
   apps and agents cannot.
4. **Mint a token per chat session** in your backend, for the signed-in user: `POST /api/v1/embed-tokens` with the
   profile and the subject, nothing else (any other field is `422`). Everything else comes from the profile, so a leaked
   mint token cannot mint wider tokens. A subject is 1-128 letters, digits and `. _ : @ -`. At most 300 tokens per minute
   per service token (`429` with `Retry-After`); each is audited as `embed_token.minted` with a keyed hash of the
   subject.

   ```js
   // Node.js (18+), in your backend
   export async function adnekEmbedToken(customerId) {
     const res = await fetch('https://analytics.example.com/api/v1/embed-tokens', {
       method: 'POST',
       headers: { Authorization: `Bearer ${process.env.ADNEK_MINT_TOKEN}`, 'Content-Type': 'application/json' },
       body: JSON.stringify({ profile_id: 3, subject: customerId }),
     })
     if (!res.ok) throw new Error(`adnek embed token: ${res.status}`)
     return res.json() // { token: "adke_…", expires_at, mcp_url }
   }
   ```

   ```go
   // Go, in your backend
   func adnekEmbedToken(ctx context.Context, customerID string) (string, error) {
   	body, _ := json.Marshal(map[string]any{"profile_id": 3, "subject": customerID})
   	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://analytics.example.com/api/v1/embed-tokens", bytes.NewReader(body))
   	if err != nil {
   		return "", err
   	}
   	req.Header.Set("Authorization", "Bearer "+os.Getenv("ADNEK_MINT_TOKEN"))
   	req.Header.Set("Content-Type", "application/json")
   	res, err := http.DefaultClient.Do(req)
   	if err != nil {
   		return "", err
   	}
   	defer res.Body.Close()
   	if res.StatusCode != http.StatusCreated {
   		return "", fmt.Errorf("adnek embed token: %s", res.Status)
   	}
   	var out struct {
   		Token string `json:"token"`
   	}
   	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
   		return "", err
   	}
   	return out.Token, nil
   }
   ```

5. **Give the token to your app's model** as the MCP server's bearer token, for example with the OpenAI Responses API:

   ```json
   {"tools": [{"type": "mcp", "server_label": "analytics", "server_url": "https://analytics.example.com/mcp/embed",
               "headers": {"Authorization": "Bearer adke_…"}, "require_approval": "never"}],
    "input": "How many visits did my shop get last week compared to the week before?"}
   ```

   Keep the token in your backend and the model's tool configuration, never in the user's browser, and mint a new one
   when it expires.

On `/mcp/embed`:

- only embed tokens work, and embed tokens work nowhere else (`/mcp`, `/mcp/readonly` and the REST API answer `401`);
- `tools/list` holds only the profile's tools that the minting token may use under the organization's MCP policy
  (a tool left out is refused when called). The websites and apps come from the token: leave out `site_ids` and
  `site_id` (they default to the profile's; a profile with several needs `site_id` on `get_timeseries` and
  `get_anomalies`), and any other site is `not found`;
- every query, its comparison period and the baseline weeks of `get_anomalies` are filtered to the subject: a filter or
  breakdown on the dimension in the arguments is added to it, never instead of it, so another subject's data stays out
  of reach. Visitor-level fields and the denied data classes are refused, and so are `visitor_type` and `visit_number`
  (they count a visitor's earlier visits for every subject);
- each subject has its own calls per minute; a call over it is refused with the time to wait;
- what the calls read counts against the minting service token's daily read budget (`read_bytes_per_day`, see
  [Cost budget](#mcp-connect-claude-chatgpt-and-other-ai-clients)), shared by all the chat sessions it minted and its own
  calls; once it is used up every call is refused until the window ends. Its call limits (`per_min`, `per_day`) do not
  apply to embed tokens;
- the token acts with the rights of the service token that minted it, narrowed to that token's own MCP restrictions
  (denied data classes, longest period, toolsets) and to the profile as it is at the time of each call: websites and
  apps in the trash drop out (a token left without one is refused with `401` and the reason, minting answers `409`
  `embed_profile_no_sites`); disabling the profile, removing a tool, a class or a site from it, or revoking the minting token takes
  effect on the next call. Turning MCP off for the organization stops embed tokens too;
- every call writes `mcp.tool_called` with credential type `embed`, the minting token as credential, `embed_profile_id`
  and `embed_subject`, a keyed hash of the subject (never the subject).

Embed tokens are signed with a key derived from `ADNEK_SECRET_KEY`; without it minting answers `503`
([configuration](configuration.md#without-a-secret-key)). When you rotate the key, keep the old one in
`ADNEK_SECRET_KEY_PREVIOUS`: tokens signed with it before the rotation (when a server first ran with the new key, or
`ADNEK_SECRET_KEY_PREVIOUS_UNTIL`) still work until they expire, so open chat sessions continue (a token lives at most
60 minutes); restarts do not extend that ([rotating the secret key](configuration.md#rotating-the-secret-key)).

## Command-line client (`adnek` CLI)

The `adnek` binary is also a client for the REST API of any instance: no database access, just a URL and a token
(Settings › API tokens, or a service-account token). Get the binary from the release page or run it from the image
(`docker run --rm -e ADNEK_URL -e ADNEK_TOKEN ghcr.io/adnek-com/adnek:<version> sites list`, e.g. `0.0.1`; from 1.0 also `:1`).

```sh
# Log in once: the token comes from stdin (or ADNEK_TOKEN), is checked against GET /api/v1/sites and saved with
# the URL to <user config dir>/adnek/cli.json (mode 0600). ADNEK_URL / ADNEK_TOKEN override the saved login.
adnek login --url https://analytics.example.com          # paste the token, or: echo "$TOKEN" | adnek login --url …
adnek sites list
adnek query --site 1 --metrics visitors,visits,pageviews --dimensions page --from 2026-11-01 --to 2026-11-30
adnek query --site 1 --metrics visitors --interval day --filter "country in DE,AT" --format csv > daily.csv
adnek export --site 1 --metrics visitors,pageviews --dimensions page --format xlsx -o pages.xlsx
adnek goals list --site 1
adnek goals create --site 1 --name Signup --match path_equals --value /welcome --revenue 9.90   # prints the id
adnek realtime --site 1                                   # visitors now, top pages/channels/countries
adnek logout
```

- `query` takes the body of `POST /api/v1/query`: metric and dimension ids from `GET /api/v1/catalog`, `--from`/`--to`
  (default: the last 30 days including today), `--interval hour|day|week|month`, `--timezone`, `--limit` and
  repeatable `--filter "dimension op value"` (`eq`, `neq`, `contains`, `not_contains`, `starts_with`, `in`, `not_in`;
  `in`/`not_in` take a comma list). `--format table` (default), `csv` or `json` (the API response as is).
- `export` writes the file of `POST /api/v1/query/export` (`csv`, `tsv`, `xlsx`; at most 10,000 rows, a warning on
  stderr when cut) to `-o FILE` or stdout.
- Every command has `-h`. Exit codes: `0` ok, `1` error (server, network, invalid query), `2` usage, `3` not logged
  in, token rejected or missing a permission (401/403), `4` not found (404). Errors go to stderr, data to stdout.

**Annotate deploys from CI.** A service-account token with `annotations:write` (and `stats:read`) puts a marker on
every chart of the site:

```yaml
# GitHub Actions, after the deploy step
- name: Annotate deploy in adnek
  env:
    ADNEK_URL: https://analytics.example.com
    ADNEK_TOKEN: ${{ secrets.ADNEK_TOKEN }}
  run: docker run --rm -e ADNEK_URL -e ADNEK_TOKEN ghcr.io/adnek-com/adnek:0.0.1 annotate --site 1 --note "Deploy ${GITHUB_SHA::7}"
```

`annotate` takes `--day` (default today), `--end-day` for a range and `--private` (only the token's owner sees it).

## Alerts and webhooks

Alerts (Settings › Site › Alerts) watch one metric of a site per complete hour, day or week in the site's time zone
and notify org members by email and **notification channels** (Settings › Organization › Notification channels):
Slack and Microsoft Teams incoming webhooks, and generic webhooks. An alert sends once when its condition starts to
hold (`alert.fired`) and once when it stops (`alert.resolved`); "Send test" sends `alert.test`. Scheduled reports
go by email only. Messages carry aggregated figures only, never visitor-level data.

### Alert conditions

| Type (UI) | `condition` | Fires when | `threshold` |
|---|---|---|---|
| A number crosses a line | `above`, `below` | the value of the last complete period is above or below the threshold | the line |
| | `change_pct_up`, `change_pct_down` | the value rose or fell vs the previous period by at least the threshold | percent (percentage points for percent metrics such as `bounce_rate`) |
| A number looks unusual | `unusual` | the value leaves the range expected from the same weekday of recent weeks | the sensitivity *k* (0–10, 3 is a good start) |
| Tracking stops | `tracking_stopped` | the site received no event at all for *threshold* hours | hours, 1–72 (the UI suggests 6) |
| New errors | `new_error_group` | error groups were first seen in the last complete period, came back after 14 or more silent days, or resolved groups regressed in it; ignored groups never alert ([error tracking](tracking/errors.md#alerts-webhooks-api-and-mcp)) | – (plays no part) |

**Unusual** works with any metric and period. The baseline is the same period of the week in each of the last
`baseline_weeks` weeks (4–8, default 6): the same weekday for daily alerts, the same hour of the same weekday for
hourly alerts, the previous weeks for weekly alerts. The expected range is the median of those periods ± the larger of
*k* × the scaled median absolute deviation (MAD × 1.4826, so *k* reads like a z-score) and `min_change`, the smallest
difference that counts, in the metric's unit (required, more than 0; the UI suggests 10, 5 pp for percent metrics,
30 s for durations). The median and MAD ignore a single odd week (an outage, a campaign), and `min_change` keeps
small or very steady websites from alerting on tiny moves. Periods before the site's first event are left out; with
fewer than 4 baseline periods the alert waits. Messages show the actual value, the expected range and the typical
value (the median).

**New errors** watches the whole website or app (no `filter`; `metric` and `threshold` play no part). It sends one
message for every complete period with new or regressed error groups, listing up to 10 of them (type, message,
events) and how many more there are; quiet periods send nothing and there is no "back to normal". A group is new when
its first exception within the last 90 days lies in the period, or when it comes back in the period after 14 days
without an exception; a resolved group counts when its first regressing
exception after it was resolved lies in it (an exception of the resolving release, of a release first seen
afterwards, or without a release; exceptions of older releases in between stay resolved and change nothing). Ignored
groups never count. Webhook payloads add `error_groups` (`fingerprint`, `type`, `message`, `events`, `kind` `new` or
`regressed`, `release`; type, message and release are untrusted text sent by the website, backend or app) and
`more_error_groups`.

**Tracking stops** watches the whole website or app (no `filter`; `metric` and `period` play no part) and is checked
every 5 minutes. It sends "Tracking stopped" once when the last event is *threshold* hours old and "Tracking resumed"
once when events arrive again, never in between, and it does not fire before the site's first event. Choose more hours
than the quietest stretch of the site, such as the night of a small website. `last_value` is the hours since the last
event.

adnek posts only over `https` to public internet addresses (the resolved address is checked when connecting, so
DNS tricks cannot reach private networks), follows no redirects and gives up after 10 seconds. A `2xx` answer is a
delivery; `408`, `429`, `5xx` and network errors are retried after 1 min, 5 min, 30 min and 2 h (5 attempts); other
answers fail at once. Every attempt is in the delivery log (`GET /api/v1/orgs/{id}/deliveries?alert_id=…`).

### Webhook payload

`POST` with `Content-Type: application/json`, `User-Agent: adnek-Notifications/1` and:

| Header | Value |
|---|---|
| `adnek-Event` | `alert.fired`, `alert.resolved` or `alert.test` |
| `adnek-Delivery` | Event id, the same on retries: use it to drop duplicates |
| `adnek-Signature` | `t=<unix seconds>,v1=<hex HMAC-SHA256 of "<t>.<raw body>" with the channel's signing secret>` |

```json
{
  "id": "evt_6f1c2b0e9d3a4c5b6a7f8e9d",
  "type": "alert.fired",
  "created_at": "2026-12-10T08:10:00Z",
  "org": { "id": 1, "name": "Acme" },
  "site": { "id": 3, "name": "Shop", "domain": "shop.example" },
  "alert": {
    "id": 9, "name": "Traffic drop", "metric": "visits", "filter": "country==DE",
    "period": "day", "condition": "below", "threshold": 100,
    "rule": "Visits below 100 per day"
  },
  "period": { "start": "2026-12-08T23:00:00Z", "end": "2026-12-09T23:00:00Z" },
  "value": 87,
  "previous_value": 412,
  "url": "https://adnek.example/sites/3?from=2026-12-09&to=2026-12-09&f=country%3D%3DDE"
}
```

`condition` is one of the [alert conditions](#alert-conditions). `unusual` alerts add `alert.baseline_weeks`,
`alert.min_change` and `"expected": { "typical": 1000, "low": 820, "high": 1180 }` (absent while the history is too
short); `previous_value` is 0 for them. `tracking_stopped` alerts add `last_event_at` (the site's latest event), their
`value` is the hours since it, and `period` runs from that event to the check. The signing secret (`whsec_…`) is shown once when the channel is
created or its secret is rotated.

### Verifying the signature

Compute the HMAC over the **raw** request body before parsing it, compare in constant time and reject old
timestamps (replays):

```js
// Node.js (18+), e.g. an Express route with express.raw({ type: 'application/json' })
import { createHmac, timingSafeEqual } from 'node:crypto'

export function verifyAdnek(rawBody, header, secret, toleranceSeconds = 300) {
  const parts = Object.fromEntries(header.split(',').map((p) => p.split('=', 2)))
  const t = Number(parts.t)
  if (!t || Math.abs(Date.now() / 1000 - t) > toleranceSeconds) return false
  const expected = createHmac('sha256', secret).update(`${t}.`).update(rawBody).digest()
  const got = Buffer.from(parts.v1 ?? '', 'hex')
  return got.length === expected.length && timingSafeEqual(got, expected)
}
```

```python
# Python 3
import hashlib, hmac, time

def verify_adnek(raw_body: bytes, header: str, secret: str, tolerance: int = 300) -> bool:
    parts = dict(p.split("=", 1) for p in header.split(","))
    t = int(parts.get("t", "0"))
    if abs(time.time() - t) > tolerance:
        return False
    expected = hmac.new(secret.encode(), f"{t}.".encode() + raw_body, hashlib.sha256).hexdigest()
    return hmac.compare_digest(expected, parts.get("v1", ""))
```

Slack receives `{"text": …}` (mrkdwn) and Microsoft Teams an Adaptive Card 1.4 message; both are unsigned, because
their webhook URL is the secret (stored encrypted, never shown again).

<a id="event-webhooks-goal-reached-and-orders"></a>

### Event webhooks: goal reached, orders, refunds and error groups

Settings › Site › **Webhooks** subscribes a notification channel to a site's events: `goal.reached` posts once per visit and goal (all goals or
chosen ones), `error_group.new` and `error_group.regressed` once per new error group (again when a group comes back
after 14 days without an exception) and per regression of a resolved one (kind `error_group`; checked every 5 minutes,
ignored groups never post), `order.created` once per order id and visitor (a reloaded thank-you page posts once; the same id
from another visitor is another order), `refund.created` once per booked [refund](tracking/README.md#refunds) (order and
refund id; refunds that are dropped post nothing). The ingest worker matches events as they are written, so a post
leaves within about a minute of the hit; delivery is **at least once** with the retries above. `adnek-Delivery` and
`Idempotency-Key` carry the event's stable id (the same on retries and if the worker processes a batch twice): drop
duplicates by it. Signature and headers are the same as for alerts; "Send test" posts a sample event (an id
starting `evt_test_`). Payloads carry no visitor id, session id, IP or city:

```json
{
  "id": "evt_5f365f7f13804c2a9b1e0d7c6a5b4f3e",
  "type": "goal.reached",
  "created_at": "2026-12-10T21:49:12Z",
  "occurred_at": "2026-12-10T21:49:05Z",
  "org": { "id": 1, "name": "Acme" },
  "site": { "id": 3, "name": "Shop", "domain": "shop.example", "currency": "EUR" },
  "goal": { "id": 7, "name": "Signup", "value": null },
  "page": { "path": "/signup" },
  "visit": {
    "channel": "search", "referrer_host": "www.google.com", "utm_source": "", "utm_medium": "",
    "utm_campaign": "", "country": "DE", "device_type": "mobile"
  },
  "url": "https://adnek.example/sites/3?from=2026-12-10&to=2026-12-10"
}
```

`order.created` has `"order": {"id", "revenue", "subtotal", "tax", "shipping", "discount", "items": [{"sku", "name",
"category", "price", "quantity"}]}` (site currency) instead of `goal` and `page`. `refund.created` has `"refund":
{"order_id", "refund_id", "amount"}` (`refund_id` empty without one; `amount` positive, in the site currency, the whole
order's revenue for a full refund) and the refunded order's `visit`; `occurred_at` is when adnek booked the refund and
`url` opens the order's day, where revenue drops. `error_group.*` has `"error_group": {"fingerprint",
"type", "message", "source", "events", "first_seen", "first_release", "last_release", "state"}` (type, message and releases
are untrusted text) and an empty `visit`. API: `GET|POST
/api/v1/sites/{id}/webhooks`, `PATCH|DELETE …/webhooks/{webhookId}`, `POST …/{webhookId}/test`, log:
`GET /api/v1/orgs/{id}/deliveries?webhook_id=…`.

**Do not act on these payloads as facts.** Goals, orders and refunds are reported through the
public tracking endpoint, so anybody can send a made-up order, refund or goal for your site. A valid `adnek-Signature` only
proves that adnek sent the post, not that the order exists or was paid: never ship goods, grant access or book
revenue from an `order.created` or `refund.created` webhook; check the order in your shop system first. One webhook gets at most
`ADNEK_WEBHOOK_MAX_PER_HOUR` deliveries (default 500) in any hour; further events of that hour are dropped and show as
one failed row ("Dropped N events in this hour") in its delivery log ([Abuse limits](configuration.md#abuse-limits)).

### Exports and PDF reports

Every report's Share menu downloads its table as **CSV, Excel (.xlsx) or TSV**: the server runs the report's own
query again and streams every row (up to 10,000; `X-adnek-Truncated: true` when cut) with a header row of display
names. Scripts call the same endpoint with any `runQuery` body:

```sh
curl -H "Authorization: Bearer $ADNEK_TOKEN" -H 'Content-Type: application/json'   'https://adnek.example/api/v1/query/export?format=xlsx&name=pages'   -d '{"site_ids":[3],"from":"2026-11-01","to":"2026-11-30","metrics":["visitors","pageviews"],"dimensions":["page"]}' -o pages.xlsx
```

**Download PDF** (reports and dashboards) and scheduled reports with **Attach PDF** render an A4 PDF on the server:
key figures with their change, a chart over time against the previous period and top lists
(`POST /api/v1/sites/{id}/report.pdf`, blocks `kpis`, `chart`, `top`; aggregate data only). AI clients get the same
files with the MCP tool `export_report` ([Charts, exports and the chart app](#charts-exports-and-the-chart-app)).

## Embedding a public dashboard

A dashboard can be published as a read-only page: open it, **Share › Share publicly…** (needs the `shares:manage`
permission: Owner, Admin, Analyst, site admins and site analysts; never granted to OAuth apps). Choose:

- **Period**: a rolling preset (Today, Last 7/30/90 days, This month, Last month, Last 12 months), resolved in the
  site's time zone each time the page loads, or the fixed range you are looking at.
- **Comparison** (previous period, same period last year, off) and whether the current **filters** apply. The viewer
  cannot change any of them.
- **Expiry** (7, 30, 90 days, 1 year or never) and **embedding**: the origins that may show the page in an iframe.

The link is `https://analytics.example.com/share/d/adkd_…`. **The URL is the secret**: anyone who has it sees the
dashboard, so share it like a password-protected document. adnek stores only its SHA-256, so it is shown once; revoke
it in the same dialog (it stops working at once on that server, within 60 seconds on every other replica).

```html
<iframe src="https://analytics.example.com/share/d/adkd_…" title="Website statistics"
        width="100%" height="800" style="border:0" loading="lazy" referrerpolicy="no-referrer"></iframe>
```

- **Framing** is allowed only for the listed origins (`https://example.com`, `https://*.example.com`, or
  `http://localhost:<port>` for development): the page is served with `Content-Security-Policy: frame-ancestors
  <your origins>`, otherwise `frame-ancestors 'none'`. Your own site's CSP needs `frame-src https://analytics.example.com`.
- The page shows totals, charts and top lists only. It can never show visitor ids, single visits or the visits log:
  the public endpoint always runs without visitor-level access.
- Data comes from `GET /api/v1/public/dashboards/<token>` (no credential, same origin as the page): cached for 60
  seconds, limited to 60 requests per minute per client address, and counted against your organization's query limit.
  It sends `X-Robots-Tag: noindex`; the page sends no referrer.
- Light and dark follow the viewer's system setting.
- Role-split deployments: embedding needs the `web` role to reach Postgres (it reads the link's origins); a web-only pod
  serves the page with `frame-ancestors 'none'`.

## What has been verified

- The MCP `initialize` and `tools/list` calls above answered `200` with a `stats:read` service-account token, `401`
  without one.
- CLI (2026-12-11, dev instance): `login` (token from stdin, rejected token not saved), `sites list`, `query`
  (table, csv, json, `--filter`, `--interval day`), `export --format xlsx` (a valid Excel 2007+ file), `goals create`/`list`,
  `annotate` and `realtime` ran against a live server with four test pageviews; an unknown metric exited 1, an unknown
  site 4, a bad token 3, a missing flag 2. `cmd/adnek/client_test.go` covers the same against `httptest`.
