import { type APIRequestContext, type BrowserContext, expect, type Page, test } from '@playwright/test'
import { apiLogin, call, createSite, mailedInvite, me, pickOption, run, watchPage } from '../lib/helpers'
import { baseURL, external } from '../lib/stack'

// Scenario 3: invite (emailed to the stack's mail sink; copy link on a server without email) → accept in a second browser → role-limited UI → change role → remove →
// the member's session and token stop working; service account token shown once → API → revoke → 401.
test.describe.configure({ mode: 'serial' })

const memberEmail = `mia-${run}@e2e.adnek.test`
const memberName = `Mia ${run}`
const memberPassword = 'mia picks a long passphrase 2026'
let admin: BrowserContext
let adminPage: Page
let member: BrowserContext
let memberPage: Page
let granted = 0
let other = 0
let org = 0
let memberToken = ''

test.beforeAll(async ({ browser }) => {
  admin = await browser.newContext()
  adminPage = await admin.newPage()
  await apiLogin(admin)
  org = (await me(admin)).orgs[0].id
  granted = await createSite(admin, `IAM granted ${run}`, `granted-${run}.e2e.test`)
  other = await createSite(admin, `IAM other ${run}`, `other-${run}.e2e.test`)
  member = await browser.newContext()
  memberPage = await member.newPage()
})
test.afterAll(async () => {
  await admin.close()
  await member.close()
})

const toasts = (p: Page) => p.getByRole('region', { name: /^Notifications/ })
const bearer = (r: APIRequestContext, path: string, token: string) =>
  r.get(`${baseURL}${path}`, { headers: { Authorization: `Bearer ${token}` } })

test('invite a member for one site, accept it in a second browser', async () => {
  const watch = watchPage(adminPage)
  await adminPage.goto('/settings/members')
  await adminPage.getByRole('button', { name: 'Invite people' }).click()
  // Step 1: a Viewer limited to chosen sites becomes a "member" with a viewer grant on each.
  const dialog = adminPage.getByRole('dialog')
  await expect(dialog).toHaveAccessibleName(/^Invite people to /)
  await dialog.getByLabel('Email addresses').fill(memberEmail)
  await pickOption(adminPage, dialog.getByRole('combobox', { name: 'Role' }), 'Viewer')
  await dialog.getByRole('radiogroup', { name: 'Websites and apps' }).getByRole('radio', { name: 'Choose websites and apps' }).click()
  await dialog.getByRole('button', { name: 'Invite', exact: true }).click()
  await expect(dialog.getByRole('alert')).toHaveText('Choose at least one website or app.')
  await dialog.getByRole('checkbox', { name: `IAM granted ${run}` }).check()
  await dialog.getByRole('button', { name: 'Invite', exact: true }).click()

  // Step 2: the compose stack sends email (Mailpit), so the link only reaches the address; a server without email
  // (E2E_BASE_URL) shows it once instead.
  let url = ''
  if (external) {
    await expect(dialog).toHaveAccessibleName('Invitation ready')
    url = ((await dialog.locator('code').textContent()) ?? '').trim()
    await dialog.getByRole('button', { name: 'Done' }).click()
    await dialog.getByRole('button', { name: 'Close', exact: true }).click() // "Close without copying?"
  } else {
    await expect(dialog).toHaveAccessibleName('Invitations ready')
    await expect(dialog.getByText('They get an email and have 7 days to accept.')).toBeVisible()
    await expect(dialog.locator('code')).toHaveCount(0)
    await dialog.getByRole('button', { name: 'Done' }).click()
    url = await mailedInvite(admin, memberEmail)
  }
  expect(url).toMatch(new RegExp(`^${baseURL}/invite\\?token=`))
  await expect(dialog).toBeHidden()
  await expect(adminPage.getByRole('row', { name: new RegExp(memberEmail) })).toContainText('Invited')
  expect(watch.violations).toEqual([])

  await memberPage.goto(url)
  await expect(memberPage.getByRole('heading', { name: /^Join / })).toBeVisible()
  await expect(memberPage.getByText(`Invitation for ${memberEmail}`)).toBeVisible()
  await memberPage.getByLabel('Your name').fill(memberName)
  await memberPage.getByLabel('Password', { exact: true }).fill(memberPassword)
  await memberPage.getByLabel('Repeat password').fill(memberPassword)
  await memberPage.getByRole('button', { name: 'Create account and join' }).click()
  await expect(memberPage.getByRole('button', { name: /^Account:/ })).toBeVisible()
  const m = await me(member)
  expect(m.user.email).toBe(memberEmail)
  expect(m.orgs).toEqual([expect.objectContaining({ id: org, role: 'member' })])
})

test('a member sees only the granted site and no organization settings', async () => {
  const sites = (await call(member, 'GET', '/api/v1/sites')).sites.map((s: { id: number }) => s.id)
  expect(sites).toEqual([granted])
  expect((await member.request.get(`/api/v1/sites/${other}`)).status()).toBe(404)
  expect((await member.request.get(`/api/v1/orgs/${org}/members`)).status()).toBe(403)

  await memberPage.goto(`/sites/${granted}?range=today`)
  await expect(memberPage.getByRole('heading', { name: 'Overview' })).toBeVisible()
  // Organization panes stay listed (design D3) but show why they are blocked and offer no actions.
  await memberPage.goto('/settings/members')
  await expect(memberPage.getByText('Members needs the admin or owner role.')).toBeVisible()
  await expect(memberPage.getByRole('button', { name: 'Invite people' })).toHaveCount(0)
  await memberPage.goto('/settings/service-accounts')
  await expect(memberPage.getByText('Service accounts needs the admin or owner role.')).toBeVisible()
  await expect(memberPage.getByRole('button', { name: 'Create service account' })).toHaveCount(0)
  await memberPage.goto(`/sites/${other}`)
  await expect(memberPage.getByText(`IAM other ${run}`)).toHaveCount(0)

  // A personal token for later: it must die with the membership.
  memberToken = (
    await call(member, 'POST', '/api/v1/me/tokens', { org_id: org, name: 'mia', scopes: ['stats:read'], expires_in_days: 30 })
  ).token
  expect((await bearer(member.request, `/api/v1/sites/${granted}`, memberToken)).status()).toBe(200)
})

