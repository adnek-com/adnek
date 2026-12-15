import { expect, test } from '@playwright/test'
import { apiLogin, call, createPat, mailedInvite, me, mcpTool as tool, orgId, run } from '../lib/helpers'
import { admin, baseURL, external, sql } from '../lib/stack'

// invite_member over MCP (MCP concept §11 P4): a coding agent's personal token can only ask. The owner approves on
// /approve/<id> with a fresh sign-in ("Confirm it's you"); only then adnek emails the invitation in the owner's name
// (to the stack's mail sink). The client never sees the link; the invitee accepts it and joins with the asked role.

test('invite_member over MCP: approved with a fresh sign-in, emailed, never shown to the client', async ({
  page,
  request,
  browser,
}) => {
  test.skip(external, 'needs the mail sink and database access (compose mode only)')
  await apiLogin(page)
  const org = await orgId(page)
  const policy = await call(page, 'GET', `/api/v1/orgs/${org}/policies`)
  await call(page, 'PUT', `/api/v1/orgs/${org}/policies`, {
    ...policy,
    mcp_enabled: true,
    mcp_scope_ceiling: [...new Set([...policy.mcp_scope_ceiling, 'stats:read', 'members:invite'])],
  })
  const pat = await createPat(page, org, ['stats:read', 'members:invite'], `claude invite ${run}`)
  const email = `nora-${run}@e2e.adnek.test`

  const asked = await tool(request, pat, 'invite_member', { email, role: 'viewer' })
  expect(asked.status).toBe('approval_pending')

  // The owner's sign-in is an hour old: approving an invitation asks to confirm it first.
  sql(`UPDATE sessions SET auth_time = now() - interval '1 hour'
       WHERE revoked_at IS NULL AND user_id = (SELECT id FROM users WHERE email = '${admin.email}')`)
  await page.goto(new URL(asked.approval_url).pathname)
  await expect(page.getByText('It invites someone: you’ll confirm it’s you first.')).toBeVisible()
  await page.getByRole('button', { name: 'Approve', exact: true }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toHaveAccessibleName('Confirm it’s you')
  await dialog.getByLabel('Password').fill(admin.password)
  await dialog.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('Approved. The changes ran.')).toBeVisible()

  // The email carries the link; the tool results and the approval API never do.
  const url = await mailedInvite(page, email)
  expect(url).toMatch(new RegExp(`^${baseURL}/invite\\?token=`))
  const token = new URL(url).searchParams.get('token') ?? ''
  const status = await tool(request, pat, 'get_approval', { id: asked.approval_id })
  expect(status.status).toBe('approved')
  for (const seen of [asked, status, await call(page, 'GET', `/api/v1/approvals/${asked.approval_id}`)]) {
    expect(JSON.stringify(seen)).not.toContain(token)
  }

  // The invitee accepts in their own browser and joins as a viewer.
  const nora = await browser.newContext()
  const p = await nora.newPage()
  await p.goto(url)
  await expect(p.getByText(`Invitation for ${email}`)).toBeVisible()
  await p.getByLabel('Your name').fill(`Nora ${run}`)
  await p.getByLabel('Password', { exact: true }).fill('nora picks a long passphrase 2026')
  await p.getByLabel('Repeat password').fill('nora picks a long passphrase 2026')
  await p.getByRole('button', { name: 'Create account and join' }).click()
  await expect(p.getByRole('button', { name: /^Account:/ })).toBeVisible()
  expect((await me(nora)).orgs).toEqual([expect.objectContaining({ id: org, role: 'viewer' })])
  await nora.close()
})
