# AI agents, changes and approvals

This page is for owners and admins who let AI clients work with adnek: agents that run on their own, and AI clients
that change configuration. It covers how you give an agent limited access, how changes made over MCP are confirmed or
approved by a person, and where you approve them. Connecting a client and the organization's MCP policy are on
[Connect AI clients (MCP)](mcp.md).

## Connect an agent

For an agent that runs without a person in the chat (a scheduled digest, a monitoring bot, one agent of a group), use
Settings › Security › AI access › *Connect an agent* instead of a personal token. It creates a service account of kind
`agent` for this one agent ([agent accounts](sso-and-users.md#agents)) and a token. Creating it needs a fresh sign-in.

1. **Agent.** Name, an optional group label (for example `paperclip`; agents of one group are listed together), the
   role (Viewer or Analyst) and a supervisor: the member who answers for the agent. Only members whose own role covers
   the agent's role are offered.
2. **Access.**
   - Endpoint: *Read only* (`/mcp/readonly`, recommended) or *Read and propose changes* (`/mcp` with `write_mode`
     `propose`, so every change waits for a person's approval).
   - Websites and apps: all, or selected ones.
   - Data: visitor-level data (off; only offered when the MCP policy allows it), commerce data and error texts (on;
     turning them off adds them to the token's `deny_classes`).
   - Calls per minute and per day (optional), allowed networks (optional).
   - Sign-in: a token, or an OAuth client with a public key or a secret, see
     [OAuth client credentials](#oauth-client-credentials-for-headless-agents).
   - Lifetime: 30 or 90 days. Owners and admins can also choose *Never expires*, whatever the organization's policy on
     non-expiring service tokens; AI access then marks the agent with a warning for as long as it exists.
3. **Result.** The MCP URL, the token (shown once) and configuration for Claude Code, other HTTP clients and local
   stdio. The snippets read the token from the `ADNEK_TOKEN` environment variable, so it never sits in a config file.

The token gets `stats:read`, plus `visits:read` if you allowed visitor-level data. Creation is audited as
`token.created` with `never_expires`, `expires_at`, the scopes, websites and apps and the restrictions.

Rules for every agent:

- **MCP only.** Agent tokens work on `/mcp`, `/mcp/readonly` and stdio. The REST API refuses them with `403` and
  problem type `agent_mcp_only`.
- **Scopes within the MCP areas.** An agent's scopes must be covered by `stats:read`, `visits:read`, `config:write`,
  `sites:create`, `sites:manage`, `sites:delete`, `alerts:write`, `members:read`, `audit:read` and `members:invite`.
  Anything else, such as `shares:manage` or `ingest:write`, answers `422`. The organization's MCP policy still decides
  which of them work.
- **Changes are proposed.** An agent token without an explicit `write_mode` proposes: each change it may make waits for
  an approval.

## Manage agents and connected apps

Settings › Security › AI access (owners and admins) lists:

- every member's connected apps (OAuth connections: app, person, access, last use);
- every agent (group, supervisor, expiry, last use, *OAuth client* when it has one);
- the embed profiles ([Embed adnek in your app](mcp-embed.md));
- the organization's open approvals.

| Action | What it does |
|---|---|
| *Show activity* | The agent's or app's `mcp.tool_called` entries of the last 30 days. *Show all AI tool calls* opens the audit log. |
| *Edit restrictions…* | Replaces the [MCP restrictions](mcp.md#restrictions-per-token-or-connection) of an agent's tokens or of one of your own connected apps (fresh sign-in). Tokens of an agent with the same restrictions are edited together; tokens a save missed are named and retried alone. Other people's connections can only be disconnected. |
| *Edit…* | Changes an agent's supervisor, group and allowed networks (fresh sign-in; `PATCH /api/v1/orgs/{org_id}/service-accounts/{id}` with `supervisor_user_id`, `group`, `allowed_cidrs`, where `[]` allows any network). |
| *Skip confirmations…* | Lets an agent skip T1 confirmations, see [below](#skip-confirmations-for-an-agent). Owners only. |
| *Rotate credential of …* | A new secret or new public keys for an agent's OAuth client. |
| *Disable…*, *Enable…* | Stops or resumes the agent. Enabling needs a fresh sign-in, disabling does not. |
| *Disconnect…*, *Revoke…* | Stops one connection or token on its next request. |
| *Revoke all AI access* | Disconnects every app connected to `/mcp` and revokes every agent token at once (fresh sign-in, audited as `ai_access.revoked_all`). The agents stay and can get new tokens. Personal tokens, other service tokens and apps connected to the REST API stay; revoke them one by one. |

Every other change of an agent (name, role, visitor data) also needs a fresh sign-in. A token used from outside the
agent's allowed networks is refused with `403` and problem type `network_not_allowed`; this does not count as an
invalid token for rate limiting.

API: `GET /api/v1/orgs/{org_id}/oauth-grants` and `DELETE /api/v1/orgs/{org_id}/oauth-grants/{id}` (`tokens:manage`),
`POST /api/v1/orgs/{org_id}/ai-access/revoke-all` (`tokens:manage` and `service_accounts:manage`, browser session
only). The audit log filters by `grant_id`.

## Supervision and suspension

Every agent has a supervisor whose role covers the agent's. When the supervisor leaves the organization, is disabled
or no longer holds the agent's role, the agent is suspended:

- AI access shows *Suspended – no supervisor*, and the service account list shows `unsupervised: true`.
- Its tokens are refused: over REST with `403` and problem type `agent_unsupervised`, on `/mcp` with `403` and a body
  starting `agent_unsupervised:`, by `adnek mcp --stdio` with that error, and at the token endpoint with
  `unauthorized_client`.
- A suspended token does not count as a wrong guess towards the limit of invalid tokens per address.

Nothing is revoked. The agent works again when an owner or admin assigns a supervisor with *Assign a supervisor…*, or
when the supervisor is enabled again or gets the role back. Details and audit entries:
[agents](sso-and-users.md#agents).

## OAuth client credentials for headless agents

Instead of a long-lived token, an agent can get an OAuth client (the MCP extension *OAuth Client Credentials*). Choose
*Sign-in* › *OAuth client with a public key* (recommended) or *OAuth client with a secret* in *Connect an agent*. The
client has what a token of the agent would have: scopes, websites and apps, restrictions, lifetime, allowed networks
and supervision. The agent never sends the client credential to `/mcp`. It asks the token endpoint for an access token
that lasts 15 minutes, and asks again when it gets `401`:

```sh
curl https://analytics.example.com/oauth/token \
  -u "adkc_…:$ADNEK_CLIENT_SECRET" \
  -d grant_type=client_credentials \
  -d resource=https://analytics.example.com/mcp
```

| Topic | Rule |
|---|---|
| Client authentication | `private_key_jwt` (RFC 7523): `client_assertion_type=urn:ietf:params:oauth:client-assertion-type:jwt-bearer` and a `client_assertion` signed with the agent's private key. `iss` and `sub` are the client ID, `aud` is the issuer `https://analytics.example.com` (not the token endpoint), `exp` at most one hour ahead, and a `jti` that is never reused. Keys: a JWK Set of RSA (2048 bits or more), EC P-256/P-384 or Ed25519 keys; adnek stores no private key. Or the client secret, by HTTP Basic (`client_secret_basic`) or in the body (`client_secret_post`); it is shown once. |
| Resource | `/mcp` (default) or `/mcp/readonly` (the token then gets `write_mode` `read` on both). The REST API is refused with `invalid_target`, and an agent token presented there gets `401`. |
| Scope | Optional; may narrow the client's scopes (`invalid_scope` beyond them). |
| Errors | A wrong secret or assertion, or a revoked or expired client: `401 invalid_client`. A suspended agent, a request from outside its allowed networks or an organization with MCP turned off: `400 unauthorized_client`. |
| Requirements | `ADNEK_SECRET_KEY`; without it the server does not offer the grant. |

The access tokens are signed, not stored. Every use checks the client as it is now, so revoking it, disabling or
suspending the agent, changing its restrictions or networks, and *Rotate credential* (a new secret or new public keys;
the client ID stays) take effect on the next call, also for tokens already issued.

API: `POST /api/v1/orgs/{org_id}/service-accounts/{id}/tokens` with `"oauth_client": {}` (secret) or
`"oauth_client": {"jwks": {…}}` answers `client_id` and `client_secret` instead of `token`;
`POST …/tokens/{token_id}/rotate` with `{}` or `{"jwks": {…}}`. Both need a browser session with a fresh sign-in. The
token list shows the client by `oauth_client_id` and `client_auth`. Audit: `token.created`, `token.client_rotated` and
`oauth.client_credentials` (each token issued or refused, with the client ID and the reason).

## Enterprise-managed authorization (ID-JAG)

If your organization signs in with an OIDC identity provider, the provider can decide which AI clients your members
use with adnek (the MCP extension *Enterprise-Managed Authorization*). An owner turns on *Accept identity assertion
grants* on the organization's [single sign-on connection](sso-and-users.md#ai-clients-through-the-identity-provider-id-jag).
A client then exchanges the member's sign-in at the identity provider for an Identity Assertion JWT Authorization Grant
(ID-JAG, RFC 8693 token exchange with audience `https://analytics.example.com`) and presents it at adnek's token
endpoint:

```
POST /oauth/token
grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer&assertion=<ID-JAG>
  &client_id=<client>&client_assertion_type=…&client_assertion=<private_key_jwt>
```

What adnek checks:

- the ID-JAG's `typ` (`oauth-id-jag+jwt`), that its issuer is the identity provider of a connection with the setting
  on, its signature against that provider's published keys, `aud` (adnek's issuer), `exp` (at most one hour ahead),
  `iat`, `jti`, that `client_id` is the client that authenticates, and the `resource` (`/mcp` or `/mcp/readonly`, never
  the REST API);
- each ID-JAG is exchanged once: a second exchange answers `invalid_grant`;
- the subject must be linked to a member by an earlier single sign-on; no account is created;
- the client must authenticate with `private_key_jwt`: a client metadata document with
  `"token_endpoint_auth_method": "private_key_jwt"` and its public keys inline in `jwks`. Public clients get
  `401 invalid_client`.

The access token lasts 1 hour, without a refresh token: the client asks the identity provider for a new ID-JAG. It acts
as the member, with the scopes of the ID-JAG that the member's role holds and the MCP scope ceiling covers. There is no
consent screen. The connection appears under Connected apps and AI access and can be disconnected there; removing the
member ends it.

Two-step verification: the ID-JAG's `amr` and `acr` claims count as for a browser sign-in through the connection (its
two-step setting). With evidence of a second factor, or with *trust*, the token counts as two-step verified, so
*Require two-step verification* is met. With *require*, an ID-JAG without that evidence is refused. Every exchange
counts as a single sign-on, so where single sign-on is required, the member's MCP connections keep working while the
identity provider keeps issuing ID-JAGs.

Refusals answer `invalid_grant`, `invalid_target`, `invalid_scope` or `access_denied` (the description names why:
`role`, `mfa_required`, `mcp_disabled`, `client_not_allowed` or `no_scopes`) and are audited as `oauth.id_jag_refused`;
so are failed client authentications on this grant (at most 5 entries per minute and address, never the assertion).
Issued tokens are audited as `oauth.id_jag_exchanged`, with the assurance level the identity provider vouched for.

The authorization server metadata (`/.well-known/oauth-authorization-server`) lists `client_credentials` and
`urn:ietf:params:oauth:grant-type:jwt-bearer` in `grant_types_supported` when they are available, `private_key_jwt`,
`client_secret_basic` and `client_secret_post` in `token_endpoint_auth_methods_supported` with the signing algorithms,
and `urn:ietf:params:oauth:grant-profile:id-jag` in `authorization_grant_profiles_supported`. It never lists which
identity providers are trusted.

## How changes are released

A change over MCP runs through the same `/api/v1` endpoint as in the web UI, inside the server and as the caller. The
role, the token's scopes, the MCP policy and every check of the endpoint apply, and the endpoint writes its audit entry
with `"via": "mcp"`. Each tool takes only its own arguments (`create_site` cannot set a tracking host or make a group,
for example). Its tier decides how a call is released:

| Tier | For | What happens |
|---|---|---|
| T0 | Notes, private segments, dashboards and saved reports, proposals, error group states | Runs at once. |
| T1 | Reversible changes inside adnek: goals, funnels, calculated metrics, shared segments, dashboards and saved reports and deleting them, website settings, tightening privacy where it only stores less, `create_publishable_key`, `create_site` | The first call answers `status: confirmation_required` with a `summary`, adnek's `diff` and a `confirm_token`. The client asks you, then repeats the call with `confirm_token`. Clients with form elicitation (MCP 2026-07-28) show the confirmation in their own UI instead. |
| T2 | Deletions without a trash (`delete_goal`, `delete_funnel`, `delete_calculated_metric`), `revoke_publishable_key`, `delete_site`, everything that sends data out (alerts, scheduled reports, webhooks, test sends), changes of data collection, `request_ingest_token`, `invite_member`, and every T1 change of a connection with `write_mode` `propose` | The call answers `status: approval_pending` with `approval_id` and `approval_url`. A person approves it in adnek; the client polls `get_approval`. |
| T3 | Everything without a tool: members and roles, security policies, credentials, loosening privacy, new notification channels and recipients, share links, restoring from the trash | Only in the web UI. Tools link the page (`settings_url`). |

`get_access` lists the tier your calls run at (`tiers`). With `write_mode` `propose`, T1 shows as T2; with skip
confirmations, as T0.

A `confirm_token` is valid for 10 minutes, once, for exactly this credential, tool and arguments. Every change is
checked against its endpoint's request schema when it is planned (types, required fields, allowed values, lengths), so
`dry_run`, a confirmation or an approval never show a change the endpoint would refuse as malformed. What only the
endpoint checks when it runs, such as a duplicate goal name or a funnel step pointing to a deleted goal, can still fail
then.

Every change takes two more arguments:

- `dry_run: true` returns the tier, a `summary` and adnek's `diff` (`action` create, update, delete or send, `object`,
  `label`, and `fields` with `before` and `after`) without changing anything.
- `client_ref` (1-200 characters) is an idempotency key per credential. A repeated call with the same `client_ref`
  returns the first result (`replayed: true`); the same `client_ref` with other arguments is refused. References are
  kept for 7 days.

### Skip confirmations for an agent

T1 is an operating brake, not a security boundary. An owner can let an agent skip it: *Skip confirmations…* on the
agent in AI access, which then shows *Skips confirmations* (API:
`PUT /api/v1/orgs/{org_id}/service-accounts/{id}/write-without-confirmation` with `{"enabled": true}`, owners only,
fresh sign-in, audited as `service_account.write_without_confirmation`; the service account shows
`write_without_confirmation`). It never skips T2. Because `write_mode` `propose` turns T1 into T2, it only affects
tokens with `write_mode` `direct`. Agent tokens propose unless set otherwise, and the dialog says so when none of the
agent's tokens is direct.

### Plans

`apply_config_plan` takes `plan`, a list of 1-20 changes: `{"tool": "save_goal", "arguments": {...}}`. A step can be
any change tool of the [`config` and `tracking` toolsets](mcp.md#tools) except `request_ingest_token` and the plan
itself; `create_annotation`, `set_error_group_state`, `propose` and `invite_member` are not steps.

- adnek plans every step first (arguments, permissions, diff) and refuses the whole plan if one step cannot be made.
  `dry_run` returns the diff of each step in `changes`.
- The plan is released once, at the highest tier of its steps: one confirmation for T0 and T1 steps, one approval for
  all steps if one is T2 (or the connection proposes).
- The steps run in order, each through its own endpoint. The REST API has no transactions across endpoints: if one
  fails, the steps before it stay and the ones after it do not run. The result has `status: failed`, names the failed
  step in `summary` and lists each step in `items` as `done` (with its result), `failed` (with the error) or `not_run`.
- With a `client_ref`, repeating a failed plan returns that report instead of running the first steps again. Send a
  new plan with the remaining steps. An `update_site` step that fails after its first of two requests says
  `partly done: …`.
- An OAuth connection that lacks a step's scope is asked for the scopes of the plan's steps.

## Approve or deny a change

A change at T2 waits on adnek's approval page `https://analytics.example.com/approve/<id>`. The link carries no
credential and no personal data; you sign in as usual. Only the person the approval waits for can decide: the user of
an OAuth connection or personal token, or, for a service account, its supervisor or an owner.

Where you find open approvals:

- your own: Settings › API & apps › Approvals (API `GET /api/v1/me/approvals`);
- every open approval of the organization: Settings › Security › AI access, owners and admins (API
  `GET /api/v1/orgs/{org_id}/approvals`, `tokens:manage`; `?all=true` includes decided ones).

The page shows adnek's diff of each change and the client's text in a separate box marked as written by the AI. Its
heading names only the kind of change and the number of changes, never a name the client chose. Recipients of alerts,
reports and webhooks are named with your rights, not the requester's ([Alerts and webhooks over MCP](#alerts-and-webhooks-over-mcp)).

When you click **Approve**, adnek plans every change again with the rights of both you and the requesting connection
as they are now:

| Result | When |
|---|---|
| The changes run | Otherwise. They run to the end even if the browser goes away. The result lists each change as `done` (with the endpoint's answer), `failed` or `not_run`, as `get_approval` shows them in `items`. |
| `403`, the approval stays open | You or the connection may no longer make a change, or the connection's restrictions now rule it out (`write_mode` `read`, toolsets, data classes, also of what an alert, report or webhook sends). |
| `409 agent_unsupervised` | The requesting agent is suspended. |
| `409 requester_gone` | The requesting connection was revoked. |
| `409 stale`, the approval closes with status `stale` | What the change would change was changed or removed since the request (a goal edited in the UI, a channel no longer verified, a website moved to the trash). Nothing runs; the client can look at the current state and ask again. |
| `503`, the approval stays open | The current state could not be read (database or query limit busy). Nothing runs; approve again in a moment. |

Deletions and secrets (an ingest token) need a sign-in within the last 10 minutes (the approval's `step_up`). A change
of a scheduled report needs its permission on every website and app of the report. A test send keeps of each delivery
only `kind`, `status` and `error`, never the recipient.

| Limit | Value |
|---|---|
| Open approvals expire | after 10 minutes for people in a chat (OAuth, personal tokens), 24 hours for service accounts, 7 days for proposals |
| Open approvals per connection | 10 at a time |

Audit: `approval.requested`, `approval.granted` (with the outcome), `approval.denied`, `approval.expired`,
`approval.stale`. API: `GET /api/v1/approvals/{id}`, `POST /api/v1/approvals/{id}/approve` and `/deny` (browser session
only).

## Proposals

`propose` files a proposal in the approvals inbox of the people in charge: a `title`, a `rationale` (plain text; links
are not clickable), `evidence` (up to 20 references to tool calls or queries the agent ran, with a note) and optionally
`changes`, up to 20 calls of change tools with their arguments. adnek plans each change at once and refuses the
proposal if one cannot be made. Approving the proposal runs its changes like an approval. Recommendations outside
adnek, such as budgets or prices, belong in the text.

```json
{"title": "Track trial signups", "rationale": "38% of trials start on /pricing; no goal measures it.",
 "evidence": [{"tool": "query", "args": {"metrics": ["visits"], "dimensions": ["entry_page"]}, "note": "last 30 days"}],
 "changes": [{"tool": "save_goal", "arguments": {"site_id": 1, "name": "Trial signup", "match_type": "event_name", "match_value": "trial_start"}}]}
```

## Configure adnek from Claude Code

A developer can add a website and set it up from the coding agent that builds the integration. In the MCP policy,
tick Configuration and Set up websites and apps (Settings › Security › Policies › AI and MCP). Then connect Claude Code
to `https://analytics.example.com/mcp` (OAuth; it asks for the scopes on first use) or with a personal token over stdio.
A session typically runs:

1. `get_access`: what the connection may do and at which tier.
2. `create_site` with a `client_ref` (T1: Claude Code shows the confirmation, or asks you and repeats the call with
   `confirm_token`). The result holds the new website id (`site_id`) and its snippet.
3. `get_tracking_setup` for the platform (for example `nextjs`). Claude Code adds the snippet or SDK and sends a test
   event; `verify_install` with that marker confirms that events arrive, or explains drops.
4. `suggest_goals` once data comes in, then `apply_config_plan` with `dry_run: true` to show you one diff of all
   changes:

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

   The same call without `dry_run` (and with a `client_ref`) needs one confirmation for the whole plan. A plan with a
   deletion waits for one approval in adnek instead.
5. Server-side tracking: `request_ingest_token` for the website. You approve it in adnek with a fresh sign-in; the
   approval page shows the token once, and you copy it into the project's `.env` as `ADNEK_INGEST_TOKEN`. Claude Code
   never sees the secret, so it writes code that reads `ADNEK_INGEST_TOKEN` from the environment.
6. Privacy: Claude Code reads the settings with `get_site_state` and tightens them with `update_privacy`, for example
   more `excluded_query_params` or a coarser `location_detail` (T1). A tightening that drops events, such as
   `consent_mode` `required` to match the consent banner it wired, waits for your approval (T2). Loosening is refused
   with a link to Settings › Privacy.

Every change shows up in the audit log with `"via": "mcp"`, and AI access lists the connection with its activity.

## Data collection over MCP

### Privacy settings

`update_privacy` changes a website's or app's privacy settings (`sites:manage`). Each field is classified by what the
change does. A call is released at the strictest tier of its fields, and refused if one of them loosens privacy: only a
person can do that, in the web UI, and the error names the page. A tightening that only stores less is T1. A
tightening that drops events changes data collection, so a person approves it (T2, no fresh sign-in needed), like
shortening the retention.

| Field | Tightens | Loosens (refused) |
|---|---|---|
| `retention_months` | shorter: T2, older events are deleted (0 = forever counts as longest) | longer, or forever |
| `store_ip_none` | on (T1) | off |
| `respect_dnt` | on: T2, requests with Do Not Track or Global Privacy Control are dropped | off |
| `excluded_query_params`, `referral_exclusions` | entries added (the complete new list; T1) | an entry removed |
| `url_rules` | rules appended at the end (the complete new list; T1) | a rule removed, edited, reordered or inserted before another |
| `excluded_ips`, `excluded_user_agents` | entries added: T2, their requests are dropped | an entry removed |
| `allowed_hosts` | a host removed: T2, its events are dropped | a host added |
| `consent_mode` | `optional` to `cookieless` (T1); to `required` from either: T2, visits without consent are dropped | to `optional`, or `required` to `cookieless` |
| `location_detail` | coarser (city, region, country; T1) | finer |
| `recording_sample_rate` | lower (0 counts as the default, 10; T1) | higher |
| `accept_without_key` | off: T2, events without a publishable key or ingest token are dropped | on |
| `cross_domain_linking`, `user_id_enabled`, `recording_unmask_text`, `visitor_log_enabled`, `cross_site` | off (T1) | on |

Very broad exclusions are refused like a loosening: IP ranges wider than `/8` (IPv4) or `/32` (IPv6), `0.0.0.0/0` and
`::/0` included, and user agent patterns shorter than 4 characters or found in the user agent of an ordinary browser
(such as `Mozilla`, `Chrome` or `Safari`). Entries already in the list stay as they are. `preset` applies a compliance
preset first, field by field under the same rules.

### Tracking and website settings

- `update_tracking_config` changes the first-party tracking host (`""` removes it and strict mode), strict mode and the
  heatmap sample. It is always T2. A new host stays pending until a person verifies it by DNS TXT record in the UI
  ([verify the tracking domain](tracking/multi-domain.md#verify-the-tracking-domain)); `get_tracking_setup` says so in
  `tracking_host_note`. adnek has no custom JavaScript setting.
- `update_site` is T1, except where it changes data collection, which is T2: a new domain (an app's app id) decides
  which events are accepted, and a currency without an ECB reference rate, before or after, rejects amounts sent in
  another currency. The same domain in another spelling (`https://Shop.Example/`) is no change. Name, time zone, a
  switch between ECB currencies and added excluded query parameters stay T1.
- `set_site_search` and `save_custom_dimension` only change how stored data is read and stay T1.

### Server-side tracking tokens

`request_ingest_token` asks for a server-side tracking token: a service token with only `ingest:write` on one website
or app (`site_id`, optional `name`), for [`POST /api/v1/ingest/events`](tracking/server-side.md#credentials). It is
always its own call (never in a plan or proposal) and T2.

- The approver needs `service_accounts:manage` (owners and admins) and a sign-in within the last 10 minutes.
- Approving creates the token on the organization's ingest service account and shows the secret once on the approval
  page, with a copy button and the `.env` line.
- The account is created on the first approval as *Server-side tracking* (*Server-side tracking (MCP)* if that name is
  taken), with the role Member and Site admin on each website or app it got a token for, the lowest roles that can send
  events. adnek recognizes it by a mark, not its name, so you can rename it. If you disable it, approvals fail until you
  enable it again; if you delete it, the next approval creates a new one.
- adnek keeps no copy of the secret. The tool result, `get_approval`, the approval page after a reload and the audit log
  (`token.created` with `"via": "approval"`) hold only the token id, its service account and the variable name
  `ADNEK_INGEST_TOKEN`. Revoke the token under Settings › Members › Service accounts.

### Deleting a website or app

`delete_site` moves a website, app or group to the trash (T2, `sites:delete`, the approver signs in again). How the
trash works and how to restore: [Delete and restore websites and apps](api.md#delete-and-restore-websites-and-apps).
`delete_goal`, `delete_funnel` and `delete_calculated_metric` stay T2 because they have no trash.

## Alerts and webhooks over MCP

Alerts, scheduled reports and event webhooks send data out of adnek, so every change to them, and every test send, is
T2 (`alerts:write`). They may only send to destinations that already exist and are verified. `list_notification_targets`
lists them for a website or app:

- **Members**: active members with a verified email address who can read the website or app (every one of a scheduled
  report). adnek checks them again when it sends. A test of a scheduled report goes to the approver's own address.
- **Notification channels** (Slack, Teams, signed webhooks): a channel is verified once a person sent a successful test
  from adnek (Settings › Notifications › Channels › *Send test*; `verified_at` on the channel). A test with an API
  token sends but does not verify. Changing the URL clears it until the next successful test.

`list_notification_targets` shows members by user id and masked email (`a***@example.com`), and their names only to a
connection with `members:read`. A change or test that names, or keeps, an unverified member or channel is refused
before it is filed, with the settings page to fix it. New channels, other recipients and share links have no tool; a
person adds them in the web UI.

| Tool | Does |
|---|---|
| `save_alert`, `save_scheduled_report`, `save_webhook` | Create one (without `id`) or change one (`id`; omitted recipients and channels stay) |
| `delete_alert`, `delete_scheduled_report`, `delete_webhook` | Delete one |
| `send_test_notification` | Send a test (`kind` `alert`, `webhook` or `scheduled_report`) |

What they send must be data the connection may read itself; the organization's and the connection's denied data
classes apply, checked again on approval and on test sends:

| Denied class | Refused |
|---|---|
| `commerce` | Alerts and report sections on revenue, orders or other commerce metrics; `order` and `refund` webhooks; `goal` webhooks whose goals (`goal_ids`, or every goal of the website) have a value |
| `error_text` | `new_error_group` alerts and `error_group` webhooks |
| `visitor` | Visitor-level dimensions and `goal` webhooks (each `goal.reached` carries one visit's channel, referrer, UTM parameters, country, device and page) |

adnek's diff names every destination as the requesting connection may see it: members as in
`list_notification_targets`, channels by name, kind and host. Each such field also lists whom it names, item by item
(`before_refs`, `after_refs`: `member:<user id>`, `channel:<id>`). The approval page names them again with the rights of
the person looking at it: members by name and full email address with `members:read`, otherwise masked, and channels
by name, kind and host. Those names appear only in the answers of `GET /api/v1/approvals/{id}`, `/approve` and `/deny`
(`resolved`, browser session only); the tool result, `get_approval` and the stored approval keep the requester's diff.
The page shows the whole rule of an alert.

## Invite members over MCP

Member and access management stays in the web UI, with one exception: `invite_member` asks for someone to be invited
(`email`, `role`, optional `sites` with a role on each website or app). It never invites by itself.

- It is always T2, also for a connection with `write_mode` `direct` or skip confirmations. It is not a step of a plan
  or a change of a proposal.
- It needs `members:invite` (owners and admins; `members:manage` includes it) and the MCP policy tick Invite members,
  which is off by default. The server must send email (SMTP); otherwise the tool is not offered.
- The role is at most `admin`, and at most the role of the one who asks and of the one who approves. Never `owner` or
  `billing`.
- The approver needs `members:manage`, a browser session and a fresh sign-in. adnek then invites in the approver's name
  and emails the invitation. The client never sees the invitation link: `get_approval` reports the invitation id,
  address, role and expiry.
- The invitation counts towards the 50 invitations per organization per day and is audited as `invitation.created`
  with `details.via` `mcp_approval`.

There is no tool to change roles, remove members, or create service accounts or tokens.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| The agent's token gets `403 agent_mcp_only` | Agents work only over MCP. Point the agent at `/mcp` or `/mcp/readonly`. |
| `422` when creating an agent token | A scope outside the MCP areas, such as `ingest:write` or `shares:manage`. |
| The agent proposes instead of changing | Its token has `write_mode` `propose` (the default for agents). Edit the restrictions to `direct` if confirmations are enough. |
| `approval_pending` never ends | Nobody approved it. Open approvals expire after 10 minutes (chat), 24 hours (service accounts) or 7 days (proposals). The approver finds them under Settings › API & apps › Approvals or AI access. |
| Too many open approvals | A connection may have 10 open at a time. Approve, deny or wait for expiry. |
| Approving answers `409 stale` | Something changed since the request. The client reads the current state and asks again. |
| Approving answers `403` | You or the connection may no longer make the change. Check roles, the MCP policy and the connection's restrictions. |
| `save_alert` is refused before it is filed | A recipient or channel is not verified. Send a test to the channel from adnek, or pick a member with a verified address. |
| `invite_member` is missing | The tick Invite members is off, the server has no SMTP, or the connection lacks `members:invite`. |
