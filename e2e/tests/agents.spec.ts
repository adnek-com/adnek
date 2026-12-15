import { expect, test } from '@playwright/test'
import { apiLogin, call, createSite, createUser, orgId, pickOption, run } from '../lib/helpers'
import { baseURL } from '../lib/stack'

// Connect an agent (Settings › AI access): the wizard creates a service account of kind agent with a group and a
// supervisor and a read-only token for one site, shows the token once with the MCP URL and snippets; the token
// works on /mcp/readonly; the agent is listed under AI access with its group; Revoke stops the token (401).

const initialize = (
  r: import('@playwright/test').APIRequestContext,
  token: string,
  url = `${baseURL}/mcp`,
) =>
  r.post(url, {
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: 'application/json, text/event-stream',
      'Content-Type': 'application/json',
      'MCP-Protocol-Version': '2025-06-18',
    },
    data: {
      jsonrpc: '2.0',
      id: 1,
      method: 'initialize',
      params: { protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'adnek-e2e', version: '1' } },
    },
  })

test('connect an agent: token once with the MCP URL, works over MCP, listed, revoke → 401', async ({ page, request }) => {
  await apiLogin(page)
  const siteName = `Agent site ${run}`
  await createSite(page, siteName, `agent-${run}.e2e.test`)
  const name = `Digest ${run}`

  await page.goto('/settings/ai-access')
  await page.getByRole('button', { name: 'Connect an agent' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toHaveAccessibleName('Connect an agent')
  await dialog.getByLabel('Name').fill(name)
  await dialog.getByLabel('Group').fill('paperclip')
  // The signed-in owner is the default supervisor.
  await dialog.getByRole('button', { name: 'Continue' }).click()
  await expect(dialog).toHaveAccessibleName(`What ${name} may read`)
  await dialog.getByRole('checkbox', { name: siteName }).check()
  await dialog.getByRole('button', { name: 'Connect agent' }).click()

  await expect(dialog).toHaveAccessibleName('Agent connected')
  await expect(dialog.getByText('This is the only time the token is shown.')).toBeVisible()
  const token = ((await dialog.locator('code').first().textContent()) ?? '').trim()
  expect(token).toMatch(/^adks_[0-9A-Za-z]{49}$/)
  const url = await dialog.getByLabel('MCP URL').inputValue()
  expect(url).toBe(`${baseURL}/mcp/readonly`)
  await expect(dialog.getByRole('heading', { name: 'Claude Code' })).toBeVisible()
  await dialog.getByRole('button', { name: 'Done' }).click()
  await dialog.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(dialog).toBeHidden()

  expect((await initialize(request, token, url)).status()).toBe(200)

  const row = page.getByRole('row', { name: new RegExp(name) })
  await expect(row).toBeVisible()
  await expect(row.getByText(/paperclip/)).toBeVisible()
  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: 'Revoke…' }).click()
  const alert = page.getByRole('alertdialog')
  await alert.getByRole('button', { name: 'Revoke', exact: true }).click()
  await expect(alert).toBeHidden()
  expect((await initialize(request, token)).status()).toBe(401)
})

