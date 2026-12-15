import { type ChildProcess, spawn } from 'node:child_process'
import { fileURLToPath } from 'node:url'
import { type BrowserContext, expect, type Page, test } from '@playwright/test'
import { apiLogin, createPat, orgId, pickOption, query, run, track, watchPage } from '../lib/helpers'
import { baseURL, port } from '../lib/stack'

// Scenario 4: add a site in the UI → snippet → privacy settings → embed it in examples/website → browse (pages,
// SPA, custom event, outlink, download) → Overview KPIs, Pages, Sources channel, entry page, Realtime → goal with
// retroactive conversions → excluded query parameter stripped → delete: to the trash, restore, to the trash again,
// then delete permanently with typed confirmation.
test.describe.configure({ mode: 'serial' })

const sitePort = Number(process.env.E2E_SITE_PORT || port + 1)
const demo = `http://localhost:${sitePort}`
const siteName = `Demo shop ${run}`
const campaign = `e2e-${run}`
let context: BrowserContext
let page: Page
let siteId = 0
let token = ''
let server: ChildProcess | undefined

test.beforeAll(async ({ browser }) => {
  context = await browser.newContext()
  page = await context.newPage()
  await apiLogin(context)
  token = await createPat(context, await orgId(context))
})
test.afterAll(async () => {
  server?.kill()
  await context.close()
})

/** Rows of a query on this run's site. */
const rows = (body: Record<string, unknown>) => query(context.request, token, { site_ids: [siteId], ...body })

test('add a site in the UI and get its snippet', async () => {
  const watch = watchPage(page)
  // With two websites /sites shows All websites and apps; adding starts from the switcher.
  await page.goto('/sites')
  await page.getByRole('button', { name: /Switch website or app$/ }).click()
  await page.getByRole('option', { name: 'Add website…' }).click()
  await page.getByRole('textbox', { name: 'Domain' }).fill(`https://shop-${run}.e2e.test/`)
  await page.getByRole('textbox', { name: 'Domain' }).blur()
  await page.getByLabel('Name', { exact: true }).fill(siteName)
  await page.getByRole('button', { name: 'Add website' }).click()
  await expect(page.getByText(`${siteName} added`, { exact: true })).toBeVisible()
  await expect(page).toHaveURL(/\/sites\/(\d+)/)
  siteId = Number(page.url().match(/\/sites\/(\d+)/)?.[1])

  await expect(page.getByText('Waiting for the first pageview')).toBeVisible()
  // The server adds attributes after data-site (data-domains, consent and cookie settings).
  await expect(page.locator('pre code')).toContainText(
    `<script defer src="${new URL(baseURL).origin}/adnek.js" data-site="${siteId}"`,
  )
  await expect(page.locator('pre code')).toHaveText(/><\/script>$/)
  expect(watch.violations).toEqual([])
})

test('privacy: allow the demo host and exclude a URL parameter', async () => {
  await page.goto('/settings/privacy')
  await expect(page.getByRole('heading', { name: 'Privacy', level: 1 })).toBeVisible()
  // Lists are summary rows; each opens a list-editor dialog that saves on its own.
  const editList = async (group: string, button: RegExp, dialogName: string, entry: string, value: string) => {
    const region = page.getByRole('region', { name: group })
    await region.getByRole('button', { name: button }).click()
    const dialog = page.getByRole('dialog', { name: dialogName })
    await dialog.getByRole('textbox', { name: entry }).fill(value)
    await dialog.getByRole('button', { name: 'Save' }).click()
    await expect(dialog).toBeHidden()
    await expect(region.getByText(value, { exact: true })).toBeVisible()
  }
  // Accepted hosts joined the exclusions in one group (ui-refinement-v3 §2.2).
  await editList('Hosts and exclusions', /^Add allowed hosts/, 'Edit allowed hosts', 'Host 1', 'localhost')
  await editList('Hosts and exclusions', /^Add URL parameters/, 'Edit removed URL parameters', 'Parameter name 1', 'ref_code')
  const saved = await (await context.request.get(`/api/v1/sites/${siteId}/privacy`)).json()
  expect(saved).toMatchObject({ allowed_hosts: ['localhost'], excluded_query_params: ['ref_code'] })

  // The collector picks up privacy changes with its site refresh (ADNEK_SITE_REFRESH_INTERVAL, 30 s): until
  // then pages on localhost are dropped. Probe until one is stored.
  await expect(async () => {
    await track(context.request, { site: siteId, type: 'pageview', url: `${demo}/probe?ref_code=leak` })
    const pages = await rows({ metrics: ['pageviews'], dimensions: ['page'] })
    expect(pages.map((r) => r.page)).toContain('/probe')
  }).toPass({ timeout: 60_000, intervals: [2000] })
})

