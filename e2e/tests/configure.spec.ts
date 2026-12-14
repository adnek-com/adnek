import { expect, test } from '@playwright/test'
import { apiLogin, call, createPat, mcpTool as tool, orgId, run } from '../lib/helpers'

// Use case 2 of the MCP concept, as Claude Code runs it: a developer's personal token adds a website (one
// confirmation, idempotent by client_ref), reads its tracking setup and sets it up with one apply_config_plan (one
// diff, one confirmation for all changes).

test('a coding agent adds a website and sets it up with one plan', async ({ page, request }) => {
  await apiLogin(page)
  const org = await orgId(page)
  const policy = await call(page, 'GET', `/api/v1/orgs/${org}/policies`)
  await call(page, 'PUT', `/api/v1/orgs/${org}/policies`, {
    ...policy,
    mcp_enabled: true,
    mcp_scope_ceiling: [
      ...new Set([...policy.mcp_scope_ceiling, 'stats:read', 'config:write', 'sites:create', 'sites:manage']),
    ],
  })
  const token = await createPat(page, org, ['stats:read', 'config:write', 'sites:create', 'sites:manage'], `claude code ${run}`)

  const domain = `configured-${run}.e2e.test`
  const site = { name: `Configured ${run}`, domain, timezone: 'UTC', currency: 'EUR', client_ref: `site-${run}` }
  const ask = await tool(request, token, 'create_site', site)
  expect(ask.status).toBe('confirmation_required')
  const created = await tool(request, token, 'create_site', { ...site, confirm_token: ask.confirm_token })
  expect(created.status).toBe('done')
  const id = created.result.id
  expect((await tool(request, token, 'create_site', site)).replayed).toBe(true)

  const setup = await tool(request, token, 'get_tracking_setup', { site_id: id, platform: 'html' })
  expect(setup.snippet).toContain(String(id))

  const plan = {
    plan: [
      { tool: 'save_goal', arguments: { site_id: id, name: 'Signup', match_type: 'event_name', match_value: 'signup' } },
      { tool: 'save_goal', arguments: { site_id: id, name: 'Pricing', match_type: 'path_equals', match_value: '/pricing' } },
      { tool: 'set_site_search', arguments: { site_id: id, params: ['q'] } },
    ],
    client_ref: `plan-${run}`,
  }
  const dry = await tool(request, token, 'apply_config_plan', { ...plan, dry_run: true })
  expect(dry.status).toBe('dry_run')
  expect(dry.tier).toBe('T1')
  expect(dry.changes).toHaveLength(3)
  const confirm = await tool(request, token, 'apply_config_plan', plan)
  expect(confirm.status).toBe('confirmation_required')
  const done = await tool(request, token, 'apply_config_plan', { ...plan, confirm_token: confirm.confirm_token })
  expect(done.status).toBe('done')
  expect(done.items.map((i: { status: string }) => i.status)).toEqual(['done', 'done', 'done'])

  const goals = await call(page, 'GET', `/api/v1/sites/${id}/goals`)
  expect(goals.goals.map((g: { name: string }) => g.name).sort()).toEqual(['Pricing', 'Signup'])
  expect((await call(page, 'GET', `/api/v1/sites/${id}/site-search`)).params).toEqual(['q'])
})
