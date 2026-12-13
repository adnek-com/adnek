# Cloudflare

A website behind Cloudflare can send adnek what Cloudflare sees, so the [Bots and AI traffic
reports](bots-and-ai.md) include the crawlers and AI bots that never run the tracker (and pages served from
Cloudflare's cache). Two ways, both to `POST /api/v1/ingest/cloudflare`:

| | Logpush | Worker |
|---|---|---|
| Cloudflare plan | One that includes Logpush of HTTP request logs | Any plan with Workers |
| Delay | Batches every few minutes | Each request |
| Load on adnek | Few large requests | One small request per forwarded page |
| Fits | Large websites | Small and medium websites |

Both need a token with the `ingest:write` scope (Settings › Organization › Service accounts, or
`adnek token create --org-id 1 --name cloudflare --scopes ingest:write`).

By default only **bot hits** are stored, because most websites also run the tracker. A website without the tracker
can count people's pageviews from Cloudflare too: add `pageviews=true` to the URL (and never on a website that runs the
tracker, or every visit counts twice). Each request's Ray ID is its id, so a batch Logpush sends again adds nothing.
Pageviews follow the rules of the [log import](server-logs.md#what-counts-as-a-pageview) and its
[privacy](server-logs.md#privacy) and [limits](server-logs.md#limits).

## Logpush

Create a Logpush job (Analytics & Logs › Logpush, or the API) with an **HTTP destination**:

- **Destination:** `https://analytics.example.com/api/v1/ingest/cloudflare?site=3&header_Authorization=Bearer%20adks_…`
  Cloudflare sends `header_…` parameters as request headers and drops them from the URL. Without `site`, each line goes
  to the website whose domain matches its host, among the websites the token may ingest into.
- **Dataset:** HTTP requests.
- **Fields:** `ClientIP`, `ClientRequestHost`, `ClientRequestMethod`, `ClientRequestScheme`, `ClientRequestURI`,
  `ClientRequestReferer`, `ClientRequestUserAgent`, `EdgeResponseStatus`, `EdgeStartTimestamp`, `RayID`, and when
  available `VerifiedBotCategory` (Cloudflare's category of a verified bot; used when the user agent alone does not
  give a bot away). To detect signed AI agents, add the request header `Signature-Agent` as a custom log field
  (it arrives in `RequestHeaders`).
- **Timestamp format:** any (`unixnano`, `unix` or `rfc3339`). Output: NDJSON, gzip.
- **Filter (optional):** only HTML responses (`EdgeResponseContentType` contains `text/html`) to cut the volume.

Logpush's test upload when the job is created is answered with `200` and stores nothing.

## Worker

A Worker in front of the website forwards the metadata of each HTML response after it was sent
(`ctx.waitUntil`), so visitors do not wait for adnek. Set the variables `ADNEK_URL` (`https://analytics.example.com`)
and `ADNEK_SITE` (the website's id) and the secret `ADNEK_TOKEN` (`wrangler secret put ADNEK_TOKEN`):

```js
export default {
  async fetch(request, env, ctx) {
    const response = await fetch(request)
    if ((response.headers.get('content-type') || '').includes('text/html')) {
      const url = new URL(request.url)
      const line = {
        ClientIP: request.headers.get('CF-Connecting-IP') || '',
        ClientRequestHost: url.host,
        ClientRequestMethod: request.method,
        ClientRequestScheme: url.protocol.slice(0, -1),
        ClientRequestURI: url.pathname + url.search,
        ClientRequestReferer: request.headers.get('Referer') || '',
        ClientRequestUserAgent: request.headers.get('User-Agent') || '',
        EdgeResponseStatus: response.status,
        EdgeStartTimestamp: new Date().toISOString(),
        RayID: request.headers.get('CF-Ray') || '',
        VerifiedBotCategory: request.cf?.verifiedBotCategory || '',
        RequestHeaders: { 'signature-agent': request.headers.get('Signature-Agent') || '' },
      }
      ctx.waitUntil(
        fetch(`${env.ADNEK_URL}/api/v1/ingest/cloudflare?site=${env.ADNEK_SITE}`, {
          method: 'POST',
          headers: { Authorization: `Bearer ${env.ADNEK_TOKEN}`, 'Content-Type': 'application/x-ndjson' },
          body: `${JSON.stringify(line)}\n`,
        }),
      )
    }
    return response
  },
}
```

The client address travels to adnek only, inside the request body, and is processed there like a tracker request's
address (hashed and anonymised in the collector, never stored).

## The endpoint

`POST /api/v1/ingest/cloudflare` takes NDJSON (plain or gzip) with the fields above, one request per line, with
`Authorization: Bearer <token with ingest:write>`. Query parameters: `site`, `pageviews` (default `false`), `exclude`
(path prefixes that are never pageviews). The answer and errors are those of the
[log import endpoint](server-logs.md#rest-api).
