# REST API and command-line client

This page is for developers and operators who automate adnek: the REST API, the `adnek` command-line client, file
exports and public dashboards. The web UI, the REST API and the [MCP server for AI clients](mcp.md) answer from the same
metrics, dimensions, filters and access rules, so a metric means the same everywhere.

`https://analytics.example.com` stands for your adnek instance (`ADNEK_BASE_URL`) throughout.

## Make your first request

1. Create a token: a personal token under Settings › API & apps › API tokens, or a service token under Settings ›
   Members › Service accounts (or `adnek token create` on the server). Give it `stats:read` to read reports.
2. Call the query endpoint:

```sh
curl -s https://analytics.example.com/api/v1/query \
  -H "Authorization: Bearer $ADNEK_TOKEN" -H 'Content-Type: application/json' \
  -d '{"site_ids":[1],"from":"2026-12-01","to":"2026-12-31","metrics":["visitors","pageviews"],"dimensions":["page"]}'
```

`GET /api/v1/catalog` lists every metric and dimension id you can use.

## Reference and conventions

- **Reference.** The OpenAPI 3.1 spec is generated from the code. Every instance serves interactive docs at
  `/api/docs`, and `adnek openapi` prints the spec ([`api/openapi.json`](../api/openapi.json) in the repository).
- **Format.** JSON, `snake_case`, [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details for errors.
- **Versions.** Everything is under `/api/v1`. Breaking changes come only in a new version, announced with
  `Deprecation` and `Sunset` headers.

### Tokens

Send `Authorization: Bearer <token>` with a personal token (`adkp_…`) or a service token (`adks_…`).

- A token is bound to one organization and optionally to some websites and apps (`site_ids`; omit it for all, an empty
  list is `422`). A token restricted to some websites and apps can read organization data but change nothing
  organization-wide (members, invitations, organization settings, all-sites segments, dashboards and calculated
  metrics), and it cannot add websites or apps: that answers `403 site_restricted`. Organization-level reads that
  need a manage or write permission are refused the same way: API tokens, service accounts, embed profiles, data
  export settings, the trash, and the organization-wide notification recipients and delivery log.
- It carries scopes such as `sites:read`, `stats:read`, `visits:read` (visitor-level data), `config:write` and
  `ingest:write`. The effective rights are the token's scopes intersected with its owner's current role, on every
  request.
- It expires after 90 days by default.

All scopes and roles: [Users, roles and single sign-on](sso-and-users.md#api-tokens-and-ai-clients). Agent tokens and
embed tokens work only over MCP.

### Errors

| Status | Meaning |
|---|---|
| `401` | Missing or invalid credential |
| `403` | Refused, with a problem `type` such as `forbidden`, `insufficient_scope`, `mfa_required`, `visitor_data`, `session_required` or `agent_mcp_only` |
| `404` | Unknown resource, or a resource of another organization (both look the same) |
| `422` | The request is refused; the reason is in `detail` (for schema validation the per-field reasons, e.g. `validation failed: body: expected required property metrics to be present`) |
| `429` | The per-organization query limit is reached; wait for `Retry-After` |

## How figures are counted

A visit, with all its actions, belongs to the period in which it starts. So visitors, visits or revenue are one number
whether you ask for them alone, next to bounce rate or as the totals row of a breakdown by channel, country or any
other visit attribute. A visitor in two channels appears in both rows, but once in the total. Breakdowns by an action
attribute (page, URL, title, host, event name, custom property) count the actions inside the period instead, and their
totals cover the visitors with such an action ("Total with a pageview").

## Endpoints

The OpenAPI spec has the complete list. The main endpoints:

| Area | Endpoints |
|---|---|
| Query | `POST /api/v1/query` (metrics, dimensions, filters, period, `interval` for time series, comparison period), `POST /api/v1/query/export` (CSV, TSV, Excel) |
| Catalog | `GET /api/v1/catalog`: every metric and dimension with its definition and data class; `?org_id=` adds that organization's calculated metrics as `calculated` and lists its custom channel rules in the details of `custom_channel` |
| Calculated metrics | `GET` and `POST /api/v1/orgs/{id}/calculated-metrics`, `PATCH` and `DELETE …/{metricId}`: a name, two metric ids and `op` `ratio` (a ÷ b, empty where b is 0) or `difference` (a − b), `format` `number`, `percent` (a ratio × 100) or `currency`. Query them as `calc:<id>` like any metric; a visit-level operand makes the query visit-level. Listing needs `org:read`, writing `goals:write` |
| Attribution | `POST /api/v1/sites/{id}/attribution`: conversions of a period (`conversion` `conversions`, `goal:<id>` or `orders`) credited to the visits before them by `dimension` (`channel`, `custom_channel`, `referrer_host`, `utm_*`, `entry_page`, …) under `model` `last_non_direct` (default), `first_touch`, `linear`, `position_based`, `time_decay` (`half_life_days`, default 7), `last_touch` or `visit`, `lookback_days` 30 or 90; people are joined by user ID or consented visitor ID, cookieless conversions keep the converting visit (`identified`, `multi_visit`); up to 92 days ([tracking](tracking/README.md#attribution-across-visits)) |
| Experiments | `POST /api/v1/sites/{id}/experiments`: per experiment (the property `exp_<name>`, its value the variant) the visits, visitors, conversions and conversion rate of one goal (`goal_id`) per variant, the uplift against the control and a two-sided two-proportion z-test (`status` `significant`, `not_significant` or `insufficient_data` below 100 visits or 5 conversions); websites and apps only ([tracking](tracking/README.md#experiments)) |
| Paths | `POST /api/v1/sites/{id}/paths`: the page (screen) paths of the visits starting in a period, from the entry page, from `start_page` or backwards from `end_page`; `steps` 2-10, the top `nodes` pages per step (default 5) and one other node, `links` between the steps and `drop_off` per node; websites and apps only, up to 92 days ([tracking](tracking/README.md#paths)) |
| Custom channels | `GET` and `PUT /api/v1/orgs/{id}/channel-rules`: the organization's ordered rules (name, 1-5 conditions on `utm_source`, `utm_medium`, `utm_campaign`, `referrer_host` or `channel`; `eq`, `neq`, `contains`, `starts_with`, `ends_with`), queried as the dimension `custom_channel`. Reading needs `org:read`, writing `org:manage`; audited as `channel_rules.changed` ([tracking](tracking/README.md#custom-channels)) |
| Properties | `GET /api/v1/sites/{id}/event-props[?event=<name>]`: custom property keys of the last 30 days, most used first (top 50); numeric ones work as the metrics `sum:props.<key>` and `avg:props.<key>` ([tracking](tracking/README.md#custom-events-values-and-properties)) |
| Real time | `GET /api/v1/sites/{id}/realtime` (snapshot), `GET /api/v1/sites/{id}/live` (Server-Sent Events) |
| Errors | `GET /api/v1/sites/{id}/error-groups?from=&to=&source=&state=&release=&env=&filter=&segment_id=&limit=`: the error groups with exceptions in the period (default the last 30 days, at most 3660), most events first, with type, latest message, `source`, `events`, `unhandled`, `visitors`, `first_seen`/`last_seen`, `first_release`/`last_release` (last 90 days), `state` (`open`, `regressed`, `resolved`, `ignored`; ignored groups only with `state=ignored` or `all`) and `resolved_in_release`. `GET /api/v1/sites/{id}/exceptions/{fingerprint}`: one group with its latest stack trace, release, environment, route and state. `PUT …/error-groups/{fingerprint}/state` `{state, resolved_in_release?, ignored_until?, ignore_count?, note?}` (needs `config:write`, the role permission `annotations:write`): resolve or ignore a group ([error tracking](tracking/errors.md#alerts-webhooks-api-and-mcp), [mobile apps](tracking/mobile-apps.md)) |
| Ecommerce and subscriptions | `GET /api/v1/sites/{id}/orders`: the orders log (amounts in the website's currency, refunded amount, the original currency and amount of converted orders); `GET /api/v1/sites/{id}/subscriptions`: the Subscriptions report of a period, in total and per plan ([subscriptions](tracking/subscriptions.md)) |
| Bots and AI traffic | `GET /api/v1/sites/{id}/bots?from=…&to=…[&category=…&bot=…]`: bot hits per category and source, top bots and pages, per day ([bots](tracking/bots-and-ai.md#bots)); `GET /api/v1/sites/{id}/ai-traffic?from=…&to=…`: AI assistant referrals, signed AI agent visits, AI fetches and AI crawlers ([AI traffic](tracking/bots-and-ai.md#ai-traffic)) |
| Forms and media | `GET /api/v1/sites/{id}/forms`: per form views, starters, start rate, submissions, abandons, conversion rate and time to submit; with `form=<name>` that form and its per-field funnel. `GET /api/v1/sites/{id}/media`: per video or audio impressions, plays, play rate, plays reaching 25/50/75 %, completions, time watched ([forms and media](tracking/forms-and-media.md)) |
| Visits | `GET /api/v1/sites/{id}/visits`, `…/visits/{visit_id}`, `…/visitors/{visitor_id}` (needs `visits:read`) |
| Session recordings | `GET /api/v1/sites/{id}/recordings`, `…/recordings/{recording_id}` (metadata, needs `visits:read`; the recorded events only to the web UI's session, [details](tracking/recordings.md)) |
| Raw data | `GET /api/v1/sites/{id}/events`: the stored events, oldest first, up to 10,000 per page with a cursor, as JSON or NDJSON (needs `visits:read`, every page audited); `GET`, `PUT`, `DELETE /api/v1/orgs/{org_id}/data-export`: the bucket of the daily raw data export (`org:manage`; [data export](data-export.md)) |
| Websites and apps | See [below](#websites-apps-and-groups) |
| Trash | `GET /api/v1/orgs/{org_id}/trash`, `POST /api/v1/orgs/{org_id}/trash/{id}/restore`, `POST /api/v1/sites/{id}/trash` (see [Delete and restore](#delete-and-restore-websites-and-apps)) |
| Configuration | Goals (with property conditions, `value_mode` and `path_matches`, [details](tracking/README.md#goals-and-funnel-steps-on-events-and-properties)), funnels (incl. `…/funnels/{id}/run`), segments, dashboards, annotations, alerts, scheduled reports, webhooks ([alerts and webhooks](alerts-and-webhooks.md)) |
| Groups | Funnels of a group are ordinary funnels on its site id (`/api/v1/sites/{group}/funnels…`): a step may carry `site_id` (a member; goal steps must), steps on different members need `mode: across_visits`, which counts people joined by cross-site visitors. `GET /api/v1/journeys?site_id=<group>&from=…&to=…[&timezone=…&window_days=…]`: people across the members, flows between them and assisted conversions (`cross_site`, `estimated`). Viewing needs `stats:read` on every member, editing funnels `funnels:write` on every member; partial access is `403` |
| Cross-site visitors | `GET /api/v1/orgs/{org_id}` returns `cross_site_visitors` (`cookieless`, `consented`, `user_ids`), `controller_confirmed_at`, `controller_confirmed_by` and `cross_site_paused`. `PATCH /api/v1/orgs/{org_id}` with `cross_site_visitors` changes it: owner only, browser session with a fresh sign-in; turning a mechanism on needs `controller_confirmed: true`; audited as `cross_site.changed` ([privacy](privacy-and-compliance.md)) |
| Privacy | `GET` and `PATCH /api/v1/sites/{id}/privacy` (including `url_rules`); `POST /api/v1/sites/{id}/gdpr/search`, `…/gdpr/export`, `…/gdpr/delete` ([GDPR tools](privacy-and-compliance.md#4-gdpr-tools-data-subject-requests)) |
| Tracking | `POST /api/event` (public, [server-side tracking](tracking/server-side.md)); `POST /api/v1/ingest/events` (ingest token); `POST /api/v1/ingest/logs` (server access logs, [log import](tracking/server-logs.md)) and `POST /api/v1/ingest/cloudflare` ([Cloudflare](tracking/cloudflare.md)), both with `ingest:write`; `GET /api/v1/sites/{id}` carries the website's `snippet`; `GET /api/v1/sites/{id}/drops`: events dropped in the last hour by reason ([troubleshooting](tracking/README.md#troubleshooting)) |
| MCP administration | Policy, agents, approvals and embed profiles: [AI agents, changes and approvals](ai-agents.md), [Embed adnek in your app](mcp-embed.md) |

### Websites, apps and groups

In the API, a site is a website, an app or a group of them, addressed by `site_id`.

- `GET /api/v1/sites` lists them with `kind` (`website`, `app`, `group`), `features` (`ecommerce`, `subscriptions`,
  `funnels`, `behavior`, `performance`, `errors`, `internal_search`, `content`, `forms`, `media`, `heatmaps`,
  `insights`, `app`, `recordings`) and, for groups, `site_ids`. Websites and apps carry `cross_site` (included in
  cross-site visitors, default `true`).
- An organization with two or more websites and apps has the automatic group *All websites and apps* (`all: true`).
  It is created with the second one, resolves its members at query time and is listed only for callers who can read
  every website and app. It cannot be renamed, given members or deleted.
- `POST /api/v1/sites` takes `kind` (default `website`), `name`, `domain` (an app id for apps), `timezone`,
  `currency`, `preset` (`blog`, `shop`, `saas`, `landing`; websites only, seeds the features once and is not stored),
  `features`, and for a group `site_ids` (2-100 websites and apps; `stats:read` on each).
- `PATCH /api/v1/sites/{id}` changes them; a group also takes `features`, a website or app `cross_site`.
- `GET /api/v1/own-website-traffic?site_ids=…&from=…&to=…`: visits and conversions between your own websites, and
  outlink clicks.

### Delete and restore websites and apps

Deleting a website, app or group moves it to the trash, in the web UI (its General settings) and through
`POST /api/v1/sites/{id}/trash` with `confirm_name`, from a browser session or an approved MCP `delete_site`, never
with an API token alone. Audited as `site.trashed`.

In the trash, a website or app:

- is hidden from every list, report, export and MCP tool, and groups leave it out;
- accepts and drops everything sent to it with reason `site_deleted` (`202`; tracker events, ingest tokens,
  recordings, bot requests and server logs, whose answer counts the lines under `skipped.site_deleted`), so its
  trackers are never told off;
- evaluates no alerts;
- keeps its domain taken;
- is still reached by the [GDPR tools](privacy-and-compliance.md#4-gdpr-tools-data-subject-requests), so an erasure
  is complete and a restore cannot bring erased data back.

Owners and admins see the trash under Settings › General (the organization) and restore a website or app there within
30 days (`GET /api/v1/orgs/{org_id}/trash`, `POST /api/v1/orgs/{org_id}/trash/{id}/restore`, browser session; audited
as `site.restored`). A collector in another process accepts its events again at its next refresh of websites and apps
(`ADNEK_SITE_REFRESH_INTERVAL`). After 30 days the worker deletes it with all its data, audited as `site.deleted` by
the system (`"via": "trash"`).

To delete at once, owners and admins use *Delete permanently* in the trash: they type the name and sign in again if
their sign-in is older than 10 minutes. This is `DELETE /api/v1/sites/{id}`, audited as `site.deleted`. For API
compatibility, `DELETE /api/v1/sites/{id}` also deletes a website or app that is not in the trash, with the same rules:
browser session with a fresh sign-in only; API tokens and OAuth clients get `403 session_required`.

## Export reports as files

Every report's Share menu downloads its table as CSV, Excel (`.xlsx`) or TSV. The server runs the report's query again
and streams every row, up to 10,000 (`X-adnek-Truncated: true` when cut), with a header row of display names. Scripts
call the same endpoint with any `POST /api/v1/query` body:

```sh
curl -H "Authorization: Bearer $ADNEK_TOKEN" -H 'Content-Type: application/json' \
  'https://analytics.example.com/api/v1/query/export?format=xlsx&name=pages' \
  -d '{"site_ids":[3],"from":"2026-11-01","to":"2026-11-30","metrics":["visitors","pageviews"],"dimensions":["page"]}' \
  -o pages.xlsx
```

*Download PDF* (reports and dashboards) and scheduled reports with *Attach PDF* render an A4 PDF on the server: key
figures with their change, a chart over time against the previous period and top lists
(`POST /api/v1/sites/{id}/report.pdf`, blocks `kpis`, `chart`, `top`; aggregate data only). AI clients get the same
files with the MCP tool `export_report` ([Charts and exports](mcp.md#charts-and-exports)). For all raw events, use the
[daily data export](data-export.md).

## Embed a public dashboard

A dashboard can be published as a read-only page: open it, then *Share › Share publicly…*. This needs `shares:manage`
(Owner, Admin, Analyst, and admins and analysts of a website or app); it is never granted to OAuth apps or agents.
Choose:

- **Period**: a rolling preset (Today, Last 7/30/90 days, This month, Last month, Last 12 months), resolved in the
  website's time zone each time the page loads, or the fixed range you are looking at.
- **Comparison** (previous period, same period last year, off) and whether the current filters apply. The viewer
  cannot change any of them.
- **Expiry** (7, 30, 90 days, 1 year or never) and **embedding**: the origins that may show the page in an iframe.

The link is `https://analytics.example.com/share/d/adkd_…`. The URL is the secret: anyone who has it sees the
dashboard. adnek stores only its SHA-256, so it is shown once. Revoke it in the same dialog; it stops working at once
on that server and within 60 seconds on every other replica.

Only dashboards shared with the organization can be published, so everyone with `shares:manage` on the website
sees and can revoke their links; a link stops working while its dashboard is private. A link also stops when the
person who created it is removed, disabled or no longer holds `shares:manage` on every website it shows. A link to
a group shows the group's websites and apps together.

```html
<iframe src="https://analytics.example.com/share/d/adkd_…" title="Website statistics"
        width="100%" height="800" style="border:0" loading="lazy" referrerpolicy="no-referrer"></iframe>
```

- **Framing** is allowed only for the listed origins (`https://example.com`, `https://*.example.com`, or
  `http://localhost:<port>` for development): the page is served with `Content-Security-Policy: frame-ancestors
  <your origins>`, otherwise `frame-ancestors 'none'`. Your own website's CSP needs
  `frame-src https://analytics.example.com`.
- The page shows totals, charts and top lists only. It never shows visitor ids, single visits or the visits log: the
  public endpoint always runs without visitor-level access.
- Data comes from `GET /api/v1/public/dashboards/<token>` (no credential, same origin as the page): cached for 60
  seconds, limited to 60 requests per minute per client address, and counted against your organization's query limit.
  It sends `X-Robots-Tag: noindex`; the page sends no referrer.
- With a comparison, changes show under the same rule as in the app: none when the previous period has data on fewer
  than 90 % of its days (the answer's `previous_days_with_data`).
- Light and dark follow the viewer's system setting.
- Role-split deployments: embedding needs the `web` role to reach Postgres (it reads the link's origins); a web-only
  pod serves the page with `frame-ancestors 'none'`.

To let the users of your own app ask questions about their own data, see [Embed adnek in your app](mcp-embed.md).

## Command-line client (`adnek` CLI)

The `adnek` binary is also a client for the REST API of any instance. It needs no database access, only a URL and a
token. Get the binary from the release page or run it from the image
(`docker run --rm -e ADNEK_URL -e ADNEK_TOKEN ghcr.io/adnek-com/adnek:<version> sites list`, e.g. `0.0.2`; from 1.0
also `:1`).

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

| Command | Notes |
|---|---|
| `query` | Takes the body of `POST /api/v1/query`: metric and dimension ids from `GET /api/v1/catalog`, `--from`/`--to` (default: the last 30 days including today), `--interval hour\|day\|week\|month`, `--timezone`, `--limit` and repeatable `--filter "dimension op value"` (`eq`, `neq`, `contains`, `not_contains`, `starts_with`, `in`, `not_in`; `in`/`not_in` take a comma list). `--format table` (default), `csv` or `json` (the API response as is). |
| `export` | Writes the file of `POST /api/v1/query/export` (`csv`, `tsv`, `xlsx`; at most 10,000 rows, a warning on stderr when cut) to `-o FILE` or stdout. |
| `annotate` | Puts a note on every chart of the website: `--note`, `--day` (default today), `--end-day` for a range, `--private` (only the token's owner sees it). |

Every command has `-h`. Errors go to stderr, data to stdout.

| Exit code | Meaning |
|---|---|
| `0` | OK |
| `1` | Error (server, network, invalid query) |
| `2` | Usage |
| `3` | Not logged in, token rejected or missing a permission (401/403) |
| `4` | Not found (404) |

### Annotate deploys from CI

A service token with `annotations:write` (and `stats:read`) puts a marker on every chart of the website:

```yaml
# GitHub Actions, after the deploy step
- name: Annotate deploy in adnek
  env:
    ADNEK_URL: https://analytics.example.com
    ADNEK_TOKEN: ${{ secrets.ADNEK_TOKEN }}
  run: docker run --rm -e ADNEK_URL -e ADNEK_TOKEN ghcr.io/adnek-com/adnek:0.0.2 annotate --site 1 --note "Deploy ${GITHUB_SHA::7}"
```
