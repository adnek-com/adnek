# Demo website

A small static site that uses every tracker feature, plus a Playwright test that clicks through it and checks the
numbers in adnek. See the [tracking guide](../../docs/tracking/README.md) for the explanations.

| Page | Shows |
|---|---|
| `index.html` | Pageview, custom event with value and property (`adnek('event', 'signup_click', {value: 49, props: {plan: 'pro'}})`), error tracking (`data-errors="true"`, `data-release`, `data-env`; a button throws an uncaught `TypeError`) |
| `about.html` | Automatic outlink (`https://example.com/partner`) and download (`/files/brochure.pdf`) tracking |
| `privacy.html` | Opt-out widget (`adnek('optout')` / `adnek('optin')`, state from the tracking host's `GET /api/optout`), button to change the consent choice |
| `app/` | Single-page app with history routing (`/app/`, `/app/reports`, `/app/settings`): each route is a pageview without tracking code |
| all pages | Consent banner: Accept → `adnek('consent', true)`, Decline → `adnek('consent', false)`; a stored acceptance is reported again on every page load |

No inline scripts (`site.js`, `app/app.js`), so the pages work under a strict CSP.

## Run it

Needs Node 18+ and an adnek instance with a site (`adnek bootstrap` prints the site id).

```sh
ADNEK_URL=https://analytics.example.com ADNEK_SITE=1 node serve.mjs
# open http://localhost:4321/?utm_source=newsletter&utm_medium=email
```

`serve.mjs` (no dependencies) replaces `{{ADNEK_URL}}` and `{{ADNEK_SITE}}` in the HTML and serves `app/index.html`
for every `/app/*` path. To host the files elsewhere, replace the two placeholders yourself
(`sed -i 's|{{ADNEK_URL}}|https://analytics.example.com|; s|{{ADNEK_SITE}}|1|' *.html app/*.html`) and configure the
same `/app/*` fallback.

Watch the beacons in the browser's network tab (`POST /api/event`) and the numbers in the adnek realtime view.

## End-to-end test

Standalone (not part of the pnpm workspace):

```sh
cd e2e
npm install
npx playwright install chromium
ADNEK_URL=https://analytics.example.com ADNEK_SITE=1 ADNEK_TOKEN=adks_... npx playwright test
```

| Variable | |
|---|---|
| `ADNEK_URL` | adnek base URL, reachable from the browser and from Node |
| `ADNEK_SITE` | Site id to send events to |
| `ADNEK_TOKEN` | API token with `stats:read` for the site's org (used for `POST /api/v1/query`) |
| `SITE_PORT` | Port for the demo site, default 4321 |
| `ADNEK_INSECURE_TLS=1` | Accept a self-signed certificate (test stacks with Caddy `tls internal`) |

The test lands with a unique `utm_campaign`, declines consent, sends the custom event, clicks the download and the
outlink, walks the SPA (three `pushState` routes and one back-button `popstate`), opts out (the widget then shows the
state stored by the tracking host), opts in, accepts consent and starts a second visit. It then polls `POST /api/v1/query` (filtered on its own
campaign, so runs never interfere) until it sees: pageviews for all six paths, the `signup_click` event with
`props.plan = pro`, one outlink, one download, one visit with channel `email` and entry page `/`, no pageview from
the opted-out phase, and the visit after consent.

It sets a normal Chrome user agent, because adnek drops `HeadlessChrome` as a bot (with a `202`).
