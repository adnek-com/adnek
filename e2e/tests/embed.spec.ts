import { type APIRequestContext, expect, test } from '@playwright/test'
import { apiLogin, call, createSite, day, orgId, run, ua } from '../lib/helpers'
import { baseURL } from '../lib/stack'

// Embed profiles (Settings › AI access): an owner with a fresh sign-in creates a profile on a srv_ property; a
// backend sends events with that property through an ingest token, mints one embed token per subject with a service
// token holding embed:mint, and each token sees only its subject's visits on /mcp/embed, whatever the arguments.
// Disabling the profile stops its tokens at once; enabling it lets them work again.

/** Calls query on /mcp/embed; returns the HTTP status and, on success, the visits of the only row. */
async function embedVisits(r: APIRequestContext, token: string, filters: unknown[] = []) {
  const res = await r.post(`${baseURL}/mcp/embed`, {
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: 'application/json, text/event-stream',
      'Content-Type': 'application/json',
      'MCP-Protocol-Version': '2025-06-18',
    },
    data: {
      jsonrpc: '2.0',
      id: 1,
      method: 'tools/call',
      params: { name: 'query', arguments: { from: day(-1), to: day(1), metrics: ['visits'], filters } },
    },
  })
  const text = await res.text()
  if (res.status() !== 200) return { status: res.status(), visits: -1 }
  const json = text.trimStart().startsWith('{') ? text : (text.match(/^data: (.*)$/m)?.[1] ?? '')
  const result = JSON.parse(json).result
  expect(result.isError, JSON.stringify(result.content)).toBeFalsy()
  const rows: number[][] = result.structuredContent.rows
  return { status: 200, visits: rows[0]?.[0] ?? 0 }
}

test('embed profile: create, tokens see their subject only, disable stops them, enable again', async ({ page, request }) => {
  await apiLogin(page) // a fresh sign-in: creating and enabling profiles need one
  const org = await orgId(page)
  const siteName = `Embed site ${run}`
  const siteId = await createSite(page, siteName, `embed-${run}.e2e.test`)
  const name = `Portal ${run}`

  await page.goto('/settings/ai-access')
  await page.getByRole('button', { name: 'New embed profile' }).click()
  const dialog = page.getByRole('dialog', { name: 'New embed profile' })
  await dialog.getByRole('textbox', { name: 'Name' }).fill(name)
  await dialog.getByRole('checkbox', { name: siteName }).check()
  await dialog.getByRole('textbox', { name: 'Property key' }).fill('customer_id')
  await dialog.getByRole('button', { name: 'Create profile' }).click()
  await expect(dialog).toBeHidden() // no older srv_customer_id data on this site: no warning
  const row = page.getByRole('row', { name: new RegExp(name) })
  await expect(row.getByText('props.srv_customer_id')).toBeVisible()
  const { profiles } = await call(page, 'GET', `/api/v1/orgs/${org}/embed-profiles`)
  const profile = profiles.find((p: { name: string }) => p.name === name)
  expect(profile).toMatchObject({ site_ids: [siteId], enabled: true, ttl_minutes: 15 })

  // The backend: one service account, an ingest token and a mint token.
  const sa = await call(page, 'POST', `/api/v1/orgs/${org}/service-accounts`, {
    name: `Portal backend ${run}`,
    role: 'admin',
    kind: 'integration',
  })
  const token = async (scope: string) =>
    (
      await call(page, 'POST', `/api/v1/orgs/${org}/service-accounts/${sa.id}/tokens`, {
        name: `${scope} ${run}`,
        scopes: [scope],
        expires_in_days: 30,
      })
    ).token as string
  const ingestToken = await token('ingest:write')
  const mintToken = await token('embed:mint')

  // 3 visits of customer c-a, 5 of c-b (one address each).
  const events = ['c-a', 'c-a', 'c-a', 'c-b', 'c-b', 'c-b', 'c-b', 'c-b'].map((sub, i) => ({
    site: siteId,
    type: 'event',
    name: 'report_viewed',
    url: `https://embed-${run}.e2e.test/reports`,
    ip: `198.51.100.${i + 1}`,
    ua,
    props: { srv_customer_id: sub },
  }))
  await expect
    .poll(
      async () =>
        (
          await request.post(`${baseURL}/api/v1/ingest/events`, {
            data: events,
            headers: { Authorization: `Bearer ${ingestToken}` },
          })
        ).status(),
      { timeout: 30_000 }, // the collector loads the new site and token on a miss
    )
    .toBe(202)

  const mint = (subject: string) =>
    request.post(`${baseURL}/api/v1/embed-tokens`, {
      data: { profile_id: profile.id, subject },
      headers: { Authorization: `Bearer ${mintToken}` },
    })
  const minted = await mint('c-a')
  expect(minted.status(), await minted.text()).toBe(201)
  const a = await minted.json()
  expect(a.token).toMatch(/^adke_/)
  expect(a.mcp_url).toBe(`${baseURL}/mcp/embed`)
  const b = (await (await mint('c-b')).json()).token as string

  // Each token sees its own visits only; a filter on the other subject cannot widen it.
  await expect.poll(async () => (await embedVisits(request, a.token)).visits, { timeout: 60_000 }).toBe(3)
  expect((await embedVisits(request, b)).visits).toBe(5)
  const other = [{ dimension: 'props.srv_customer_id', op: 'eq', values: ['c-b'] }]
  expect((await embedVisits(request, a.token, other)).visits).toBe(0)
  // Embed tokens are only for /mcp/embed.
  const onMcp = await request.post(`${baseURL}/mcp`, {
    headers: { Authorization: `Bearer ${a.token}`, 'Content-Type': 'application/json', Accept: 'application/json, text/event-stream' },
    data: { jsonrpc: '2.0', id: 1, method: 'tools/list' },
  })
  expect(onMcp.status()).toBe(401)

  // Disable: the token stops at once and no new one is minted.
  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: 'Disable…' }).click()
  const disable = page.getByRole('alertdialog', { name: `Disable ${name}?` })
  await disable.getByRole('button', { name: 'Disable', exact: true }).click()
  await expect(disable).toBeHidden()
  await expect(row.getByText('Disabled')).toBeVisible()
  expect((await embedVisits(request, a.token)).status).toBe(401)
  expect((await mint('c-a')).status()).toBe(409)

  // Enable: the same token works again within its lifetime.
  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: 'Enable…' }).click()
  const enable = page.getByRole('alertdialog', { name: `Enable ${name}?` })
  await enable.getByRole('button', { name: 'Enable', exact: true }).click()
  await expect(enable).toBeHidden()
  await expect(row.getByText('Disabled')).toBeHidden()
  expect((await embedVisits(request, a.token)).visits).toBe(3)
})
