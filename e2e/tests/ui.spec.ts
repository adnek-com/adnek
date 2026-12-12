import { expect, test } from '@playwright/test'
import { apiLogin, isOnTop } from '../lib/helpers'

// UI checks that the flows above work around (they pick options with the keyboard), kept as their own tests so a
// fix shows up as a pass here.

test('select options inside a dialog can be clicked with the mouse', async ({ page }) => {
  await apiLogin(page)
  await page.goto('/settings/members')
  await page.getByRole('button', { name: 'Invite people' }).click()
  const dialog = page.getByRole('dialog', { name: /Invite people to/ })
  // The redesigned invite dialog (settings.md §5.4) picks the role in a pop-up (a Select inside the dialog).
  const role = dialog.getByRole('combobox', { name: 'Role' })
  await role.click()
  const option = page.getByRole('option', { name: 'Analyst', exact: true })
  await expect(option).toBeVisible()
  // D1: menus, popovers and selects use --z-popover (55), above the dialog layer --z-overlay (50).
  expect(await isOnTop(option), 'the listbox is drawn under the dialog overlay').toBe(true)
  await option.click()
  await expect(role).toHaveText(/Analyst/)
})