// OAuth client credentials (MCP extension): the wizard creates an OAuth client instead of a token and shows the client
// secret once with the client ID and token endpoint; client_credentials gives a short-lived token for /mcp/readonly that
// REST refuses; rotating in AI access ends the old secret and its tokens; Revoke ends the client.
test('agent with an OAuth client: secret once, client_credentials → /mcp, rotate, revoke', async ({ page, request }) => {
  await apiLogin(page)
  const siteName = `Client site ${run}`
  await createSite(page, siteName, `client-${run}.e2e.test`)
  const name = `Hermes ${run}`

  await page.goto('/settings/ai-access')
  await page.getByRole('button', { name: 'Connect an agent' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name').fill(name)
  await dialog.getByRole('button', { name: 'Continue' }).click()
  await dialog.getByRole('checkbox', { name: siteName }).check()
  await pickOption(page, dialog.getByRole('combobox', { name: 'Sign-in' }), 'OAuth client with a secret')
  await dialog.getByRole('button', { name: 'Connect agent' }).click()

  await expect(dialog).toHaveAccessibleName('Agent connected')
  const secret = ((await dialog.locator('code').first().textContent()) ?? '').trim()
  const clientId = await dialog.getByLabel('Client ID').inputValue()
  expect(clientId).toMatch(/^adkc_/)
  expect(await dialog.getByLabel('Token endpoint').inputValue()).toBe(`${baseURL}/oauth/token`)
  const resource = await dialog.getByLabel('MCP URL (resource)').inputValue()
  expect(resource).toBe(`${baseURL}/mcp/readonly`)
  await dialog.getByRole('button', { name: 'Done' }).click()
  await dialog.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(dialog).toBeHidden()

  const tokenFor = (s: string) =>
    request.post(`${baseURL}/oauth/token`, {
      form: { grant_type: 'client_credentials', client_id: clientId, client_secret: s, resource },
    })
  const issued = await tokenFor(secret)
  expect(issued.status()).toBe(200)
  const body = await issued.json()
  expect(body.expires_in).toBe(900)
  expect(body.refresh_token).toBeUndefined()
  expect((await initialize(request, body.access_token, resource)).status()).toBe(200)
  const rest = await request.get(`${baseURL}/api/v1/me`, { headers: { Authorization: `Bearer ${body.access_token}` } })
  expect(rest.status()).toBe(401)

  const row = page.getByRole('row', { name: new RegExp(name) })
  await expect(row.getByText('OAuth client')).toBeVisible()
  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: `Rotate credential of ${name}…` }).click()
  const rotate = page.getByRole('dialog')
  await rotate.getByRole('button', { name: 'Rotate' }).click()
  await expect(rotate).toHaveAccessibleName('Credential rotated')
  const fresh = ((await rotate.locator('code').first().textContent()) ?? '').trim()
  expect(fresh).not.toBe(secret)
  await rotate.getByRole('button', { name: 'Done' }).click()
  await rotate.getByRole('button', { name: 'Close', exact: true }).click()
  expect((await tokenFor(secret)).status()).toBe(401)
  expect((await initialize(request, body.access_token, resource)).status()).toBe(401)
  expect((await tokenFor(fresh)).status()).toBe(200)

  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: 'Revoke…' }).click()
  const alert = page.getByRole('alertdialog')
  await alert.getByRole('button', { name: 'Revoke', exact: true }).click()
  await expect(alert).toBeHidden()
  expect((await tokenFor(fresh)).status()).toBe(401)
})

// An agent whose supervisor leaves the organization is suspended: REST answers 403 agent_unsupervised (agent_mcp_only
// while supervised), /mcp 403 agent_unsupervised too, and AI access marks it until an owner assigns a new supervisor there.
test('supervisor leaves: agent suspended, listed on removal, reassign on AI access lifts it', async ({ page, request, browser }) => {
  await apiLogin(page)
  const org = await orgId(page)
  const email = `supervisor-${run}@e2e.test`
  const other = await browser.newContext()
  await createUser(page, other.request, email, 'correct horse battery staple', 'analyst')
  await other.close()
  const members: { user_id: number; email: string; name: string }[] = (await call(page, 'GET', `/api/v1/orgs/${org}/members`)).members
  const sup = members.find((m) => m.email === email)
  const self = (await call(page, 'GET', '/api/v1/me')).user
  expect(sup).toBeTruthy()
  const name = `Watcher ${run}`
  const sa = await call(page, 'POST', `/api/v1/orgs/${org}/service-accounts`, {
    name,
    kind: 'agent',
    role: 'viewer',
    supervisor_user_id: sup?.user_id,
  })
  const token: string = (
    await call(page, 'POST', `/api/v1/orgs/${org}/service-accounts/${sa.id}/tokens`, {
      name,
      scopes: ['stats:read'],
      expires_in_days: 30,
    })
  ).token
  const asAgent = () => request.get(`${baseURL}/api/v1/me`, { headers: { Authorization: `Bearer ${token}` } })
  // Agents are MCP-only: REST refuses even a supervised agent's token; /mcp takes it.
  const mcpOnly = await asAgent()
  expect(mcpOnly.status()).toBe(403)
  expect((await mcpOnly.json()).type).toBe('agent_mcp_only')
  expect((await initialize(request, token)).status()).toBe(200)

  const removal = await call(page, 'DELETE', `/api/v1/orgs/${org}/members/${sup?.user_id}`)
  expect(removal.unsupervised_agents).toEqual([{ id: sa.id, name }])
  const refused = await asAgent()
  expect(refused.status()).toBe(403)
  expect((await refused.json()).type).toBe('agent_unsupervised')
  const mcpRefused = await initialize(request, token)
  expect(mcpRefused.status()).toBe(403)
  expect(await mcpRefused.text()).toContain('agent_unsupervised')

  await page.goto('/settings/ai-access')
  const row = page.getByRole('row', { name: new RegExp(name) })
  await expect(row.getByText('Suspended – no supervisor')).toBeVisible()
  await page.getByRole('button', { name: `Actions for ${name}` }).click()
  await page.getByRole('menuitem', { name: 'Assign a supervisor…' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toHaveAccessibleName(`Assign a supervisor to ${name}`)
  await pickOption(page, dialog.getByRole('combobox'), self.name ? `${self.name} (${self.email})` : self.email)
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(dialog).toBeHidden()
  await expect(row.getByText('Suspended – no supervisor')).toBeHidden()
  expect((await initialize(request, token)).status()).toBe(200)
})
