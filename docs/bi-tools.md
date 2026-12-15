# BI tools: Grafana, Metabase, Looker Studio

Recipes for putting adnek numbers next to your other business data in Grafana, Metabase or Looker Studio. It is for the
people who build dashboards. Two sources work:

| Source | Use it for | Sees |
|---|---|---|
| **Query API** (`POST /api/v1/query`, `POST /api/v1/query/export`) | Numbers that match the reports: same metrics and definitions. The default choice ([API](api.md)) | One organization, through a token |
| **ClickHouse directly**, with a read-only user | Plain SQL over the raw rows, for operators of the instance | Any organization it names, unless you restrict the user |

**Fastest path:** [create a dashboard token](#a-token-for-dashboards), then follow the recipe of your tool. For a
warehouse copy of the raw rows, use the [daily data export](data-export.md) instead.

## A token for dashboards

Create a service account with the role Viewer under Settings › Organization › Service accounts and a token with the
scope `stats:read` (aggregates only; add `site_ids` to restrict it further). Dashboards then cannot read visitor-level
data, and revoking the token cuts them off.

## Direct read-only ClickHouse access

The ClickHouse user of `ADNEK_CLICKHOUSE_READ_URL` ([read-only ClickHouse user](configuration.md#read-only-clickhouse-user))
can only read, under fixed limits. Where its [row policies](configuration.md#row-policies) are in place (the Docker
Compose install sets them up), a query sees only the organization it names (`SETTINGS SQL_adnek_org = '1'`, or
`SET SQL_adnek_org = '1'` once per session) and nothing without one. **Any organization can be named**: ClickHouse has
no adnek roles, and tenancy is the `org_id` column. Hand this user only to the instance's operators, or give each BI
tool its own user restricted to one organization with a row policy. A user without a policy on a table reads every row
of it, so grant only tables you also restrict:

```sql
CREATE USER bi_acme IDENTIFIED BY 'PASSWORD' SETTINGS PROFILE adnek_reader;
GRANT SELECT ON adnek.events TO bi_acme;
GRANT SELECT ON adnek.visits TO bi_acme;
CREATE ROW POLICY acme_events ON adnek.events FOR SELECT USING org_id = 1 TO bi_acme;
CREATE ROW POLICY acme_visits ON adnek.visits FOR SELECT USING org_id = 1 TO bi_acme;
```

The tables:

- `events`: one row per event, the fields of the [raw export](data-export.md#fields) (`session_id` is the visit,
  `visitor_id` the stored visitor id as a number; a `refund` row carries a negative `revenue`). A redelivered event can sit twice until a background merge: count
  with `uniqExact(event_id)`, or read `FROM events FINAL` (slower).
- `visits`: one row per visit and UTC day (a visit across midnight has two rows); read with `FINAL` and group by
  `session_id` for exact visit counts.

Direct SQL bypasses the semantic layer: bot filtering and the stored attribution are already in the rows, but goals,
calculated metrics, custom channels and the visitor definitions of the reports (cookieless ids rotate daily) are not.
Numbers that must match the reports come from the query API.

```sql
-- visits and pageviews per day in the website's time zone
SELECT toDate(ts, 'Europe/Berlin') AS day,
       uniqExact(session_id)       AS visits,
       countIf(type = 'pageview')  AS pageviews
FROM events
WHERE org_id = 1 AND site_id = 3 AND ts >= now() - INTERVAL 30 DAY
GROUP BY day ORDER BY day
```

Expose ClickHouse to the BI tool over TLS only (port 9440 or 8443), never to the internet without it. Docker Compose
keeps ClickHouse on its internal network; publish a port deliberately if the BI tool runs elsewhere.

## Grafana

**ClickHouse data source** (operators): install the ClickHouse plugin, add a data source with the server, port and the
read-only user, and query with SQL like the example above; Grafana's `$__timeFilter(ts)` macro fills the dashboard's
time range.

**Query API** (one organization): install the Infinity data source plugin and add a data source with the instance URL
as allowed host and the header `Authorization: Bearer <token>`. A panel query:

- Type **CSV**, source **URL**, method **POST**, URL `https://analytics.example.com/api/v1/query/export?format=csv`
- Header `Content-Type: application/json`, body:

```json
{"site_ids": [3], "from": "${__from:date:YYYY-MM-DD}", "to": "${__to:date:YYYY-MM-DD}",
 "interval": "day", "metrics": ["visits", "pageviews", "bounce_rate"]}
```

The CSV has a header row of display names; set the date column's type to time. Any body of `POST /api/v1/query`
works (dimensions, filters, segments). An export holds at most 10,000 rows; the header `X-adnek-Truncated: true` marks a cut result.

## Metabase

Add a ClickHouse database (Admin › Databases) with the host, port 8443 (HTTPS) or 8123, database `adnek` and the
read-only user, or a `bi_<org>` user from above. Metabase then lists `events` and `visits` for questions and models.
Build models on SQL like the example above, so people asking questions do not need to know about `FINAL` and
duplicate rows. Metabase cannot call the query API itself; for numbers with goals or calculated metrics, schedule a
CSV export into a table it reads.

## Looker Studio

Looker Studio reads Google Sheets, so a sheet that pulls from the query API is the connector:

1. Create a Google Sheet, open **Extensions › Apps Script** and paste:

```js
function refreshAdnek() {
  const token = PropertiesService.getScriptProperties().getProperty('ADNEK_TOKEN');
  const to = new Date(), from = new Date(Date.now() - 90 * 864e5);
  const day = (d) => Utilities.formatDate(d, 'UTC', 'yyyy-MM-dd');
  const res = UrlFetchApp.fetch('https://analytics.example.com/api/v1/query/export?format=csv', {
    method: 'post', contentType: 'application/json', headers: { Authorization: 'Bearer ' + token },
    payload: JSON.stringify({ site_ids: [3], from: day(from), to: day(to), interval: 'day',
      dimensions: ['channel'], metrics: ['visits', 'conversions'] }),
  });
  const rows = Utilities.parseCsv(res.getContentText());
  const sheet = SpreadsheetApp.getActive().getSheetByName('adnek') || SpreadsheetApp.getActive().insertSheet('adnek');
  sheet.clearContents().getRange(1, 1, rows.length, rows[0].length).setValues(rows);
}
```

2. Store the token under **Project Settings › Script properties** as `ADNEK_TOKEN` (never in the code), run
   `refreshAdnek` once to grant access, and add a time-driven trigger (e.g. daily).
3. In Looker Studio, add the sheet as a data source and build the report on it.

One query per sheet tab keeps the columns stable; add tabs for other breakdowns.
