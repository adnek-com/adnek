# Acceptance suite

Playwright end-to-end tests that prove a fresh adnek is ready to deploy and to embed in a website. By default the
suite starts its own isolated stack (`deploy/compose/docker-compose.yml` + `compose.e2e.yml`, unique project name,
fresh volumes, ports 18580/18590, random `ADNEK_SECRET_KEY`) and removes it afterwards. The stack includes a stub OIDC
identity provider (`idp/idp.mjs` on `node:24-alpine`): adnek reaches it as `http://idp:8080` (`ADNEK_SSO_PRIVATE_ISSUERS`
on in `compose.e2e.yml`), the tests on port 18582; besides discovery and JWKS it signs any claims posted to `/id-jag`
as an ID-JAG, so it is for tests only. A Mailpit mail sink receives every email adnek sends: it shares adnek's network
namespace, so `ADNEK_SMTP_URL` is `smtp://127.0.0.1:1025` (a loopback relay needs no STARTTLS), and the tests read the
messages over its API on port 18583 (`mailTo` and `mailedInvite` in `lib/helpers.ts`; the web UI is there too while a
kept stack runs). Invitations are therefore emailed, never shown as a link.

```sh
docker build -t adnek:dev .                       # the image under test (E2E_IMAGE to use another tag)
pnpm install
pnpm --filter @adnek/e2e exec playwright install chromium
pnpm --filter @adnek/e2e e2e                      # whole suite, ~5 min
pnpm --filter @adnek/e2e e2e tests/sites.spec.ts  # one file (the first-run setup always runs first)
```

| Variable | |
|---|---|
| `E2E_BASE_URL` | Run against an existing adnek instead of compose. Checks that need the containers (server log, CLI, database, metrics port) are skipped. |
| `E2E_ADMIN_EMAIL`, `E2E_ADMIN_PASSWORD` | Owner account of an existing instance (password only, no second factor). |
| `E2E_IMAGE` | Image for the compose stack, default `adnek:dev`. |
| `E2E_PORT`, `E2E_METRICS_PORT`, `E2E_SITE_PORT`, `E2E_IDP_PORT`, `E2E_MAIL_PORT` | Default 18580, 18590, 18581 (demo website), 18582 (stub identity provider), 18583 (mail sink API). |
| `E2E_KEEP=1`, `E2E_PROJECT`, `E2E_REUSE=1` | Keep the stack after the run; reuse a kept one (also set the same `ADNEK_SECRET_KEY`, `ADNEK_DB_PASSWORD` and `ADNEK_DB_READER_PASSWORD`). |