test('embed in the demo website and browse: pages, SPA, event, outlink, download', async () => {
  const root = fileURLToPath(new URL('../../examples/website/', import.meta.url))
  server = spawn(process.execPath, ['serve.mjs'], {
    cwd: root,
    env: { ...process.env, PORT: String(sitePort), ADNEK_URL: baseURL, ADNEK_SITE: String(siteId) },
    stdio: 'ignore',
  })
  await expect(async () => expect((await context.request.get(`${demo}/`)).ok()).toBeTruthy()).toPass()

  const site = await context.newPage()
  const watch = watchPage(site)
  const beacons: string[] = []
  site.on('requestfinished', (r) => r.url().startsWith(`${baseURL}/api/event`) && beacons.push(r.url()))
  await site.route('https://example.com/**', (r) => r.fulfill({ body: 'partner site', contentType: 'text/html' }))

  // Land from a newsletter (channel email, entry page /) with a parameter the site excludes.
  await site.goto(`${demo}/?utm_source=newsletter&utm_medium=email&utm_campaign=${campaign}&ref_code=secret123`)
  await site.getByRole('button', { name: 'Decline' }).click()
  await site.getByRole('button', { name: /Sign up/ }).click()
  await expect(site.locator('#signup-done')).toBeVisible()
  await site.getByRole('link', { name: 'About', exact: true }).click()
  await site.waitForURL('**/about.html')
  const download = site.waitForEvent('download')
  await site.click('#download')
  await download
  await site.click('#outlink')
  await site.waitForURL('https://example.com/partner')
  await site.goto(`${demo}/app/`)
  await site.click('a[href="/app/reports"]')
  await site.click('a[href="/app/settings"]')
  await site.goBack()
  await expect(site).toHaveURL(/\/app\/reports$/)
  await expect.poll(() => beacons.length).toBeGreaterThanOrEqual(8)
  expect(watch.violations, 'the demo site has a CSP-friendly snippet').toEqual([])
  await site.close()
})

test('the data shows up within seconds: KPIs, pages, channel, entry page, events', async () => {
  const started = Date.now()
  await expect(async () => {
    const pages = Object.fromEntries((await rows({ metrics: ['pageviews'], dimensions: ['page'] })).map((r) => [r.page, r.pageviews]))
    for (const p of ['/', '/about.html', '/app/', '/app/reports', '/app/settings']) expect(pages[p], p).toBeGreaterThanOrEqual(1)
    expect(pages['/app/reports'], 'pushState + popstate').toBeGreaterThanOrEqual(2)
    const names = Object.fromEntries(
      (await rows({ metrics: ['events', 'outlinks', 'downloads'], dimensions: ['event_name'] })).map((r) => [r.event_name, r]),
    )
    expect(names.signup_click?.events, 'custom event').toBe(1)
    expect(names['https://example.com/partner']?.outlinks, 'outlink').toBe(1)
    const pdf = Object.keys(names).find((n) => n.endsWith('/files/brochure.pdf'))
    expect(pdf && names[pdf]?.downloads, 'download').toBe(1)
  }).toPass({ timeout: 30_000, intervals: [500, 1000] })
  const lag = Date.now() - started
  test.info().annotations.push({ type: 'ingest lag', description: `${lag} ms until every event was queryable` })
  expect(lag, 'events queryable within a few seconds').toBeLessThan(10_000)

  const visits = await rows({
    metrics: ['visits'],
    dimensions: ['channel', 'entry_page'],
    filters: [{ dimension: 'utm_campaign', op: 'eq', values: [campaign] }],
  })
  expect(visits).toEqual([{ channel: 'email', entry_page: '/', visits: 1 }])
  const props = await rows({
    metrics: ['events'],
    dimensions: ['props.plan'],
    filters: [{ dimension: 'event_name', op: 'eq', values: ['signup_click'] }],
  })
  expect(props).toEqual([{ 'props.plan': 'pro', events: 1 }])

  // The same numbers in the UI.
  const watch = watchPage(page)
  await page.goto(`/sites/${siteId}?range=today`)
  await expect(page.getByRole('button', { name: /^Visitors [1-9]/ })).toBeVisible()
  await expect(page.getByRole('button', { name: /^Pageviews ([7-9]|\d{2})/ })).toBeVisible()
  await page.goto(`/sites/${siteId}/pages?range=today`)
  await expect(page.getByRole('rowheader', { name: '/about.html', exact: true })).toBeVisible()
  await expect(page.getByRole('rowheader', { name: '/app/reports', exact: true })).toBeVisible()
  await page.getByRole('tab', { name: 'Entry pages' }).click()
  await expect(page.getByRole('rowheader', { name: '/', exact: true })).toBeVisible()
  await page.goto(`/sites/${siteId}/sources?range=today`)
  await expect(page.getByRole('rowheader', { name: /^email$/i })).toBeVisible()
  await page.goto(`/sites/${siteId}/events?range=today`)
  await expect(page.getByRole('rowheader', { name: 'signup_click', exact: true })).toBeVisible()
  expect(watch.violations).toEqual([])
})

