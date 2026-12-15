import { createHash, randomBytes } from 'node:crypto'
import { type APIRequestContext, expect, test } from '@playwright/test'
import { apiLogin, call, createPat, createSite, orgId, run, track } from '../lib/helpers'
import { baseURL, cli, external } from '../lib/stack'

// Scenario 6: MCP over Streamable HTTP (JSON-RPC). A personal token: initialize, tools/list, query, scoped to
// the token's organization. Then OAuth 2.1 if the server advertises it: discovery → DCR → PKCE → consent screen
// in the browser → token → tools/list; audience binding and revocation.

/** One JSON-RPC call on /mcp; answers may be JSON or a single SSE message. */
async function rpc(r: APIRequestContext, token: string, method: string, params: unknown = {}, id = 1) {
  const res = await r.post(`${baseURL}/mcp`, {
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: 'application/json, text/event-stream',
      'Content-Type': 'application/json',
      'MCP-Protocol-Version': '2025-06-18',
    },
    data: { jsonrpc: '2.0', id, method, params },
  })
  const text = await res.text()
  expect(res.status(), `${method}: ${text}`).toBe(200)
  const json = text.trimStart().startsWith('{') ? text : (text.match(/^data: (.*)$/m)?.[1] ?? '')
  const body = JSON.parse(json)
  expect(body.error, `${method}: ${json}`).toBeUndefined()
  return body.result
}

const init = (r: APIRequestContext, token: string) =>
  rpc(r, token, 'initialize', {
    protocolVersion: '2025-06-18',
    capabilities: {},
    clientInfo: { name: 'adnek-e2e', version: '1' },
  })

/** tools/call; returns the structured result (or the parsed text) and the isError flag. */
async function callTool(r: APIRequestContext, token: string, name: string, args: unknown) {
  const res = await rpc(r, token, 'tools/call', { name, arguments: args })
  return { isError: !!res.isError, data: res.structuredContent, text: (res.content ?? []).map((c: { text?: string }) => c.text).join('\n') }
}

test('MCP with a personal token: initialize, tools/list, query, scoped to the organization', async ({ page, request }) => {
  await apiLogin(page)
  const site = await createSite(page, `MCP ${run}`, `mcp-${run}.e2e.test`)
  await track(request, { site, type: 'pageview', url: `https://mcp-${run}.e2e.test/pricing` })
  const token = await createPat(page, await orgId(page))

  const info = await init(request, token)
  expect(info.serverInfo.name).toBe('adnek')
  const tools = (await rpc(request, token, 'tools/list')).tools.map((t: { name: string }) => t.name)
  expect(tools).toEqual(expect.arrayContaining(['list_sites', 'get_catalog', 'query', 'get_realtime', 'list_goals']))

  const listed = await callTool(request, token, 'list_sites', {})
  expect(listed.isError).toBe(false)
  const ids = (listed.data?.sites ?? []).map((s: { id: number }) => s.id)
  expect(ids).toContain(site)

  await expect(async () => {
    const q = await callTool(request, token, 'query', {
      site_ids: [site],
      metrics: ['pageviews'],
      dimensions: ['page'],
      from: new Date(Date.now() - 864e5).toISOString().slice(0, 10),
      to: new Date(Date.now() + 864e5).toISOString().slice(0, 10),
    })
    expect(q.isError, q.text).toBe(false)
    expect(q.text).toContain('/pricing')
    // Values from tracking are marked untrusted for the model.
    expect(q.text).toMatch(/website visitors|untrusted/i)
  }).toPass({ timeout: 20_000, intervals: [1000] })

  // Another organization's site is invisible: not listed, and a query on it is a "not found" tool error.
  if (external) {
    test.info().annotations.push({ type: 'skipped part', description: 'foreign org check needs the CLI (compose mode)' })
    return
  }
  const out = cli('bootstrap', '--org', `Other org ${run}`, '--site', `Other ${run}`, '--domain', `other-${run}.e2e.test`)
  const foreign = Number(out.match(/site id:\s+(\d+)/)?.[1])
  expect(foreign).toBeGreaterThan(0)
  const again = await callTool(request, token, 'list_sites', {})
  expect((again.data?.sites ?? []).map((s: { id: number }) => s.id)).not.toContain(foreign)
  const denied = await callTool(request, token, 'query', {
    site_ids: [foreign],
    metrics: ['visitors'],
    from: '2026-01-01',
    to: '2026-12-31',
  })
  expect(denied.isError).toBe(true)
  expect(denied.text).toMatch(/not found/i)
})

