import { type BrowserContext, type CDPSession, expect, type Page, test } from '@playwright/test'
import { apiLogin, createUser, freshTotp, run, uiLogin, watchPage } from '../lib/helpers'
import { external, sql } from '../lib/stack'

// Scenario 2: password sign-in/out, TOTP enrolment and sign-in, recovery code, passkey (CDP virtual
// authenticator) registration and sign-in, step-up "Confirm it's you". One user, state carried test to test.
test.describe.configure({ mode: 'serial' })

const email = `alice-${run}@e2e.adnek.test`
const password = 'alice uses a long passphrase 2026'
let totpSecret = ''
let recoveryCodes: string[] = []
let context: BrowserContext
let page: Page
let cdp: CDPSession
let authenticatorId = ''

test.beforeAll(async ({ browser, playwright }) => {
  const adminReq = await playwright.request.newContext()
  await apiLogin(adminReq)
  context = await browser.newContext()
  page = await context.newPage()
  await createUser(adminReq, context, email, password)
  await adminReq.dispose()
  // A platform authenticator with resident keys and user verification, approving every prompt.
  cdp = await context.newCDPSession(page)
  await cdp.send('WebAuthn.enable')
  ;({ authenticatorId } = await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: {
      protocol: 'ctap2',
      transport: 'internal',
      hasResidentKey: true,
      hasUserVerification: true,
      isUserVerified: true,
      automaticPresenceSimulation: true,
    },
  }))
})
test.afterAll(() => context.close())

async function signOut() {
  await page.getByRole('button', { name: /^Account:/ }).click()
  await page.getByRole('menuitem', { name: 'Sign out' }).click()
  await expect(page).toHaveURL(/\/login/)
  expect((await page.request.get('/api/v1/me')).status()).toBe(401)
}

const signedIn = async () => {
  await expect(page).not.toHaveURL(/\/login/)
  await expect(page.getByRole('button', { name: /^Account:/ })).toBeVisible()
}

test('password: wrong password is refused, right one signs in, sign out ends the session', async () => {
  const watch = watchPage(page)
  await page.request.post('/api/v1/auth/logout')
  await uiLogin(page, email, 'not the password at all')
  await expect(page.getByText('The email or password is incorrect.')).toBeVisible()
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await signedIn()
  await signOut()
  expect(watch.violations).toEqual([])
})

test('TOTP: enrol from the secret text, then sign in with password + code', async () => {
  await uiLogin(page, email, password)
  await signedIn()
  await page.goto('/settings/security')
  const passwordOnly = page.getByRole('status').filter({ hasText: 'protected by a password only' })
  await expect(passwordOnly).toBeVisible()
  const twoStep = page.getByRole('region', { name: 'Two-step verification' })
  await twoStep.getByRole('button', { name: /^Set up/ }).click()

  // One dialog, three steps: scan → enter the code (verified on the 6th digit) → recovery codes.
  const dialog = page.getByRole('dialog')
  await expect(dialog).toHaveAccessibleName('Scan this code')
  await expect(dialog.getByRole('img', { name: 'QR code for your authenticator app' })).toBeVisible()
  totpSecret = ((await dialog.locator('pre code').textContent()) ?? '').replace(/\s/g, '')
  expect(totpSecret).toMatch(/^[A-Z2-7]{16,}$/)
  await dialog.getByRole('button', { name: 'Next' }).click()
  await expect(dialog).toHaveAccessibleName('Enter the 6-digit code')
  await dialog.getByLabel('Code from the app').fill(await freshTotp(totpSecret))

  await expect(dialog).toHaveAccessibleName('Save your recovery codes')
  recoveryCodes = await dialog.getByRole('list', { name: 'Recovery codes' }).getByRole('listitem').allTextContents()
  expect(recoveryCodes).toHaveLength(10)
  await expect(dialog.getByRole('button', { name: 'Done' })).toBeDisabled()
  await dialog.getByRole('checkbox', { name: 'I saved these codes' }).check()
  await dialog.getByRole('button', { name: 'Done' }).click()
  await expect(dialog).toBeHidden()
  await expect(twoStep.getByText('Sign-in asks for a 6-digit code after your password.')).toBeVisible()
  await expect(twoStep.getByRole('button', { name: /^Turn off/ })).toBeVisible()
  await expect(passwordOnly).toBeHidden()
  await signOut()

  // Password alone is not enough any more.
  await uiLogin(page, email, password)
  await expect(page.getByRole('heading', { name: 'Two-step verification' })).toBeVisible()
  await page.getByLabel('Authenticator code').fill('000000')
  await page.getByRole('button', { name: 'Verify' }).click()
  await expect(page.getByText('That code didn’t work.')).toBeVisible()
  await page.getByLabel('Authenticator code').fill(await freshTotp(totpSecret))
  await page.getByRole('button', { name: 'Verify' }).click()
  await signedIn()
  await signOut()
})