test('changing the role applies immediately (viewer sees every site)', async () => {
  await adminPage.goto('/settings/members')
  // The role pop-up in the row commits at once (Undo in the toast).
  await pickOption(adminPage, adminPage.getByRole('combobox', { name: `Role of ${memberName}` }), 'Viewer')
  await expect(toasts(adminPage).getByText(`${memberName} is now a Viewer`, { exact: true })).toBeVisible()

  const sites = (await call(member, 'GET', '/api/v1/sites')).sites.map((s: { id: number }) => s.id)
  expect(sites).toEqual(expect.arrayContaining([granted, other]))
  expect((await bearer(member.request, `/api/v1/sites/${other}`, memberToken)).status()).toBe(200)
  // Viewer: read-only, no site creation.
  const res = await member.request.post('/api/v1/sites', {
    data: { name: 'nope', domain: `nope-${run}.e2e.test`, timezone: 'UTC', currency: 'EUR' },
  })
  expect(res.status()).toBe(403)
})

test('removing the member ends their access: session sees nothing, token is 401', async () => {
  await adminPage.goto('/settings/members')
  await adminPage.getByRole('button', { name: `Actions for ${memberName}` }).click()
  await adminPage.getByRole('menuitem', { name: 'Remove…' }).click()
  await adminPage.getByRole('alertdialog').getByRole('button', { name: 'Remove member' }).click()
  await expect(toasts(adminPage).getByText(`${memberName} was removed`, { exact: true })).toBeVisible()
  await expect(adminPage.getByText(memberEmail)).toHaveCount(0)

  expect((await bearer(member.request, `/api/v1/sites/${granted}`, memberToken)).status()).toBe(401)
  expect((await member.request.get(`/api/v1/sites/${granted}`)).status()).toBe(404)
  expect((await me(member)).orgs).toEqual([])
})

test('service account: token shown once, works with stats:read, revoked → 401', async () => {
  const name = `CI ${run}`
  await adminPage.goto('/settings/service-accounts')
  // The head action; the empty state repeats it.
  await adminPage.getByRole('button', { name: 'Create service account' }).first().click()
  // One dialog: 1 the account → 2 its first token → 3 the token, shown once.
  const dialog = adminPage.getByRole('dialog')
  await expect(dialog).toHaveAccessibleName('Create a service account')
  await dialog.getByLabel('Name').fill(name)
  await dialog.getByRole('button', { name: 'Create service account' }).click()
  await expect(dialog).toHaveAccessibleName(`Create a token for ${name}`)
  await dialog.getByLabel('Name').fill('deploys')
  await dialog.getByRole('button', { name: 'Create token' }).click()
  await expect(dialog).toHaveAccessibleName('Token created')
  await expect(dialog.getByText('This is the only time the token is shown.')).toBeVisible()
  const token = ((await dialog.locator('code').first().textContent()) ?? '').trim()
  expect(token).toMatch(/^adks_[0-9A-Za-z]{49}$/)
  // Done without copying asks once more before the secret is gone.
  await dialog.getByRole('button', { name: 'Done' }).click()
  await expect(dialog.getByText('Close without copying?')).toBeVisible()
  await dialog.getByRole('button', { name: 'Close', exact: true }).click()
  await expect(dialog).toBeHidden()

  // Shown once: the account's sheet lists only the masked form.
  await adminPage.getByRole('row', { name: new RegExp(name) }).click()
  const sheet = adminPage.getByRole('dialog')
  await expect(sheet).toHaveAccessibleName(name)
  await expect(sheet.getByText(`adks_…${token.slice(-4)}`)).toBeVisible()
  await expect(sheet.getByText(token)).toHaveCount(0)

  const q = () =>
    admin.request.post(`${baseURL}/api/v1/query`, {
      headers: { Authorization: `Bearer ${token}` },
      data: { site_ids: [granted], metrics: ['visitors'], from: '2026-01-01', to: '2026-12-31' },
    })
  expect((await q()).status()).toBe(200)
  // Viewer role: read only, even with a token.
  const write = await admin.request.post(`${baseURL}/api/v1/sites`, {
    headers: { Authorization: `Bearer ${token}` },
    data: { name: 'nope', domain: 'nope.e2e.test', timezone: 'UTC', currency: 'EUR' },
  })
  expect([401, 403]).toContain(write.status())

  // Revoking is a step inside the sheet.
  await sheet.getByRole('button', { name: 'Revoke deploys' }).click()
  await expect(sheet).toHaveAccessibleName('Revoke “deploys”?')
  await sheet.getByRole('button', { name: 'Revoke token' }).click()
  await expect(sheet.getByText('No tokens yet.')).toBeVisible()
  expect((await q()).status()).toBe(401)
})