test('MCP OAuth: discovery, dynamic registration, PKCE, consent in the browser, tools/list', async ({ page, request }) => {
  const prm = await request.get(`${baseURL}/.well-known/oauth-protected-resource`)
  test.skip(prm.status() === 404, 'OAuth is not wired on this server (/.well-known/oauth-protected-resource is 404)')
  expect(prm.status()).toBe(200)

  // 1. Unauthenticated /mcp points at the resource metadata.
  const anon = await request.post(`${baseURL}/mcp`, {
    headers: { Accept: 'application/json, text/event-stream', 'Content-Type': 'application/json' },
    data: { jsonrpc: '2.0', id: 1, method: 'tools/list' },
  })
  expect(anon.status()).toBe(401)
  expect(anon.headers()['www-authenticate']).toMatch(/resource_metadata="[^"]+oauth-protected-resource/)

  // 2. Discovery.
  const resource = await prm.json()
  expect(resource.resource).toBe(`${baseURL}/mcp`)
  const issuer = resource.authorization_servers[0]
  expect(issuer).toBe(baseURL)
  const as = await (await request.get(`${issuer}/.well-known/oauth-authorization-server`)).json()
  expect(as.issuer).toBe(issuer)
  expect(as.code_challenge_methods_supported).toEqual(['S256'])
  test.skip(!as.registration_endpoint, 'dynamic client registration is off (ADNEK_OAUTH_DCR=false)')

  // 3. Dynamic client registration (native client, loopback redirect).
  const redirect = 'http://127.0.0.1:53682/callback'
  const reg = await request.post(as.registration_endpoint, {
    data: {
      client_name: `E2E MCP client ${run}`,
      redirect_uris: [redirect],
      grant_types: ['authorization_code', 'refresh_token'],
      response_types: ['code'],
      token_endpoint_auth_method: 'none',
      application_type: 'native',
    },
  })
  expect(reg.status(), await reg.text()).toBe(201)
  const client = await reg.json()

  // 4. Authorization code + PKCE through the consent screen of a signed-in user.
  await apiLogin(page)
  const verifier = randomBytes(32).toString('base64url')
  const state = randomBytes(8).toString('hex')
  const auth = new URL(as.authorization_endpoint)
  for (const [k, v] of Object.entries({
    response_type: 'code',
    client_id: client.client_id,
    redirect_uri: redirect,
    code_challenge: createHash('sha256').update(verifier).digest('base64url'),
    code_challenge_method: 'S256',
    state,
    scope: 'stats:read',
    resource: `${baseURL}/mcp`,
  }))
    auth.searchParams.set(k, v)
  let callback = ''
  await page.route('http://127.0.0.1:53682/**', (r) => {
    callback = r.request().url()
    return r.fulfill({ body: 'done', contentType: 'text/plain' })
  })
  await page.goto(auth.toString())
  await expect(page).toHaveURL(/\/oauth\/consent/)
  await expect(page.getByRole('heading', { name: `Connect E2E MCP client ${run}` })).toBeVisible()
  await expect(page.getByText('Unverified (dynamically registered)')).toBeVisible()
  await page.getByRole('button', { name: 'Allow access' }).click()
  await expect.poll(() => callback).toContain('code=')
  const cb = new URL(callback)
  expect(cb.searchParams.get('state')).toBe(state)
  expect(cb.searchParams.get('iss')).toBe(issuer)

  const tok = await request.post(as.token_endpoint, {
    form: {
      grant_type: 'authorization_code',
      code: cb.searchParams.get('code') ?? '',
      redirect_uri: redirect,
      client_id: client.client_id,
      code_verifier: verifier,
      resource: `${baseURL}/mcp`,
    },
  })
  expect(tok.status(), await tok.text()).toBe(200)
  const t = await tok.json()
  expect(t.access_token).toMatch(/^adko_/)
  expect(t.scope).toContain('stats:read')

  // 5. The token works on /mcp, not on /api/v1 (audience binding), and dies with revocation.
  await init(request, t.access_token)
  const tools = (await rpc(request, t.access_token, 'tools/list')).tools.map((x: { name: string }) => x.name)
  expect(tools).toContain('query')
  const rest = await request.get(`${baseURL}/api/v1/sites`, { headers: { Authorization: `Bearer ${t.access_token}` } })
  expect(rest.status()).toBe(401)
  const grants = await (await page.request.get('/api/v1/me/oauth-grants')).json()
  expect(JSON.stringify(grants)).toContain(`E2E MCP client ${run}`)
  const revoke = await request.post(as.revocation_endpoint, {
    form: { token: t.access_token, client_id: client.client_id },
  })
  expect(revoke.status()).toBe(200)
  const after = await request.post(`${baseURL}/mcp`, {
    headers: { Authorization: `Bearer ${t.access_token}`, Accept: 'application/json, text/event-stream', 'Content-Type': 'application/json' },
    data: { jsonrpc: '2.0', id: 1, method: 'tools/list' },
  })
  expect(after.status()).toBe(401)
})

