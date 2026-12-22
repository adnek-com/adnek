# First-party serving (ad blockers)

Filter lists in ad blockers block requests to known analytics hosts and paths, so part of your visitors is never
counted. Serve the script and the endpoint from your own domain under a neutral path to avoid that; it also removes
the [CSP entries](README.md#content-security-policy-on-your-website) for another host.

**Without a proxy of your own: a tracking domain.** Give the website a subdomain of its own domain with a neutral
name (`m.example.org` for `www.example.org`; not `analytics.` or `stats.`, which filter lists match), point it at the
adnek instance with an A/AAAA record and set it in Settings › Tracking & snippets. adnek serves only the tracker's
scripts and endpoints on it ([the list](multi-domain.md#how-it-works)), Caddy (compose) or cert-manager (Kubernetes)
issues its certificate, and the snippet loads from it under the [neutral paths](#neutral-paths). One instance serves
any number of websites this way, each on its own domain, with nothing to proxy and no IP forwarding to set up. This is
the way to choose when you can add a DNS record. The rest of this page is the alternative: proxying through the
website's own server under a path.

## Neutral paths

Filter lists match well-known script and endpoint names (`adnek.js`, `/api/event`) as well as host names. adnek
therefore serves every tracker path under a short neutral name too, on every host:

| Neutral path | Same as |
|---|---|
| `GET /a.js` | `/adnek.js` |
| `GET /a-ext.js` | `/adnek-ext.js` (loaded by `/a.js` for Web Vitals, content tracking, form and media analytics, cross-domain linking, Google Consent Mode, debug mode) |
| `GET /a-hm.js` | `/adnek-hm.js` (loaded by `/a.js` for [heatmaps](heatmaps.md)) |
| `GET /a-rec.js` | `/adnek-rec.js` (loaded by `/a.js` for [session recordings](recordings.md)) |
| `GET /a-errors.js` | `/adnek-errors.js` (loaded by `/a.js` for [error tracking](errors.md)) |
| `POST /e` | `/api/event` |
| `POST /r` | `/api/rec` (session recording uploads, next to `/e`) |
| `POST /optout`, `POST /optin`, `GET /optout` | `/api/optout`, `/api/optin` |

The snippet of a website with a tracking domain uses them:

```html
<script defer src="https://m.example.org/a.js" data-site="1" data-api="https://m.example.org/e"></script>
```

The tracker loads its extension from next to itself (`<name>-ext.js` for `<name>.js`) and posts opt-outs next to the
endpoint (`/optout` next to `/e`), so nothing in the page names adnek. Snippets copied before keep working: the old
paths stay. Whether a given filter list blocks a host or path changes over time; test with your visitors' common
blockers.

## Proxy through your website

Proxy the script and the endpoint:

| Your website | → adnek |
|---|---|
| `GET /stats/s.js` | `GET https://analytics.example.com/adnek.js` |
| `POST /stats/e` | `POST https://analytics.example.com/api/event` |

and point the tracker at the proxied endpoint (`data-api` is required here; without it the tracker would post to
`/api/event` on your website):

```html
<script defer src="/stats/s.js" data-site="1" data-api="/stats/e"></script>
```

The tracker loads its extensions from next to itself (`<name>-<extension>.js` for `<name>.js`), so the snippets below
also proxy them: `/stats/s-ext.js` → `/adnek-ext.js` (Web Vitals, content tracking, form and media analytics,
cross-domain linking, [consent mode](consent-managers.md#google-consent-mode-v2), debug mode), `/stats/s-hm.js` →
`/adnek-hm.js` ([heatmaps](heatmaps.md)), `/stats/s-rec.js` → `/adnek-rec.js` ([session recordings](recordings.md))
and `/stats/s-errors.js` → `/adnek-errors.js` ([error tracking](errors.md)). Without them those features fail
silently: the extension request gets a `404` from your website. Session recordings also need `POST /stats/r` →
`/api/rec` (the recorder posts next to `data-api`).

**The visitor IP must survive the extra hop**, or every visitor looks like your proxy (one visitor id per user
agent, wrong geo, IP exclusions useless). Your proxy appends the visitor IP to `X-Forwarded-For`; adnek walks that
header from the right and skips addresses in `ADNEK_TRUSTED_PROXIES`. So:

1. Your proxy sets `X-Forwarded-For` and drops a visitor's own `X-Forwarded-Host` (snippets below): adnek believes
   that header from a trusted proxy (its last value), so passing the visitor's through would let them pick the host.
2. Add your proxy's egress IP to `ADNEK_TRUSTED_PROXIES` (comma-separated CIDRs) on the adnek side.
3. If adnek runs behind its own Caddy (the [production compose setup](../install/docker-compose-vps.md)), Caddy must keep that header
   from your proxy too: add to the top of `deploy/compose/Caddyfile`

   ```
   {
   	servers {
   		trusted_proxies static 203.0.113.10/32
   	}
   }
   ```

   and set `ADNEK_TRUSTED_PROXIES=172.30.53.0/24,203.0.113.10/32` (compose network + your proxy).

Proxy the paths only; forward no cookie except adnek's opt-out cookie `adnek_ignore` (see
[opt-out through a proxy](#opt-out-through-a-proxy)) and keep `/stats/e` and `/stats/r` free of caching. All four snippets were run against a real adnek stack (see Verification at the end); the `/stats/r` routes in the nginx, Caddy and Traefik snippets were added later and are not part of that run yet.

## nginx

```nginx
# The script and its extensions: s.js, s-ext.js, s-hm.js, s-rec.js, s-errors.js.
location ~ ^/stats/s(-ext|-hm|-rec|-errors)?\.js$ {
    rewrite ^/stats/s(.*)$ /adnek$1 break; # not in proxy_pass: a variable there needs a resolver
    proxy_pass https://analytics.example.com;
    proxy_set_header Host analytics.example.com;
    proxy_ssl_server_name on;
    proxy_set_header X-Forwarded-Host "";
    proxy_set_header Cookie "";
    proxy_hide_header Set-Cookie;
}
location = /stats/e {
    proxy_pass https://analytics.example.com/api/event;
    proxy_set_header Host analytics.example.com;
    proxy_ssl_server_name on;
    proxy_set_header X-Forwarded-Host "";
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header Cookie "";
}
# Only for session recordings.
location = /stats/r {
    proxy_pass https://analytics.example.com/api/rec;
    proxy_set_header Host analytics.example.com;
    proxy_ssl_server_name on;
    proxy_set_header X-Forwarded-Host "";
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header Cookie "";
}
```

If nginx itself sits behind a load balancer, configure `set_real_ip_from` / `real_ip_header` first, so
`$remote_addr` is the visitor.

## Caddy

```
example.com {
	# The script and its extensions: s.js, s-ext.js, s-hm.js, s-rec.js, s-errors.js.
	@script path_regexp script ^/stats/s(-ext|-hm|-rec|-errors)?\.js$
	handle @script {
		rewrite * /adnek{re.script.1}.js
		reverse_proxy https://analytics.example.com {
			header_up Host {upstream_hostport}
		}
	}
	handle /stats/e {
		rewrite * /api/event
		reverse_proxy https://analytics.example.com {
			header_up Host {upstream_hostport}
		}
	}
	# Only for session recordings.
	handle /stats/r {
		rewrite * /api/rec
		reverse_proxy https://analytics.example.com {
			header_up Host {upstream_hostport}
		}
	}
	# ... your website
}
```

Caddy sets `X-Forwarded-For` to the client address by itself.

## Traefik (Docker labels)

One router per path on your website's host, each with a path-rewriting middleware, pointing at a service for adnek
(Traefik adds `X-Forwarded-For` itself). The labels can sit on any container Traefik watches, e.g. Traefik's own:

```yaml
services:
  traefik:
    image: traefik:v3
    command:
      - --providers.docker=true
      - --providers.docker.exposedbydefault=false
      - --providers.file.filename=/etc/traefik/dynamic.yml
      - --entrypoints.web.address=:80
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
      - ./dynamic.yml:/etc/traefik/dynamic.yml:ro
    labels:
      traefik.enable: "true"
      # The script and its extensions: s.js, s-ext.js, s-hm.js, s-rec.js, s-errors.js ($$ is a $ in compose files).
      traefik.http.routers.adnek-script.rule: Host(`example.com`) && PathRegexp(`^/stats/s(-ext|-hm|-rec|-errors)?\.js$$`)
      traefik.http.routers.adnek-script.middlewares: adnek-script-path
      traefik.http.routers.adnek-script.service: adnek@file
      traefik.http.middlewares.adnek-script-path.replacepathregex.regex: ^/stats/s(-ext|-hm|-rec|-errors)?\.js$$
      traefik.http.middlewares.adnek-script-path.replacepathregex.replacement: /adnek$$1.js
      traefik.http.routers.adnek-event.rule: Host(`example.com`) && Path(`/stats/e`)
      traefik.http.routers.adnek-event.middlewares: adnek-event-path
      traefik.http.routers.adnek-event.service: adnek@file
      traefik.http.middlewares.adnek-event-path.replacepath.path: /api/event
      # Only for session recordings.
      traefik.http.routers.adnek-rec.rule: Host(`example.com`) && Path(`/stats/r`)
      traefik.http.routers.adnek-rec.middlewares: adnek-rec-path
      traefik.http.routers.adnek-rec.service: adnek@file
      traefik.http.middlewares.adnek-rec-path.replacepath.path: /api/rec
```

Labels cannot define a service with an external URL, so declare it in Traefik's file provider:

```yaml
# traefik dynamic config (file provider)
http:
  services:
    adnek:
      loadBalancer:
        passHostHeader: false # send Host: analytics.example.com, not your website's host
        servers:
          - url: https://analytics.example.com
```

If adnek runs as a container on the same Docker network as Traefik, drop the file provider, label the adnek
container instead (`traefik.http.services.adnek.loadbalancer.server.port: "8080"`) and use `service: adnek`.

## Cloudflare Worker

Route `example.com/stats/*` to this Worker:

```js
// Cloudflare Worker: first-party proxy for adnek.
const ADNEK = 'https://analytics.example.com'
const ROUTES = {
  '/stats/s.js': '/adnek.js',
  '/stats/s-ext.js': '/adnek-ext.js',
  '/stats/s-hm.js': '/adnek-hm.js',
  '/stats/s-rec.js': '/adnek-rec.js',
  '/stats/s-errors.js': '/adnek-errors.js',
  '/stats/e': '/api/event',
  '/stats/r': '/api/rec',
}

export default {
  async fetch(request) {
    const url = new URL(request.url)
    const target = ROUTES[url.pathname]
    if (!target) return new Response('not found', { status: 404 })
    const headers = new Headers({
      'User-Agent': request.headers.get('User-Agent') || '',
      'X-Forwarded-For': request.headers.get('CF-Connecting-IP') || '',
    })
    for (const h of ['Content-Type', 'Accept-Language', 'DNT', 'Sec-GPC', 'Origin']) {
      const v = request.headers.get(h)
      if (v) headers.set(h, v)
    }
    // User-Agent Client Hints (Sec-CH-UA, -Mobile, -Platform, …): device detection reads them from the request.
    for (const [h, v] of request.headers) if (h.startsWith('sec-ch-ua')) headers.set(h, v)
    return fetch(ADNEK + target + url.search, {
      method: request.method,
      headers,
      body: request.method === 'POST' ? await request.arrayBuffer() : undefined, // beacons are <= 64 KiB
    })
  },
}
```

The Worker forwards `DNT` / `Sec-GPC` so the visitor's choice still applies, `Accept-Language` and the `Sec-CH-UA*`
client hints for language and device detection, `Origin` and the query string for the opt-in (see
[opt-out through a proxy](#opt-out-through-a-proxy)), and it does not forward cookies. nginx, Caddy and Traefik
forward these request headers and the query string by themselves.
Cloudflare subrequests leave from Cloudflare's network, so trust Cloudflare's published ranges
(<https://www.cloudflare.com/ips/>) in Caddy's `trusted_proxies` and in `ADNEK_TRUSTED_PROXIES`, or the
`X-Forwarded-For` set here is ignored.

## Opt-out through a proxy

`adnek('optout')` and `adnek('optin')` post next to the event endpoint: with `data-api="/stats/e"` to
`/stats/optout` and `/stats/optin`, which adnek serves as `/api/optout` and `/api/optin` (the opt-out widget reads
`GET /stats/optout`). adnek answers with a `Set-Cookie` for `adnek_ignore`, which then lives on your website's own
host, and drops every event that carries it. So the proxy must

1. route `/stats/optout` → `/api/optout` and `/stats/optin` → `/api/optin` (GET and POST) and pass `Set-Cookie`
   back,
2. forward the cookie `adnek_ignore` (and no other) on `/stats/e` and `/stats/optout`,
3. keep the query string and the `Origin` header on `/stats/optin`: adnek accepts an opt-in only with `?site=<id>`
   and an `Origin` that is one of that website's hosts, and answers `403` otherwise.

nginx, in addition to the two locations above (replace `proxy_set_header Cookie "";` in `/stats/e` with the two
cookie lines):

```nginx
location ~ ^/stats/(optout|optin)$ {
    set $adnek_cookie "";
    if ($cookie_adnek_ignore = "1") { set $adnek_cookie "adnek_ignore=1"; }
    # After set/if (break ends them), not in proxy_pass: a variable there drops ?site= and needs a resolver.
    rewrite ^/stats/(.*)$ /api/$1 break;
    proxy_pass https://analytics.example.com;
    proxy_set_header Host analytics.example.com;
    proxy_ssl_server_name on;
    proxy_set_header X-Forwarded-Host "";
    proxy_set_header Cookie $adnek_cookie;
}
```

Caddy: add `/stats/optout` and `/stats/optin` handles like `/stats/e` (`rewrite * /api/optout`, `/api/optin`), and
filter the cookie as in [multi-domain tracking › cookies](multi-domain.md#cookies-on-a-tracking-host).
Cloudflare Worker: add both paths to `ROUTES`, and set `Cookie: adnek_ignore=1` on the subrequest when the visitor's
cookie has it. Traefik forwards all cookies and cannot filter them; adnek ignores every cookie but `adnek_ignore`.
These additions are newer than the verification below.

## What has been verified

On 2026-12-10, against the production compose stack:

- The nginx, Caddy and Traefik snippets ran as containers in front of the stack, the Cloudflare Worker's `fetch`
  handler under Node 24's Fetch API (not in Cloudflare's runtime). Each served the script (`200`, 2717 bytes) and
  the beacon (`202`). With the visitor address in the website's IP exclusion list each beacon was dropped as
  `reason="ip"` (4 of 4), while the same beacon sent from another address was accepted: `X-Forwarded-For` survives
  both hops. The test variants differed only in skipping certificate verification for Caddy's internal CA.

On 2026-12-15 the extension routes and the client hints, against a stub upstream that echoed the request: the nginx
(1.31), Caddy (2) and Traefik (v3, the labels in a compose file) snippets as containers and the Worker under Node 24
mapped `/stats/s.js`, `s-ext.js`, `s-hm.js`, `s-rec.js` and `s-errors.js` to the matching `/adnek*.js` and answered
`404` for other names; `Sec-CH-UA-Platform`, and on the beacon `X-Forwarded-For`, reached the upstream through each.
