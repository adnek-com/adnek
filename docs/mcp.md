# Connect AI clients (MCP)

adnek runs an MCP server, so AI clients such as Claude, ChatGPT, Claude Code, Cursor or VS Code can read your reports
and, if you allow it, change configuration. This page is for the person who connects a client and for the owner who
decides what AI clients may do. The server answers from the same metrics, filters and access rules as the web UI and
the [REST API](api.md).

Related pages:

- [AI agents, changes and approvals](ai-agents.md): agents that run on their own, and how changes made by AI clients
  are confirmed or approved.
- [Embed adnek in your app](mcp-embed.md): let the users of your own product ask about their own data.

`https://analytics.example.com` stands for your adnek instance (`ADNEK_BASE_URL`) throughout.

## Connect a client

The fastest path is OAuth: give the client the URL `https://analytics.example.com/mcp`, sign in to adnek when the
browser opens, pick the organization, the permissions and the websites and apps, and confirm. By default the
connection can read aggregated reports and change nothing.

| Client | How to connect |
|---|---|
| Claude (web and desktop app), ChatGPT | Add a custom connector with the URL `https://analytics.example.com/mcp` and sign in when asked (OAuth). |
| Claude Code | `claude mcp add --transport http adnek https://analytics.example.com/mcp` (OAuth), or with a token, see below. |
| Cursor, VS Code, Windsurf and other clients with HTTP and headers | `mcp.json` with the URL and an `Authorization` header, see below. |
| Claude Desktop with a token | `mcp-remote` as a local bridge, see below. |
| OpenAI Responses API | An `mcp` tool with the URL and a token header, see below. |
| A local client on the adnek server | `adnek mcp --stdio`, see [Local stdio mode](#local-stdio-mode). |

OAuth needs `ADNEK_BASE_URL` to start with `https://` (or `http://localhost`). The client registers itself with a
client metadata document, or with dynamic client registration while `ADNEK_OAUTH_DCR=true`. A connection lasts 1 or 30
days, as chosen on the consent screen; after that the client signs in again. You see and revoke your connections under
Settings › API & apps › Connected apps.

### Connect with a token

For clients that take a static header, and for scripts, use a personal token (`adkp_…`, Settings › API & apps › API
tokens) or a service token (`adks_…`, Settings › Members › Service accounts). For an agent that runs on its own, use
[Connect an agent](ai-agents.md#connect-an-agent) instead. On the server you can create a read-only service token on
the command line:

```sh
docker compose exec adnek /adnek token create --org-id 1 --name "Claude" --scopes stats:read
```

The token is shown once and expires after 90 days. `--expires 30d|never` changes the lifetime, `--site-ids 1,2` limits
it to some websites and apps. Such a token changes nothing organization-wide: `create_site`, the organization-wide
tools and organization-level lists that need a manage permission are refused (`site_restricted`, see
[API › Tokens](api.md#tokens)); `get_access` shows what remains. Older `adk_…` tokens keep working until v1.0.
Replace `adks_...` in the examples below with your token.

Claude Code:

```sh
claude mcp add --transport http adnek https://analytics.example.com/mcp \
  --header "Authorization: Bearer adks_..."
```

Claude Desktop (`claude_desktop_config.json`; Desktop starts local commands, and `mcp-remote` bridges to HTTP):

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

Cursor, VS Code, Windsurf and other clients with HTTP and headers (`mcp.json`):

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

ChatGPT's connector settings accept OAuth or no authentication, so connect it with OAuth. The OpenAI Responses API
takes a token:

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
  "input": "Which channels brought the most visitors to website 1 last week?"
}
```

### Check the connection

`initialize` must answer `200`. A `401` means a wrong or missing token.

```sh
curl -s https://analytics.example.com/mcp -H "Authorization: Bearer adks_..." \
  -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}'
```

Then ask the client to call `get_access`. It lists your role, your token's scopes, the organization's MCP policy, the
websites and apps you can see, the tools you can call, the tier each change runs at and your call limits.

### Local stdio mode

On a machine with access to adnek's databases (the server itself, or a container of the same image),
`adnek mcp --stdio` serves the same tools on stdin and stdout for clients that start a local command. It reads the
usual `ADNEK_*` database settings and needs `ADNEK_TOKEN`, a personal or service token. Database access alone grants
nothing: the token's scopes, role, website restriction, organization policies, expiry and audit apply as over HTTP,
and the audit log names the credential type `stdio`. Approvals, `confirm_token` and `client_ref` belong to the token,
so they work across stdio and HTTP. Export tasks work over stdio too. The process runs no migrations or background jobs
and logs to stderr. It does not offer the Skills extension; load the skill folders from disk instead.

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

## Endpoints and credentials

| Endpoint | For | Credentials | Tools |
|---|---|---|---|
| `/mcp` | People and agents | OAuth connections, personal and service tokens, agent OAuth clients | All tools the credential and the policy allow |
| `/mcp/readonly` | Agents that should only report | The same as `/mcp` | Read tools only (`readOnlyHint: true`), whatever the credential allows |
| `/mcp/embed` | The users of your own app | Embed tokens (`adke_…`) only | The embed profile's tools, [Embed adnek in your app](mcp-embed.md) |
| `adnek mcp --stdio` | Local clients on the server | A token in `ADNEK_TOKEN` | As `/mcp` |

The server is Streamable HTTP and stateless. `/mcp/readonly` sets `write_mode` to `read`. OAuth clients discover it
like `/mcp`: its protected resource metadata (`/.well-known/oauth-protected-resource/mcp/readonly`) names
`https://analytics.example.com/mcp/readonly`, which the authorization server accepts as `resource` and binds to the
`/mcp` audience. A connection authorized for `/mcp/readonly` is stored with `write_mode` `read`, so it stays read-only on
`/mcp` too.

## Decide what AI clients may do

Four layers decide what a call may do. Each one can only narrow the one before:

1. The person's role, or the service account's role ([roles](sso-and-users.md#roles)).
2. The token's or connection's scopes and websites and apps.
3. The organization's MCP policy: whether MCP is on, which permissions AI clients may use, which data classes they may
   never read.
4. The restrictions of the token or connection: toolsets, denied data classes, write mode, longest period, call limits
   and a daily read budget.

### Organization MCP policy

Owners set it under Settings › Security › Policies › AI and MCP, with a fresh sign-in (API: `GET` and
`PUT /api/v1/orgs/{org_id}/policies`, permission `security:manage`; audited as `policy.changed`). It binds every MCP
credential of the organization: OAuth connections, personal and service tokens, agents and local stdio.

| Setting | Field | Default | Effect |
|---|---|---|---|
| Allow MCP connections | `mcp_enabled` | on | Off: `/mcp` answers tokens with `403` and OAuth connections with `401`, and `adnek mcp --stdio` does not start. Embed tokens stop too. |
| What AI clients may do | `mcp_scope_ceiling` | `stats:read` | The permissions AI clients may use at most, see the table below. |
| Keep from AI clients | `mcp_deny_classes` | none | [Data classes](#data-classes) no MCP connection may read. The UI offers Commerce data and Error texts; visitor data is the Visitor data tick above. |

Each tick under *What AI clients may do* adds permissions:

| Tick | Permissions | Tools it opens |
|---|---|---|
| Reports | `stats:read` | Reports, insights, state, charts and exports |
| Visitor data | `visits:read` | `list_visits`, `get_visit`, `get_visitor_profile`, `list_recordings` and visitor-level dimensions |
| Configuration | `config:write` | Goals, funnels, segments, dashboards, calculated metrics, annotations, error group states |
| Set up websites and apps | `sites:create`, `sites:manage` | `create_site`, website and app settings, privacy and tracking settings, publishable keys, ingest tokens |
| Delete websites and apps | `sites:delete` | `delete_site` (to the trash, after an approval) |
| Alerts & webhooks | `alerts:write` | Alerts, scheduled reports, event webhooks, test sends |
| Organization state | `members:read`, `audit:read` | `list_members`, `list_audit_events` |
| Invite members | `members:invite` | `invite_member` (always an approval) |

A tool whose permission the ceiling does not cover is not listed and answers a policy error. The OAuth consent screen
offers only scopes inside the ceiling. The ceiling never widens a role or a token's scopes. The API accepts only these
ten permissions (anything else answers `422`), and a `PUT` without `mcp_scope_ceiling` or `mcp_deny_classes` leaves
that field unchanged.

OAuth connections of `/mcp` can be granted `sites:create`, `sites:manage`, `sites:delete`, `alerts:write`,
`members:read`, `members:invite` and `audit:read`, which REST OAuth clients never get. The consent screen leaves them
unticked, so a client usually asks for them with a step-up (`insufficient_scope`) when it first calls such a tool.

### Data classes

Every metric and dimension in the catalog (`get_catalog`, `GET /api/v1/catalog`) has a `class`, and every tool reads
one:

| Class | Covers |
|---|---|
| `aggregate` | Counts, rates and breakdowns. Custom properties and `sum:props.<key>` / `avg:props.<key>` are `aggregate`, because adnek cannot tell what a website puts into its own properties. Error counts are `aggregate` too. |
| `visitor` | Single visits, visitor profiles, recordings and the dimension `user_id`. |
| `commerce` | Ecommerce metrics such as `revenue`, `orders`, `refunds`, `average_order_value` and goal revenue, the product dimensions, subscription events, and the tools `list_orders` and `get_subscriptions`. |
| `error_text` | Error messages and stack traces: `get_exception`, `list_error_groups`, `set_error_group_state`, the dimensions `exception_type`, `exception_route`, `exception_release` and `exception_env`, and the exception properties `props.message`, `props.route`, `props.release` and `props.env` (also as `visit_props.<key>`). |

When the organization or the credential denies a class:

- the tools of that class are hidden and refused with an explanation;
- `query`, the insight tools and the other analyses refuse its metrics and dimensions, also inside a calculated metric
  and in the filters of `list_visits`, `list_recordings` and `list_error_groups`;
- `get_catalog` and `list_event_props` leave them out;
- the other tools leave out what the class covers. Without `commerce`, `get_attribution` refuses `conversion` `orders`
  and reports goal conversions without revenue; the visit tools show no orders, revenue or ecommerce actions; a filter,
  retention event or funnel step that selects a subscription event is refused, and `event_name` breakdowns leave
  subscription events out. Without `error_text`, `get_visit` leaves out the visit's exceptions.

Data classes apply over MCP only. The REST API and the web UI are unchanged.

### Restrictions per token or connection

A personal or service token and an OAuth connection can be narrowed further for MCP. Restrictions never widen the
role, the scopes or the organization's policy.

| Field | Effect over MCP |
|---|---|
| `toolsets` | Only tools of these toolsets are listed and callable: `reporting`, `insights`, `state`, `config`, `tracking`, `agent` (see [Tools](#tools)). Empty: all. `get_access` is always offered. |
| `deny_classes` | Data classes this credential cannot read, on top of the organization's: `visitor`, `commerce`, `error_text`. |
| `write_mode` | `read`: no write tools. `propose`: every change that would need a confirmation (T1) needs an approval instead (T2). `direct`: T1 changes run after a confirmation. Empty: `propose` for agent tokens, `direct` otherwise. |
| `max_range_days` | The longest period one call may ask for (details below). |
| `limits.per_min`, `limits.per_day` | Tool calls per minute and per day. |
| `limits.writes_per_hour` | Changes that run or wait for an approval per hour. A plan or proposal counts each of its changes; `dry_run` and the call that asks for a confirmation do not count. |
| `limits.read_bytes_per_day` | The [daily read budget](#cost-budget-and-query-limits). |

Where to set them:

- When you create a token: *MCP restrictions* in the token dialog, or `restrictions` in `POST /api/v1/me/tokens` or
  `POST /api/v1/orgs/{org_id}/service-accounts/{id}/tokens`.
- Later: `PATCH /api/v1/me/tokens/{id}` or `PATCH /api/v1/orgs/{org_id}/service-accounts/{id}/tokens/{token_id}` with
  `{"restrictions": {...}}`, the complete new set, with a fresh sign-in. For agents and your own OAuth connections:
  *Edit restrictions…* on Settings › Security › AI access, or `PATCH /api/v1/me/oauth-grants/{id}`.
- The OAuth consent screen offers the toolsets.

Changes are audited (`token.restrictions_changed`, `oauth.restrictions_changed`) and apply from the next request. A
call over a limit is refused with the time to wait; a changed limit keeps the calls already counted in its window.
Limits count per credential across `/mcp`, `/mcp/readonly` and stdio. With Valkey (`ADNEK_VALKEY_URL`) all replicas
and every `adnek mcp --stdio` session share the counts; without it each process, and so each stdio session, counts on
its own. `get_access` shows each limit with the calls counted
in its current window.

`max_range_days` applies to `from`/`to` (a missing `to` counts as today) and, separately, `compare_from`/`compare_to` of
every tool, and to `since`/`until` of `list_audit_events` (without `since`, it starts at most `max_range_days` before
`until`). Days that the result shows count with the period: `lookback_days` of `get_attribution`, `window_days` of
`get_journeys` and the follow-up periods of `get_retention`. Baselines that only feed a figure do not: the weeks before each day in
`get_anomalies` and `get_digest`, and the history of `get_forecast` (which then leaves out `history_total`). Fixed
windows are cut to the limit and say so: `verify_install` counts from a later time (`counted_from`), the health counts
of `get_org_state` and `get_site_state` start at `counts_from`, and `get_visitor_profile`, `get_exception` and
`list_error_groups` read only the last `max_range_days` days, with a `note`. `get_visit` finds only visits within the
last `max_range_days` days.

### Cost budget and query limits

`limits.read_bytes_per_day` caps the bytes the ClickHouse queries of one credential's tool calls, resource reads and
exports may read in 24 hours, uncompressed, as ClickHouse counts them (the `read_bytes` of the `mcp.tool_called` audit
entries). The token dialog sets it in GiB.

- The window starts with the first counted call. Each call adds what it read when it ends, failed calls included.
- Once the budget is used up, every tool call except `get_access` and every resource read is refused with the time
  until the window ends.
- The check runs when a call starts, so calls already running finish. The budget can be exceeded by what those calls
  read, at most `ADNEK_MCP_MAX_BYTES_PER_QUERY` per query.
- It counts per credential, across replicas with Valkey. Embed tokens draw from the budget of the service token that
  minted them.

Every ClickHouse query of an MCP tool call or resource read, on every MCP endpoint, also runs with two limits:

| Limit | Setting | Default |
|---|---|---|
| Execution time | `ADNEK_MCP_QUERY_TIMEOUT` (never above `ADNEK_QUERY_TIMEOUT`) | 20 s |
| Bytes read | `ADNEK_MCP_MAX_BYTES_PER_QUERY` | 10 GiB |

A query over either limit fails with a message that asks the client to narrow the period, the websites and apps or the
filters. MCP queries also count against the per-organization limit `ADNEK_QUERY_CONCURRENCY_PER_ORG` like any other
query. The REST API and the web UI are unchanged.

A tool call or resource read as a whole ends after 3 minutes, whatever number of queries it runs; exports run on their
own for up to 2 minutes. On protocol `2026-07-28`, a call also ends when the client closes its request, so an abandoned
call frees the organization's query slots at once.

## Tools

The tables list every tool, grouped by toolset. A tool appears in `tools/list` only when the server supports it, your
role and scopes hold its permission and the organization's MCP policy covers it. Changes (tier T0 to T2) are explained
in [How changes are released](ai-agents.md#how-changes-are-released). Values that visitors or members wrote (page
titles, referrers, names) come back inside a marked untrusted-data block.

Several tools work on many websites and apps at once, at most `ADNEK_QUERY_CONCURRENCY_PER_ORG` queries in parallel.
A `query`, `run_funnel`, `get_paths` or `get_experiments` call that groups or filters by a visitor-level dimension needs
`visits:read` and is audited as `visits.read`, as in REST.

### State (`state`)

Codes, counts and settings. They never show secrets and never show other people except as counts or masked addresses.

| Tool | What it returns | Permission | Tier |
|---|---|---|---|
| `get_access` | Your role, scopes and MCP restrictions, the organization's MCP policy, your websites and apps with your permissions on each, the tools you can call and those a token with more scopes could call (`step_up_tools`), the tier of each change (`tiers`), your call limits and budget with their current use. Call it first. | `org:read` | read |
| `list_sites` | Websites, apps and groups with id, name, domain or app id, time zone, currency, first and last event, kind and features. | `sites:read` | read |
| `get_org_state` | Members per role (counts), the organization's MCP calls per credential type in the last 24 hours and 7 days, and per website and app (up to 200, `truncated` when more): a report link, tracking health (last event, visits, pageviews and events in 24 hours and 7 days, drops in the last hour by reason) and how many goals, funnels, segments, dashboards, alerts and webhooks it has. | `org:read` | read |
| `get_site_state` | One website, app or group: settings, privacy settings (read only), tracking health, configuration by id and name, publishable keys by name and last four characters, and links to its settings pages (`?site=`). | `sites:read` | read |
| `list_members` | Members with role, roles on websites and apps, two-step status, join date and last sign-in; email addresses masked as `a***@example.com`. | `members:read` | read |
| `list_audit_events` | The audit log, newest first, 100 per page with `next_cursor`, filtered by `action` (id or prefix), `credential_type`, `credential_id`, actor, website or app, outcome and `since`/`until`. Never client addresses or user agents; email addresses masked; network lists left out. | `audit:read` | read |
| `invite_member` | Asks for someone to be invited, see [Invite members over MCP](ai-agents.md#invite-members-over-mcp). | `members:invite` | T2 |

### Reporting (`reporting`)

| Tool | What it returns | Permission | Tier |
|---|---|---|---|
| `get_catalog` | Every metric and dimension with its definition and class, the organization's calculated metrics (`calc:<id>`) and its custom channel rules. | `stats:read` | read |
| `query` | Metrics by dimensions with filters, interval and comparison period. Pages of up to 1000 rows: a result with more carries `next_cursor`; repeat the call with the same arguments plus `cursor`, up to 10,000 rows per query. The cursor is signed and works only for the same credential and arguments. | `stats:read` | read |
| `get_realtime` | Visitors now, top pages, channels and countries. | `stats:read` | read |
| `get_transitions` | Pages before and after a page. | `stats:read` | read |
| `list_goals`, `list_custom_dimensions`, `list_funnels`, `list_segments` | The configuration of a website or app. | `stats:read` | read |
| `list_event_props` | Custom property keys of the last 30 days. | `stats:read` | read |
| `run_funnel` | A funnel's steps for a period. Also takes a group's site id. | `stats:read` | read |
| `list_reports`, `run_saved_report` | Saved Explorer reports; `run_saved_report` runs one for a period with your own access, paged like `query` (a period pinned in the report is not applied). | `stats:read` | read |
| `list_annotations` | Annotations of a period; the author's email address masked. | `stats:read` | read |
| `get_own_website_traffic` | Traffic between your own websites. | `stats:read` | read |
| `get_journeys` | People across a group's websites and apps. | `stats:read` | read |
| `get_attribution` | Conversions credited across visits by model. | `stats:read` | read |
| `get_retention` | Retention cohorts of consented visitors or user IDs, aggregates only. | `stats:read` | read |
| `get_paths` | Page paths step by step. | `stats:read` | read |
| `get_experiments` | A/B variants of one goal with significance. | `stats:read` | read |
| `get_heatmap` | Most-clicked elements and scroll reach of a page ([heatmaps](tracking/heatmaps.md)). | `stats:read` | read |
| `get_bots`, `get_ai_traffic` | Bots by category, bot and page; AI referrals, agents, fetches and crawlers. | `stats:read` | read |
| `get_forms`, `get_media` | Form and media analytics. | `stats:read` | read |
| `get_exception`, `list_error_groups` | One error group with its latest stack trace; the error groups of a period (default: the last 30 days in the site's time zone, as in REST) with state and releases (`filters` and `segment_id` as in `query`). Class `error_text`. | `stats:read` | read |
| `list_orders`, `get_subscriptions` | Ecommerce orders; the subscriptions report. Class `commerce`. | `stats:read` | read |
| `list_visits`, `get_visit`, `get_visitor_profile` | The visits log, one visit with its actions, a visitor or user profile. Every call audited as `visits.read`; also needs the visitor log switch of the website. | `visits:read` | read |
| `list_recordings` | Metadata of [session recordings](tracking/recordings.md) with their visits, never the recording itself. | `visits:read` | read |
| `render_chart`, `export_report`, `get_export` | A chart as PNG and SVG, a file (CSV, Excel, PDF), and a file that was still being made. See [Charts and exports](#charts-and-exports). | `stats:read` | read |

### Insights (`insights`)

Statistics over the same queries, without a language model. Your AI client writes the narrative.

| Tool | What it returns | Permission | Tier |
|---|---|---|---|
| `get_digest` | What changed since a day across up to 50 websites and apps: key figures against the period before, unusual days, new or returning error groups by fingerprint, pages and referrers that entered the top 10 (as rank and hash, never their text). | `stats:read` | read |
| `get_insights` | Movers and shakers across dimensions. | `stats:read` | read |
| `get_timeseries` | A metric over time with the previous period or the year before, aligned bucket by bucket. | `stats:read` | read |
| `get_anomalies` | Days outside the range expected from the same weekday of the last weeks, the method of [unusual alerts](alerts-and-webhooks.md#alert-conditions). | `stats:read` | read |
| `get_forecast` | Linear trend plus day-of-week effect, with a 95% interval. | `stats:read` | read |
| `explain_change` | Which channels, pages, countries and other dimension values account for a change, with the annotations of the period. | `stats:read` | read |
| `suggest_goals` | Goal candidates from confirmation pages, custom events, forms and contact links, minus existing goals. | `stats:read` | read |

### Tracking (`tracking`)

| Tool | What it does | Permission | Tier |
|---|---|---|---|
| `get_tracking_setup` | Snippet, endpoint and install steps for `html`, `npm`, `nextjs`, `react`, `vue`, `flutter`, `android`, `ios` or `react_native`, consent notes and the publishable keys by name. Never creates or shows a key. | `sites:read` | read |
| `verify_install` | Whether events arrive since a time: counts, `marker_seen`, a count per expected event, platforms and app versions, the tracker and SDK versions (`sdk_versions`), `drops_last_hour` by reason and `hints`. | `sites:read` | read |
| `create_site` | Adds a website or app. Pass a `client_ref`, so a retry never adds it twice. | `sites:create` | T1 |
| `update_site` | Name, domain, time zone, currency, and adds excluded query parameters (never removes any). | `sites:manage` | T1; T2 for a new domain or app id, or a currency without an ECB rate |
| `set_site_search` | Search parameters of internal site search. | `sites:manage` | T1 |
| `save_custom_dimension` | Creates or changes a custom dimension. | `sites:manage` | T1 |
| `create_publishable_key` | A publishable key (`adkw_…`, public by design; the result holds it). | `sites:manage` | T1 |
| `revoke_publishable_key` | Revokes a publishable key. | `sites:manage` | T2 |
| `update_privacy` | Tightens privacy settings; loosening is refused. | `sites:manage` | T1 or T2, see [Data collection over MCP](ai-agents.md#data-collection-over-mcp) |
| `update_tracking_config` | Tracking host, strict mode, heatmap sample. | `sites:manage` | T2 |
| `request_ingest_token` | Asks for a server-side tracking token; the secret appears only on adnek's approval page. | `sites:manage` | T2 |
| `delete_site` | Moves a website, app or group to the trash (restorable for 30 days). | `sites:delete` | T2 |

### Configuration (`config`)

| Tool | What it does | Permission | Tier |
|---|---|---|---|
| `list_dashboards` | Dashboards with their widget queries. | `stats:read` | read |
| `list_alerts`, `list_scheduled_reports` | Alerts and scheduled reports, without recipients or channels. | `stats:read` | read |
| `save_segment`, `delete_segment` | Segments. Without `visibility`, a change keeps the segment's visibility. | `segments:write` | private T0, shared T1, delete T1 |
| `save_dashboard`, `delete_dashboard` | Dashboards. | `dashboards:write` | private T0, shared T1, delete T1 |
| `save_report`, `delete_report` | Saved Explorer reports. | `dashboards:write` | private T0, shared T1, delete T1 |
| `save_goal`, `delete_goal` | Goals. | `goals:write` | T1, delete T2 |
| `save_funnel`, `delete_funnel` | Funnels. | `funnels:write` | T1, delete T2 |
| `save_calculated_metric`, `delete_calculated_metric` | Calculated metrics. | `goals:write` | T1, delete T2 |
| `apply_config_plan` | Several changes in one step, see [Plans](ai-agents.md#plans). Offered when you may make any of its changes. | any of its changes | the highest tier of its changes |
| `list_notification_targets` | Members and verified notification channels that alerts, reports and webhooks may send to. | `alerts:write` | read |
| `save_alert`, `delete_alert` | Alerts. | `alerts:write` | T2 |
| `save_scheduled_report`, `delete_scheduled_report` | Scheduled reports. | `alerts:write` | T2 |
| `save_webhook`, `delete_webhook` | Event webhooks. | `alerts:write` | T2 |
| `send_test_notification` | Sends a test of an alert, webhook or scheduled report. | `alerts:write` | T2 |

`config:write` includes `goals:write`, `funnels:write`, `segments:write`, `dashboards:write` and `annotations:write`.

### Agent (`agent`)

| Tool | What it does | Permission | Tier |
|---|---|---|---|
| `create_annotation` | Puts a note on a day or range. | `annotations:write` | T0 |
| `set_error_group_state` | Resolves, ignores or reopens an error group. Class `error_text`. | `annotations:write` | T0 |
| `propose` | Files a proposal for the people in charge, optionally with changes, see [Proposals](ai-agents.md#proposals). | `org:read` | T0 |
| `get_approval` | The status of an approval or proposal of this connection. | `org:read` | read |

Every change takes `dry_run` and `client_ref`. Changes are listed and callable only while the organization's MCP policy
includes their permission; by default MCP is read-only for everyone.

### Tool annotations

Every tool carries MCP annotations that your client may show. They are hints only: adnek enforces permissions and
policies on the server whatever the client shows.

| Annotation | Tools |
|---|---|
| `readOnlyHint: true`, `idempotentHint: true` | Every read tool |
| `destructiveHint: false` | Changes that only add: `create_annotation`, `create_site`, `create_publishable_key`, `request_ingest_token`, `propose`, `set_error_group_state` |
| `destructiveHint: true` | Changes that may overwrite or delete: the `save_…` and `delete_…` tools, `set_site_search`, `update_site`, `update_privacy`, `update_tracking_config`, `revoke_publishable_key`, `send_test_notification`, `invite_member`, `apply_config_plan` |
| `idempotentHint: true` (changes) | The deletions and the tools that set a whole value: `set_site_search`, `update_site`, `update_privacy`, `update_tracking_config`, `set_error_group_state` |
| `openWorldHint: true` | Tools that send outside adnek: `save_alert`, `save_scheduled_report`, `save_webhook`, `send_test_notification`, `invite_member`, and `apply_config_plan` and `propose`, whose changes may be such a tool. All other tools: `false`. |

## Prompts and skills

The server offers four prompts that your client may show as commands:

| Prompt | What it does |
|---|---|
| `integrate_tracker` | Adds adnek to the project's code and checks the install, see below. |
| `weekly_review` | Calls `get_digest`, then explains what moved. |
| `investigate_drop` | Checks tracking health first, then unusual days, `explain_change` and annotations. |
| `setup_goals_from_site` | Runs `suggest_goals` against the existing goals; a person creates the goals. |

The same workflows ship as [Agent Skills](../skills/), one folder with a `SKILL.md` each:
[`integrate-adnek`](../skills/integrate-adnek/SKILL.md), [`weekly-review`](../skills/weekly-review/SKILL.md) and
[`investigate-drop`](../skills/investigate-drop/SKILL.md). Copy a folder into your agent's skills directory (for
Claude Code `.claude/skills/`), or let the client load them from adnek: `/mcp` and `/mcp/readonly` serve them over the
Skills extension (`io.modelcontextprotocol/skills`, declared in `server/discover`). `skills/list` lists each skill with
its frontmatter and a manifest (URI, SHA-256 digest and size of each file), `skills/get` returns one by URI, and
`resources/list` and `resources/read` serve each file as `skill://<name>/SKILL.md`. Skills only describe tool calls;
each tool still checks the connection's permissions.

### Add tracking to a project with Claude Code

With adnek connected (a token with `stats:read`, or OAuth), ask Claude Code in your project to "integrate adnek
tracking", or run the prompt `integrate_tracker`. It calls `get_tracking_setup` for your website or app and platform,
adds the snippet or SDK, runs the project, sends one test event with a unique name and calls `verify_install` with that
name as `marker`:

```json
{"site_id": 1, "marker": "adnek_install_check_7f3a", "expect_events": ["signup"]}
```

The answer says whether events arrive (`receiving`, counted since `counted_from`), `marker_seen`, a count per expected
event, and for dropped events the reason with a hint. For example, `host` means you add the development host such as
`localhost` under Settings › Privacy › Allowed hosts, and `consent` means you wire the consent call into your banner.
Claude Code fixes the code and checks again. The website or app must exist first, unless the policy lets the client
call `create_site` ([Configure adnek from Claude Code](ai-agents.md#configure-adnek-from-claude-code)).

## Resources and change notifications

Clients that attach context instead of calling tools can read the state as MCP resources:

| Resource | Content | Same as | Fresh for |
|---|---|---|---|
| `adnek://org/state` | Organization overview (JSON) | `get_org_state` | 60 s |
| `adnek://sites/{id}/state` (template; `id` from `list_sites`) | One website, app or group; names written by members inside the marked untrusted-data block | `get_site_state` | 60 s |
| `adnek://catalog` | Metrics and dimensions of the organization (JSON) | `get_catalog` | 5 min |

A resource read is checked and limited exactly like its tool: the same permission, the same restrictions (toolsets,
denied data classes, call limits, read budget, longest period), the same query limits and one `mcp.tool_called` audit
entry per read (target type `mcp_resource`, target the URI). `resources/list` shows only what the connection may read;
an OAuth client without the scope gets the same `insufficient_scope` step-up as for the tool. Every read carries
`cacheScope: "private"` and `ttlMs` (the "fresh for" above); tool and resource lists are private too. `/mcp`,
`/mcp/readonly` and stdio offer resources, `/mcp/embed` does not.

### Subscribe to changes

A client on protocol `2026-07-28` can open a `subscriptions/listen` stream with the resource URIs it wants to follow,
instead of reading again after `ttlMs`:

```json
{"jsonrpc": "2.0", "id": 7, "method": "subscriptions/listen",
 "params": {"notifications": {"resourceSubscriptions": ["adnek://org/state", "adnek://sites/1/state"]}}}
```

The answer is a long-lived Server-Sent Events stream on the `POST`: first `notifications/subscriptions/acknowledged`,
then `notifications/resources/updated` with the URI whenever that state changes, each tagged with the subscription id.
Read the resource again to get the new state.

What counts as a change:

- an audited change of a website's or app's settings, keys, privacy or tracking settings, of goals, funnels, segments, dashboards,
  calculated metrics, custom dimensions, channel rules, alerts or webhooks, of members or of the MCP policy, on any
  replica (`adnek://catalog` only for calculated metrics, channel rules, custom dimensions and goals);
- a change of a website's or app's tracking health (`receiving`, `quiet` or `no_data`, or dropped events starting or stopping in
  the last hour), checked once a minute.

Changes within two seconds arrive as one notification per URI.

| Rule | Value |
|---|---|
| Subscribed URIs | At most 20 per connection on each server process, across `/mcp`, `/mcp/readonly` and stdio (a stream without URIs counts as one; a URI named twice counts once). A request over the limit is refused before any URI is checked. Each stream counts as one call against `limits.per_min` and `limits.per_day`. |
| Authorization | Every URI is checked like a read and audited (`mcp.tool_called` with `details.subscribe`). One URI the connection may not read refuses the whole request. |
| Re-check | Every minute. A revoked or expired token, a suspended agent, MCP turned off or a URI the connection may no longer read ends the stream, and so do 30 minutes without a notification. adnek ends it with the listen request's result; open a new stream, with a fresh token if it expired. An ended stream adds one `denied` audit entry per URI with `details.ended` and the reason. |
| Keep-alive | A comment every 30 seconds. |
| Not supported | `resources/subscribe` of earlier protocol versions (a stateless server has no session to notify; `initialize` does not offer it, and a call answers `-32601`). `toolsListChanged`, `promptsListChanged` and `resourcesListChanged` are not acknowledged, because these lists never change while adnek runs. |

Behind a proxy, allow idle reads longer than 30 seconds and do not buffer `text/event-stream` responses. The Caddy
configuration of the compose deployment sets no write or idle timeout, and the Helm chart recommends
`nginx.ingress.kubernetes.io/proxy-read-timeout: "660"`. Several replicas share changes over NATS
(`adnek.state.<org>.<site>`, core NATS, no stored messages): API and MCP pods connect to `ADNEK_NATS_URL`. Without NATS a
process notifies only of its own changes.

## Charts and exports

### Draw a chart

`render_chart` takes the arguments of `query` plus:

| Argument | Values |
|---|---|
| `type` | `line`, `area`, `bar`, `stacked_bar`, `pie`, `donut`, `table` or `kpi` |
| `width`, `height` | Pixels, 240-1600 × 120-1200; default 800 × 400 (key figures 160 high) |
| `theme` | `light` or `dark` |
| `title` | Optional |
| `format` | `png`, `svg` or `both` (default) |

adnek draws the chart itself, in the colours, font and layout of its web charts. The PNG comes as image content, the
SVG as text, and `structuredContent.data` holds the rows drawn (at most 500; `truncated` when the query had more). A
time series (`interval`) suits line, area and bars; with one dimension each value is a series (the 7 largest plus
*Other*), and a comparison period is drawn dashed. A breakdown suits bars, pie, donut and table. `kpi` shows each
metric's total with its change against the comparison period. The query runs exactly as `query` runs it. Labels from
visitor data are drawn as plain text, cleaned of control characters and shortened.

```json
{"site_ids": [1], "from": "2026-03-01", "to": "2026-03-31", "metrics": ["visitors"], "interval": "day", "type": "line"}
```

### Export a file

`export_report` returns the file inside the tool result, as an embedded resource (`blob`, base64) with name, MIME type
and size. It never sends a link or an email.

| Format | Content |
|---|---|
| `csv`, `xlsx` | The table of one query (the arguments of `query`, without a comparison period), at most 10,000 rows (`truncated` when cut), a header row of display names. Text cells starting with `=`, `+`, `-` or `@` get a leading `'`. |
| `pdf` | The print report of one website, app or group: `title` and `blocks` (`kpis`, `chart`, `top`) as `POST /api/v1/sites/{id}/report.pdf`, compared with the previous period or `compare_from`/`compare_to`. Aggregate data only. |

```json
{"format": "xlsx", "site_ids": [1], "from": "2026-03-01", "to": "2026-03-31", "metrics": ["visitors", "pageviews"], "dimensions": ["page"]}
```

A file is at most 8 MB. adnek makes it in the background:

- A client that declares the MCP Tasks extension (`io.modelcontextprotocol/tasks`) gets a task (`resultType: "task"`,
  `taskId`, `ttlMs`, `pollIntervalMs`), polls `tasks/get` until the status is `completed` and may stop it with
  `tasks/cancel`.
- Any other client gets `report_id` with `status` `working` (a small file often comes at once with `completed`) and
  calls `get_export` after `poll_interval_ms`.

Task ids and report ids are signed and work only for the credential that asked, for 30 minutes (`expires_at`). The file
is made with that credential's rights at the time, within its query limits and read budget. The call and the finished
file are both audited. With several replicas, a poll that reaches another replica makes the file again there, and a
cancel reaches only the replica that received it. Each process keeps at most 4 files per connection, 16 per
organization and 64 in all. When a limit is full, a new export replaces the oldest finished file of the same connection
or organization, never someone else's, and is refused with "exports in progress" while all of them are still being made.

### The chart app

Hosts that support MCP Apps (extension `io.modelcontextprotocol/ui`, for example Claude and VS Code) show `render_chart`
and `query` results as an interactive chart: both tools link the app resource `ui://adnek/chart`
(`_meta.ui.resourceUri`, MIME type `text/html;profile=mcp-app`). It shows a line, area, bar or pie chart, a table or key
figures, with values on hover. *Refresh* runs `query` again through the host, so every call goes through your connection
with its permissions, restrictions and audit. The app is one page with its script and styles inline; its Content
Security Policy allows only them and no network access, and it shows every value as text. The resource is offered only
to connections that may use `render_chart`, with `cacheScope: "private"`. `/mcp/embed` does not offer it.

## Audit

Every tool call, reads included, writes one `mcp.tool_called` entry to the organization's audit log (Settings ›
Security › Audit log, category *AI tool calls (MCP)*). Each entry is one row, so an agent that makes many calls fills
the log accordingly; the log's normal retention applies.

| Field | Content |
|---|---|
| Target | The tool (or the resource URI, target type `mcp_resource`) |
| Actor | The credential, OAuth client and person or service account; for agents also `agent_id` and `agent_group` |
| Outcome | `success`; `denied` for a missing scope, role, access to the website or app, or policy; `failure` for invalid arguments and errors |
| Request | The client's address and user agent family, and a request id (the `X-Request-Id` response header; a well-formed `X-Request-Id` from your proxy is kept: at most 64 letters, digits, `-`, `_` and `.`) |
| `details.args_hash` | A keyed hash of the arguments, so equal calls can be matched without storing filter values |
| `details.classes` | The data classes the call read, including those of its metrics, dimensions, filters, funnel steps and retention events |
| `details.site_ids`, `rows`, `duration_ms` | The websites and apps, the size of the result and the duration |
| `details.read_rows`, `read_bytes` | What ClickHouse read for the call's report queries (0 for tools that run none) |
| Arguments of changes | Logged with free text (`note`, `description`, a proposal's `rationale` and `evidence`) replaced by `[redacted]` |

Visitor-level reads also write their `visits.read` entry, and changes write the entry of the REST endpoint they ran
through (`goal.created`, `site.created`, …, with `"via": "mcp"`), with the same request id. `tasks/get` and
`tasks/cancel` of an export are logged too (target type `mcp_task`).

Requests refused before any tool runs are logged as `denied` with a `reason`: `mcp_off` (the organization turned MCP
off) or `agent_unsupervised` (a suspended agent's token), at most once a minute per credential and reason, so a client
retrying in a loop does not fill the log.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `401` on `initialize` | Wrong, expired or revoked token, or an embed token on `/mcp`. Create a new token or sign in again. |
| `403` for every token, `401` for every OAuth connection | The organization turned MCP off (Allow MCP connections). An owner turns it on. |
| A tool is missing from the client | Its permission is outside your role, your token's scopes, the MCP policy or your toolsets, or a data class is denied. `get_access` lists the tools you can call and those a token with more scopes could call. |
| `insufficient_scope` | The OAuth connection lacks the tool's scope. Your client asks you to approve the extra scope; tokens need a new token with that scope. |
| `403` with `agent_unsupervised` | The agent has no supervisor. An owner or admin assigns one under AI access ([suspension](ai-agents.md#supervision-and-suspension)). |
| `403` with `network_not_allowed` | The agent's token is used outside its allowed networks. |
| `429` with `rate_limited` and `Retry-After` | Too many wrong tokens came from your address (shared egress addresses count together). Wait the given seconds; the token itself stays valid. |
| `400` "JSON-RPC batches are not supported" | The client sent several requests in one JSON array. adnek takes one request per `POST`, as MCP does from protocol `2025-06-18` on. |
| A call is refused with a time to wait | A call limit or the daily read budget is used up. `get_access` shows the use. |
| A query fails and asks to narrow the period | It hit `ADNEK_MCP_QUERY_TIMEOUT` or `ADNEK_MCP_MAX_BYTES_PER_QUERY`. Ask for fewer days, fewer websites and apps or more filters. |
| A change answers `confirmation_required` or `approval_pending` | Normal. See [How changes are released](ai-agents.md#how-changes-are-released). |
| A subscription stream closes after about a minute | A proxy buffers or times out `text/event-stream`. See [Subscribe to changes](#subscribe-to-changes). |
| `adnek mcp --stdio` does not start | `ADNEK_TOKEN` is missing or invalid, or MCP is off for the organization. |
