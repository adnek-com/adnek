# Privacy and compliance: defaults, presets, consent and GDPR tools

What adnek enforces per website or app, and what stays the website owner's job. It is for the person who configures
privacy and answers to a data protection officer. **This is not legal advice.** The presets are technical settings
that match common readings of the rules. Whether they are enough depends on your jurisdiction, your other processing
and your privacy notice. Check with your data protection officer or counsel.

## Quick start

1. Open **Settings › Privacy** of the website or app and pick a preset (Standard is the default). The
   [presets](#2-the-presets) differ in retention, consent mode and location detail.
2. If you need consent for more than cookieless counting, connect your consent banner to
   `adnek('setConsent', …)` ([consent in the tracker](#3-consent-in-the-tracker),
   [consent managers](tracking/consent-managers.md)).
3. Name adnek in your privacy notice. Wording per mode and an Art. 30 entry: [Privacy templates](privacy/templates.md).
4. For a data-subject request, open **Settings › GDPR tools** ([section 4](#4-gdpr-tools-data-subject-requests)).

The settings are also in the API (`GET` and `PATCH /api/v1/sites/{id}/privacy`, `GET /api/v1/privacy/presets`). How the
tracker handles consent on the page: [Tracking › Privacy](tracking/README.md#privacy-cookieless-by-default-consent-optional).
What is read, sent and stored per event, and the legal basis commonly relied on per mode:
[Data inventory](privacy/data-inventory.md).

## Privacy defaults

Every website and app starts with these settings:

- **Cookieless.** Without consent the tracker reads and stores nothing on the device: no cookie, no `localStorage`,
  no screen size or language, no client hints. The visitor id is a daily-rotating hash. A visitor's own opt-out is a
  cookie of the tracking host, set only when they opt out. Field by field: [Data inventory](privacy/data-inventory.md).
  The raw IP never leaves the collector. An anonymised IP (IPv4 /24, IPv6 /48) is used only for the location lookup
  and is not stored. Optionally no IP at all reaches processing (no location then).
- **Do Not Track and Global Privacy Control are honoured.**
- **Sensitive URL parameters are stripped** from page URLs, referrers, outlink and download URLs and content
  tracking targets and pieces, in the query and in parameter-style fragments, before storage: `email`, `e-mail`,
  `mail`, `token`, `access_token`, `auth`, `password`, `pass`, `pwd`, `key`, `apikey`, `api_key`, `session`,
  `sessionid`, `sid`, `code`, `otp`, `phone`, `tel`, the tracker's own `adnek_xd` and `adnek_debug`, every name
  containing `token`, `secret`, `password`, `passwd`, `jwt`, `signature`, `auth`, `session` or `sessid` or ending in
  `_key` (`id_token`, `client_secret`, `X-Amz-Signature`, `PHPSESSID` …), plus any names you add. Campaign parameters
  (`utm_*`, `mtm_*`) and `author` are kept.
- **Data is kept for 25 months**, then deleted daily (choose 6, 13, 25 or 37 months, or forever).
- **Opt-out:** visitors can call `adnek('optout')` / `adnek('optin')`; Settings › Privacy has a copy-paste checkbox
  for your privacy policy. The opt-out is stored by the tracking host and holds on every website and subdomain that
  tracks through it ([sibling subdomains](tracking/multi-domain.md#sibling-subdomains-one-brand-several-hosts)).
- **No third parties.** Browsers send events only to your own instance. adnek makes outbound requests only for
  features you configure (GeoIP download, email, webhooks and chat channels, single sign-on) and, from the worker, for
  the ECB's daily exchange rates (`ADNEK_FX_RATES_URL`, a static file without any data from your instance; `off`
  disables it).

### Settings without a preset

Presets do not touch these. All are in **Settings › Privacy** and in the `privacy` API.

| Setting (API field) | What it does | Limit |
|---|---|---|
| Excluded IPs (`excluded_ips`) | Drops requests from these IP addresses or CIDR ranges | 100 |
| Excluded user agents (`excluded_user_agents`) | Drops requests whose user agent contains the text, ignoring case (for example uptime monitors). Known bots are always excluded | 50 |
| Removed URL parameters (`excluded_query_params`) | Parameter names removed from URLs in addition to the list above; `utm_*` and `mtm_*` are refused | 50 |
| Allowed hosts (`allowed_hosts`) | Extra hosts, with their subdomains, whose pages may send events (staging, `localhost`); events from other hosts are dropped | 50 |
| Referral exclusions (`referral_exclusions`) | Hosts that never count as a referrer; a visit from them is direct (payment pages, login providers) | 50 |
| Accept events without a key (`accept_without_key`) | On by default. Off drops events that carry no publishable key or ingest token | |
| URL rewriting (`url_rules`) | See below | 20 rules |
| Recording sample rate (`recording_sample_rate`) | Share of consented visits recorded when the Recordings feature is on, in percent; default 10 | 1-100 |
| Show page text in recordings (`recording_unmask_text`) | Off by default: text is replaced by asterisks. Input values are always masked | |

**URL rewrite rules** mask ids and names in paths. A rule is an RE2 regular expression and a replacement, each up to
200 characters, applied in order to the part of a URL after the host (path, query and fragment) of page URLs,
referrers and link targets, after the parameters above are removed. `^/workouts/\d+` → `/workouts/:id` stores
`/workouts/123?x=1` as `/workouts/:id?x=1`. `$1` or `${name}` insert a group. Rules run on every tracked URL, so a
rule too complex to match quickly (large repeat counts such as `{500}`) is refused. The editor in **Settings › Privacy › URL
rewriting** previews an example URL. Rules apply to new data within the site refresh interval (30 seconds by default,
`ADNEK_SITE_REFRESH_INTERVAL`); stored data is not rewritten. Over MCP an agent may only append rules, after a
confirmation. Removing, editing or reordering them is up to a person in the web UI.

## 1. Switches a preset sets

| Setting (API field) | What adnek does |
|---|---|
| Retention (`retention_months`) | Deletes the events, visit rows and ecommerce lines of the website or app older than N months, once a day: everything before midnight (in its time zone) of the same date N months back; at month ends the date is capped at the last day of that month (Mar 31 − 1 month = Feb 28), so nothing is deleted early. |
| Do Not Track / GPC (`respect_dnt`) | Drops requests with `DNT: 1` or `Sec-GPC: 1` in the collector, before anything is stored. |
| Don't process IP addresses (`store_ip_none`) | No IP address (not even the anonymised one) reaches processing; no location at all. |
| Consent (`consent_mode`) | `optional`: everyone is counted cookieless; after consent the tracker keeps a random id in `localStorage` (or a cookie on `data-cookie-domain`) and returning visitors are recognised. `cookieless`: the collector ignores any id and stores every event as anonymous (consent is never used); the snippet carries `data-cookieless="true"`, so the tracker reads and stores no id either. `required`: the collector drops every event sent without consent. |
| Location detail (`location_detail`) | `city`, `region` or `country`: the worker drops region and city below this level before storage. |
| User IDs (`user_id_enabled`) | Keep the pseudonymised id from `adnek('setUserId', …)` on consented events (HMAC-SHA256 with the server key, per website or app; never the raw id). |
| Cross-domain linking (`cross_domain_linking`) | Continue consented visits across the website's domains. |

Always on, whatever the preset: the raw IP address never leaves the collector (it is truncated before it is
queued and never stored); full user agents are never stored; nothing is read from or stored on the device without
consent (except the opt-out cookie, on request); query parameters that often
carry personal data (`email`, `token`, …) are stripped from URLs; the cookieless visitor id is a daily-rotating
salted hash, so it cannot follow a person across days.

A preset is not stored. A website or app *has* a preset while its settings equal the preset's. After a manual
change of one of them, it reads **Custom**. Applying a preset changes only the switches above; host and exclusion
lists are untouched. Shortening retention deletes older data within a day, and that cannot be undone.

## 2. The presets

### Standard (default for new websites and apps)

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
- does not track people across websites,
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

- use the snippet from Settings › Tracking (with `data-cookieless="true"`); after switching an existing website to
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
says even cookieless counting needs consent, switch Consent to **Required** (the settings then read Custom) and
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

**Session recordings** ([details](tracking/recordings.md)) follow the same rule, more strictly: they need consent in
every mode. In consent mode *cookieless* (CNIL exemption) nothing is ever recorded, because consent is ignored there;
with *optional* (Standard, Strict EU) and *required* only visitors after `adnek('consent', true)` on the page, and
never browsers that send Do Not Track or Global Privacy Control. Every input value is masked, page text too by default.
GDPR erasure deletes a visitor's recordings with their visits.

**Heatmaps** ([details](tracking/heatmaps.md#privacy)) carry no id. They need consent only in consent mode *required*
and with the Strict EU preset; in the other modes they are collected without it.

## 4. GDPR tools (data-subject requests)

**Settings › GDPR tools**, permission `privacy:gdpr` (owners and admins; never grantable to OAuth clients).

**Find.** Search the stored data of a website or app by one of:

- **Visitor ID**: the 16-hex id in the visitor's browser (`localStorage.adnek_vid`, or the `adnek_vid` cookie with
  `data-cookie-domain`; exists only after consent) or a visitor key copied from the visits log. Cookieless
  visitor keys cover the one day they existed (the cookieless salt rotates at midnight in its time zone).
- **User ID**: the id the website or app passed to `adnek('setUserId', …)`. The tool hashes it the same way ingest
  does and searches the hash.
- **Custom property or dimension**: visits with an action whose dimension equals the value exactly, e.g.
  `props.customer_id = c-42` (a pseudonymous customer key; never put e-mail addresses or names into properties:
  [data inventory › properties](privacy/data-inventory.md#4-properties-and-personal-data)).

**IP addresses cannot be searched**: adnek never stores them. A cookieless visit carries no identifier of the
person, so it can only be found through a user ID or a property the website or app sent. Results are whole visits. More
than 5,000 matching visits means the identifier is not one person's: export and delete refuse it.

**Export** (Art. 15/20): JSON with every action and ecommerce line, or CSV with one row per action. Spreadsheet
formulas in cells are neutralised.

**Delete** (Art. 17): erases the matching visits from `events`, `visits` and `ecommerce_items` with
ClickHouse lightweight DELETEs, together with the matching events that joined no visit (a backend error without a
visit, or a form, media, content or product view sent after the visit ended, with its line items; the search counts
them as `visitless_errors`). The stored stack trace sample of every exception group
and version those exceptions belong to goes too, and every sample whose exception came from one of the matching
visitors; the group's next exception stores a new one. Each waits until the rows are masked, so reports stop counting them when the
call returns. The `visits` table (AggregatingMergeTree, one row per visit and UTC day) loses every day row
of those visits, so no partial aggregate survives. `ALTER TABLE … APPLY DELETED MASK` then rewrites the affected
parts in the background, so the rows are physically gone shortly afterwards and not only at some later merge
(old partitions may never merge again). Deleting needs a fresh sign-in (step-up, 10 minutes) and typed
confirmation of the number of visits. If the match changed since the search, the request fails (409) and
deletes nothing.
The daily rollups of the affected days are recomputed by the next rollup run (within minutes), and the recompute
deletes every older rollup generation, so no aggregate state keeps the erased visitor's hash.
**A visit still in progress** (actions within the last 30 minutes) can come back partly: events still queued, or
sent after the erasure while the worker's session store still knows the visit, are written after the DELETE.
Repeat the search and deletion after 30 minutes for a person who was active on the website or app at the time of the request.

**In the trash.** Deleting a website or app in the UI moves it to the trash (**Settings › Organization › General ›
Trash**), where it stays restorable for 30 days before it and its data are deleted for good. The GDPR endpoints
(`POST /api/v1/sites/{id}/gdpr/search`, `/export` and `/delete`) also reach a trashed website or app by its id, so a
request answered during those 30 days is complete and restoring it cannot bring the erased data back. Trashed
websites and apps are listed by `GET /api/v1/orgs/{org_id}/trash`.

**Audit.** Every search, export and delete writes `gdpr.searched`, `gdpr.exported` or `gdpr.deleted` to the
audit log. Identifiers appear only as HMACs under the org's audit key (the searched value and up to 20 visitor
ids), so a later request can find its own audit rows, but the log never holds the identifier.

Known limits:

- ClickHouse's own `system.mutations` and query log hold the internal visit ids of a deletion until they rotate.
  These are opaque numbers and no identifier of the person.
- `gdpr.*` audit rows are kept at least 36 months by the audit retention job (or the org's audit retention when it is
  longer; see `ADNEK_AUDIT_RETENTION_MONTHS` in [Configuration](configuration.md#environment-reference)), as proof that requests were handled.
- Deletion runs inside the request (seconds for most websites and apps). Very large ones can take longer; the call is
  safe to retry.
- Backups (clickhouse-backup) keep deleted rows until they expire; set backup retention accordingly.
- Files the [data export](data-export.md) already wrote to the organization's own bucket are not changed: a written
  day is never written again. With **Include visitor IDs** on they hold the person's `visitor_id` and `user_id`; delete
  or rewrite the files of the days of the erased visits in the bucket yourself (the bucket is a recipient you control).

## 5. Recognize visitors across websites and apps

The organization setting **Recognize visitors across websites and apps** lets the websites and apps of one
organization share visitor identity, so a person's journey across them becomes visible. This is cross-site tracking
of a person, so it is never on by default:

- **One setting per organization**, in **Settings › Organization › Privacy**, listed once the organization has two
  or more websites or apps. An organization is one company, that is one data controller under GDPR; an agency
  creates one organization per client, so websites and apps of different controllers never share identity. Turning a mechanism on needs the owner's confirmation that **all websites and
  apps of the organization belong to the same controller**, with a fresh sign-in (step-up). adnek records who
  confirmed and when, and writes it to the audit log.
- **Include, per website or app** (also in Settings › Organization › Privacy, on by default; API `cross_site` on the
  website or app): turn it off for a website or app that should keep its own visitor ids.
- **Paused with the CNIL exemption or Strict EU preset.** The CNIL exemption requires that the tool "does not track
  people across sites"; Strict EU allows no linking. A website or app with one of these presets shares no identity
  (from the next refresh, about 30 s), and the organization setting shows the conflict. Standard and custom settings
  are allowed.

| Mechanism (switch) | What changes for included websites and apps | Consent |
|---|---|---|
| Cookieless | The daily-rotating visitor hash is keyed by the organization instead of the website or app: same IP address and browser (user agent) on the same day = one visitor across them. Still no device storage, still rotates daily. The day is that of the time zone of the included website or app with the lowest site id (an organization has no time zone of its own), so all included websites and apps rotate at the same midnight. | Same legal basis as cookieless counting; reports label it "estimated, same day only". |
| Consented | The cross-domain parameter (`adnek_xd`, see [tracking extensions](tracking/README.md#tracking-extensions)) links the domains of all included websites, not only a website's own. | Only events with consent; the parameter lives 2 minutes. |
| User IDs | `adnek('setUserId')` ids are pseudonymised per organization (HMAC with the server key) instead of per website or app. | Only where **Keep user IDs** is on and events with consent. |

Your part: name the combination of visits across your websites and apps in your privacy notice (purpose and legal
basis), and use one consent covering all of them if you turn on the consented mechanism. Data stored before a website
or app was included keeps its own ids (nothing is re-linked retroactively); excluding it or turning the setting off
stops sharing at once and leaves stored data as it is. With the setting off, ids are computed per website or app.

What it shows: **All websites and apps** and every [Group](tracking/multi-domain.md#groups-reports-over-several-websites-and-apps)
count people once across their members (**People** instead of summed visitors), with journeys between them and
assisted conversions on their Overview (journeys cover at most 92 days). **Funnels** on a group are ordinary funnels
whose steps may name a member (any step type; a goal step names the website or app of its goal). Steps on different
members count people (across visits, a time limit of up to 30 days) who did them in order, joined by the shared ids, and
carry the same label (estimated, same day only, with cookieless sharing). With the setting off, a group funnel counts
each member's visitors separately, so steps on different members do not chain (only steps on one member complete).
Days before the setting was on undercount, because steps on different members could not be joined then. Funnels on a
group need read access to every member, creating or changing them `funnels:write` on every member.

GDPR tools: a user-id search tries the pseudonym of the website or app, the organization's and those of every former
site group (adnek before 0.1.0 shared identity per site group), so ids stored while it was included, while it was not
and under an old site group are all found.

Upgrading from a release with site groups: an organization with exactly one site group takes over its mechanisms and
confirmation, and only its member websites and apps stay included; an organization with several site groups starts
with the setting off and an audit entry `cross_site.migration_needs_review`, so the owner decides (sharing is never
widened silently). Site groups with saved cross-site funnels become groups with the same name and members, and their
funnels become funnels of those groups.

## Keeping data from AI clients

AI clients connected over MCP read through the same permissions as the person or token behind them. Owners can keep
whole kinds of data from every MCP connection of the organization under **Settings › Organization › AI access**
(*Keep from AI clients*, needs a fresh sign-in):

| Data class | What it covers |
|---|---|
| Commerce data | Orders, revenue, refunds, products and subscriptions |
| Error texts | Error messages, stack traces, error types and routes |

Their tools are hidden and refused, and queries and reports that include them are refused. API tokens can keep more
out. The scope ceiling on the same pane limits what permissions a connection can hold, visitor-level access included. Name AI clients as recipients in your
[record of processing](privacy/templates.md#2-record-of-processing-activities-art-301-gdpr-one-entry) if you use them.
