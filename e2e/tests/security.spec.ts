import AxeBuilder from '@axe-core/playwright'
import { expect, type Page, test } from '@playwright/test'
import { apiLogin, createSite, run, track, watchPage } from '../lib/helpers'
import { baseURL, external, metricsPort } from '../lib/stack'

// Scenario 7: security smoke (headers, cookie, CSRF, CORS, metrics port, CSP violations while browsing) and an
// accessibility smoke with axe (no serious or critical findings on the main pages).

test('security headers on the UI, the API and the tracker', async ({ request }) => {
  for (const path of ['/', '/login', '/sites', '/api/v1/auth/setup']) {
    const h = (await request.get(path)).headers()
    const csp = h['content-security-policy'] ?? ''
    for (const d of ["default-src 'self'", "script-src 'self'", "object-src 'none'", "base-uri 'none'", "frame-ancestors 'none'"])
      expect(csp, `${path} CSP`).toContain(d)
    expect(h['x-content-type-options'], path).toBe('nosniff')
    expect(h['referrer-policy'], path).toBe('same-origin')
    expect(h['permissions-policy'], path).toContain('camera=()')
    if (baseURL.startsWith('http:')) expect(h['strict-transport-security'], path).toBeUndefined()
  }
})

test('session cookie is __Host-, HttpOnly, Secure, SameSite=Lax', async ({ context }) => {
  await apiLogin(context)
  const c = (await context.cookies(baseURL)).find((x) => x.name === '__Host-adnek_session')
  expect(c).toMatchObject({ httpOnly: true, secure: true, sameSite: 'Lax', path: '/' })
  expect(c?.domain).not.toMatch(/^\./)
})

test('cross-origin writes with the session cookie are rejected (CSRF)', async ({ context }) => {
  await apiLogin(context)
  const res = await context.request.post('/api/v1/sites', {
    headers: { Origin: 'https://evil.example', 'Sec-Fetch-Site': 'cross-site' },
    data: { name: 'csrf', domain: `csrf-${run}.e2e.test`, timezone: 'UTC', currency: 'EUR' },
  })
  expect(res.status()).toBe(403)
  // /api/v1 is same-origin: no CORS grant for other origins.
  const read = await context.request.get('/api/v1/me', { headers: { Origin: 'https://evil.example' } })
  expect(read.headers()['access-control-allow-origin']).toBeUndefined()
})

test('tracker endpoints allow any origin (CORS), without credentials', async ({ request }) => {
  const pre = await request.fetch('/api/event', {
    method: 'OPTIONS',
    headers: {
      Origin: 'https://customer.example',
      'Access-Control-Request-Method': 'POST',
      'Access-Control-Request-Headers': 'content-type',
    },
  })
  expect(pre.status()).toBeLessThan(300)
  expect(pre.headers()['access-control-allow-origin']).toBe('*')
  expect(pre.headers()['access-control-allow-methods']).toMatch(/POST/)
  expect(pre.headers()['access-control-allow-credentials']).toBeUndefined()
  const js = await request.get('/adnek.js', { headers: { Origin: 'https://customer.example' } })
  expect(js.status()).toBe(200)
  expect(js.headers()['content-type']).toMatch(/javascript/)
  expect(js.headers()['access-control-allow-origin']).toBe('*')
  expect(js.headers()['cross-origin-resource-policy']).toBeUndefined()
  const post = await request.post('/api/event', {
    headers: { Origin: 'https://customer.example', 'Content-Type': 'text/plain' },
    data: JSON.stringify({ site: 999999, type: 'pageview', url: 'https://customer.example/' }),
  })
  expect(post.headers()['access-control-allow-origin']).toBe('*')
})

test('/metrics is not on the public port', async ({ request }) => {
  const pub = await request.get('/metrics')
  expect(await pub.text()).not.toContain('adnek_')
  expect(pub.headers()['content-type'] ?? '').not.toMatch(/openmetrics|text\/plain; version=0\.0\.4/)
  test.skip(external, 'the metrics port is published by the e2e compose override only')
  const priv = await request.get(`http://localhost:${metricsPort}/metrics`)
  expect(priv.status()).toBe(200)
  expect(await priv.text()).toContain('adnek_')
})

// ── Browsing the main pages: no CSP violations, no page errors, axe clean ──────────────────────

let site = 0
async function signedIn(page: Page) {
  await apiLogin(page)
  if (!site) {
    site = await createSite(page, `Smoke ${run}`, `smoke-${run}.e2e.test`)
    await track(page.request, [
      { site, type: 'pageview', url: `https://smoke-${run}.e2e.test/`, ref: 'https://www.google.com/' },
      { site, type: 'pageview', url: `https://smoke-${run}.e2e.test/pricing` },
      { site, type: 'event', name: 'signup', url: `https://smoke-${run}.e2e.test/pricing` },
    ])
  }
}

const pages = () => [
  `/sites/${site}?range=today`,
  `/sites/${site}/pages?range=today`,
  `/sites/${site}/sources?range=today`,
  `/sites/${site}/realtime`,
  `/sites/${site}/goals?range=today`,
  '/sites',
  '/settings/privacy',
  '/settings/members',
  '/settings/security',
  '/settings/tokens',
]

test('no CSP violations or page errors across the main pages', async ({ page }) => {
  await signedIn(page)
  const watch = watchPage(page)
  for (const p of pages()) {
    await page.goto(p)
    await expect(page.locator('main h1').first()).toBeVisible()
    await page.waitForTimeout(1000) // charts, tooltips and polling render (pages poll, so no networkidle)
  }
  // Overlays: command palette and a dialog (Radix injects styles for scroll locking).
  await page.keyboard.press('Control+k')
  await expect(page.getByRole('dialog')).toBeVisible()
  await page.keyboard.press('Escape')
  await page.goto('/settings/security')
  await page.getByRole('region', { name: 'Password', exact: true }).getByRole('button', { name: /^Change/ }).click()
  await expect(page.getByRole('dialog', { name: 'Change password' })).toBeVisible()
  await page.request.post('/api/v1/auth/logout')
  await page.goto('/login')
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  expect(watch.violations).toEqual([])
  expect(watch.errors).toEqual([])
})

test('accessibility smoke: no serious or critical axe findings', async ({ page }) => {
  await signedIn(page)
  const findings: string[] = []
  const scan = async (label: string) => {
    // label-content-name-mismatch (WCAG 2.5.3) is experimental in axe, so it is enabled explicitly.
    const r = await new AxeBuilder({ page })
      .withTags(['wcag2a', 'wcag2aa', 'wcag21a', 'wcag21aa'])
      .options({ rules: { 'label-content-name-mismatch': { enabled: true } } })
      .analyze()
    for (const v of r.violations.filter((x) => x.impact === 'serious' || x.impact === 'critical'))
      findings.push(`${label}: [${v.impact}] ${v.id} (${v.nodes.length}×) ${v.nodes[0]?.target.join(' ')}`)
  }
  for (const p of pages()) {
    await page.goto(p)
    await expect(page.locator('main h1').first()).toBeVisible()
    await page.waitForTimeout(500) // charts and tables settle
    await scan(p)
  }
  await page.request.post('/api/v1/auth/logout')
  await page.goto('/login')
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible()
  await scan('/login')
  expect(findings).toEqual([])
})
