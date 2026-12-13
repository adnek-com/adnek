// End-to-end check of the demo website against a real adnek instance.
//   ADNEK_URL=https://analytics.example.com ADNEK_SITE=1 ADNEK_TOKEN=adks_... npx playwright test
// Every run lands with its own utm_campaign, and all queries filter on it, so runs never see each other.
import { expect, test } from '@playwright/test'

const { ADNEK_URL, ADNEK_SITE, ADNEK_TOKEN } = process.env
if (!ADNEK_URL || !ADNEK_SITE || !ADNEK_TOKEN) throw new Error('set ADNEK_URL, ADNEK_SITE and ADNEK_TOKEN')

const run = `e2e-${Date.now()}`
const day = (d) => new Date(Date.now() + d * 864e5).toISOString().slice(0, 10)

// POST /api/v1/query for this run's visits; returns rows as objects keyed by column id.
async function query(request, body, campaign = run) {
  const res = await request.post(`${ADNEK_URL}/api/v1/query`, {
    headers: { Authorization: `Bearer ${ADNEK_TOKEN}` },
    data: {
      site_ids: [Number(ADNEK_SITE)],
      from: day(-1),
      to: day(1),
      ...body,
      filters: [{ dimension: 'utm_campaign', op: 'eq', values: [campaign] }, ...(body.filters || [])],
    },
  })
  expect(res.status(), await res.text()).toBe(200)
  const { columns, rows } = await res.json()
  return rows.map((r) => Object.fromEntries(columns.map((c, i) => [c.id, r[i]])))
}

test('demo website is tracked end to end', async ({ page, request }) => {
  await page.route('https://example.com/**', (r) => r.fulfill({ body: 'partner site', contentType: 'text/html' }))

  // 1. Land from a newsletter: channel "email", entry page "/". Decline consent: stay cookieless.
  await page.goto(`/?utm_source=newsletter&utm_medium=email&utm_campaign=${run}`)
  await page.getByRole('button', { name: 'Decline' }).click()
  await page.getByRole('button', { name: /Sign up/ }).click() // custom event signup_click {value 49, plan pro}
  await expect(page.locator('#signup-done')).toBeVisible()

  // 2. Multi-page navigation, a download and an outlink.
  await page.getByRole('link', { name: 'About', exact: true }).click()
  await page.waitForURL('**/about.html')
  const download = page.waitForEvent('download')
  await page.click('#download')
  await download
  await page.click('#outlink')
  await page.waitForURL('https://example.com/partner')

  // 3. SPA: three routes via pushState, one via the back button (popstate).
  await page.goto('/app/')
  await page.click('a[href="/app/reports"]')
  await page.click('a[href="/app/settings"]')
  await page.goBack()
  await expect(page).toHaveURL(/\/app\/reports$/)

  // 4. Opt-out widget: the tracking host's opt-out cookie makes the collector drop what the browser still sends
  // (checked below: no pageview of the opted-out phase); the page stores nothing itself.
  await page.goto('/privacy.html')
  await page.uncheck('#adnek-optout-box')
  await page.waitForTimeout(500)
  await page.goto('/about.html?after_optout=1')
  await page.waitForTimeout(500)
  await page.goto('/privacy.html')
  await expect(page.locator('#adnek-optout-box')).not.toBeChecked() // state read from GET /api/optout
  await page.check('#adnek-optout-box') // opt back in
  await page.waitForTimeout(500)

  // 5. Consent: accepting stores a random visitor id; the next visit is counted under it.
  await page.click('#consent-reset')
  await page.click('#consent-accept')
  expect(await page.evaluate(() => localStorage.getItem('adnek_vid'))).toMatch(/^[0-9a-f]{16}$/)
  await page.goto(`/?utm_source=newsletter&utm_medium=email&utm_campaign=${run}-consent`)
  await page.waitForTimeout(500)

  // Ingest is asynchronous (batch flush ~1 s): poll until everything is visible.
  await expect(async () => {
    const pages = Object.fromEntries(
      (await query(request, { metrics: ['pageviews'], dimensions: ['page'] })).map((r) => [r.page, r.pageviews]),
    )
    for (const p of ['/', '/about.html', '/privacy.html', '/app/', '/app/reports', '/app/settings']) {
      expect(pages[p], `pageviews of ${p}`).toBeGreaterThanOrEqual(1)
    }
    expect(pages['/app/reports'], 'pushState + popstate').toBeGreaterThanOrEqual(2)

    const names = Object.fromEntries(
      (await query(request, { metrics: ['events', 'outlinks', 'downloads'], dimensions: ['event_name'] })).map(
        (r) => [r.event_name, r],
      ),
    )
    expect(names.signup_click?.events, 'custom event').toBe(1)
    expect(names['https://example.com/partner']?.outlinks, 'outlink').toBe(1)
    const pdf = Object.keys(names).find((n) => n.endsWith('/files/brochure.pdf'))
    expect(names[pdf]?.downloads, 'download').toBe(1)

    const props = await query(request, {
      metrics: ['events'],
      dimensions: ['props.plan'],
      filters: [{ dimension: 'event_name', op: 'eq', values: ['signup_click'] }],
    })
    expect(props).toEqual([{ 'props.plan': 'pro', events: 1 }])

    const visits = await query(request, { metrics: ['visits'], dimensions: ['channel', 'entry_page'] })
    expect(visits).toEqual([{ channel: 'email', entry_page: '/', visits: 1 }])

    const optedOut = await query(request, {
      metrics: ['pageviews'],
      filters: [{ dimension: 'url', op: 'contains', values: ['after_optout'] }],
    })
    expect(optedOut.reduce((n, r) => n + r.pageviews, 0), 'opted-out pageview').toBe(0)

    const consent = await query(request, { metrics: ['visits'] }, `${run}-consent`)
    expect(consent[0]?.visits, 'visit after consent').toBe(1)
  }).toPass({ timeout: 60_000, intervals: [1000, 2000, 5000] })
})
