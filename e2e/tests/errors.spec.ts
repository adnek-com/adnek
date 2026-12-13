import { type ChildProcess, spawn } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { type APIRequestContext, type BrowserContext, expect, type Page, test } from '@playwright/test'
import { apiLogin, call, createPat, createSite, day, orgId, query, run, track, ua, watchPage } from '../lib/helpers'
import { baseURL, external, port } from '../lib/stack'

// Error tracking (docs/tracking/errors.md, server-side.md): feature switch → snippet with data-errors → the demo
// website throws in a real browser → Behavior › Errors (Browser, deduplicated per page load, query string stripped
// from the stack) → a backend error with an ingest token joins the browser's visit by ip + ua → a visitless error
// leaves traffic alone → resolve and reopen → bad tokens are 401 → publishable keys with "Accept events without a
// key" off, revoked key 400.
test.describe.configure({ mode: 'serial' })

const sitePort = Number(process.env.E2E_SITE_PORT || port + 1)
const demo = `http://localhost:${sitePort}`
const siteName = `Errors shop ${run}`
// The browser's client address as the collector sees it: compose.e2e.yml trusts the Docker network, so the
// X-Forwarded-For the test adds to the browser's tracking requests is what the collector uses (a reverse proxy in
// production). A backend forwards the same address and user agent to link its error to the visit.
const browserIp = '203.0.113.7'
const backendError = `PaymentError${run}`
const visitlessError = `NightlyJobError${run}`
let context: BrowserContext
let page: Page
let api: APIRequestContext
let siteId = 0
let token = '' // owner PAT, stats:read
let ingestToken = ''
let server: ChildProcess | undefined
let typeErrorFp = ''

test.beforeAll(async ({ browser }) => {
  context = await browser.newContext()
  page = await context.newPage()
  api = context.request
  await apiLogin(context)
  const org = await orgId(context)
  token = await createPat(context, org)
  siteId = await createSite(context, siteName, `errors-${run}.e2e.test`)
  // The demo serves on localhost (a privacy write reaches this process's collector at once).
  await call(context, 'PATCH', `/api/v1/sites/${siteId}/privacy`, { allowed_hosts: ['localhost'] })
  await call(context, 'PATCH', `/api/v1/sites/${siteId}`, { visitor_log_enabled: true })
  // Service account with an ingest token (the owner may: service accounts need the admin role for ingest:write).
  const sa = await call(context, 'POST', `/api/v1/orgs/${org}/service-accounts`, {
    name: `Backend ${run}`,
    role: 'admin',
    kind: 'integration',
  })
  ingestToken = (
    await call(context, 'POST', `/api/v1/orgs/${org}/service-accounts/${sa.id}/tokens`, {
      name: 'errors',
      scopes: ['ingest:write'],
      site_ids: [siteId],
      expires_in_days: 30,
    })
  ).token
  expect(ingestToken).toMatch(/^adks_/)
})
test.afterAll(async () => {
  server?.kill()
  await context.close()
})

type Group = { fingerprint: string; type: string; message: string; source: string; events: number; state: string }
const groups = async (params = ''): Promise<Group[]> =>
  call(context, 'GET', `/api/v1/sites/${siteId}/error-groups?from=${day(-1)}&to=${day(1)}${params}`)
const errorTable = () => page.getByRole('table', { name: 'Error groups by events' })
const rows = (body: Record<string, unknown>) => query(api, token, { site_ids: [siteId], ...body })
/** Settings panes act on the last visited site (localStorage): visit it first. */
async function openSite() {
  await page.goto(`/sites/${siteId}`)
  await expect.poll(() => page.evaluate(() => localStorage.getItem('adnek_last_site'))).toBe(String(siteId))
}
/** The visits of the site (visits:read, visitor log on) with the exception types of each visit. */
async function visitsLog(): Promise<{ pageviews: number; exceptions: string[] }[]> {
  const { visits } = await call(context, 'GET', `/api/v1/sites/${siteId}/visits?from=${day(-1)}&to=${day(1)}`)
  return Promise.all(
    visits.map(async (v: { id: string }) => {
      const d = await call(context, 'GET', `/api/v1/sites/${siteId}/visits/${v.id}`)
      const actions: { type: string; name: string }[] = d.action_list
      return { pageviews: d.pageviews, exceptions: actions.filter((a) => a.type === 'exception').map((a) => a.name) }
    }),
  )
}
const ingest = (data: unknown, auth = ingestToken) =>
  api.post(`${baseURL}/api/v1/ingest/events`, { data, headers: { Authorization: `Bearer ${auth}` } })
