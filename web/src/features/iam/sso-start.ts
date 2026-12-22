import { useEffect } from 'react'
import { t } from '@/lib/i18n'
import { useCurrentOrg } from './api'

// The SSO entry points the shell, login and reauth need; kept apart from sso.tsx (the settings
// pane, a lazy chunk) so they don't pull it into the entry.

export const SSO_START = '/api/v1/auth/sso/start'

/** Full-page navigation into the SSO flow (redirect to the IdP and back). */
export function startSSO(p: { email?: string; returnTo?: string; reauth?: boolean }) {
  const q = new URLSearchParams()
  if (p.email) q.set('email', p.email)
  if (p.reauth) q.set('reauth', '1')
  if (p.returnTo) q.set('return_to', p.returnTo)
  window.location.assign(`${SSO_START}?${q}`)
}

/** Login error codes from the callback (/login?sso_error=…) in words. No account enumeration: none says
 * whether an address has an account. */
export function ssoErrorText(code: string): string {
  switch (code) {
    case 'unavailable':
      return t(
        'Single sign-on isn’t set up for this email domain. Sign in with your password or passkey.',
      )
    case 'state':
      return t('The sign-in took too long or was started in another tab. Try again.')
    case 'idp':
      return t(
        'Your identity provider didn’t complete the sign-in. Try again or ask your administrator.',
      )
    case 'email_unverified':
      return t('Your identity provider didn’t confirm your email address. Ask your administrator.')
    case 'domain':
      return t('Your email domain isn’t allowed for this organization’s single sign-on.')
    case 'stale':
      return t(
        'Your identity provider didn’t confirm a fresh sign-in. Try again or ask your administrator.',
      )
    case 'unverified_account':
      return t(
        'This account’s email address isn’t confirmed yet. Sign in with your password, confirm the address, then use single sign-on.',
      )
    case 'link_required':
      return t(
        'This account already has its own sign-in. Sign in with your password or passkey first, then use single sign-on to link it.',
      )
    case 'no_account':
      return t('Your account isn’t a member of this organization. Ask an owner to invite you.')
    case 'disabled':
      return t('This account is disabled. Ask your administrator.')
    case 'token':
      return t(
        'The identity provider’s answer couldn’t be verified. Ask your administrator to test the connection.',
      )
    case 'mfa':
      return t(
        'Your identity provider didn’t confirm two-step verification for this sign-in. Sign in again with your second factor, or ask your administrator.',
      )
  }
  return t('Single sign-on is misconfigured. Ask your administrator to test the connection.')
}

/** Sends the user to the org's SSO when the current org requires it and this session isn't from it. */
export function SSORequiredRedirect() {
  const org = useCurrentOrg()
  useEffect(() => {
    if (org?.sso_required) startSSO({ returnTo: window.location.pathname + window.location.search })
  }, [org?.sso_required])
  return null
}