test('recovery code: signs in once, the same code is refused afterwards', async () => {
  const code = recoveryCodes[0] ?? ''
  for (const attempt of ['first', 'reuse']) {
    await uiLogin(page, email, password)
    await page.getByRole('button', { name: 'Use a recovery code instead' }).click()
    await page.getByLabel('Recovery code').fill(code)
    await page.getByRole('button', { name: 'Verify' }).click()
    if (attempt === 'first') {
      await signedIn()
      await signOut()
    } else {
      await expect(page.getByText('That recovery code didn’t work. Each code works once.')).toBeVisible()
    }
  }
})

test('passkey: register with the virtual authenticator, then sign in with it alone', async () => {
  await uiLogin(page, email, password)
  await page.getByLabel('Authenticator code').fill(await freshTotp(totpSecret))
  await page.getByRole('button', { name: 'Verify' }).click()
  await signedIn()
  await page.goto('/settings/security')
  // The browser prompt comes first (the virtual authenticator approves it), then the name.
  await page.getByRole('button', { name: 'Add passkey' }).click()
  const dialog = page.getByRole('dialog', { name: 'Name your passkey' })
  await dialog.getByLabel('Name').fill('E2E virtual key')
  await dialog.getByRole('button', { name: 'Save' }).click()
  await expect(page.getByText('Passkey “E2E virtual key” added', { exact: true })).toBeVisible()
  await expect(page.getByText('E2E virtual key', { exact: true })).toBeVisible()
  const creds = await cdp.send('WebAuthn.getCredentials', { authenticatorId })
  expect(creds.credentials).toHaveLength(1)
  expect(creds.credentials[0]?.isResidentCredential).toBe(true)
  await signOut()

  // Usernameless: the passkey button alone (both factors).
  await page.getByRole('button', { name: 'Sign in with a passkey' }).click()
  await signedIn()
  const sessions = await (await page.request.get('/api/v1/me/sessions')).json()
  const current = (sessions.sessions ?? sessions).find((s: { current: boolean }) => s.current)
  expect(current?.auth_method).toBe('passkey')
})

test('step-up: an old sign-in asks "Confirm it’s you" before a sensitive change', async () => {
  test.skip(external, 'needs database access to age the session (compose mode only)')
  // auth_time is checked against a fixed 10-minute window (authz.StepUpMaxAge, no setting): age the session.
  const age = () =>
    sql(`UPDATE sessions SET auth_time = now() - interval '1 hour'
         WHERE revoked_at IS NULL AND user_id = (SELECT id FROM users WHERE email = '${email}')`)
  await page.goto('/settings/security')
  const dialog = page.getByRole('dialog')
  // Regenerate → the reauth step replaces the dialog body ("a step inside the current dialog") → the codes.
  const regenerate = async () => {
    await page.getByRole('region', { name: 'Recovery codes' }).getByRole('button', { name: /^Regenerate/ }).click()
    await expect(dialog).toHaveAccessibleName('Regenerate recovery codes')
    await dialog.getByRole('button', { name: 'Regenerate codes' }).click()
    await expect(dialog).toHaveAccessibleName('Confirm it’s you')
  }
  const savedCodes = async () => {
    await expect(dialog).toHaveAccessibleName('Save your recovery codes')
    const codes = await dialog.getByRole('list', { name: 'Recovery codes' }).getByRole('listitem').allTextContents()
    await dialog.getByRole('checkbox', { name: 'I saved these codes' }).check()
    await dialog.getByRole('button', { name: 'Done' }).click()
    await expect(dialog).toBeHidden()
    return codes
  }

  // 1. Password + authenticator code.
  age()
  await regenerate()
  await dialog.getByLabel('Password').fill(password)
  await dialog.getByLabel('Authenticator code').fill(await freshTotp(totpSecret))
  await dialog.getByRole('button', { name: 'Continue' }).click()
  const fresh = await savedCodes()
  expect(fresh).toHaveLength(10)
  expect(fresh).not.toContain(recoveryCodes[1])

  // 2. Passkey.
  age()
  await regenerate()
  await dialog.getByRole('button', { name: 'Confirm with a passkey' }).click()
  expect(await savedCodes()).toHaveLength(10)
})