const exception = (name: string, extra: Record<string, unknown>) => ({
  site: siteId,
  type: 'exception',
  name,
  props: { message: 'card declined', fatal: '1', status: '500' },
  stack: `${name}: card declined\n    at charge (/app/payments/charge.js:42:7)\n    at route (/app/orders.js:17:3)`,
  url: 'https://api.e2e.test/orders/42?coupon=SECRET',
  route: '/orders/:id',
  release: 'api-7',
  env: 'production',
  ...extra,
})

test('Settings › Features: turn on Errors, the snippet gets data-errors', async () => {
  const watch = watchPage(page)
  await openSite()
  await page.goto('/settings/features')
  const sw = page.locator('#module-errors')
  await expect(sw).not.toBeChecked()
  await sw.click()
  await expect(page.getByText('Errors on', { exact: true }).first()).toBeVisible()
  await expect(sw).toBeChecked()
  expect((await call(context, 'GET', `/api/v1/sites/${siteId}`)).features).toContain('errors')

  await page.goto('/settings/tracking')
  await expect(page.locator('pre code').first()).toContainText(`data-site="${siteId}"`)
  await expect(page.locator('pre code').first()).toContainText('data-errors="true"')
  expect(watch.violations).toEqual([])
})

test('the demo website throws in a real browser: groups in Behavior › Errors, once per page load', async () => {
  const root = fileURLToPath(new URL('../../examples/website/', import.meta.url))
  server = spawn(process.execPath, ['serve.mjs'], {
    cwd: root,
    env: { ...process.env, PORT: String(sitePort), ADNEK_URL: baseURL, ADNEK_SITE: String(siteId) },
    stdio: 'ignore',
  })
  await expect(async () => expect((await api.get(`${demo}/`)).ok()).toBeTruthy()).toPass()

  const site = await context.newPage()
  // The address a reverse proxy would pass on (see browserIp).
  await site.route(`${baseURL}/api/event**`, (r) =>
    r.continue({ headers: { ...r.request().headers(), 'x-forwarded-for': browserIp } }),
  )
  // Exceptions the tracker sent (they share the event queue, so one request may carry several events).
  let sent = 0
  let payloads = ''
  site.on('request', (r) => {
    if (!r.url().startsWith(`${baseURL}/api/event`)) return
    payloads += r.postData() ?? ''
    sent += (r.postData() ?? '').split('"exception"').length - 1
  })
  await site.goto(demo)
  await site.getByRole('button', { name: 'Decline' }).click()
  // The same uncaught TypeError twice in one page load is sent once …
  await site.getByRole('button', { name: 'Apply coupon (broken)' }).click()
  await site.getByRole('button', { name: 'Apply coupon (broken)' }).click()
  // … plus one unhandled promise rejection.
  await site.evaluate(() => {
    void Promise.reject(new RangeError('coupon quota exhausted'))
  })
  await expect.poll(() => sent).toBe(2)
  // A new page load counts the same error again.
  await site.reload()
  await site.getByRole('button', { name: 'Apply coupon (broken)' }).click()
  await expect.poll(() => sent).toBe(3)
  await site.close()
  expect(payloads, 'the browser sends the script URL with its query string').toContain('site.js?v=demo-1')

  // Ingest is asynchronous: poll the API, then read the UI.
  await expect(async () => {
    const g = await groups()
    const typeError = g.find((x) => x.type === 'TypeError')
    const range = g.find((x) => x.type === 'RangeError')
    expect(typeError, JSON.stringify(g)).toMatchObject({ source: 'browser', events: 2, state: 'open' })
    expect(range).toMatchObject({ source: 'browser', events: 1, message: 'coupon quota exhausted' })
    typeErrorFp = typeError?.fingerprint ?? ''
  }).toPass({ timeout: 30_000, intervals: [500, 1000] })
  // Reports show once the site has its first event (activity is cached for a few seconds).
  await expect
    .poll(async () => (await call(context, 'GET', `/api/v1/sites/${siteId}`)).first_event_at, { timeout: 15_000 })
    .toBeTruthy()

  const watch = watchPage(page)
  await page.goto(`/sites/${siteId}/errors?range=today`)
  const table = errorTable()
  const row = table.getByRole('row', { name: /TypeError/ })
  await expect(row).toContainText("Cannot read properties of undefined (reading 'apply')")
  await expect(row).toContainText('Browser')
  await expect(row).toContainText('2')
  await expect(row).toContainText('demo-1')
  await expect(table.getByRole('row', { name: /RangeError/ })).toContainText('coupon quota exhausted')

  // Group detail: the stack sample names the script without its query string.
  await row.click()
  await expect(page).toHaveURL(new RegExp(`/sites/${siteId}/errors/${typeErrorFp}`))
  await expect(page.getByText('Latest sample, release demo-1')).toBeVisible()
  const stack = page.locator('pre code').last()
  await expect(stack).toContainText(`${demo}/site.js`)
  await expect(stack).not.toContainText('v=demo-1')
  const detail = await call(context, 'GET', `/api/v1/sites/${siteId}/exceptions/${typeErrorFp}`)
  expect(detail).toMatchObject({ source: 'browser', release: 'demo-1', env: 'demo' })
  expect(detail.stack).toContain(`${demo}/site.js`)
  expect(detail.stack).not.toContain('v=demo-1')
  expect(watch.violations).toEqual([])
})

