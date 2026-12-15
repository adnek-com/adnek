# Embed adnek in your app

This page is for developers who want the users of their own product to ask questions about their own data, for
example a merchant on your shop platform asking about their shop, through the language model your app already uses.
adnek never sees your users. Your backend asks adnek for a short-lived embed token (`adke_…`) per chat session, and your
app's model calls `https://analytics.example.com/mcp/embed` with it. Every query of that token is filtered on the server
to one value of one dimension, the subject (for example your customer id), whatever the model asks for.

`https://analytics.example.com` stands for your adnek instance. Connecting your own AI client to adnek is on
[Connect AI clients (MCP)](mcp.md).

## Set it up

### 1. Send the subject from your backend

The filter works on a trusted dimension: a custom property whose key starts with `srv_` (`srv_customer_id`). adnek
accepts these only on events sent to `POST /api/v1/ingest/events` with an ingest token, a service token with
`ingest:write` ([server-side tracking](tracking/server-side.md#credentials)). The browser tracker, apps with a
publishable key and every other tracking endpoint cannot set them (`400` on `/api/v1/ingest/events`, dropped
elsewhere), so a visitor can never claim someone else's subject. Send the visitor's `ip` and `ua` along, so the event
joins their visit:

```sh
curl https://analytics.example.com/api/v1/ingest/events \
  -H "Authorization: Bearer $ADNEK_INGEST_TOKEN" -H 'Content-Type: application/json' \
  -d '{"site":1,"type":"event","name":"report_viewed","url":"https://app.example.com/reports",
       "ip":"203.0.113.7","ua":"Mozilla/5.0 …","props":{"srv_customer_id":"c-42"}}'
```

The profile filters on one of two forms of the property:

| Filter dimension | Covers |
|---|---|
| `props.srv_customer_id` | The actions that carry the property, and the visits that contain one |
| `visit_props.srv_customer_id` | Whole visits: every action of a visit in which your backend sent it |

One subject per visit: a visit in which actions carry two different values of the property (two customers behind one
address and browser, or backend events that share a visitor) belongs to neither. Embed tokens leave it out completely,
so no subject ever sees another one's actions or visit details such as country or entry page. An event with `srv_`
properties but without both `ip` and `ua` (a backend job, not a visitor's request) gets a visitor of its own, derived
from its `srv_` values and the day, so your customers' backend events never share a visit. Send `ip` and `ua` whenever
the event belongs to a visitor's request; without them it does not join the visitor's browser visit.

Events stored before your adnek version accepted `srv_` properties only from backends, or on the day after that
upgrade, may carry browser-sent values. When you save a profile whose property has such events, adnek warns you
(`legacy_data: "found"`); when it cannot check in time, it warns too (`legacy_data: "unknown"`). Filter on a key you
start sending now, or make sure the older data came from your backend.

### 2. Create an embed profile

Settings › Security › AI access › *New embed profile* (owners and admins, fresh sign-in):

| Setting | Values |
|---|---|
| Name | Free text |
| Websites and apps | 1-100 |
| Filter dimension | `props.srv_…` or `visit_props.srv_…`; anything else is refused |
| Tools | `query`, `get_timeseries`, `get_anomalies`, `render_chart` (a comparison is `query` with `compare_from` and `compare_to`) |
| Data | Aggregates always; commerce data (revenue, orders) optionally; visitor data and error texts never |
| Token lifetime | Default 15 minutes, at most 60 |
| Calls per minute per subject | Default 20, at most 600 |

AI access lists each profile with its last use (to the minute). API: `GET` and
`POST /api/v1/orgs/{org_id}/embed-profiles`, `PATCH …/{id}` (`ai:configure`; every change in a browser session with a
fresh sign-in, except `{"enabled": false}`), audited as `embed_profile.created` and `embed_profile.changed`.

### 3. Create a service token with `embed:mint`

Create it for your backend under Settings › Members › Service accounts. The account's role must cover the profile's
websites and apps. Only service tokens can hold `embed:mint`; personal tokens, OAuth apps and agents cannot.

### 4. Mint a token per chat session

In your backend, for the signed-in user, call `POST /api/v1/embed-tokens` with the profile and the subject, nothing
else (any other field is `422`). Everything else comes from the profile, so a leaked mint token cannot mint wider
tokens. A subject is 1-128 letters, digits and `. _ : @ -`. Each service token mints at most 300 tokens per minute
(`429` with `Retry-After`). Each mint is audited as `embed_token.minted` with a keyed hash of the subject.

```js
// Node.js (18+), in your backend
export async function adnekEmbedToken(customerId) {
  const res = await fetch('https://analytics.example.com/api/v1/embed-tokens', {
    method: 'POST',
    headers: { Authorization: `Bearer ${process.env.ADNEK_MINT_TOKEN}`, 'Content-Type': 'application/json' },
    body: JSON.stringify({ profile_id: 3, subject: customerId }),
  })
  if (!res.ok) throw new Error(`adnek embed token: ${res.status}`)
  return res.json() // { token: "adke_…", expires_at, mcp_url }
}
```

```go
// Go, in your backend
func adnekEmbedToken(ctx context.Context, customerID string) (string, error) {
	body, _ := json.Marshal(map[string]any{"profile_id": 3, "subject": customerID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://analytics.example.com/api/v1/embed-tokens", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+os.Getenv("ADNEK_MINT_TOKEN"))
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("adnek embed token: %s", res.Status)
	}
	var out struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return "", err
	}
	return out.Token, nil
}
```

### 5. Give the token to your app's model

Pass it as the MCP server's bearer token, for example with the OpenAI Responses API:

```json
{"tools": [{"type": "mcp", "server_label": "analytics", "server_url": "https://analytics.example.com/mcp/embed",
            "headers": {"Authorization": "Bearer adke_…"}, "require_approval": "never"}],
 "input": "How many visits did my shop get last week compared to the week before?"}
```

Keep the token in your backend and the model's tool configuration, never in the user's browser, and mint a new one
when it expires.

## What an embed token can do

- Only embed tokens work on `/mcp/embed`, and embed tokens work nowhere else: `/mcp`, `/mcp/readonly` and the REST API
  answer `401`.
- `tools/list` holds only the profile's tools that the minting token may use under the organization's MCP policy. A tool
  left out is refused when called.
- The websites and apps come from the token. Leave out `site_ids` and `site_id`; they default to the profile's. A
  profile with several needs `site_id` on `get_timeseries` and `get_anomalies`. Any other website or app is
  `not found`.
- Every query, its comparison period and the baseline weeks of `get_anomalies` are filtered to the subject. A filter or
  breakdown on the dimension in the arguments is added to the subject filter, never instead of it.
- Visitor-level fields and the denied data classes are refused, and so are `visitor_type` and `visit_number`, because
  they count a visitor's earlier visits for every subject.
- Each subject has its own calls per minute; a call over it is refused with the time to wait.
- What the calls read counts against the minting service token's daily read budget
  ([`read_bytes_per_day`](mcp.md#cost-budget-and-query-limits)), shared by all chat sessions it minted and its own calls.
  Once it is used up, every call is refused until the window ends. The minting token's call limits (`per_min`,
  `per_day`) do not apply to embed tokens.
- The token acts with the rights of the service token that minted it, narrowed to that token's own MCP restrictions
  (denied data classes, longest period, toolsets) and to the profile as it is at the time of each call. Disabling the
  profile, removing a tool, a class or a website or app from it, or revoking the minting token takes effect on the next
  call. Turning MCP off for the organization stops embed tokens too.
- Websites and apps in the trash drop out. A token left without any is refused with `401` and the reason; minting
  answers `409` `embed_profile_no_sites`.
- Every call writes `mcp.tool_called` with credential type `embed`, the minting token as credential,
  `embed_profile_id` and `embed_subject`, a keyed hash of the subject (never the subject).

## Secret key and key rotation

Embed tokens are signed with a key derived from `ADNEK_SECRET_KEY`; without it, minting answers `503`
([configuration](configuration.md#without-a-secret-key)). When you rotate the key, keep the old one in
`ADNEK_SECRET_KEY_PREVIOUS`. Tokens it signed before the rotation (the time a server first ran with the new key, or
`ADNEK_SECRET_KEY_PREVIOUS_UNTIL`) keep working until they expire, at most 60 minutes, so open chat sessions continue.
Restarts do not move the rotation time ([rotating the secret key](configuration.md#rotating-the-secret-key)).

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| `400` on `/api/v1/ingest/events` with a `srv_` property | The request did not use an ingest token. Only server-side events may carry `srv_` properties. |
| The model sees no data for a subject | No event carries that `srv_` value yet, or each visit with it also carries another subject's value (such visits are left out). Check that your backend sends `ip` and `ua`. |
| `422` when minting | The body holds a field other than `profile_id` and `subject`, or the subject has characters outside `A-Z a-z 0-9 . _ : @ -`. |
| `429` when minting | More than 300 tokens per minute from one service token. |
| `409 embed_profile_no_sites` | Every website and app of the profile is in the trash. |
| `503` when minting | `ADNEK_SECRET_KEY` is not set. |
| Calls on `/mcp/embed` are refused | The token expired (mint a new one), or the profile is disabled, the minting token was revoked, or MCP is off for the organization. |
| A call is refused with a time to wait | The subject's calls per minute or the minting token's daily read budget is used up. |
