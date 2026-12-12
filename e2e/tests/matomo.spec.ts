import { readFileSync } from 'node:fs'
import { expect, test } from '@playwright/test'
import { apiLogin, createPat, createSite, orgId, query, run, ua } from '../lib/helpers'
import { baseURL } from '../lib/stack'

// Scenario 5: Matomo compatibility. matomo.js is GPL and not available offline, so the requests it sent
// (captured from the real matomo.js, internal/collector/testdata/matomo-js.tsv) are replayed against /matomo.php,
// with idsite pointing at a fresh site. Then the data must be in the reports like any tracker data.
const fixture = new URL('../../internal/collector/testdata/matomo-js.tsv', import.meta.url)

test('requests captured from matomo.js are counted and visible in the reports', async ({ page, request }) => {
  await apiLogin(page)
  // The captured pages ran on localhost:8103: a loopback site domain accepts them.
  const site = await createSite(page, `Matomo compat ${run}`, 'localhost')
  const token = await createPat(page, await orgId(page))

  const lines = readFileSync(fixture, 'utf8')
    .split('\n')
    .filter((l) => l.trim() && !l.startsWith('#'))
  expect(lines.length).toBeGreaterThan(5)
  for (const line of lines) {
    const [, , method, target, body] = line.split('\t')
    const withSite = (s = '') => s.replaceAll('idsite=1&', `idsite=${site}&`)
    const res = await request.fetch(`${baseURL}${withSite(target)}`, {
      method,
      data: body ? withSite(body) : undefined,
      headers: {
        'User-Agent': ua,
        Origin: 'http://localhost:8103',
        ...(body ? { 'Content-Type': 'application/x-www-form-urlencoded; charset=UTF-8' } : {}),
      },
    })
    expect(res.status(), `${target.slice(0, 80)}: ${await res.text()}`).toBe(body ? 200 : 204)
    // matomo.js reads CORS headers on its XHR.
    expect(res.headers()['access-control-allow-origin']).toBeTruthy()
  }

  await expect(async () => {
    const titles = Object.fromEntries(
      (await query(request, token, { site_ids: [site], metrics: ['pageviews'], dimensions: ['title'] })).map((r) => [
        r.title,
        r.pageviews,
      ]),
    )
    expect(titles).toMatchObject({ 'Matomo compat home': 2, 'Matomo compat page 2': 1 })
    const names = Object.fromEntries(
      (
        await query(request, token, {
          site_ids: [site],
          metrics: ['events', 'outlinks', 'downloads'],
          dimensions: ['event_name'],
        })
      ).map((r) => [r.event_name, r]),
    )
    for (const n of ['Video/Play', 'goal:7', 'Queue/One', 'Queue/Two']) expect(names[n]?.events, n).toBe(1)
    expect(names['https://example.org/partner?ref=adnek']?.outlinks).toBe(1)
    expect(names['http://localhost:8103/files/report.pdf']?.downloads).toBe(1)
  }).toPass({ timeout: 30_000, intervals: [1000] })

  // Custom dimension → property, visible like any other property.
  const props = await query(request, token, {
    site_ids: [site],
    metrics: ['pageviews'],
    dimensions: ['props.dimension1'],
  })
  expect(props[0]).toMatchObject({ 'props.dimension1': 'pro' })

  await page.goto(`/sites/${site}/events?range=today`)
  await expect(page.getByRole('rowheader', { name: 'Video/Play', exact: true })).toBeVisible()
  await page.goto(`/sites/${site}/pages?range=today&tab=title`)
  await expect(page.getByRole('rowheader', { name: 'Matomo compat home', exact: true })).toBeVisible()
})