test('privacy: the excluded parameter never reaches storage, campaign parameters stay', async () => {
  const urls = await rows({ metrics: ['pageviews'], dimensions: ['url'] })
  expect(urls.length).toBeGreaterThan(0)
  for (const r of urls) expect(r.url).not.toMatch(/ref_code|secret123|leak/)
  expect(urls.some((r) => String(r.url).includes(`utm_campaign=${campaign}`))).toBe(true)
})

test('realtime shows the visitors of the last minutes', async () => {
  await page.goto(`/sites/${siteId}/realtime`)
  const hero = page.getByRole('heading', { name: 'Visitors now' }).locator('xpath=..')
  await expect(hero.locator('p').first()).toHaveText(/^[1-9]\d*$/, { timeout: 15_000 })
  await expect(page.getByRole('list', { name: 'Latest actions, newest first' })).toBeVisible()
})

test('a new goal reports conversions retroactively', async () => {
  await page.goto(`/sites/${siteId}?range=today`)
  await page.goto('/settings/goals')
  await page.getByRole('button', { name: 'New goal' }).click() // only in the head row (ui-refinement-v3 D8)
  const dialog = page.getByRole('dialog', { name: 'New goal' })
  await dialog.getByLabel('Name').fill('Signed up')
  await pickOption(page, dialog.getByRole('group', { name: 'Counts a visit when' }).getByRole('combobox', { name: 'Match type' }), 'Custom event is')
  await dialog.getByLabel('Event name').fill('signup_click')
  await dialog.getByLabel(/^Value per conversion/).fill('49')
  await dialog.getByRole('button', { name: 'Create goal' }).click()
  await expect(dialog).toBeHidden()

  await page.goto(`/sites/${siteId}/goals?range=today`)
  const table = page.getByRole('table', { name: 'Goals: conversions per goal' })
  await expect(table.getByRole('row', { name: /Signed up/ })).toContainText('1')
  const conv = await rows({ metrics: ['conversions'] })
  expect(Number(conv[0]?.conversions)).toBe(1)
})

test('delete: to the trash, restore, then delete permanently with typed confirmation', async () => {
  const org = await orgId(context)
  const trashed = async () =>
    ((await (await context.request.get(`/api/v1/orgs/${org}/trash`)).json()).sites as { id: number }[]).map(
      (s) => s.id,
    )
  const toTrash = async () => {
    await page.goto(`/settings/general?site=${siteId}`) // not the last viewed site: that changed with the trash
    await page.getByRole('button', { name: 'Delete website…' }).click()
    const dialog = page.getByRole('alertdialog', { name: `Delete ${siteName}?` })
    await expect(dialog).toContainText('tracking stops at once')
    await dialog.getByRole('button', { name: 'Move to trash' }).click()
    await expect(page.getByText(`${siteName} moved to the trash`, { exact: true })).toBeVisible()
    expect((await context.request.get(`/api/v1/sites/${siteId}`)).status()).toBe(404)
    expect(await trashed()).toContain(siteId)
  }
  const row = page
    .getByRole('region', { name: 'Trash' })
    .locator('div')
    .filter({ hasText: siteName })
    .filter({ has: page.getByRole('button', { name: 'Restore' }) })
    .last()

  // Delete moves the site to the trash; Restore brings it back with its data.
  await toTrash()
  await page.goto('/settings/org-general')
  await row.getByRole('button', { name: 'Restore' }).click()
  await expect(page.getByText(`${siteName} restored`, { exact: true })).toBeVisible()
  expect((await context.request.get(`/api/v1/sites/${siteId}`)).status()).toBe(200)
  expect(Number((await rows({ metrics: ['conversions'] }))[0]?.conversions)).toBe(1)

  // Delete permanently in the trash: typed name and a fresh sign-in (step-up, at most 10 minutes old).
  await toTrash()
  await apiLogin(context)
  await page.goto('/settings/org-general')
  await row.getByRole('button', { name: 'Delete permanently…' }).click()
  const dialog = page.getByRole('alertdialog', { name: `Delete ${siteName} permanently?` })
  const confirm = dialog.getByRole('button', { name: 'Delete permanently' })
  await expect(confirm).toBeDisabled()
  await dialog.getByLabel(`Type “${siteName}” to confirm`).fill('wrong name')
  await expect(confirm).toBeDisabled()
  await dialog.getByLabel(`Type “${siteName}” to confirm`).fill(siteName)
  await confirm.click()
  await expect(page.getByText(`${siteName} deleted permanently`, { exact: true })).toBeVisible()
  expect(await trashed()).not.toContain(siteId)
  const q = await context.request.post(`${baseURL}/api/v1/query`, {
    headers: { Authorization: `Bearer ${token}` },
    data: { site_ids: [siteId], metrics: ['pageviews'], from: '2026-01-01', to: '2027-01-01' },
  })
  expect(q.status()).toBe(404)
})
