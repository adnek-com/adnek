import { expect, test } from '@playwright/test'
import { apiLogin, createSite, run } from '../lib/helpers'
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