test('a backend error with an ingest token joins the browser visit (ip + ua), source Server', async () => {
  test.skip(external, 'needs the trusted proxy of compose.e2e.yml to know the browser address')
  const res = await ingest(exception(backendError, { ip: browserIp, ua }))
  expect(res.status(), await res.text()).toBe(202)

  let fp = ''
  await expect(async () => {
    const g = (await groups()).find((x) => x.type === backendError)
    expect(g).toMatchObject({ source: 'server', events: 1 })
    fp = g?.fingerprint ?? ''
  }).toPass({ timeout: 30_000, intervals: [500, 1000] })
  const detail = await call(context, 'GET', `/api/v1/sites/${siteId}/exceptions/${fp}`)
  expect(detail).toMatchObject({ source: 'server', route: '/orders/:id', release: 'api-7', env: 'production' })
  expect(detail.stack).toContain('/app/payments/charge.js')

  // The visits log: the browser's visit holds its pageviews, its own exceptions and the backend's.
  const visit = (await visitsLog()).find((v) => v.exceptions.includes('TypeError'))
  expect(visit, 'the browser visit').toBeTruthy()
  expect(visit?.exceptions).toEqual(expect.arrayContaining(['TypeError', 'RangeError', backendError]))
  expect(visit?.pageviews).toBe(2)

  await page.goto(`/sites/${siteId}/errors?range=today&source=server`)
  const row = errorTable().getByRole('row', { name: new RegExp(backendError) })
  await expect(row).toContainText('Server')
  await expect(row).toContainText('api-7')
})

test('a visitless backend error changes no traffic figure and still shows as an error', async () => {
  const metrics = ['visits', 'visitors', 'pageviews', 'bounce_rate', 'avg_visit_duration', 'views_per_visit']
  const traffic = async () => (await rows({ metrics }))[0]
  const before = await traffic()
  expect(before?.visits).toBeGreaterThan(0)
  const res = await ingest(
    exception(visitlessError, {
      url: 'https://worker.e2e.test/jobs/nightly-invoices',
      route: undefined,
      // The browser's user agent from another address: no visitor matches, so it must not join that visit.
      ip: '198.51.100.23',
      ua,
    }),
  )
  expect(res.status(), await res.text()).toBe(202)
  await expect(async () => {
    expect((await groups()).find((x) => x.type === visitlessError)).toMatchObject({ source: 'server', events: 1 })
  }).toPass({ timeout: 30_000, intervals: [500, 1000] })
  expect(await traffic()).toEqual(before)
  for (const v of await visitsLog()) expect(v.exceptions).not.toContain(visitlessError)

  await page.goto(`/sites/${siteId}/errors?range=today`)
  await expect(errorTable().getByRole('row', { name: new RegExp(visitlessError) })).toBeVisible()
})

