# One instance, many websites, first-party tracking hosts

One adnek instance (one VM with Docker Compose, or a Kubernetes cluster) can serve many websites so that every
website sends its data **only to a subdomain of its own domain**:

| Website | Tracking host (this doc's examples) | Served by |
|---|---|---|
| `www.example.com` | `analytics.example.com` | the same adnek instance |
| `www.example.org` | `analytics.example.org` | the same adnek instance |
| (admin UI, API, MCP) | `adnek.example.net` (`ADNEK_BASE_URL`) | the same adnek instance |

Pick neutral tracking host names: filter lists block hosts such as `analytics.` or `stats.`, so prefer something
like `m.example.com` (this page keeps `analytics.` only to make the examples obvious).

Nothing is edited in a config file per website: the tracking host is a setting of the website
(Settings › Tracking & snippets, or the API), DNS points it at the instance, and TLS certificates are
issued automatically.

## How it works

1. **Tracking host per website.** `tracking_host` is stored on the website (`site_id`). It must be the website domain's
   *registrable domain* or a subdomain of it, decided with the Public Suffix List: for `www.example.com` both
   `analytics.example.com` and `example.com` are fine, `analytics.example.org` is not; for `shop.example.co.uk` the
   registrable domain is `example.co.uk`; for `team.github.io` it is `team.github.io` itself (a private suffix), so
   `x.other.github.io` is rejected. IP addresses, `localhost` and the instance's own admin host(s) are rejected.
   A host may be shared by several websites **of one organization** (e.g. `www.example.com` and `shop.example.com` both
   on `analytics.example.com`). A new host is **pending** until the organization proves it controls the domain with a
   DNS TXT record ([below](#verify-the-tracking-domain)); only a verified host is served for the organization.
2. **Snippet.** With a verified tracking host the snippet loads `https://<tracking host>/a.js` and posts to
   `https://<tracking host>/e`, the [neutral paths](first-party.md#neutral-paths) of `/adnek.js` and `/api/event`.
   Nothing else changes for the website.
3. **Host separation.** adnek looks at the request host (the `Host` header; `X-Forwarded-Host` only from
   `ADNEK_TRUSTED_PROXIES`):
   - **admin hosts** (the host of `ADNEK_BASE_URL` plus `ADNEK_ADMIN_HOSTS`) serve everything, as before;
   - **tracking hosts** serve only the collector surface: the scripts `/adnek.js`, `/adnek-ext.js`, `/adnek-hm.js`,
     `/adnek-rec.js` and `/adnek-errors.js`, the endpoints `/api/event`, `/api/v1/ingest/events` and `/api/rec`
     (session recordings), the opt-out endpoints `/api/optout` and `/api/optin`, their
     [neutral paths](first-party.md#neutral-paths) (`/a.js`, `/a-ext.js`, `/a-hm.js`, `/a-rec.js`, `/a-errors.js`,
     `/e`, `/r`, `/optout`, `/optin`), the [compatible tracking paths](compatibility.md) and `GET /healthz`. The log
     and store notification endpoints are not among them: they stay on the admin host. Everything else (UI, `/api/v1`, `/mcp`, `/oauth`,
     `/.well-known`, `/readyz`) answers a plain `404 page not found`, the same body as any unknown path, so a tracking
     host reveals nothing about the instance. A process without the collector role (an api pod) answers only
     `/healthz` on a tracking host;
   - **other hosts** are served as before (single-host installs keep working), unless `ADNEK_STRICT_HOSTS=true`:
     then they get 404 as well, except `/healthz` and `/readyz` on IP addresses and `localhost` (probes and the
     container healthcheck connect that way).
4. **Strict mode (optional, per website).** With `tracking_host_strict` the collector accepts the website's events only
   when they arrive via its tracking host. Events through any other host (e.g. an old snippet pointing at the admin
   host) are dropped with `202` like every other drop and counted as
   `adnek_collector_dropped_total{reason="tracking_host"}`. Turn it on once every page loads the new snippet. It
   applies once the host is verified.
5. **Automatic TLS.** Compose: Caddy issues a certificate per tracking host on its first TLS handshake
   ("on-demand TLS"), after asking adnek whether the host is configured. Kubernetes: list the hosts in the Helm
   values; cert-manager issues the certificates.

The registry of websites and apps (and so of tracking hosts) is held in memory by every process with Postgres and reloaded
every `ADNEK_SITE_REFRESH_INTERVAL` (30 s); the process that saved a change reloads at once, and the TLS `ask`
reloads on a miss (at most every 2 s).

## Verify the tracking domain

A tracking host is not first-come: saving `analytics.example.com` gives the organization a *claim* on it with a random
token, and the host stays pending until this DNS TXT record exists (Settings › Tracking & snippets › Domain
ownership shows it with a copy button):

```
_adnek-challenge.analytics.example.com.  TXT  "adnek-verification=<token>"
```

Click **Verify** (or `POST /api/v1/sites/{id}/tracking-host/verify`). The server looks up only that TXT record, with a
5 s timeout; it opens no connection to the host. Pending hosts are also looked up in the background by the worker,
each at most every 10 minutes for 7 days, so a host is verified soon after the record appears; after that only
**Verify** checks it. **Verify** looks up DNS at most 10 times a minute per organization (then `429` with
`Retry-After`). The token is per organization and host; once verified, the record may be removed.

While a host is pending:

- it is not served: no certificate is issued for it (on-demand TLS answers 404), and with `ADNEK_STRICT_HOSTS=true`
  requests to it get 404;
- the snippet, the CSP sources and the setup in the MCP tool `get_tracking_setup` keep using the admin host, so
  tracking works meanwhile. Replace the snippet after verification;
- strict mode is not applied yet;
- the setup check (**Check**) is off, because the host cannot answer yet.

Several organizations may claim the same host; a pending claim blocks nobody. The **first organization that verifies**
owns the host: from then on it is served for that organization, and **Verify** in any other organization answers
`409` ("verified by another organization"). When the owning organization removes the host from all its websites
and apps (websites in the trash count until they are deleted for good), its claim ends and another organization can
verify. Hosts saved before this check existed, and a host from `ADNEK_BOOTSTRAP_SITE_TRACKING_HOST`, count as
verified. An operator can free a host in PostgreSQL (`*`: the statement sees every organization):

```sql
SET adnek.org_id = '*';
DELETE FROM tracking_host_claims WHERE host = '<host>' AND verified_at IS NOT NULL;
```

The organization's websites keep the host, but as pending: it is no longer served for them, and they get a new
token, so their old TXT record no longer verifies it. Another organization can then verify the host.

## Setup with Docker Compose (one VM)

Start from the production stack in [compose guide](../install/docker-compose-vps.md) (`docker-compose.prod.yml` + Caddy). The shipped
[`Caddyfile`](../../deploy/compose/Caddyfile) already contains everything:

```caddyfile
{
	on_demand_tls {
		ask http://adnek:9090/internal/tls-allowed
	}
}

{$ADNEK_DOMAIN} {
	reverse_proxy adnek:8080
}

https:// {
	tls {
		on_demand
	}
	reverse_proxy adnek:8080
}
```

`GET /internal/tls-allowed?domain=<host>` is served on adnek's **internal port 9090** (the metrics port, never
published or routed): `200` for the admin host(s) and configured tracking hosts, `404` otherwise. So Caddy requests
certificates only for hosts you configured; random names pointed at your VM cannot exhaust Let's Encrypt limits.

1. In `.env` set `ADNEK_DOMAIN=adnek.example.net` (the admin host) and `ADNEK_PUBLIC_IPS` to the VM's public
   address(es), e.g. `ADNEK_PUBLIC_IPS=203.0.113.10,2001:db8::10`. Optionally `ADNEK_STRICT_HOSTS=true`.
   `docker compose -f docker-compose.yml -f docker-compose.prod.yml up -d --wait`.
2. Per website, in **Settings › Tracking & snippets › Tracking domain**: enter `analytics.example.com`,
   save. The pane shows the TXT record that proves the domain is yours and the DNS records to create.
3. At the website's DNS provider create the records (TXT for the [verification](#verify-the-tracking-domain), A for
   IPv4, AAAA for IPv6), then click **Verify** in the pane:

   ```
   _adnek-challenge.analytics.example.com.  TXT  "adnek-verification=<token from the pane>"
   analytics.example.com.  A     203.0.113.10
   analytics.example.com.  AAAA  2001:db8::10
   ```

   Use A/AAAA records. A CNAME to a third-party domain would route visitor data through that party; the check flags
   it. (A CNAME to the instance's own admin host works and is reported as such.)
4. Click **Check** in the pane. The server resolves the host and requests `https://analytics.example.com/healthz`
   (5 s, no redirects, public addresses only). It reports **DNS** (resolves; to `ADNEK_PUBLIC_IPS` if set; no
   third-party CNAME), **HTTPS certificate** and **Reaches this instance**: `/healthz` answers with the header
   `adnek-Instance`, a value every process of the installation derives from `ADNEK_BASE_URL`. This tells "my
   website's server answered" apart from "adnek answered". With `ADNEK_SECRET_KEY` set, `/healthz` sends the header
   only to the check's own request (signed with a key derived from it), so nobody else can link the tracking host
   to the adnek instance behind it; without the key every request gets it. The first check may take a few seconds
   while Caddy obtains the certificate.
5. Replace the snippet on the website with the one in the pane
   (`<script defer src="https://analytics.example.com/a.js" data-site="1" data-api="https://analytics.example.com/e"></script>`),
   add the CSP sources the pane shows, and when all pages use it, turn on **Strict host check**.
6. Repeat for `www.example.org` → `analytics.example.org`.

API equivalent:

```sh
curl -X PATCH https://adnek.example.net/api/v1/sites/1 -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"tracking_host":"analytics.example.com"}'
curl https://adnek.example.net/api/v1/sites/1/tracking-host -H "Authorization: Bearer $TOKEN"        # TXT record, DNS target, snippet, CSP
curl -X POST https://adnek.example.net/api/v1/sites/1/tracking-host/verify -H "Authorization: Bearer $TOKEN"
curl -X POST https://adnek.example.net/api/v1/sites/1/tracking-host/check -H "Authorization: Bearer $TOKEN"
curl -X PATCH https://adnek.example.net/api/v1/sites/1 -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"tracking_host_strict":true}'
```

**Behind a CDN or another proxy?** Caddy must still terminate TLS for the tracking hosts, or the proxy in front
must forward `Host` (or `X-Forwarded-Host`, then add the proxy to `ADNEK_TRUSTED_PROXIES`).

## Setup on Kubernetes (Helm)

adnek itself needs no change per website; the ingress needs a rule and a certificate per tracking host:

```yaml
# values.yaml
config:
  ADNEK_BASE_URL: https://adnek.example.net
  ADNEK_PUBLIC_IPS: "203.0.113.10"     # the ingress load balancer's address(es), shown in Settings
  ADNEK_STRICT_HOSTS: "true"           # optional
ingress:
  enabled: true
  className: nginx
  host: adnek.example.net
  annotations:
    cert-manager.io/cluster-issuer: letsencrypt   # cert-manager issues every TLS entry below
  tls:
    - secretName: adnek-tls
      hosts: [adnek.example.net]
  trackingHosts:
    - analytics.example.com
    - analytics.example.org
  trackingTLS: true                    # one TLS entry per tracking host (secret <release>-tracking-<host>)
```

Each tracking host gets an ingress rule for the collector paths only (the list in
[how it works](#how-it-works), step 3) to the collector Service; other paths have no rule (404 at the ingress, and
404 from adnek). The collector Deployment scales horizontally as before (`components.collector.autoscaling`). Then set the
same host per website in Settings (step 2 above): adnek answers 404 on hosts it does not know as tracking hosts when
`ADNEK_STRICT_HOSTS=true`, and strict mode per website needs it. Adding a website = one line in `trackingHosts`
(`helm upgrade`), one DNS record, one setting.

If you cannot list hosts in advance, run Caddy (or another proxy with on-demand TLS) as the ingress in front of the
collector Service and point its `ask` at `http://<release>-collector:9090/internal/tls-allowed` (allow that port in
your NetworkPolicy from the proxy only).

## Sibling subdomains: one brand, several hosts

A brand often runs several hosts under one registrable domain: `example.com` (marketing), `app.example.com` (web
app), `timer.example.com` (a tool). Track them as **one website** with domain `example.com` (subdomains are accepted
automatically) and one tracking host, e.g. `analytics.example.com`. Then:

| Concern | How it works across the subdomains |
|---|---|
| Referrers | A referrer on `example.com` or any subdomain is internal: the visit continues (no self-referral). |
| Outlinks | The snippet carries `data-domains="example.com"`: links between the subdomains are no outlinks. |
| Cookieless visits | The cookieless id is per website, so a visitor moving from `www` to `app` stays one visitor and one visit (same day, same browser). Nothing is stored on the device. |
| Opt-out | `adnek('optout')` on any subdomain sets the opt-out cookie on the tracking host, which every subdomain sends to: the opt-out holds on all of them, and the pages themselves store nothing. Without consent, nothing but this opt-out (on request) is ever stored. |
| Consent | Your consent tool should store the choice for the whole domain (most offer a domain-wide cookie) and report it on every page load (`adnek('consent', true)`). Add `data-cookie-domain="example.com"` to the snippet so the consent id `adnek_vid` is a cookie on `example.com` (SameSite=Lax, Secure, 393 days), shared by all subdomains: one visitor instead of one per subdomain. Without it the id lives in each origin's `localStorage`. |
| Redirects | Logins, OAuth returns and form posts between the subdomains need nothing: no URL parameter is involved. |

Use separate websites only when the hosts must be reported apart (different teams, permissions or questions); a
[group](#groups-reports-over-several-websites-and-apps) still reports them together. Hosts of different controllers
belong in different organizations. *Cross-domain linking*
(`data-cross-domain`, `adnek_xd`) is for **other registrable domains** (`example.com` and `example-shop.de`), not for
subdomains.

**Settings › Tracking › Setup checklist** shows the state of such a setup in one list, each item linked to the pane
that sets it: the domains covered (domain and allowed hosts), the internal hosts (`data-domains`), the tracking host,
the consent mode with the shared consent cookie, whether user IDs can be kept (switch, `ADNEK_SECRET_KEY`, consent),
the hosts that sent events in the last 30 days (allowed hosts without events are flagged) and the events dropped in the
last hour by reason. On a group it lists the members with their tracking status and the organization's cross-site
visitors setting. *Add website* asks "Part of a larger website?"; answering yes opens the checklist after adding.

## Groups: reports over several websites and apps

A **group** is a saved set of websites and apps of one organization, reported together: **New group…** in the
switcher, or `POST /api/v1/sites` with `{"kind": "group", "name": "…", "site_ids": [1, 2, 3]}`. Every report works on a
group; it is never tracked itself (no snippet). Reading a group needs read access to every member, so it never shows
partial numbers. The same holds for its PDFs, alerts and scheduled reports: they show the members' numbers, creating
them needs read access to every member, and a recipient who cannot read every member gets no e-mail (the delivery
log says why). **All websites and apps** is the automatic group of everything in the organization, for people who
can read every website and app, once the organization has two of them (for everyone else it lists them one by one);
it cannot be renamed, given members or deleted.

Visitors are summed across the members, unless the organization turns on [Recognize visitors across websites and
apps](../privacy-and-compliance.md#5-recognize-visitors-across-websites-and-apps): then a group counts people once, and
its funnels join steps on different members into one person's path. The Overview of a group and the All websites and apps page show
**Traffic between own websites**: visits that came from another website of the organization (channel *Own
websites*) and outlink clicks between them.

## Cookies on a tracking host

`navigator.sendBeacon` sends the browser's cookies for the tracking host. For `analytics.example.com` that includes
every cookie your websites set for `.example.com` (often a session cookie of the app). adnek reads only its own opt-out
cookie `adnek_ignore`; strip the rest at the proxy so it never reaches adnek or any log. The shipped
[`Caddyfile`](../../deploy/compose/Caddyfile) does it for every tracking host:

```caddyfile
 {
	header Cookie *
	not header_regexp Cookie (^|;\s*)adnek_ignore=1(;|$)
}
request_header  -Cookie
request_header Cookie (^|.*;\s*)(adnek_ignore=1)(;.*|$) $2
```

nginx (tracking-host server block):

```nginx
set $adnek_cookie "";
if ($cookie_adnek_ignore = "1") { set $adnek_cookie "adnek_ignore=1"; }
proxy_set_header Cookie $adnek_cookie;
```

Kubernetes with ingress-nginx: the same three lines as a `nginx.ingress.kubernetes.io/configuration-snippet`
annotation on the tracking-host ingress (snippet annotations must be allowed by the controller). Traefik has no
built-in cookie filter; put Caddy or nginx in front of the collector, or accept that adnek ignores the cookies.

## Demonstrating that data stays within the website's domain

- **In the browser:** open the website with the developer tools' Network tab, filter by "adnek" or the website: the
  only requests are `GET https://analytics.example.com/a.js` and `POST https://analytics.example.com/e` (plus the
  extension scripts next to `a.js` when features need them). No request leaves `example.com`. With the CSP below, the browser itself blocks any other destination.
- **DNS:** `dig +short analytics.example.com` returns your instance's address (A/AAAA), not a CNAME to a vendor.
- **Settings › Tracking & snippets › Data flow** states it: "Visitors' browsers send data only to
  analytics.example.com (same domain as www.example.com). No third-party services are involved."
- **The instance:** adnek stores events in its own ClickHouse and metadata in its own Postgres; it makes no
  outbound calls with visitor data. Its own outbound requests (the GeoIP and exchange-rate downloads, e-mail) carry
  none; alerts, webhooks and the raw data export send only what you configure them to send, to destinations you set.
  The IP address is anonymised before storage ([privacy](README.md#privacy-cookieless-by-default-consent-optional)).
- **Strict mode** guarantees the reverse direction: the website's data is accepted only via its own tracking host.

CSP for the website (shown in the pane):

```
script-src 'self' https://analytics.example.com;
connect-src 'self' https://analytics.example.com;
```

## Privacy policy text (template)

Adapt to your setup and legal basis; this is not legal advice.

> **Web analytics.** We measure the use of this website with adnek, an open-source analytics software that we
> operate ourselves [or: that [operator] operates for us as a processor]. The analytics script is loaded from
> analytics.example.com, a subdomain of this website; usage data is sent only there. No data is transferred to
> third parties, and nothing is stored on or read from your device [unless you consent: then a random identifier
> recognises your browser on later visits]. We process: the page visited, the referring page, browser language,
> browser and operating system type[, and an approximate location derived from your IP address]. Your IP address is shortened (IPv4 to /24, IPv6 to /48) before storage. To count
> visitors, a pseudonymous hash is computed with a secret key that changes every day, so visits on different days
> cannot be linked to each other or to you. If your
> browser sends "Do Not Track" or "Global Privacy Control", you are not counted. Data is kept for [25] months.
> Legal basis: Art. 6(1)(f) GDPR (our legitimate interest in understanding how the website is used). You can opt
> out here: [opt-out checkbox from Settings › Tracking & snippets]. Your opt-out is remembered with a cookie of
> analytics.example.com (13 months) that serves no other purpose.

## Reference

| Setting | Where | Notes |
|---|---|---|
| `tracking_host`, `tracking_host_strict` | website (`PATCH /api/v1/sites/{id}`, `POST /api/v1/sites`) | see above; clearing the host turns strict mode off |
| `GET /api/v1/sites/{id}/tracking-host` | `sites:read` | verification status and TXT record, DNS target, admin host, snippet, CSP |
| `POST /api/v1/sites/{id}/tracking-host/verify` | `sites:manage` | looks up the TXT record; `422` not found yet, `409` verified by another organization |
| `POST /api/v1/sites/{id}/tracking-host/check` | `sites:manage` | DNS, TLS, instance; contacts only the saved host |
| `ADNEK_ADMIN_HOSTS` | env | extra hosts that serve the full surface |
| `ADNEK_STRICT_HOSTS` | env, default `false` | 404 on hosts that are neither admin nor tracking hosts |
| `ADNEK_PUBLIC_IPS` | env | DNS target shown in Settings and verified by the check |
| `GET /internal/tls-allowed?domain=` | internal port (`ADNEK_METRICS_ADDR`, 9090) | Caddy on-demand TLS `ask` |
| `ingress.trackingHosts`, `ingress.trackingTLS` | Helm | collector-only ingress rules + TLS entries |
| `adnek_collector_dropped_total{reason="tracking_host"}` | metrics | events dropped by strict mode |

Verification (2026-12-10): Go unit tests (`internal/sites`, `internal/httpserver`, `internal/api`,
`internal/collector`), integration tests `TestIntegrationSiteTrackingHost` (Postgres) and `TestHostSeparation`
(full and api-only processes, every route × host), web tests of the pane, `helm lint`/`helm template`
(`--kube-version 1.30.0`), `caddy validate` of the shipped Caddyfile, and the compose stack with Caddy `tls internal`
in an isolated project (tracking host reaches the collector, not the UI; `ask` answers 200/404).
