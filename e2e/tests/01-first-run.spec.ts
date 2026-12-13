import { expect, test } from '@playwright/test'
import { track, watchPage } from '../lib/helpers'
import { admin, baseURL, external } from '../lib/stack'

// Scenario 1: setup link from the container log → wizard (admin, org, first site) → snippet, waiting for the
// first event → live once an event arrives. Every other file depends on the administrator created here.
test('first run: setup wizard creates admin, org and site, then waits for the first event', async ({
  page,
  request,
}) => {
  const token = process.env.E2E_SETUP_TOKEN
  const status = await (await request.get('/api/v1/auth/setup')).json()
  if (!status.setup_required) {
    test.skip(
      external || process.env.E2E_REUSE === '1',
      'stack is already set up: E2E_ADMIN_EMAIL/E2E_ADMIN_PASSWORD are used as is',
    )
    throw new Error('fresh compose stack, but setup is not required')
  }
  expect(token, 'setup token from the server log').toBeTruthy()

  const watch = watchPage(page)
  // Without the token /setup is a dead end; with it the wizard starts at "Your account".
  await page.goto(`/setup?token=${token}`)
  await expect(page.getByRole('heading', { name: 'Your account' })).toBeVisible()
  await page.getByLabel('Name').fill(admin.name)
  await page.getByLabel('Email').fill(admin.email)
  await page.getByLabel('Password', { exact: true }).fill('too short')
  await page.getByLabel('Repeat password').fill('too short')
  await page.getByRole('button', { name: 'Continue' }).click()
  await expect(page.getByText('Use at least 15 characters')).toBeVisible()
  await page.getByLabel('Password', { exact: true }).fill(admin.password)
  await page.getByLabel('Repeat password').fill(admin.password)
  await page.getByRole('button', { name: 'Continue' }).click()

  await expect(page.getByRole('heading', { name: 'Organization' })).toBeVisible()
  await page.getByLabel('Organization name').fill(admin.org)
  await page.getByRole('button', { name: 'Continue' }).click()

  await expect(page.getByRole('heading', { name: 'First website' })).toBeVisible()
  await page.getByRole('textbox', { name: 'Domain' }).fill('https://www.first-site.e2e.test/landing')
  await page.getByRole('textbox', { name: 'Domain' }).blur()
  await expect(page.getByLabel('Name', { exact: true })).toHaveValue('first-site.e2e.test')
  await page.getByRole('button', { name: 'Finish setup' }).click()

  // Snippet + waiting state.
  await expect(page.getByRole('heading', { name: 'Install the snippet' })).toBeVisible()
  await expect(page.locator('pre code').first()).toContainText('</script>') // filled once the site loads
  const snippet = await page.locator('pre code').first().textContent()
  const m = snippet?.match(/<script defer src="([^"]+)\/adnek\.js" data-site="(\d+)"[^>]*><\/script>/)
  expect(m, `snippet: ${snippet}`).toBeTruthy()
  expect(m?.[1]).toBe(new URL(baseURL).origin)
  const siteId = Number(m?.[2])
  await expect(page.getByText('Waiting for the first event…')).toBeVisible()

  // The wizard signed the new owner in.
  const meRes = await page.request.get('/api/v1/me')
  expect(meRes.status()).toBe(200)
  const me = await meRes.json()
  expect(me.user.email).toBe(admin.email)
  expect(me.orgs).toEqual([expect.objectContaining({ name: admin.org, role: 'owner' })])

  // A first event flips the page to "live". The page polls every 5 s, but last_event_at comes from a per-org
  // activity cache with a 1-minute TTL (internal/api activityTTL), so this can take up to ~65 s (defect, see README).
  await track(request, { site: siteId, type: 'pageview', url: 'https://www.first-site.e2e.test/' })
  await expect(page.getByText('First event received. Tracking works.')).toBeVisible({ timeout: 80_000 })
  await page.getByRole('button', { name: 'Open Overview' }).click()
  await expect(page).toHaveURL(new RegExp(`/sites/${siteId}`))

  // The setup token is single use.
  expect((await (await request.get('/api/v1/auth/setup')).json()).setup_required).toBe(false)
  expect(watch.violations).toEqual([])
  expect(watch.errors).toEqual([])
})