test('resolve the group in the UI, then reopen it', async () => {
  await page.goto(`/sites/${siteId}/errors/${typeErrorFp}?range=today`)
  await page.getByRole('button', { name: 'Resolve…' }).click()
  const dialog = page.getByRole('dialog', { name: 'Resolve “TypeError”?' })
  await dialog.getByLabel('In release').fill('demo-2')
  await dialog.getByRole('button', { name: 'Resolve', exact: true }).click()
  await expect(dialog).toBeHidden()
  await expect(page.getByText('Resolved in demo-2').first()).toBeVisible()
  expect((await groups('&state=resolved')).map((g) => g.fingerprint)).toEqual([typeErrorFp])

  // The default list (all but ignored) keeps it, marked Resolved; the Open filter leaves it out.
  await page.goto(`/sites/${siteId}/errors?range=today`)
  const table = errorTable()
  await expect(table.getByRole('row', { name: /TypeError/ })).toContainText('Resolved')
  await page.goto(`/sites/${siteId}/errors?range=today&state=open`)
  await expect(table.getByRole('row', { name: /RangeError/ })).toBeVisible()
  await expect(table.getByRole('row', { name: /TypeError/ })).toHaveCount(0)

  await page.goto(`/sites/${siteId}/errors/${typeErrorFp}?range=today`)
  await page.getByRole('button', { name: 'Reopen' }).click()
  await expect(page.getByText('Error group reopened').first()).toBeVisible()
  await expect(page.getByRole('button', { name: 'Resolve…' })).toBeVisible()
  expect((await groups()).find((g) => g.fingerprint === typeErrorFp)?.state).toBe('open')
})

test('ingest with an unknown, malformed or non-ingest token is 401', async () => {
  const event = exception('NeverStored', {})
  for (const bad of [`adks_${'0'.repeat(49)}`, 'not-a-token', token]) {
    const res = await ingest(event, bad)
    expect(res.status(), `${bad.slice(0, 8)}… → ${await res.text()}`).toBe(401)
  }
})

test('publishable key: without-key events off are dropped, the key works until revoked', async () => {
  const keyName = `Website snippet ${run}`
  await openSite()
  await page.goto('/settings/keys')
  await page.getByRole('button', { name: 'New key' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByLabel('Name').fill(keyName)
  await dialog.getByRole('button', { name: 'Create key' }).click()
  await expect(dialog).toHaveAccessibleName('Key created')
  const key = ((await dialog.locator('code').first().textContent()) ?? '').trim()
  expect(key).toMatch(/^adkw_/)
  await dialog.getByRole('button', { name: 'Done' }).click()
  await dialog.getByRole('button', { name: 'Close', exact: true }).click() // "Close without copying?"
  await expect(dialog).toBeHidden()
  await expect(page.getByText(`adkw_…${key.slice(-4)}`)).toBeVisible()
  await expect(page.getByText(key)).toHaveCount(0)

  await page.goto('/settings/privacy')
  const sw = page.locator('#privacy-without-key')
  await expect(sw).toBeChecked()
  await sw.click()
  await expect(page.getByText('Events without a key are dropped').first()).toBeVisible()
  expect((await call(context, 'GET', `/api/v1/sites/${siteId}/privacy`)).accept_without_key).toBe(false)

  const pageview = (path: string) => ({ site: siteId, type: 'pageview', url: `${demo}${path}` })
  const stored = async (path: string) =>
    (await rows({ metrics: ['pageviews'], dimensions: ['page'] })).some((r) => r.page === path)
  const noKeyDrops = async () => {
    const d = await call(context, 'GET', `/api/v1/sites/${siteId}/drops`)
    return d.reasons.find((r: { reason: string }) => r.reason === 'no_key')?.events ?? 0
  }
  // Without a key: accepted (202) but dropped as no_key once the collector has the setting.
  await expect(async () => {
    await track(api, pageview('/without-key'))
    expect(await noKeyDrops()).toBeGreaterThan(0)
  }).toPass({ timeout: 45_000, intervals: [1000, 2000] })
  // With ?key=: stored.
  const withKey = async (path: string) =>
    api.post(`${baseURL}/api/event?key=${key}`, { data: pageview(path), headers: { 'User-Agent': ua } })
  expect((await withKey('/with-key')).status()).toBe(202)
  await expect.poll(() => stored('/with-key'), { timeout: 30_000 }).toBe(true)
  expect(await stored('/without-key')).toBe(false)

  // Revoke in the UI: within the registry refresh the key is an invalid event (400).
  await page.goto('/settings/keys')
  await page.getByRole('button', { name: new RegExp(`^Actions for ${keyName}`) }).click()
  await page.getByRole('menuitem', { name: 'Revoke…' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Revoke key' }).click()
  await expect(page.getByText(`“${keyName}” revoked`).first()).toBeVisible()
  await expect(async () => expect((await withKey('/revoked')).status()).toBe(400)).toPass({
    timeout: 45_000,
    intervals: [1000, 2000],
  })
})
