import { expect, test } from '@playwright/test'
import { apiLogin, call, createPat, createSite, mailTo, me, mcpTool as tool, orgId, run } from '../lib/helpers'
import { admin, external, sql } from '../lib/stack'

// An AI client sets up an alert over MCP and sends a test (MCP concept §7 "Nach außen", §3 principle 4): both wait for
// the owner, who sees adnek's diff with the whole rule and the recipient named on /approve/<id>; the client gets the
// test's outcome per delivery, never the recipient's address.

test('save_alert and a test send over MCP: approved in adnek, no address reaches the client', async ({ page, request }) => {
  test.skip(external, 'marks the owner’s address verified in the database (compose mode)')
  await apiLogin(page)
  const org = await orgId(page)
  const policy = await call(page, 'GET', `/api/v1/orgs/${org}/policies`)
  await call(page, 'PUT', `/api/v1/orgs/${org}/policies`, {
    ...policy,
    mcp_enabled: true,
    mcp_scope_ceiling: [...new Set([...policy.mcp_scope_ceiling, 'stats:read', 'alerts:write'])],
  })
  sql(`UPDATE users SET email_verified_at = coalesce(email_verified_at, now()) WHERE email = '${admin.email}'`)
  const site = await createSite(page, `Alerts ${run}`, `alerts-${run}.e2e.test`)
  const pat = await createPat(page, org, ['stats:read', 'alerts:write'], `claude alerts ${run}`)
  const ownerID = (await me(page)).user.id
  const masked = `${admin.email[0]}***@${admin.email.split('@')[1]}`

  // Destinations: the owner by masked email (no members:read), never the address.
  const targets = await tool(request, pat, 'list_notification_targets', { site_id: site })
  expect(targets.members).toContainEqual({ user_id: ownerID, email: masked, verified: true })
  expect(JSON.stringify(targets)).not.toContain(admin.email)

  const name = `Traffic drop ${run}`
  const saved = await tool(request, pat, 'save_alert', {
    site_id: site,
    name,
    metric: 'visits',
    period: 'day',
    condition: 'below',
    threshold: 10,
    member_ids: [ownerID],
  })
  expect(saved.status).toBe('approval_pending')
  await page.goto(new URL(saved.approval_url).pathname)
  const diff = page.getByRole('table', { name: `Create alert “${name}”` })
  await expect(diff).toContainText('visits')
  await expect(diff).toContainText('below')
  // The owner may read the members: the page names the recipient with the owner's rights; the client's diff stays masked.
  await expect(diff).toContainText(admin.email)
  await expect(diff).not.toContainText(masked)
  await page.getByRole('button', { name: 'Approve', exact: true }).click()
  await expect(page.getByText('Approved. The changes ran.')).toBeVisible()
  const alert = (await call(page, 'GET', `/api/v1/sites/${site}/alerts`)).alerts.find(
    (a: { name: string }) => a.name === name,
  )
  expect(alert).toBeTruthy()

  const sent = await tool(request, pat, 'send_test_notification', { kind: 'alert', site_id: site, id: alert.id })
  expect(sent.status).toBe('approval_pending')
  await page.goto(new URL(sent.approval_url).pathname)
  await page.getByRole('button', { name: 'Approve', exact: true }).click()
  await expect(page.getByText('Approved. The changes ran.')).toBeVisible()

  const status = await tool(request, pat, 'get_approval', { id: sent.approval_id })
  expect(status.status).toBe('approved')
  // The email reaches the owner (the stack's mail sink); the client learns only that it was sent, not to whom.
  expect(status.items[0].result.deliveries).toEqual([expect.objectContaining({ kind: 'email', status: 'sent' })])
  expect(await mailTo(page, admin.email, name)).toContain(name)
  expect(JSON.stringify(status)).not.toContain(admin.email)
  const { resolved, ...shown } = await call(page, 'GET', `/api/v1/approvals/${saved.approval_id}`)
  expect(JSON.stringify(shown)).not.toContain(admin.email)
  expect(resolved[`member:${ownerID}`]).toContain(admin.email)
  expect(JSON.stringify(await tool(request, pat, 'get_approval', { id: saved.approval_id }))).not.toContain(admin.email)
})
