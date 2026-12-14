import { type APIRequestContext, expect, test } from '@playwright/test'
import { apiLogin, call, createPat, orgId } from '../lib/helpers'
import { baseURL } from '../lib/stack'

// Settings › Security policies › AI and MCP: the ticks of "What AI clients may do" (scope ceiling) and "Keep from AI
// clients" (denied data classes) decide which tools an MCP client sees, for every credential type (here a personal
// token that itself may read visitor data).

/** The tool names tools/list returns to token on /mcp (JSON or a single SSE message). */
async function toolNames(r: APIRequestContext, token: string): Promise<string[]> {
  const res = await r.post(`${baseURL}/mcp`, {
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: 'application/json, text/event-stream',
      'Content-Type': 'application/json',
      'MCP-Protocol-Version': '2025-06-18',
    },
    data: { jsonrpc: '2.0', id: 1, method: 'tools/list', params: {} },
  })
  const text = await res.text()
  expect(res.status(), text).toBe(200)
  const json = text.trimStart().startsWith('{') ? text : (text.match(/^data: (.*)$/m)?.[1] ?? '')
  return JSON.parse(json).result.tools.map((t: { name: string }) => t.name)
}

test('MCP policy: the ceiling and denied data classes decide the tools an MCP client sees', async ({ page, request }) => {
  await apiLogin(page)
  const org = await orgId(page)
  const path = `/api/v1/orgs/${org}/policies`
  const original = await call(page, 'GET', path)
  // Start from the default: reports only, nothing kept out.
  await call(page, 'PUT', path, { ...original, mcp_enabled: true, mcp_scope_ceiling: ['stats:read'], mcp_deny_classes: [] })
  try {
    const token = await createPat(page, org, ['stats:read', 'visits:read'], `e2e mcp policy ${Date.now()}`)
    let tools = await toolNames(request, token)
    expect(tools).toContain('query')
    expect(tools).toContain('list_orders')
    expect(tools).not.toContain('list_visits')

    const save = async () => {
      const saved = page.waitForResponse((r) => r.url().endsWith(path) && r.request().method() === 'PUT')
      await page.getByRole('button', { name: /Save changes/ }).click()
      expect((await saved).status()).toBe(200)
    }
    await page.goto('/settings/policies')
    const visitors = page.locator('#policy-mcp-visitors')
    const commerce = page.locator('#policy-mcp-deny-commerce')
    await expect(visitors).not.toBeChecked()
    await visitors.check()
    await commerce.check()
    await save()

    // Visitor tools appear, commerce tools disappear (policies are read per request; allow a short cache).
    await expect(async () => {
      tools = await toolNames(request, token)
      expect(tools).toContain('list_visits')
      expect(tools).not.toContain('list_orders')
    }).toPass({ timeout: 20_000, intervals: [1000] })
    expect((await call(page, 'GET', path)).mcp_deny_classes).toEqual(['commerce'])

    await visitors.uncheck()
    await commerce.uncheck()
    await save()
    await expect(async () => {
      tools = await toolNames(request, token)
      expect(tools).not.toContain('list_visits')
      expect(tools).toContain('list_orders')
    }).toPass({ timeout: 20_000, intervals: [1000] })
  } finally {
    await call(page, 'PUT', path, original)
  }
})
