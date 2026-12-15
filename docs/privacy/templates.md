# Privacy templates: notice wording, record of processing, processor checklist, data-subject requests

> **Needs legal review.** These are drafting aids, not legal advice and not a statement that any setup is lawful.
> They describe what adnek does in each mode and leave every legal judgement (legal basis, whether consent is
> needed, retention periods, transfers) to you and your data protection officer. Replace every `<placeholder>` and
> delete what does not apply to your setup.

Texts to copy into your privacy notice, your record of processing and your agreements, for website owners and for
agencies that run adnek for clients. Copy section 1 and section 2 first; they cover what most websites need.

| You need | Section |
|---|---|
| Wording for your privacy notice | [1](#1-privacy-notice-wording-per-tracking-mode) |
| An entry for your Art. 30 record | [2](#2-record-of-processing-activities-art-301-gdpr-one-entry) |
| A checklist for a data processing agreement, when you host adnek for clients | [3](#3-processor-dpa-checklist-for-hosting-adnek-for-others) |
| Steps to answer an access or erasure request | [4](#4-data-subject-requests-across-several-websites-and-apps) |

Source for every technical statement below: the [data inventory](data-inventory.md) (what the tracker reads, what is
stored per event, the legal basis commonly relied on per mode) and [Privacy and compliance](../privacy-and-compliance.md)
(presets, consent, GDPR tools). If your configuration differs from the defaults named here (retention, location
detail, *Keep user IDs*, features such as recordings or heatmaps), adjust the text to it.

## 1. Privacy notice wording per tracking mode

Pick the block that matches the website's consent mode (Settings › Privacy of the website) and the tracker
attributes in its snippet. Combine blocks when one website uses several (for example consent mode *optional*: block
A before consent, block B after it).

### A. Cookieless (consent mode *cookieless*, the CNIL preset, or *optional* before consent)

> **Web analytics.** We measure the use of this website with adnek, a web analytics software that `<we host
> ourselves at <provider, location>` | `<provider> hosts for us as our processor>`. When you load a page, your browser
> sends the page address, the page title, the referring page, the browser's user agent and language header and your
> IP address. adnek stores nothing on your device and reads nothing from it for this purpose. It does not store your
> IP address or user agent: it derives an approximate location (`<country | region | city>`) from a shortened IP
> address and the browser, operating system and device type from the user agent, then discards both. To count visits,
> it computes an identifier from your IP address and user agent with a secret that changes every day and is deleted
> after a few days, so visits cannot be linked across days. We use the results only as aggregated statistics about
> our website (`<purposes, e.g. which content is read, where visitors come from>`). Legal basis: `<e.g. Art. 6(1)(f)
> GDPR, our legitimate interest in understanding and improving our website>`. The data is kept for `<retention,
> default 25 months>`. You can object at any time: `<opt-out link or checkbox>`. Your objection is stored as a
> cookie (`adnek_ignore`, 13 months) of our tracking host `<tracking host>`, set only when you opt out.

Delete the opt-out sentences if you do not offer the opt-out (Settings › Tracking › Opt-out snippet). With
*Don't process IP addresses* (a separate setting, in no preset) replace the location sentence with "It does not use your IP
address for a location." With the Heatmaps feature add: "On a sample of page views it records where on the page
clicks and scrolling happen, without any identifier." With Web Vitals, form or media analytics add what the
[data inventory](data-inventory.md#1-device-access-by-mode) lists for them.

### B. With consent (consent mode *optional* after consent, or *required*)

> **Web analytics with your consent.** If you agree, adnek additionally stores a random identifier on your device
> (`adnek_vid` in the browser's local storage` | a first-party cookie on <cookie domain>, 393 days`) and reads your
> screen size and browser language`, and the operating system version and device model your browser reports`. This
> lets us recognise your browser across visits, so we can measure returning visitors, `<conversions, funnels,
> campaigns over several visits>`. Legal basis: your consent, Art. 6(1)(a) GDPR. You can withdraw it at any time
> `<where: your consent banner or settings link>`; from then on the identifier is no longer used and the
> statistics continue as described in the section above. `<Retention as above.>`

Keep the optional parts in backticks only if they apply: the cookie with `data-cookie-domain`, the high-entropy
client hints with `data-hints="true"`. With consent mode *required* replace the last sentence: "Without your consent
we do not measure your visit at all." With session recordings (feature Recordings) add a separate paragraph: what is
recorded (page structure, scrolling, pointer movements; input values always masked, page text masked unless *show page
text* is on), that
recordings are kept `<ADNEK_RECORDINGS_RETENTION_DAYS, default 30>` days, and that they start only after consent
([recordings](../tracking/recordings.md)).

### C. With user IDs (`setUserId`, *Keep user IDs* on)

> **Signed-in users.** When you are signed in and have agreed to analytics, we pass `<your customer number | an
> internal key>` to adnek. adnek does not store it: it keeps only a keyed hash, which lets us combine your visits on
> `<devices | our websites and apps>` into one usage history. Legal basis: `<your consent, Art. 6(1)(a) | the
> contract with you, Art. 6(1)(b) - assess>`. `<Retention as above.>`

Pass a pseudonymous key, never an e-mail address or a name ([properties and personal data](data-inventory.md#4-properties-and-personal-data)).
If the organization setting **Recognize visitors across websites and apps** is on, name all websites and apps that
share identity and the mechanism used (cookieless same-day, consented cross-domain, user IDs;
[details](../privacy-and-compliance.md#5-recognize-visitors-across-websites-and-apps)) in every one of their notices.

## 2. Record of processing activities (Art. 30(1) GDPR): one entry

One entry for the analytics of one controller (one adnek organization). Copy it into your record and fill it in.

| Field | Entry |
|---|---|
| Name of the processing | Web and app analytics with adnek for `<websites and apps of the organization>` |
| Controller, representative, DPO | `<name, address, contact>`; DPO `<contact>` |
| Purposes | `<aggregated statistics on the use of the websites and apps; campaign and conversion measurement; error and performance monitoring if those features are on>` |
| Categories of data subjects | Visitors of the websites and users of the apps listed above; `<signed-in customers, if user IDs are passed>` |
| Categories of personal data | Per event: page URL, title, referrer, campaign parameters, event names and values, custom properties, approximate location (`<detail>`), browser, operating system, device type, language, time; a visitor identifier (daily-rotating hash without consent, random device identifier with consent); with user IDs a keyed hash of the user ID; ecommerce lines if sent. IP address and user agent are processed in memory only. Field list: [data inventory](data-inventory.md#2-what-is-stored-per-event) |
| Special categories (Art. 9) | None intended. `<Check that page URLs, titles and properties do not reveal any (health pages, for example).>` |
| Recipients | Persons in the organization with access to adnek (roles in Settings › Members); `<hosting provider>`; `<recipients of the raw data export, notification channels, webhooks, AI clients connected over MCP, BI tools with ClickHouse access, if used>` |
| Transfers to third countries | `<none | which, and the safeguard>` |
| Erasure periods | Events: `<retention_months per website, default 25>` months, deleted daily. Session recordings: `<ADNEK_RECORDINGS_RETENTION_DAYS>` days. GDPR request audit entries: at least 36 months. Backups: `<your backup retention>` |
| Technical and organisational measures | `<your TOMs>`; adnek side: IP address and user agent not stored, IP shortened before the location lookup, daily-rotating identifiers without consent, user IDs stored only as keyed hashes, sensitive URL parameters removed, row-level tenant isolation, role-based access with audit log, `<TLS, encryption at rest, backups of your installation>` |

If adnek also runs for other controllers on the same instance (one organization each), every controller keeps its
own entry; as their processor you keep the processor record of Art. 30(2) (categories of processing per client,
transfers, TOMs).

## 3. Processor (DPA) checklist for hosting adnek for others

For an agency or provider that runs adnek for clients, so the client is the controller and you are the processor
(Art. 28 GDPR). Check each point before the first client's data arrives.

- [ ] **One organization per client** (one controller each). Never put two clients' websites into one organization:
      [Recognize visitors across websites and apps](../privacy-and-compliance.md#5-recognize-visitors-across-websites-and-apps)
      and groups work within an organization, and its owner confirms that all its websites belong to one controller.
- [ ] **Data processing agreement** signed with each client, covering at least the points of Art. 28(3): subject
      matter and duration, nature and purpose (web analytics as configured), the data and data subjects of
      section 2, instructions, confidentiality, security, sub-processors, assistance with data-subject requests and
      breaches, deletion or return at the end, audits.
- [ ] **Instructions are the settings.** Agree who decides the consent mode, preset, retention, location detail,
      *Keep user IDs*, recognition across websites and apps and features such as recordings, and record changes
      (the audit log records who changed which setting, for `ADNEK_AUDIT_RETENTION_MONTHS`, default 13 months).
- [ ] **Sub-processors listed:** your hosting or cloud provider (servers, PostgreSQL, ClickHouse, backups), the
      object storage of backups and, if used, of session recordings, the mail provider of `ADNEK_SMTP_URL` (account
      e-mails, scheduled reports). adnek itself sends no visitor data to its makers or to third parties; the GeoIP
      and exchange rate downloads are one-way and carry no visitor data.
- [ ] **Outbound paths the client controls**, named in the agreement if they use them: the daily raw data export to
      the client's own bucket (with *Include visitor IDs* it contains `visitor_id` and `user_id`;
      [data export](../data-export.md)), notification channels and webhooks, AI clients connected over MCP (they
      receive query results; *Keep from AI clients* in Settings › Organization › AI access can keep commerce data and
      error texts from them, [MCP](../mcp.md)), BI tools with ClickHouse access (give each its own
      read-only user restricted to one organization, [BI tools](../bi-tools.md#direct-read-only-clickhouse-access)).
- [ ] **Access:** client staff get members in their organization only; your operators use named accounts of their own
      (not a shared login); API tokens carry only the scopes they need.
- [ ] **Data-subject requests:** who runs the GDPR tools (owners and admins of the organization), within which time,
      and how the result reaches the client (section 4).
- [ ] **Deletion at the end of the contract:** delete the client's websites and apps (they go to the trash, then
      are deleted with all their data after 30 days) or the organization; backups keep data until they expire, so
      state the backup retention.
- [ ] **Breach notification:** how and how fast you inform the client (Art. 33(2)).
- [ ] **Location of the data** (servers, backups, object storage) and any third-country transfer with its safeguard.

## 4. Data-subject requests across several websites and apps

The GDPR tools (Settings › GDPR tools, or `POST /api/v1/sites/{id}/gdpr/search`, `…/export`, `…/delete`, permission
`privacy:gdpr`) search **one website or app at a time**. A group (and *All websites and apps*) has no events of its
own, so search each member. For a person who may have used several websites or apps of the organization:

1. **List the websites and apps** of the organization, including those in the trash
   (`GET /api/v1/orgs/{org_id}/trash`; the GDPR tools reach a trashed one by its id).
2. **Collect the identifiers** the person can give you: the visitor ID from their browser (`adnek_vid`, exists only
   after consent), the user ID your websites pass to `setUserId`, a pseudonymous customer key you store as a property.
   An IP address cannot be searched: adnek never stores it. A visit without consent and without a user ID or
   property carries no identifier of the person and cannot be found.
3. **Search every website and app** with each identifier. User IDs are found on every member whatever the
   recognition setting was when the data was stored (the search tries the per-website, the per-organization and
   former site group pseudonyms). Visitor IDs differ per origin unless they were shared: with
   `data-cookie-domain`, the consented cross-domain link or the organization setting, the same ID appears on several
   members, so also search every visitor ID one member's result shows on the other members.
4. **Answer access requests** (Art. 15, 20) with the export of each website or app that found something (JSON or
   CSV); the JSON export names its website (`site_id`, `site_domain`).
5. **Erase** (Art. 17) on each website or app that found something: the deletion needs the number of visits the
   search showed and refuses if it changed. If the person was active in the last 30 minutes, repeat search and
   deletion after 30 minutes. Recompute nothing yourself: reports and rollups update within minutes.
6. **Document** the request: every search, export and deletion is in the audit log (`gdpr.*`, identifiers only as
   keyed hashes, kept at least 36 months). Note the websites and apps you searched and the backup retention after
   which the erased rows are also gone from backups.

Different organizations are different controllers: a request to one controller is answered with its organization's
websites and apps only.
