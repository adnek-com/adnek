import { expect, test } from '@playwright/test'
import { apiLogin, call, createPat, createSite, mcpTool as tool, orgId, run } from '../lib/helpers'
import { baseURL } from '../lib/stack'

// Claude Code asks for a server-side tracking token over MCP (MCP concept §8 use case 2, step 5): the owner approves
// it in adnek and sees the secret once on the approval page; the token sends events; the client, get_approval and a
// reload of the page never show it. Then delete_site moves the website to the trash (T2): gone from the list, its
// events dropped (site_deleted), restored by the owner.

test('an ingest token over MCP: the secret only on the approval page, once', async ({ page, request }) => {
  await apiLogin(page)
  const org = await orgId(page)
  const policy = await call(page, 'GET', `/api/v1/orgs/${org}/policies`)
  await call(page, 'PUT', `/api/v1/orgs/${org}/policies`, {
    ...policy,
    mcp_enabled: true,
    mcp_scope_ceiling: [...new Set([...policy.mcp_scope_ceiling, 'stats:read', 'sites:manage', 'sites:delete'])],
  })
  const domain = `ingest-${run}.e2e.test`
  const site = await createSite(page, `Ingest ${run}`, domain)
  const pat = await createPat(page, org, ['stats:read', 'sites:manage', 'sites:delete'], `claude code ${run}`)

  const asked = await tool(request, pat, 'request_ingest_token', { site_id: site, name: `Backend ${run}` })
  expect(asked.status).toBe('approval_pending')
  expect(asked.summary).toContain('ADNEK_INGEST_TOKEN')

  await page.goto(new URL(asked.approval_url).pathname)
  await expect(page.getByText('It creates a secret')).toBeVisible()
  await page.getByRole('button', { name: 'Approve', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByText('Ingest token created')).toBeVisible()
  const secret = ((await dialog.locator('code').filter({ hasText: /^adks_/ }).first().textContent()) ?? '').trim()
  expect(secret).toMatch(/^adks_/)
  await expect(dialog).toContainText('ADNEK_INGEST_TOKEN')

  // The token sends events for the website.
  const sent = await request.post(`${baseURL}/api/v1/ingest/events`, {
    data: { site, type: 'pageview', url: `https://${domain}/` },
    headers: { Authorization: `Bearer ${secret}` },
  })
  expect(sent.status()).toBe(202)

  // Nowhere else: the tool results, the approval API and a reload of the page.
  const status = await tool(request, pat, 'get_approval', { id: asked.approval_id })
  expect(status.status).toBe('approved')
  expect(JSON.stringify(status)).not.toContain(secret)
  expect(JSON.stringify(asked)).not.toContain(secret)
  expect(JSON.stringify(await call(page, 'GET', `/api/v1/approvals/${asked.approval_id}`))).not.toContain(secret)
  await page.reload()
  await expect(page.getByText('Ingest token created')).toHaveCount(0)
  await expect(page.locator('body')).not.toContainText(secret)

  // delete_site: to the trash after an approval, restored by the owner.
  const del = await tool(request, pat, 'delete_site', { site_id: site })
  expect(del.status).toBe('approval_pending')
  await page.goto(new URL(del.approval_url).pathname)
  await page.getByRole('button', { name: 'Approve', exact: true }).click()
  await expect(page.getByText('Approved. The changes ran.')).toBeVisible()
  const domains = async () => (await call(page, 'GET', '/api/v1/sites')).sites.map((s: { domain: string }) => s.domain)
  expect(await domains()).not.toContain(domain)
  const dropped = await request.post(`${baseURL}/api/v1/ingest/events?adnek_debug=1`, {
    data: { site, type: 'pageview', url: `https://${domain}/` },
    headers: { Authorization: `Bearer ${secret}` },
  })
  expect(dropped.status()).toBe(202)
  expect(dropped.headers()['x-adnek-drop']).toBe('site_deleted')

  await page.goto('/settings/org-general')
  await expect(page.getByText(`Ingest ${run}`)).toBeVisible()
  await page.getByRole('button', { name: 'Restore' }).first().click()
  await expect.poll(domains).toContain(domain)
})
