# Heatmaps

Heatmaps show where visitors click, where they move the mouse and how far down they scroll on one page of a website,
drawn over the live page. Open them under **Behavior › Heatmaps**; the same data is in the REST API (`getHeatmap`) and
the MCP tool `get_heatmap` ([API and MCP](../mcp.md#tools)).

## Setup

1. Turn on **Heatmaps** in Settings › Features. Below the switch, **Sampled page loads** sets the share of page loads
   that record heatmap data (default 10 %; 1 to 100 %).
2. Copy the snippet again from Settings › Tracking & snippets and replace the old one. It gains `data-heatmaps="10"`
   (the sample in percent), and `data-heatmaps-consent="true"` where the privacy profile needs consent
   ([privacy](#privacy)).
3. To see the heatmap drawn on the page, the page must allow the adnek UI to frame it ([framing](#framing)).

Heatmaps need the script snippet: the tracker on a sampled page load fetches `adnek-hm.js` from next to itself
(`/adnek-hm.js`, or `/a-hm.js` for `/a.js`; a proxy that serves the tracker as `<name>.js` also serves `<name>-hm.js` →
`/adnek-hm.js`, see [first-party serving](first-party.md)). With the npm package, pass `heatmaps: 10` (and
`heatmapsConsent: true` where needed) to `init()`. Apps have no heatmaps.

## What is recorded

On a sampled page load (the sample is drawn per page load, without storing anything) `adnek-hm.js`, about 2 KB, records:

| Kind | What | Resolution |
|---|---|---|
| Clicks | The element clicked (a link, button, form field or label when the click hit something inside one), as a CSS selector from ids and tag positions (`#pricing>div:nth-of-type(2)>a`; classes and generated-looking ids are left out, so restyling keeps it), the position inside the element and the position on the page | position in the element in % of its box; page x in ‰ of the document width, page y in CSS px |
| Mouse moves | The mouse position (mouse pointers only, at most every 100 ms), counted per cell | 1 % of the document width × 20 px |
| Scroll reach | The deepest point the viewport reached, in % of the page height | 1 % |

Each record carries the page URL without query string and fragment (the current page of the tracker: after a
[virtual pageview](README.md#manual-pageviews) its URL), and the device class from the viewport width:
**desktop** 1024 px and wider, **tablet** 768 to 1023 px, **mobile** below 768 px. A batch goes out every 30 seconds,
when the page is hidden or left (also after the next pageview, with the old page) and after 50 clicks, through the
same endpoint and rules as every event: opt-out, `data-exclude`, consent and debug mode apply.

Reports show per page and device class the sampled page loads, the clicks, the most-clicked elements, the scroll reach
per 10 % of the page height (100 % = the bottom was seen) and the overlay. Numbers are a sample: compare shares, not
counts with other reports.

## Framing

The overlay loads the live page in a frame of the adnek UI, at the width of the device class (1280, 820 or 390 px,
scaled to the card). The tracker on that page notices the frame, counts nothing, and draws the heatmap the UI sends it:
click points on the elements they were made on (found again by selector, so a changed layout still shows clicks on the
right button; points whose element is gone fall back to their page position), move cells and scroll bands by page
position.

The page must allow being framed by the adnek UI's origin:

- no `X-Frame-Options: DENY` or `SAMEORIGIN` header, and
- if it sends `Content-Security-Policy` with `frame-ancestors`, that list must include the adnek origin, e.g.
  `frame-ancestors 'self' https://analytics.example.com`.

It must also load the current snippet. When the page does not answer within a few seconds (framing refused, or no
current tracker), the page shows the ranked list of most-clicked elements and the scroll reach table, which hold the
same data. The frame runs sandboxed (scripts and the page's own origin, no forms, popups or top-level navigation).

## Security

Heatmap data only flows from the adnek UI to the framed page, never back:

- The API returns `frame_origin`, the page's origin, only when its host is the website's domain (or a subdomain) or one
  of its allowed hosts (Settings › Privacy) at the time of the request. Without it the UI frames nothing.
- The UI frames only that origin and sends the heatmap only after the frame answered the handshake from exactly that
  origin and window, with `postMessage` addressed to that origin: a frame that navigated elsewhere receives nothing.
- The tracker in the frame accepts messages only from its parent window at the origin named in the frame's URL
  (`#adnek-heatmap=<origin>`) and sends back nothing but a ready signal.

The framed page receives the aggregated heatmap of itself: selectors, positions and counts, no visitor data.

## Privacy

Heatmap records carry **no visitor id, visit, user id, IP address, user agent or referrer**: the collector strips them
before the event enters the queue, and they are stored in a table of their own (`heatmaps`), counted per website, page,
device class and hour. So erasing a visitor (GDPR tools) has nothing to delete there; the website's retention period
and deleting the website remove heatmap rows with its events. Text on the page, form input and anything typed are never read.

Consent: in consent mode *required* and with the Strict EU preset heatmap data goes out only after
`adnek('consent', true)` on the page (the snippet carries `data-heatmaps-consent="true"`); the collector drops it without
consent there. In the other modes, CNIL included, heatmaps need no consent of their own: nothing is read from or stored
on the device beyond the page layout and pointer positions. Check that with your own assessment
([data inventory](../privacy/data-inventory.md)). Switching the feature off makes the collector drop heatmap data from
old snippets at once.