// P4: the skills over the Skills extension, and a subscriptions/listen stream that hears of a settings change.
test('MCP skills and resource subscriptions', async ({ page, request }) => {
  await apiLogin(page)
  const site = await createSite(page, `MCP sub ${run}`, `mcp-sub-${run}.e2e.test`)
  const token = await createPat(page, await orgId(page))

  const skills = (await rpc(request, token, 'skills/list')).skills.map((s: { uri: string }) => s.uri)
  expect(skills).toEqual(
    expect.arrayContaining(['skill://integrate-adnek/SKILL.md', 'skill://weekly-review/SKILL.md', 'skill://investigate-drop/SKILL.md']),
  )

  const abort = new AbortController()
  const res = await fetch(`${baseURL}/mcp`, {
    method: 'POST',
    signal: abort.signal,
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: 'application/json, text/event-stream',
      'Content-Type': 'application/json',
      'MCP-Protocol-Version': '2026-07-28',
      'Mcp-Method': 'subscriptions/listen',
    },
    body: JSON.stringify({
      jsonrpc: '2.0',
      id: 7,
      method: 'subscriptions/listen',
      params: {
        _meta: {
          'io.modelcontextprotocol/protocolVersion': '2026-07-28',
          'io.modelcontextprotocol/clientInfo': { name: 'adnek-e2e', version: '1' },
          'io.modelcontextprotocol/clientCapabilities': {},
        },
        notifications: { resourceSubscriptions: [`adnek://sites/${site}/state`] },
      },
    }),
  })
  expect(res.status).toBe(200)
  const reader = (res.body as ReadableStream<Uint8Array>).getReader()
  let seen = ''
  const until = async (want: string) => {
    const deadline = Date.now() + 15_000
    while (!seen.includes(want)) {
      expect(Date.now() < deadline, `waiting for ${want}; got ${seen}`).toBe(true)
      const { value, done } = await reader.read()
      expect(done, `stream ended; got ${seen}`).toBe(false)
      seen += new TextDecoder().decode(value)
    }
  }
  try {
    await until('notifications/subscriptions/acknowledged')
    await call(page, 'PATCH', `/api/v1/sites/${site}`, { name: `MCP sub renamed ${run}` })
    await until('notifications/resources/updated')
    expect(seen).toContain(`adnek://sites/${site}/state`)
  } finally {
    abort.abort()
  }
})