| File | Scenario |
|---|---|
| `01-first-run.spec.ts` | Setup token from the container log → wizard (admin, org, first site) → snippet, waiting → first event |
| `agents.spec.ts` | Settings › AI access › Connect an agent → token shown once with the MCP URL and snippets → `initialize` on `/mcp` → REST refuses the agent (`403 agent_mcp_only`) → agent listed with its group → Revoke → 401; supervisor removed → agent suspended (`403 agent_unsupervised`, `/mcp` 401) → *Assign a supervisor…* → works again; an agent with an OAuth client: client secret shown once with the client ID → `client_credentials` → `/mcp/readonly` (REST 401) → *Rotate credential* ends the old secret and its token → Revoke |
| `embed.spec.ts` | Settings › AI access › *New embed profile* on `srv_customer_id` (fresh sign-in) → a backend sends events through an ingest token and mints one embed token per subject with an `embed:mint` service token → on `/mcp/embed` each token sees only its subject's visits, a filter on the other subject finds none, `/mcp` refuses the token → *Disable…* → `401`, minting `409` → *Enable…* → the same token works again |
| `approvals.spec.ts` | A service account with `write_mode` `propose` proposes a website over MCP (`dry_run` first) → nothing changes → the owner opens it from Settings › API & apps › Approvals → `/approve/<id>` shows adnek's diff and the agent's text boxed apart, no links → Approve and apply → the website exists, `get_approval` says approved |
| `outbound.spec.ts` | A coding agent's personal token lists the notification targets over MCP (masked email, no names without `members:read`) → `save_alert` (T2) → the owner approves on `/approve/<id>`, the diff shows the rule and names the recipient with the owner's rights (the approval API's `resolved`; the client's diff and `get_approval` stay masked) → `send_test_notification` (T2) → approved → `get_approval` reports the delivery's kind and status (`sent`), never the address → the email is in the mail sink |
| `configure.spec.ts` | A coding agent's personal token adds a website over MCP (`confirmation_required` → `confirm_token`; the same `client_ref` replays) → `get_tracking_setup` → `apply_config_plan` with two goals and site search: `dry_run` shows three changes at T1, one confirmation runs them all → the goals and parameters exist |
| `ingest-token.spec.ts` | A coding agent's personal token asks for an ingest token over MCP (`request_ingest_token`, T2) → the owner approves on `/approve/<id>` and sees the secret once → it sends events → `get_approval`, the approval API and a reload never show it → `delete_site` (T2) moves the website to the trash: listed no more, its events dropped (`site_deleted`) → restored in Settings › Organization › General |
| `invite-member.spec.ts` | A coding agent's personal token asks for an invitation over MCP (`invite_member`, T2; policy tick *Invite members*) → the owner opens `/approve/<id>` with an hour-old sign-in → Approve → *Confirm it's you* → adnek emails the invitation (mail sink) → neither the tool results nor the approval API carry the link → the invitee accepts it in a second browser and joins as viewer |
| `auth.spec.ts` | Password sign-in/out, TOTP enrolment + sign-in, recovery code (single use), passkey via the CDP virtual authenticator, step-up "Confirm it's you" (session aged in Postgres) |
| `iam.spec.ts` | Invitation emailed to the mail sink (copy link against a server without email) → accept in a second browser → member sees only the granted site → role change → removal kills session and PAT → service token shown once → revoke → 401 |
| `sites.spec.ts` | Add site → snippet → privacy (allowed host, excluded parameter) → `examples/website` embedded → reports, realtime, goal (retroactive), parameter stripped → Delete moves it to the trash → restored with its data → to the trash again → *Delete permanently* with typed name and fresh sign-in |
| `errors.spec.ts` | Features › Errors → `data-errors` in the snippet → the demo website throws (uncaught error twice, rejection, reload) → Behavior › Errors: Browser, once per page load, stack without the script's query string → backend error with an ingest token joins the browser visit by `ip` + `ua` (browser address via `X-Forwarded-For`, trusted in `compose.e2e.yml`) → visitless error leaves traffic unchanged → resolve, reopen → bad token 401 → publishable key with "Accept events without a key" off, revoked key 400 |
| `matomo.spec.ts` | Requests captured from the real matomo.js replayed to `/matomo.php` → reports |
| `mcp.spec.ts` | MCP JSON-RPC with a PAT (scoped to the org); OAuth discovery → DCR → PKCE → consent screen → token → tools/list, audience, revoke; `skills/list`; a `subscriptions/listen` stream on a site state hears of a rename of the site |
| `mcp-policy.spec.ts` | Security policies › AI and MCP: tick *Visitor data* and *Commerce data* → a PAT sees the visitor tools on `/mcp` and no longer the commerce tools → untick → back |
| `output.spec.ts` | `render_chart` with a token for one site and 7 days: a PNG and an SVG of the pages, a longer period or another site refused → `export_report` CSV through `get_export` (another token's handle reads as not found) → XLSX as a task (Tasks extension, `tasks/get` until `completed`) → a second task: `tasks/cancel` (refused for another token) |
| `id-jag.spec.ts` | Settings › Single sign-on: the owner turns on *Accept identity assertion grants* for the stub IdP (hour-old sign-in → *Confirm it’s you*) → a member's IdP identity linked, a `private_key_jwt` client's metadata seeded → unknown subject `invalid_grant` → ID-JAG exchanged at `/oauth/token` → `list_sites` on `/mcp`, REST `401` → the exchange counts as the member's SSO sign-in |
| `security.spec.ts` | Security headers, cookie flags, CSRF, tracker CORS, `/metrics` not public, no CSP violations, axe (0 serious/critical) |
| `ui.spec.ts` | Select listboxes inside dialogs are clickable (`--z-popover` above `--z-overlay`) |

CI runs the suite in the `e2e` job of `.github/workflows/ci.yml`; traces, screenshots, the HTML report and the
server log (`test-results/adnek.log`) are uploaded as the `e2e-report` artifact on failure.
