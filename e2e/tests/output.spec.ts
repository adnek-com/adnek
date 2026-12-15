import { expect, test } from '@playwright/test'
import { apiLogin, call, createPat, createSite, day, mcpRpc, mcpTool, orgId, query, run, track } from '../lib/helpers'

// Charts and exports over MCP with a raw client (MCP concept §11 P4): render_chart returns a PNG and an SVG of a query
// and keeps to a restricted token; export_report returns CSV through the get_export handle and XLSX as a task (MCP
// Tasks extension: tasks/get until completed), a second task is cancelled, and other credentials cannot touch either.

type Content = {
  type: string
  mimeType?: string
  data?: string
  text?: string
  resource?: { mimeType: string; blob: string }
}
const file = (content: Content[]) => {
  const r = content.find((c) => c.type === 'resource')?.resource
  expect(r, JSON.stringify(content).slice(0, 300)).toBeTruthy()
  return { mimeType: r?.mimeType, bytes: Buffer.from(r?.blob ?? '', 'base64') }
}

/** A site with three pageviews of two pages; returns its id and the query over them. */
async function pages(
  page: import('@playwright/test').Page,
  request: import('@playwright/test').APIRequestContext,
  name: string,
) {
  const domain = `${name}-${run}.e2e.test`
  const site = await createSite(page, `${name} ${run}`, domain)
  for (const path of ['/', '/', '/pricing'])
    await track(request, { site, type: 'pageview', url: `https://${domain}${path}` })
  return { site, q: { site_ids: [site], from: day(-1), to: day(1), metrics: ['pageviews'], dimensions: ['page'] } }
}

test('render_chart: a PNG and an SVG of the query, held to a restricted token', async ({ page, request }) => {
  await apiLogin(page)
  const org = await orgId(page)
  const { site, q } = await pages(page, request, 'chart')
  const other = await createSite(page, `Chart other ${run}`, `chart-other-${run}.e2e.test`)
  // A token for this one site that may ask for at most 7 days per call.
  const { token } = await call(page, 'POST', '/api/v1/me/tokens', {
    org_id: org,
    name: `chart ${run}`,
    scopes: ['stats:read'],
    expires_in_days: 30,
    site_ids: [site],
    restrictions: { max_range_days: 7 },
  })

  await expect(async () => {
    const { result } = await mcpRpc(request, token, 'tools/call', {
      name: 'render_chart',
      arguments: { ...q, type: 'bar', title: 'Pages' },
    })
    expect(result.isError, JSON.stringify(result.content).slice(0, 300)).toBeFalsy()
    expect(result.structuredContent.rows).toBe(2)
    const [img, svg] = result.content as Content[]
    expect(img?.type).toBe('image')
    expect(img?.mimeType).toBe('image/png')
    expect(Buffer.from(img?.data ?? '', 'base64').subarray(0, 8)).toEqual(
      Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    )
    expect(svg?.type).toBe('text')
    expect(svg?.text).toContain('<svg')
    expect(svg?.text).toContain('/pricing')
  }).toPass({ timeout: 30_000, intervals: [1000] })

  // The token's restrictions hold for charts as for query: a longer period and another site are refused.
  const refused = async (args: Record<string, unknown>) => {
    const r = await mcpRpc(request, token, 'tools/call', {
      name: 'render_chart',
      arguments: { ...q, type: 'line', ...args },
    })
    expect(r.error ?? r.result?.isError, JSON.stringify(r).slice(0, 300)).toBeTruthy()
  }
  await refused({ from: day(-30), to: day(0), interval: 'day', dimensions: [] })
  await refused({ site_ids: [other] })
})

test('export_report: CSV through get_export, XLSX as a task, a second task cancelled', async ({ page, request }) => {
  await apiLogin(page)
  const org = await orgId(page)
  const { q } = await pages(page, request, 'export')
  const token = await createPat(page, org, ['stats:read'], `export ${run}`)
  const stranger = await createPat(page, org, ['stats:read'], `export other ${run}`)
  await expect(async () => {
    const rows = await query(request, token, q)
    expect(rows.reduce((n, r) => n + Number(r.pageviews), 0)).toBe(3)
  }).toPass({ timeout: 30_000, intervals: [1000] })

  // Without the Tasks extension: a report_id, fetched with get_export.
  const started = await mcpTool(request, token, 'export_report', { ...q, format: 'csv' })
  expect(started.report_id).toBeTruthy()
  let csv = ''
  await expect(async () => {
    const { result } = await mcpRpc(request, token, 'tools/call', {
      name: 'get_export',
      arguments: { report_id: started.report_id },
    })
    expect(result.isError, JSON.stringify(result.content).slice(0, 300)).toBeFalsy()
    expect(result.structuredContent.status).toBe('completed')
    const f = file(result.content)
    expect(f.mimeType).toMatch(/^text\/csv/)
    csv = f.bytes.toString('utf8')
  }).toPass({ timeout: 30_000, intervals: [1000] })
  const lines = csv.trim().split(/\r?\n/)
  expect(lines[0]).toMatch(/^Page,/)
  expect(lines.slice(1).sort()).toEqual(['/,2', '/pricing,1'])
  // The handle is the credential's own.
  const foreign = await mcpRpc(request, stranger, 'tools/call', {
    name: 'get_export',
    arguments: { report_id: started.report_id },
  })
  expect(foreign.result?.isError).toBe(true)

  // With the Tasks extension: a task, polled with tasks/get until completed.
  const task = (
    await mcpRpc(
      request,
      token,
      'tools/call',
      { name: 'export_report', arguments: { ...q, format: 'xlsx' } },
      { tasks: true },
    )
  ).result
  expect(task.resultType).toBe('task')
  expect(task.taskId).toBeTruthy()
  await expect(async () => {
    const { result } = await mcpRpc(request, token, 'tasks/get', { taskId: task.taskId }, { tasks: true })
    expect(result.status).toBe('completed')
    expect(result.result.isError).toBeFalsy()
    const f = file(result.result.content)
    expect(f.mimeType).toBe('application/vnd.openxmlformats-officedocument.spreadsheetml.sheet')
    expect(f.bytes.subarray(0, 2).toString()).toBe('PK') // a zip container
  }).toPass({ timeout: 30_000, intervals: [1000] })

  // A second export, cancelled. Cancelling is cooperative: a file that was already finished stays finished.
  const second = (
    await mcpRpc(
      request,
      token,
      'tools/call',
      { name: 'export_report', arguments: { ...q, metrics: ['pageviews', 'visits'], format: 'xlsx' } },
      { tasks: true },
    )
  ).result
  expect(second.resultType).toBe('task')
  expect(
    (await mcpRpc(request, stranger, 'tasks/cancel', { taskId: second.taskId }, { tasks: true })).error,
  ).toBeTruthy()
  const ack = await mcpRpc(request, token, 'tasks/cancel', { taskId: second.taskId }, { tasks: true })
  expect(ack.error).toBeUndefined()
  const after = (await mcpRpc(request, token, 'tasks/get', { taskId: second.taskId }, { tasks: true })).result
  expect(['cancelled', 'completed']).toContain(after.status)
})
