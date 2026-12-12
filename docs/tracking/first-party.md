# First-party serving (ad blockers)

Filter lists block requests to known analytics hosts and paths. Serving the script and the endpoint from your own
domain under a neutral path avoids that and also removes the [CSP entries](README.md#content-security-policy-on-your-website).

**Without a proxy of your own: a tracking domain.** Give the site a subdomain of its own domain
(`analytics.example.org` for `www.example.org`), point it at the adnek instance with an A/AAAA record and set it in
Settings › Tracking & snippets. adnek serves only `/adnek.js`, `/adnek-ext.js`, `/api/event`, the [compatible
tracking paths](compatibility.md) and `/healthz` on it, Caddy (compose) or cert-manager (Kubernetes) issues its certificate, and the snippet loads from it.
One instance serves any number of sites this way, each on its own domain; nothing to proxy, no IP forwarding to set
up. See [multi-domain tracking](multi-domain.md). The rest of this page is the alternative: proxying through the
website's own server under a path.

Proxy two paths:

| Your site | → adnek |
|---|---|
| `GET /stats/s.js` | `GET https://analytics.example.com/adnek.js` |
| `POST /stats/e` | `POST https://analytics.example.com/api/event` |

and point the tracker at the proxied endpoint (`data-api` is required here; without it the tracker would post to
`/api/event` on your site):

```html
<script defer src="/stats/s.js" data-site="1" data-api="/stats/e"></script>
```

**The visitor IP must survive the extra hop**, or every visitor looks like your proxy (one visitor id per user
agent, wrong geo, IP exclusions useless). Your proxy appends the visitor IP to `X-Forwarded-For`; adnek walks that
header from the right and skips addresses in `ADNEK_TRUSTED_PROXIES`. So:

1. Your proxy sets `X-Forwarded-For` (snippets below).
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

Proxy the paths only; never forward cookies (`/api/event` ignores them anyway) and keep `/stats/e` free of
caching. All four snippets were run against a real adnek stack (see Verification at the end).

## nginx

```nginx
location = /stats/s.js {
    proxy_pass https://analytics.example.com/adnek.js;
    proxy_set_header Host analytics.example.com;
    proxy_ssl_server_name on;
    proxy_set_header Cookie "";
    proxy_hide_header Set-Cookie;
}
location = /stats/e {
    proxy_pass https://analytics.example.com/api/event;
    proxy_set_header Host analytics.example.com;
    proxy_ssl_server_name on;
    proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    proxy_set_header Cookie "";
}
```

If nginx itself sits behind a load balancer, configure `set_real_ip_from` / `real_ip_header` first, so
`$remote_addr` is the visitor.

## Caddy

```
example.com {
	handle /stats/s.js {
		rewrite * /adnek.js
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
	# ... your site
}
```

Caddy sets `X-Forwarded-For` to the client address by itself.

## Traefik (Docker labels)

Two routers on your site's host with a path-rewriting middleware each, pointing at a service for adnek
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
      traefik.http.routers.adnek-script.rule: Host(`example.com`) && Path(`/stats/s.js`)
      traefik.http.routers.adnek-script.middlewares: adnek-script-path
      traefik.http.routers.adnek-script.service: adnek@file
      traefik.http.middlewares.adnek-script-path.replacepath.path: /adnek.js
      traefik.http.routers.adnek-event.rule: Host(`example.com`) && Path(`/stats/e`)
      traefik.http.routers.adnek-event.middlewares: adnek-event-path
      traefik.http.routers.adnek-event.service: adnek@file
      traefik.http.middlewares.adnek-event-path.replacepath.path: /api/event
```

Labels cannot define a service with an external URL, so declare it in Traefik's file provider:

```yaml
# traefik dynamic config (file provider)
http:
  services:
    adnek:
      loadBalancer:
        passHostHeader: false # send Host: analytics.example.com, not your site's host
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
const ROUTES = { '/stats/s.js': '/adnek.js', '/stats/e': '/api/event' }

export default {
  async fetch(request) {
    const url = new URL(request.url)
    const target = ROUTES[url.pathname]
    if (!target) return new Response('not found', { status: 404 })
    const headers = new Headers({
      'User-Agent': request.headers.get('User-Agent') || '',
      'X-Forwarded-For': request.headers.get('CF-Connecting-IP') || '',
    })
    for (const h of ['Content-Type', 'Accept-Language', 'DNT', 'Sec-GPC']) {
      const v = request.headers.get(h)
      if (v) headers.set(h, v)
    }
    return fetch(ADNEK + target, {
      method: request.method,
      headers,
      body: request.method === 'POST' ? await request.arrayBuffer() : undefined, // beacons are <= 64 KiB
    })
  },
}
```

The Worker forwards `DNT` / `Sec-GPC` so the visitor's choice still applies, and it does not forward cookies.
Cloudflare subrequests leave from Cloudflare's network, so trust Cloudflare's published ranges
(<https://www.cloudflare.com/ips/>) in Caddy's `trusted_proxies` and in `ADNEK_TRUSTED_PROXIES`, or the
`X-Forwarded-For` set here is ignored.

## What has been verified

On 2026-12-10, against the production compose stack:

- The nginx, Caddy and Traefik snippets ran as containers in front of the stack, the Cloudflare Worker's `fetch`
  handler under Node 24's Fetch API (not in Cloudflare's runtime). Each served the script (`200`, 2717 bytes) and
  the beacon (`202`). With the visitor address in the site's IP exclusion list each beacon was dropped as
  `reason="ip"` (4 of 4), while the same beacon sent from another address was accepted: `X-Forwarded-For` survives
  both hops. The test variants differed only in skipping certificate verification for Caddy's internal CA.
