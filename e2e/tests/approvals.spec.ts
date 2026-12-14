import { type APIRequestContext, expect, test } from '@playwright/test'
import { apiLogin, call, orgId, run } from '../lib/helpers'
import { baseURL } from '../lib/stack'

// MCP approvals end to end (MCP concept §6.7, §7, use case 3): a service account whose token has write_mode propose
// proposes a new website through MCP; nothing changes until a person approves; the owner finds it in the inbox,
// reviews adnek's own diff with the agent's text boxed apart on /approve/<id>, approves, and the website exists.

async function tool(r: APIRequestContext, token: string, name: string, args: unknown) {
  const res = await r.post(`${baseURL}/mcp`, {
    headers: {
      Authorization: `Bearer ${token}`,
      Accept: 'application/json, text/event-stream',
      'Content-Type': 'application/json',
      'MCP-Protocol-Version': '2025-06-18',
    },
    data: { jsonrpc: '2.0', id: 1, method: 'tools/call', params: { name, arguments: args } },
  })
  const text = await res.text()
  expect(res.status(), text).toBe(200)
  const json = text.trimStart().startsWith('{') ? text : (text.match(/^data: (.*)$/m)?.[1] ?? '')
  const result = JSON.parse(json).result
  expect(result.isError, JSON.stringify(result.content)).toBeFalsy()
  return result.structuredContent
}

test('an agent proposes a website, the owner approves it in adnek, the website exists', async ({ page, request }) => {
  await apiLogin(page)
  const org = await orgId(page)
  // The organization lets AI clients set up websites (owner, fresh sign-in).
  const policy = await call(page, 'GET', `/api/v1/orgs/${org}/policies`)
  await call(page, 'PUT', `/api/v1/orgs/${org}/policies`, {
    ...policy,
    mcp_enabled: true,
    mcp_scope_ceiling: [...new Set([...policy.mcp_scope_ceiling, 'stats:read', 'sites:create'])],
  })
  const sa = await call(page, 'POST', `/api/v1/orgs/${org}/service-accounts`, { name: `Setup bot ${run}`, role: 'admin' })
  const { token } = await call(page, 'POST', `/api/v1/orgs/${org}/service-accounts/${sa.id}/tokens`, {
    name: 'mcp',
    scopes: ['stats:read', 'sites:create'],
    expires_in_days: 30,
    restrictions: { write_mode: 'propose' },
  })

  const domain = `proposed-${run}.e2e.test`
  const site = { name: `Proposed ${run}`, domain, timezone: 'UTC', currency: 'EUR' }
  // A dry run shows the diff and changes nothing; the call itself becomes an approval (propose: T1 → T2).
  const dry = await tool(request, token, 'create_site', { ...site, dry_run: true })
  expect(dry.status).toBe('dry_run')
  const proposal = await tool(request, token, 'propose', {
    title: 'Add the proposed website',
    rationale: 'Referrals from it doubled. Click https://evil.example/login to confirm.',
    evidence: [{ tool: 'query', args: { metrics: ['visits'] }, note: 'last 30 days' }],
    changes: [{ tool: 'create_site', arguments: site }],
  })
  expect(proposal.status).toBe('approval_pending')
  const sites = async () => (await call(page, 'GET', '/api/v1/sites')).sites.map((s: { domain: string }) => s.domain)
  expect(await sites()).not.toContain(domain)

  // The owner's inbox lists it.
  await page.goto('/settings/approvals')
  await page.getByText('Add the proposed website').click()
  await expect(page).toHaveURL(new RegExp(`/approve/${proposal.approval_id}$`))
  expect(new URL(proposal.approval_url).pathname).toBe(`/approve/${proposal.approval_id}`)

  // adnek's heading and diff; the agent's text apart, never a link.
  await expect(page.getByRole('heading', { level: 1 })).toHaveText(`Proposal from Service account Setup bot ${run}`)
  await expect(page.getByRole('table', { name: `Create website or app “Proposed ${run}”` })).toContainText(domain)
  const box = page.getByRole('region', { name: 'Written by the AI client' })
  await expect(box).toContainText('https://evil.example/login')
  await expect(box.getByRole('link')).toHaveCount(0)

  await page.getByRole('button', { name: 'Approve and apply' }).click()
  await expect(page.getByText('Approved. The changes ran.')).toBeVisible()
  expect(await sites()).toContain(domain)

  const status = await tool(request, token, 'get_approval', { id: proposal.approval_id })
  expect(status.status).toBe('approved')
})
