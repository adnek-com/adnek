# Privacy and compliance: defaults, presets, consent and GDPR tools

What adnek enforces per site, and what stays the website owner's job. **This is not legal advice.** The presets
are technical settings that match common readings of the rules. Whether they are enough for a website depends
on its jurisdiction, its other processing and its privacy notice. Check with your data protection officer or
counsel.

Settings live in **Settings › Privacy** (per site) and in the API (`GET/PATCH /api/v1/sites/{id}/privacy`,
`GET /api/v1/privacy/presets`). The data-subject tools live in **Settings › GDPR tools**. How the tracker handles
consent on the page: [Tracking › Privacy](tracking/README.md#privacy-cookieless-by-default-consent-optional). What is read, sent
and stored per event, and the legal basis commonly relied on per mode: [Data inventory](privacy/data-inventory.md).

## Privacy defaults

Every site starts with these settings (Settings › <site> › Privacy, or `PATCH /api/v1/sites/{id}/privacy`):

- **Cookieless.** Without consent the tracker reads and stores nothing on the device: no cookie, no `localStorage`,
  no screen size or language, no client hints. The visitor id is a daily-rotating hash. A visitor's own opt-out is a
  cookie of the tracking host, set only when they opt out. Field by field: [Data inventory](privacy/data-inventory.md). The raw IP never leaves the collector; an anonymised IP (IPv4 /24, IPv6 /48) is
  used only for the geo lookup and is not stored. Optionally no IP at all reaches processing (no geo then).
- **Do Not Track and Global Privacy Control are honoured.**
- **Sensitive URL parameters are stripped** from page URLs, referrers, outlink and download URLs and content
  tracking targets and pieces, in the query and in parameter-style fragments, before storage: `email`, `e-mail`,
  `mail`, `token`, `access_token`, `auth`, `password`, `pass`, `pwd`, `key`, `apikey`, `api_key`, `session`,
  `sessionid`, `sid`, `code`, `otp`, `phone`, `tel`, every name containing `token`, `secret`, `password`, `passwd`,
  `jwt`, `signature`, `auth`, `session` or `sessid` or ending in `_key` (`id_token`, `client_secret`,
  `X-Amz-Signature`, `PHPSESSID` …), plus any names you add. Campaign parameters (`utm_*`, `mtm_*`) and `author` are
  kept.
- **Data is kept for 25 months**, then deleted daily (choose 6, 13, 25 or 37 months, or forever).
- **Opt-out:** visitors can call `adnek('optout')` / `adnek('optin')`; Settings › Privacy has a copy-paste checkbox
  for your privacy policy. The opt-out is stored by the tracking host and holds on every website and subdomain that
  tracks through it ([sibling subdomains](tracking/multi-domain.md#sibling-subdomains-one-brand-several-hosts)). IP ranges and user agents (e.g. uptime monitors) can be excluded per site.
- **No third parties.** Browsers send events only to your own instance. adnek makes outbound requests only for
  features you configure (GeoIP download, email, webhooks and chat channels, single sign-on).

## 1. Switches a preset sets

| Setting (API field) | What adnek does |
|---|---|
| Retention (`retention_months`) | Deletes the site's events, visit rows and ecommerce lines older than N months, once a day: everything before midnight (in the site's time zone) of the same date N months back; at month ends the date is capped at the last day of that month (Mar 31 − 1 month = Feb 28), so nothing is deleted early. |
| Do Not Track / GPC (`respect_dnt`) | Drops requests with `DNT: 1` or `Sec-GPC: 1` in the collector, before anything is stored. |
| Don't process IP addresses (`store_ip_none`) | No IP address (not even the anonymised one) reaches processing; no location at all. |
| Consent (`consent_mode`) | `optional`: everyone is counted cookieless; after consent the tracker keeps a random id in `localStorage` (or a cookie on `data-cookie-domain`) and returning visitors are recognised. `cookieless`: the collector ignores any id and stores every event as anonymous (consent is never used); the site's snippet carries `data-cookieless="true"`, so the tracker reads and stores no id either. `required`: the collector drops every event sent without consent. |
| Location detail (`location_detail`) | `city`, `region` or `country`: the worker drops region and city below this level before storage. |
| User IDs (`user_id_enabled`) | Keep the pseudonymised id from `adnek('setUserId', …)` on consented events (HMAC-SHA256 with the server key, per site; never the raw id). |
| Cross-domain linking (`cross_domain_linking`) | Continue consented visits across the site's domains. |

Always on, whatever the preset: the raw IP address never leaves the collector (it is truncated before it is
queued and never stored); full user agents are never stored; nothing is read from or stored on the device without
consent (except the opt-out cookie, on request); query parameters that often
carry personal data (`email`, `token`, …) are stripped from URLs; the cookieless visitor id is a daily-rotating
salted hash, so it cannot follow a person across days.

A preset is not stored. The site *has* a preset while its settings equal the preset's. After a manual change
of one of them, the site reads **Custom**. Applying a preset changes only the switches above; host and exclusion
lists are untouched. Shortening retention deletes older data within a day, and that cannot be undone.

## 2. The presets

### Standard (default for new sites)

Retention 25 months · DNT/GPC honored · IP anonymised · consent `optional` · location city. User IDs and
cross-domain linking stay as they are.

Guarantees: no device access before consent (nothing read, nothing stored); IP addresses anonymised; DNT/GPC honored.
Your part: call `adnek('setConsent', true)` only after the visitor agreed, on every page load. Storing the visitor id in
`localStorage` needs consent under the ePrivacy rules. Name adnek in your privacy notice, with the legal basis
for the cookieless counting (usually legitimate interest, Art. 6(1)(f) GDPR) and the retention period.

### CNIL exemption

Retention 25 months · DNT/GPC honored · IP anonymised · consent `cookieless` · location city · no user IDs ·
no cross-domain linking.

It follows the conditions the French CNIL sets for consent-exempt audience measurement. The CNIL's audience
measurement guidance allows an exempt tool when the data:

- serves audience measurement only,
- yields anonymous statistics,
- is not cross-referenced with other processing,
- is not passed to third parties,
- does not track people across sites,
- does not geolocate more finely than the city,
- is kept no longer than 25 months (trackers no longer than 13 months).

adnek here never stores a persistent identifier on the device (so the 13-month tracker limit does not apply),
ignores consent and user IDs, keeps location at city level at most and deletes data after 25 months. Two layers
keep that promise: the collector ignores any visitor id it receives, and the snippet from Settings › Tracking
carries `data-cookieless="true"`, so the tracker never reads or writes `adnek_vid`, even if your page calls
`adnek('setConsent', true)`. It reads nothing from the device at all ([data inventory](privacy/data-inventory.md)).
The only thing stored is the visitor's own opt-out choice: a cookie of the tracking host (`adnek_ignore`), set only
when the visitor opts out.

Guarantees: no persistent id, ever; no user IDs; no cross-domain linking; anonymised IP; city at most;
25 months.
Your part (adnek cannot enforce these):

- use the snippet from Settings › Tracking (with `data-cookieless="true"`); after switching an existing site to
  this preset, replace the snippet on your pages;
- tell visitors in your privacy notice and link the opt-out (Settings › Tracking › Opt-out snippet);
- use the statistics only to measure your audience: no exports to ad platforms, no joining with CRM data;
- do not hand the data to third parties. Public dashboards and scheduled reports to outside recipients
  count as sharing;
- check the CNIL's current conditions; they may change.

### Strict EU

Retention 6 months · DNT/GPC honored · IP anonymised · consent `optional` · location **country only** ·
no user IDs · no cross-domain linking.

As little data as possible while still counting visits: without consent, only cookieless counts. With consent,
returning visitors are recognised, but there are no user IDs and no linking across domains. Region and city
reports stay empty.

Your part: your consent banner decides about the persistent id (`adnek('setConsent', …)`). If your assessment
says even cookieless counting needs consent, switch Consent to **Required** (the site then reads Custom) and
add `data-require-consent="true"` to the snippet.

## 3. Consent in the tracker

```html
<script defer src="https://stats.example.com/adnek.js" data-site="1" data-require-consent="true"></script>
```

| Command | Effect |
|---|---|
| `adnek('requireConsent')` | Same as `data-require-consent="true"`: events wait in memory (at most 30) and nothing is sent until consent. Queue it before the script loads, or call it before the first pageview. |
| `adnek('setConsent', true)` | Consent given: reads, or creates, a random 64-bit id (`adnek_vid`, in `localStorage` or with `data-cookie-domain` a cookie); held events go out with it. Call it on every page load once your consent tool reports consent (queue it before the script loads, so the first pageview carries the id): the tracker reads the stored id only after this call. `adnek('consent', true)` is the same. |
| `adnek('setConsent', false)` | Declined or withdrawn: deletes the id. Held events are dropped. With `requireConsent` nothing is sent any more; otherwise counting continues cookieless. |
| `adnek('optout')` / `adnek('optin')` | Visitor opt-out (privacy-policy checkbox), independent of consent: the tracking host sets or deletes its cookie `adnek_ignore`, and the collector drops every request that carries it. |

Connecting a consent tool (Usercentrics, Cookiebot, OneTrust, Klaro, consentmanager.net, Borlabs Cookie or Google
Consent Mode v2) to these commands, for the *optional* and *required* modes:
[Consent managers](tracking/consent-managers.md).

Every event carries its consent state (`consent: true|false`). On the server:

- `consent_mode = required`: events without consent are dropped (`adnek_collector_dropped_total{reason="consent"}`),
  so a page that still runs the old snippet cannot count anyone without consent;
- `consent_mode = cookieless`: the consent flag and id are ignored; every event is stored as anonymous;
- `consent_mode = optional`: both kinds are stored.

Reports can filter and break down by the **Consent** dimension (`consent`: `consented` or `anonymous`), e.g.
`?f=consent==consented`, and through `POST /api/v1/query` and the MCP `query` tool. Consent given during a visit
keeps the visit: the collector passes the visitor's cookieless id along with the first consented events, and the
worker continues the open cookieless visit under the new id, with its source and campaign (in consent mode
*optional*; the cookieless id itself is not stored). The visit then has actions with both values, and on that day the
visitor can count twice (once per id). Withdrawing consent starts a new cookieless visit. **Settings › Privacy** shows the
consent rate (consented visits / all visits, last 30 days) in its aside; it is hidden in cookieless mode, where
it is always 0.

## 4. GDPR tools (data-subject requests)

**Settings › GDPR tools**, permission `privacy:gdpr` (owners and admins; never grantable to OAuth clients).

**Find.** Search the site's stored data by one of:

- **Visitor ID**: the 16-hex id in the visitor's browser (`localStorage.adnek_vid`, or the `adnek_vid` cookie with
  `data-cookie-domain`; exists only after consent) or a visitor key copied from the visits log. Cookieless
  visitor keys cover the one day they existed (the cookieless salt rotates at midnight in the site's time zone).
- **User ID**: the id the website passed to `adnek('setUserId', …)`. The tool hashes it the same way ingest
  does (`internal/privacy.UserIDHash`) and searches the hash.
- **Custom property or dimension**: visits with an action whose dimension equals the value exactly, e.g.
  `props.customer_id = c-42` (a pseudonymous customer key; never put e-mail addresses or names into properties:
  [data inventory › properties](privacy/data-inventory.md#4-properties-and-personal-data)).

**IP addresses cannot be searched**: adnek never stores them. A cookieless visit carries no identifier of the
person, so it can only be found through a user ID or a property the site sent. Results are whole visits. More
than 5,000 matching visits means the identifier is not one person's: export and delete refuse it.

**Export** (Art. 15/20): JSON with every action and ecommerce line, or CSV with one row per action. Spreadsheet
formulas in cells are neutralised.

**Delete** (Art. 17): erases the matching visits from `events`, `sessions` and `ecommerce_items` with
ClickHouse lightweight DELETEs. Each waits until the rows are masked, so reports stop counting them when the
call returns. The `sessions` table (AggregatingMergeTree, one row per visit and UTC day) loses every day row
of those visits, so no partial aggregate survives. `ALTER TABLE … APPLY DELETED MASK` then rewrites the affected
parts in the background, so the rows are physically gone shortly afterwards and not only at some later merge
(old partitions may never merge again). Deleting needs a fresh sign-in (step-up, 10 minutes) and typed
confirmation of the number of visits. If the match changed since the search, the request fails (409) and
deletes nothing.
The daily rollups of the affected days are recomputed by the next rollup run (within minutes), and the recompute
deletes every older rollup generation, so no aggregate state keeps the erased visitor's hash.
**A visit still in progress** (actions within the last 30 minutes) can come back partly: events still queued, or
sent after the erasure while the worker's session store still knows the visit, are written after the DELETE.
Repeat the search and deletion after 30 minutes for a person who was active on the site at the time of the request.

**Audit.** Every search, export and delete writes `gdpr.searched`, `gdpr.exported` or `gdpr.deleted` to the
audit log. Identifiers appear only as HMACs under the org's audit key (the searched value and up to 20 visitor
ids), so a later request can find its own audit rows, but the log never holds the identifier.

Known limits:

- ClickHouse's own `system.mutations` and query log hold the internal visit ids of a deletion until they rotate.
  These are opaque numbers and no identifier of the person.
- `gdpr.*` audit rows are kept at least 36 months by the audit retention job (or the org's audit retention when it is
  longer; see `ADNEK_AUDIT_RETENTION_MONTHS` in [Configuration](configuration.md#environment-reference)), as proof that requests were handled.
- Deletion runs inside the request (seconds on normal sites). Very large sites can take longer; the call is
  safe to retry.
- Backups (clickhouse-backup) keep deleted rows until they expire; set backup retention accordingly.

## 5. Site groups (shared visitor identity across sites)

A **site group** makes several sites of one organization share visitor identity, so a person's journey across them
becomes visible. This is cross-site tracking of a person,
so it is never on by default:

- **Opt-in per group**, created in **Settings › Organization › Site groups** by an org owner or admin (`org:manage`
  plus `sites:manage` on every member). Creating a group, adding a site or turning a mechanism on requires the
  explicit confirmation that **the sites belong to the same controller** (one data controller under GDPR). adnek
  records who confirmed and when, and audits `site_group.created`, `site_group.updated`, `site_group.deleted`.
- Never automatic per organization: an agency's organization holds sites of different clients (different
  controllers). A site is in at most one group.
- **Not available with the CNIL exemption or Strict EU preset.** The CNIL exemption requires that the tool "does not
  track people across sites"; Strict EU allows no linking. adnek refuses such a site when the group is created or
  changed. If a member switches to one of these presets later, the group is paused for that site (no identity is
  shared for it from the next site refresh, about 30 s) and the group shows the conflict. Standard and custom
  settings are allowed.

| Mechanism (switch) | What changes for members | Consent |
|---|---|---|
| Cookieless | The daily-rotating visitor hash is keyed by the group instead of the site: same IP address and browser (user agent) on the same day (midnight in the zone of the group's lowest site id) = one visitor across the sites. Still no device storage, still rotates daily. | Same legal basis as cookieless counting; reports label it "estimated, same day only". |
| Consented | The cross-domain parameter (`adnek_xd`, see [tracking extensions](tracking/README.md#tracking-extensions)) links all domains of the group, not only the site's own. | Only events with consent; the parameter lives 2 minutes. |
| User IDs | `adnek('setUserId')` ids are pseudonymised per group (HMAC with the server key, `privacy.GroupUserIDHash`) instead of per site. | Only on sites with **Keep user IDs** on and events with consent. |

Your part: name the combination of visits across these sites in your privacy notice (purpose and legal basis), and
use one consent covering all of them if you turn on the consented mechanism. Data stored before a site joined keeps
its site-scoped ids (nothing is re-linked retroactively); leaving or deleting a group stops sharing at once and leaves
stored data as it is. Sites outside groups are unaffected: their ids are computed exactly as before.

What a group shows: **All sites** has a section per group whose sites you can all read, with people across the
sites, journeys between them and assisted conversions. Its **Funnels** link opens the group's **cross-site
funnels**: ordered steps on different member sites (any page of a site, a page whose path starts with a prefix, or
a goal of that site), counting people who did them in order within 1, 7, 14 or 30 days. Like site funnels they run
on stored events (retroactive), cover at most 92 days per period and label their figures like the group (estimated,
same day only, with cookieless sharing). Days before the group existed undercount, because steps on different sites
could not be joined then. Viewing a group's funnels needs read access to every member site, creating or changing
them `funnels:write` on every member; deleting the group deletes its funnels. They are also in the API and MCP
([API and MCP](api-and-mcp.md)).

GDPR tools: a user-id search on a site tries the per-site pseudonym and the group pseudonym of every site group of
the organization, so ids stored while the site was in another group, or before a group turned user-id sharing off,
are found too. Only ids stored under a group that has since lost all its member sites are missed (search by visitor
id or property instead).
