import { useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { useSyncExternalStore } from 'react'
import { ApiError, api, unwrap, unwrapEmpty } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { components, paths } from '@/lib/api/schema.gen'
import { t } from '@/lib/i18n'
import {
  isUiLanguage,
  localeSettings,
  setStoredUiLanguage,
  storedUiLanguage,
  type UiLanguage,
} from '@/lib/locale'
import { solveInWorker } from './pow'
import { withReauth } from './reauth'
import { createPasskey, getPasskey } from './webauthn'

// Every IAM call of the web UI lives here, so API changes touch one module.
// Sensitive calls (§3.4: credentials, tokens, service accounts, owner changes, policies) go
// through withReauth: a 401 reauth_required opens the "Confirm it's you" dialog and retries once.

type S = components['schemas']
export type Me = S['MeOutputBody']
export type MeOrg = S['MeOrg']
export type MeUser = S['MeUser']
/** orgs_exist: token-only upgrade, the wizard creates only the user (§5.9). */
export type SetupStatus = S['SetupStatusOutputBody']
export type SetupInput = S['SetupInputBody']
export type LoginResult = S['LoginResult']
export type RoleInfo = S['RoleInfo']
export type SiteGrant = S['InvitedSiteGrant']
export type Member = S['MemberInfo']
export type Invitation = S['InvitationInfo']
export type ServiceAccount = S['ServiceAccountInfo']
export type Token = S['TokenInfo']
export type CreatedToken = S['CreatedToken']
export type Policy = S['PolicyFields']
export type SessionInfo = S['SessionInfo']
export type Passkey = S['PasskeyInfo']
export type OrgRole = NonNullable<S['UpdateMemberInputBody']['role']>
export type SaRole = S['CreateServiceAccountInputBody']['role']
export type SaKind = S['CreateServiceAccountInputBody']['kind']
export type Restrictions = S['Restrictions']
export type NewToken = {
  name: string
  scopes: string[]
  site_ids?: number[]
  expires_in_days?: number
  never_expires?: boolean
  restrictions?: Restrictions
  /** Agents: an OAuth client instead of a bearer token; jwks for private_key_jwt, none for a client secret. */
  oauth_client?: { jwks?: Record<string, unknown> }
}

const path = (org_id: number) => ({ params: { path: { org_id } } })

// ── Auth (public) ────────────────────────────────────────────────────────────────────────────

export const getSetupStatus = () => unwrap(api.GET('/api/v1/auth/setup'))

export function useSetupStatus() {
  return useQuery({
    queryKey: ['setup-status'],
    queryFn: getSetupStatus,
    staleTime: 30_000,
    retry: false,
  })
}

export const completeSetup = (body: SetupInput) => unwrap(api.POST('/api/v1/auth/setup', { body }))

/**
 * Runs a password call; while the account is under attack (428 pow_required) solves the server's
 * proof-of-work challenge in a worker and retries. onWork tells the form to show that it is working.
 */
export async function withPoW<T>(
  call: (pow?: string) => Promise<T>,
  onWork?: () => void,
): Promise<T> {
  let pow: string | undefined
  for (let i = 0; ; i++) {
    try {
      return await call(pow)
    } catch (e) {
      // Another challenge after a solved one: it expired or another replica issued it. At most two solves.
      if (!(e instanceof ApiError) || !e.pow || i >= 2) throw e
      onWork?.()
      pow = await solveInWorker(e.pow.challenge, e.pow.bits)
    }
  }
}

export const login = (email: string, password: string, onWork?: () => void) =>
  withPoW(
    (pow) => unwrap(api.POST('/api/v1/auth/login', { body: { email, password, pow } })),
    onWork,
  )

export const loginSecondFactor = (
  attempt_token: string,
  method: 'totp' | 'recovery_code',
  code: string,
) =>
  unwrap(
    api.POST('/api/v1/auth/login/mfa', {
      body: { attempt_token, method, code: code.replace(/\s+/g, '') },
    }),
  )

/** Passkey sign-in (both factors); with attemptToken it completes a password login instead. */
export async function loginWithPasskey(attemptToken?: string): Promise<LoginResult> {
  const { options, state } = await unwrap(api.POST('/api/v1/auth/passkey/options'))
  const credential = await getPasskey(options)
  return unwrap(
    api.POST('/api/v1/auth/passkey/verify', {
      body: { state, credential, attempt_token: attemptToken },
    }),
  )
}

export const logout = () => unwrapEmpty(api.POST('/api/v1/auth/logout'))

export const reauthWithPassword = (password: string, code?: string) =>
  unwrap(api.POST('/api/v1/auth/reauth', { body: { password, code: code || undefined } }))

export async function reauthWithPasskey(): Promise<void> {
  const { options, state } = await unwrap(api.POST('/api/v1/auth/passkey/options'))
  const credential = await getPasskey(options)
  await unwrap(api.POST('/api/v1/auth/reauth', { body: { state, credential } }))
}

export const forgotPassword = (email: string, onWork?: () => void) =>
  withPoW(
    (pow) => unwrapEmpty(api.POST('/api/v1/auth/password/forgot', { body: { email, pow } })),
    onWork,
  )

export const resetPassword = (token: string, password: string) =>
  unwrapEmpty(api.POST('/api/v1/auth/password/reset', { body: { token, password } }))

export const verifyEmail = (token: string) =>
  unwrapEmpty(api.POST('/api/v1/auth/email/verify', { body: { token } }))

// ── Me ───────────────────────────────────────────────────────────────────────────────────────

export const getMe = async () => {
  const me = await unwrap(api.GET('/api/v1/me'))
  syncLanguage(me.user?.locale)
  return me
}
export const meQuery = { queryKey: keys.me(), queryFn: getMe, staleTime: 60_000 } as const
export const useMe = () => useQuery(meQuery)

export const updateProfile = (body: S['ProfileInputBody']) =>
  unwrap(api.PATCH('/api/v1/me', { body }))

export const changePassword = (password: string) =>
  withReauth(() => unwrapEmpty(api.POST('/api/v1/me/password', { body: { password } })))

let languageSynced = false

/**
 * The account's language (users.locale) sets the language of emails and of browsers without a choice
 * of their own. Empty = never chosen: adopt this browser's language. A browser without a stored choice
 * switches to the account's (strings are loaded per page, so reload) unless storage is blocked.
 */
function syncLanguage(locale: string | undefined) {
  if (locale === undefined || languageSynced) return
  languageSynced = true
  const current = localeSettings().uiLanguage
  if (!locale) {
    void updateProfile({ locale: current }).catch(() => {})
    return
  }
  if (!isUiLanguage(locale) || locale === current || storedUiLanguage()) return
  setStoredUiLanguage(locale)
  if (localeSettings().uiLanguage === locale) window.location.reload()
}

/** Saves the UI language for this browser and, when signed in, the account; then reloads. */
export async function changeLanguage(lang: UiLanguage, signedIn: boolean) {
  setStoredUiLanguage(lang)
  if (signedIn) await updateProfile({ locale: lang }).catch(() => {})
  window.location.reload()
}

export const requestEmailVerification = () => unwrapEmpty(api.POST('/api/v1/me/email-verification'))

export const beginTotp = () => withReauth(() => unwrap(api.POST('/api/v1/me/totp')))
export const confirmTotp = (secret: string, code: string) =>
  withReauth(() =>
    unwrap(
      api.POST('/api/v1/me/totp/confirm', { body: { secret, code: code.replace(/\s+/g, '') } }),
    ),
  )
export const disableTotp = () => withReauth(() => unwrapEmpty(api.DELETE('/api/v1/me/totp')))
export const regenerateRecoveryCodes = () =>
  withReauth(() => unwrap(api.POST('/api/v1/me/recovery-codes')))

export const usePasskeys = () =>
  useQuery({
    queryKey: keys.me('passkeys'),
    queryFn: () => unwrap(api.GET('/api/v1/me/passkeys')),
    select: (d) => d.passkeys,
  })

/** Step 1 of adding a passkey: the browser prompt. Step 2 (`savePasskey`) names and stores it. */
export async function createPasskeyCredential() {
  const { options, state } = await withReauth(() => unwrap(api.POST('/api/v1/me/passkeys/options')))
  return { state, credential: await createPasskey(options) }
}
export const savePasskey = (
  p: Awaited<ReturnType<typeof createPasskeyCredential>>,
  name: string,
): Promise<Passkey> => unwrap(api.POST('/api/v1/me/passkeys', { body: { ...p, name } }))

export const renamePasskey = (id: number, name: string): Promise<Passkey> =>
  unwrap(api.PATCH('/api/v1/me/passkeys/{id}', { params: { path: { id } }, body: { name } }))
export const deletePasskey = (id: number) =>
  withReauth(() =>
    unwrapEmpty(api.DELETE('/api/v1/me/passkeys/{id}', { params: { path: { id } } })),
  )

export const useSessions = () =>
  useQuery({
    queryKey: keys.me('sessions'),
    queryFn: () => unwrap(api.GET('/api/v1/me/sessions')),
    select: (d) => d.sessions,
  })
export const revokeSession = (id: number) =>
  unwrapEmpty(api.DELETE('/api/v1/me/sessions/{id}', { params: { path: { id } } }))
export const revokeOtherSessions = () => unwrapEmpty(api.DELETE('/api/v1/me/sessions'))

export const useMyTokens = () =>
  useQuery({
    queryKey: keys.me('tokens'),
    queryFn: () => unwrap(api.GET('/api/v1/me/tokens')),
    select: (d) => d.tokens,
  })
export const createMyToken = (org_id: number, item: NewToken) =>
  withReauth(() => unwrap(api.POST('/api/v1/me/tokens', { body: { org_id, ...item } })))
export const revokeMyToken = (id: number) =>
  unwrapEmpty(api.DELETE('/api/v1/me/tokens/{id}', { params: { path: { id } } }))

export type OAuthGrant = S['OAuthGrant']
export const useMyOAuthGrants = () =>
  useQuery({
    queryKey: keys.me('oauth-grants'),
    queryFn: () => unwrap(api.GET('/api/v1/me/oauth-grants')),
    select: (d) => d.grants,
  })
export const revokeMyOAuthGrant = (id: number) =>
  unwrapEmpty(api.DELETE('/api/v1/me/oauth-grants/{id}', { params: { path: { id } } }))

// ── Current organization ─────────────────────────────────────────────────────────────────────

const ORG_KEY = 'adnek_org'
const orgListeners = new Set<() => void>()
function storedOrg(): number | undefined {
  try {
    return Number(localStorage.getItem(ORG_KEY)) || undefined
  } catch {
    return undefined
  }
}
export function setCurrentOrg(id: number): void {
  try {
    localStorage.setItem(ORG_KEY, String(id))
  } catch {
    // Storage blocked: the choice lasts until reload.
  }
  for (const l of orgListeners) l()
}
const subscribeOrg = (l: () => void) => {
  orgListeners.add(l)
  return () => orgListeners.delete(l)
}

/** The organization the Organization settings act on: the stored choice, else the first one. */
export function useCurrentOrg(): MeOrg | undefined {
  const me = useMe()
  const stored = useSyncExternalStore(subscribeOrg, storedOrg, () => undefined)
  const orgs = me.data?.orgs ?? []
  return orgs.find((o) => o.id === stored) ?? orgs[0]
}

/** UI hint only (the API decides): does the current principal hold perm in the current org? */
export function useCan(perm: string): boolean {
  return holds(useCurrentOrg()?.permissions ?? [], perm)
}

// ── Roles and permissions in plain language ─────────────────────────────────────────────────

export const ROLE_LABELS: Record<string, string> = {
  owner: t('Owner'),
  admin: t('Admin'),
  analyst: t('Analyst'),
  viewer: t('Viewer'),
  member: t('Member'),
  billing: t('Billing'),
  site_admin: t('Admin'),
  site_analyst: t('Analyst'),
  site_viewer: t('Viewer'),
}
export const roleLabel = (id: string) => ROLE_LABELS[id] ?? id

/** Org roles in picker order (most to least). */
export const ORG_ROLES: OrgRole[] = ['owner', 'admin', 'analyst', 'viewer', 'member', 'billing']
/** Site grant roles as the API names them, mapped to their GET /roles ids. */
export const SITE_ROLES = [
  { value: 'site_admin', roleId: 'site_admin' },
  { value: 'analyst', roleId: 'site_analyst' },
  { value: 'viewer', roleId: 'site_viewer' },
] as const

export const PERMISSION_LABELS: Record<string, string> = {
  'org:read': t('See the organization and its members’ names'),
  'org:manage': t('Rename the organization and change its defaults'),
  'org:delete': t('Delete the organization'),
  'security:manage': t('Change security policies (two-step verification, sessions, tokens)'),
  'members:read': t('See members and their roles'),
  'members:manage': t('Invite, change and remove members'),
  'members:invite': t('Ask for members to be invited, after an approval in adnek'),
  'service_accounts:manage': t('Create service accounts and their tokens'),
  'tokens:manage': t('See and revoke every token of the organization'),
  'audit:read': t('Read the audit log'),
  'billing:read': t('See plan, usage and invoices'),
  'billing:manage': t('Change the plan and payment details'),
  'ai:use': t('Use Ask adnek'),
  'ai:configure': t('Configure AI providers and limits'),
  'mcp:connect': t('Connect AI assistants (MCP) for themselves'),
  'sites:create': t('Add websites and apps'),
  'sites:read': t('See websites, apps and their tracking code'),
  'sites:manage': t('Change tracking settings and exclusions'),
  'sites:delete': t('Delete websites, apps and their data'),
  'stats:read': t('Read reports and export data'),
  'visits:read': t('See visitor-level data (visits log, profiles)'),
  'goals:write': t('Create and edit goals'),
  'funnels:write': t('Create and edit funnels'),
  'segments:write': t('Create and edit shared segments'),
  'dashboards:write': t('Create and edit shared dashboards'),
  'shares:manage': t('Create public share links'),
  'annotations:write': t('Add annotations'),
  'alerts:write': t('Set up alerts and scheduled reports'),
  'ingest:write': t('Send server-side events'),
  'embed:mint': t('Mint embed tokens for your app'),
  'privacy:gdpr': t('Find, export and delete a visitor’s data (GDPR)'),
}

const CONFIG_BUNDLE = [
  'goals:write',
  'funnels:write',
  'segments:write',
  'dashboards:write',
  'annotations:write',
]

/** Hierarchy-aware coverage, as the API's authz.Covers: a UI hint only. */
export function holds(perms: readonly string[], perm: string): boolean {
  if (perms.includes(perm)) return true
  if (perm === 'config:write') return CONFIG_BUNDLE.every((p) => perms.includes(p))
  if (perm === 'sites:read') return perms.includes('stats:read') || perms.includes('visits:read')
  if (perm === 'stats:read') return perms.includes('visits:read')
  return false
}

/** An actor can assign a role whose permissions are a subset of their own (authz.CanAssign). */
export function canAssign(role: RoleInfo | undefined, actorPerms: readonly string[]): boolean {
  return !!role && role.permissions.every((p) => actorPerms.includes(p))
}

export const useRoles = () =>
  useQuery({
    queryKey: ['roles'],
    queryFn: () => unwrap(api.GET('/api/v1/roles')),
    select: (d) => d.roles,
    staleTime: Number.POSITIVE_INFINITY,
  })

/** Token scopes offered in token forms, filtered to what the owner holds. */
export const TOKEN_SCOPES = [
  {
    scope: 'stats:read',
    label: t('Read analytics'),
    description: t('Reports, the query API and exports.'),
  },
  {
    scope: 'visits:read',
    label: t('Read visitor-level data'),
    description: t('Visits log and visitor profiles. Treat the token like personal data.'),
    warning: true,
  },
  {
    scope: 'config:write',
    label: t('Edit configuration'),
    description: t('Goals, funnels, segments, dashboards and annotations.'),
  },
  {
    scope: 'ingest:write',
    label: t('Send events'),
    description: t('Server-side tracking and imports.'),
  },
  {
    scope: 'sites:manage',
    label: t('Manage websites and apps'),
    description: t('Tracking settings and exclusions.'),
  },
  { scope: 'members:read', label: t('Read members'), description: t('Members and their roles.') },
  {
    scope: 'members:invite',
    label: t('Ask to invite members'),
    description: t('Over MCP only: a person approves each invitation in adnek.'),
  },
  // Service tokens only: the API refuses embed:mint on personal tokens.
  {
    scope: 'embed:mint',
    label: t('Mint embed tokens'),
    description: t('For your app’s backend: short-lived tokens of its embed profiles.'),
    service: true,
  },
] as const

// ── Organization: members, invitations, service accounts, tokens, policies ───────────────────

export const useMembers = (org?: number) =>
  useQuery({
    queryKey: keys.org(org, 'members'),
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org_id}/members', path(org as number))),
    select: (d) => d.members,
    enabled: org !== undefined,
  })

const memberPath = (org_id: number, user_id: number) => ({
  params: { path: { org_id, user_id } },
})

export const updateMember = (
  org: number,
  user: number,
  body: { role?: OrgRole; visitor_data?: boolean; disabled?: boolean },
) =>
  withReauth(() =>
    unwrapEmpty(
      api.PATCH('/api/v1/orgs/{org_id}/members/{user_id}', { ...memberPath(org, user), body }),
    ),
  )

export const removeMember = (org: number, user: number, reassignTo?: number) =>
  withReauth(() =>
    unwrap(
      api.DELETE('/api/v1/orgs/{org_id}/members/{user_id}', {
        params: {
          path: { org_id: org, user_id: user },
          query: reassignTo ? { reassign_to: reassignTo } : undefined,
        },
      }),
    ),
  )

export const setSiteGrant = (
  org: number,
  user: number,
  site: number,
  role: SiteGrant['role'],
  visitorData: boolean,
) =>
  withReauth(() =>
    unwrapEmpty(
      api.PUT('/api/v1/orgs/{org_id}/members/{user_id}/sites/{site_id}', {
        params: { path: { org_id: org, user_id: user, site_id: site } },
        body: { role: role as 'site_admin' | 'analyst' | 'viewer', visitor_data: visitorData },
      }),
    ),
  )

export const removeSiteGrant = (org: number, user: number, site: number) =>
  withReauth(() =>
    unwrapEmpty(
      api.DELETE('/api/v1/orgs/{org_id}/members/{user_id}/sites/{site_id}', {
        params: { path: { org_id: org, user_id: user, site_id: site } },
      }),
    ),
  )

export const useInvitations = (org?: number, enabled = true) =>
  useQuery({
    queryKey: keys.org(org, 'invitations'),
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org_id}/invitations', path(org as number))),
    select: (d) => d.invitations,
    enabled: org !== undefined && enabled,
  })

export type InviteBody = S['CreateInvitationInputBody']
export const createInvitation = (org: number, body: InviteBody) =>
  unwrap(api.POST('/api/v1/orgs/{org_id}/invitations', { ...path(org), body }))

export const revokeInvitation = (org: number, id: number) =>
  unwrapEmpty(
    api.DELETE('/api/v1/orgs/{org_id}/invitations/{id}', { params: { path: { org_id: org, id } } }),
  )

/**
 * A new link for an open invitation (the old one stops working) and a fresh 7-day expiry. `email`
 * (default with SMTP) sends it again; `link` (default without SMTP) returns invite_url to copy.
 */
export const resendInvitation = (
  org: number,
  inv: Pick<Invitation, 'id'>,
  delivery?: 'email' | 'link',
) =>
  unwrap(
    api.POST('/api/v1/orgs/{org_id}/invitations/{id}/resend', {
      params: { path: { org_id: org, id: inv.id } },
      body: delivery ? { delivery } : undefined,
    }),
  )

export const getInvitation = (token: string) =>
  unwrap(api.GET('/api/v1/invitations/{token}', { params: { path: { token } } }))

export const acceptInvitation = (token: string, body: { name?: string; password?: string } = {}) =>
  unwrap(api.POST('/api/v1/invitations/{token}/accept', { params: { path: { token } }, body }))

export const useServiceAccounts = (org?: number, enabled = true) =>
  useQuery({
    queryKey: keys.org(org, 'service-accounts'),
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org_id}/service-accounts', path(org as number))),
    select: (d) => d.service_accounts,
    enabled: org !== undefined && enabled,
  })

export const createServiceAccount = (org: number, body: S['CreateServiceAccountInputBody']) =>
  withReauth(() =>
    unwrap(api.POST('/api/v1/orgs/{org_id}/service-accounts', { ...path(org), body })),
  )

const saPath = (org_id: number, id: number) => ({ params: { path: { org_id, id } } })

/** Role, visitor data, enabling and agent fields (group, supervisor, allowed networks) need a fresh sign-in. */
export const updateServiceAccount = (
  org: number,
  id: number,
  body: S['UpdateServiceAccountInputBody'],
) =>
  withReauth(() =>
    unwrap(api.PATCH('/api/v1/orgs/{org_id}/service-accounts/{id}', { ...saPath(org, id), body })),
  )

export const deleteServiceAccount = (org: number, id: number) =>
  unwrapEmpty(api.DELETE('/api/v1/orgs/{org_id}/service-accounts/{id}', saPath(org, id)))

export const useServiceAccountTokens = (org: number, id: number) =>
  useQuery({
    queryKey: keys.org(org, 'service-accounts', id, 'tokens'),
    queryFn: () =>
      unwrap(api.GET('/api/v1/orgs/{org_id}/service-accounts/{id}/tokens', saPath(org, id))),
    select: (d) => d.tokens,
  })

export const createServiceToken = (org: number, id: number, item: NewToken) =>
  withReauth(() =>
    unwrap(
      api.POST('/api/v1/orgs/{org_id}/service-accounts/{id}/tokens', {
        ...saPath(org, id),
        body: item,
      }),
    ),
  )

/** Gives an agent's OAuth client a new secret, or with jwks new public keys (fresh sign-in). */
export const rotateServiceAccountClient = (
  org: number,
  id: number,
  token: number,
  jwks?: Record<string, unknown>,
) =>
  withReauth(() =>
    unwrap(
      api.POST('/api/v1/orgs/{org_id}/service-accounts/{id}/tokens/{token_id}/rotate', {
        params: { path: { org_id: org, id, token_id: token } },
        body: jwks ? { jwks } : {},
      }),
    ),
  )

export const revokeServiceToken = (org: number, id: number, token: number) =>
  unwrapEmpty(
    api.DELETE('/api/v1/orgs/{org_id}/service-accounts/{id}/tokens/{token_id}', {
      params: { path: { org_id: org, id, token_id: token } },
    }),
  )

/** Every token of the org: members' personal tokens and service tokens (tokens:manage). */
export const useOrgTokens = (org?: number, enabled = true) =>
  useQuery({
    queryKey: keys.org(org, 'tokens'),
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org_id}/tokens', path(org as number))),
    select: (d) => d.tokens,
    enabled: org !== undefined && enabled,
  })

export const revokeOrgToken = (org: number, id: number) =>
  unwrapEmpty(
    api.DELETE('/api/v1/orgs/{org_id}/tokens/{id}', { params: { path: { org_id: org, id } } }),
  )

// ── AI access (tokens:manage): every member's OAuth connections, revoke all ───────────────────

export const useOrgOAuthGrants = (org?: number, enabled = true) =>
  useQuery({
    queryKey: keys.org(org, 'oauth-grants'),
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org_id}/oauth-grants', path(org as number))),
    select: (d) => d.grants,
    enabled: org !== undefined && enabled,
  })

export const revokeOrgOAuthGrant = (org: number, id: number) =>
  unwrapEmpty(
    api.DELETE('/api/v1/orgs/{org_id}/oauth-grants/{id}', {
      params: { path: { org_id: org, id } },
    }),
  )

/** Replaces a service token's MCP restrictions (fresh sign-in). */
export const setServiceTokenRestrictions = (
  org: number,
  id: number,
  token: number,
  restrictions: Restrictions,
) =>
  withReauth(() =>
    unwrap(
      api.PATCH('/api/v1/orgs/{org_id}/service-accounts/{id}/tokens/{token_id}', {
        params: { path: { org_id: org, id, token_id: token } },
        body: { restrictions },
      }),
    ),
  )

/** Replaces the MCP restrictions of one of your own OAuth connections (session). */
export const setMyOAuthGrantRestrictions = (id: number, restrictions: Restrictions) =>
  unwrapEmpty(
    api.PATCH('/api/v1/me/oauth-grants/{id}', { params: { path: { id } }, body: { restrictions } }),
  )

/** Every OAuth connection and every agent token of the org (session, step-up). */
/** Lets an agent's MCP changes skip confirmations (T1), never approvals (T2): owners, fresh sign-in. */
export const setWriteWithoutConfirmation = (org: number, id: number, enabled: boolean) =>
  withReauth(() =>
    unwrap(
      api.PUT('/api/v1/orgs/{org_id}/service-accounts/{id}/write-without-confirmation', {
        ...saPath(org, id),
        body: { enabled },
      }),
    ),
  )

export const revokeAllAIAccess = (org: number) =>
  withReauth(() => unwrap(api.POST('/api/v1/orgs/{org_id}/ai-access/revoke-all', path(org))))

// ── Embed profiles (ai:configure): what the embed tokens an app's backend mints may do ─────────

export type EmbedProfile = S['EmbedProfile']
export type EmbedProfileFields = S['EmbedProfileFields']

export const useEmbedProfiles = (org?: number, enabled = true) =>
  useQuery({
    queryKey: keys.org(org, 'embed-profiles'),
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org_id}/embed-profiles', path(org as number))),
    select: (d) => d.profiles,
    enabled: org !== undefined && enabled,
  })

export const createEmbedProfile = (org: number, body: EmbedProfileFields) =>
  withReauth(() => unwrap(api.POST('/api/v1/orgs/{org_id}/embed-profiles', { ...path(org), body })))

/** Fresh sign-in, except exactly {enabled: false}: disabling stops every token of the profile at once. */
export const updateEmbedProfile = (org: number, id: number, body: EmbedProfileFields) =>
  withReauth(() =>
    unwrap(
      api.PATCH('/api/v1/orgs/{org_id}/embed-profiles/{id}', {
        params: { path: { org_id: org, id } },
        body,
      }),
    ),
  )

// ── Audit log (audit:read) ───────────────────────────────────────────────────────────────────

export type AuditEvent = S['AuditEventInfo']
export interface AuditFilters {
  /** Part of an email or name. */
  actor?: string
  /** Action id prefix, e.g. "member.". */
  action?: string
  /** Days back from now. */
  days: number
  failuresOnly?: boolean
  /** One credential's events: a service account (agent) or an OAuth grant. */
  serviceAccountId?: number
  grantId?: number
}

type AuditParams = NonNullable<
  NonNullable<paths['/api/v1/orgs/{org_id}/audit-events']['get']['parameters']['query']>
>

/** API filters of the audit endpoints; "failures only" is everything that did not succeed. */
export function auditParams(f: AuditFilters, now = Date.now()): AuditParams {
  return {
    from: new Date(now - f.days * 86_400_000).toISOString(),
    ...(f.actor?.trim() ? { actor: f.actor.trim() } : {}),
    ...(f.action ? { action: f.action } : {}),
    ...(f.failuresOnly ? { outcome: ['denied', 'failure'] as AuditParams['outcome'] } : {}),
    ...(f.serviceAccountId
      ? { actor_type: 'service_account' as const, actor_id: f.serviceAccountId }
      : {}),
    ...(f.grantId ? { grant_id: f.grantId } : {}),
  }
}

/** Pages of 50, newest first; fetchNextPage loads older events ("Load more"). */
export const useAuditEvents = (org: number | undefined, f: AuditFilters, enabled = true) =>
  useInfiniteQuery({
    queryKey: keys.org(org, 'audit', f),
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET('/api/v1/orgs/{org_id}/audit-events', {
          params: {
            path: { org_id: org as number },
            query: { ...auditParams(f), ...(pageParam ? { cursor: pageParam } : {}) },
          },
          // The API reads lists comma-separated (outcome=denied,failure).
          querySerializer: { array: { style: 'form', explode: false } },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last) => last.next_cursor || undefined,
    enabled: org !== undefined && enabled,
  })

// The CSV export of the same filters. Fetched, not linked: an API-token sign-in authenticates with
// a header, which a plain download link doesn't send.
const listComma = { array: { style: 'form' as const, explode: false } }

export async function exportAuditCsv(org: number, f: AuditFilters): Promise<Blob> {
  return unwrap(
    api.GET('/api/v1/orgs/{org_id}/audit-events/export', {
      params: { path: { org_id: org }, query: auditParams(f) },
      querySerializer: listComma,
      parseAs: 'blob',
    }),
  ) as unknown as Promise<Blob>
}

export type AuditVerify = S['AuditVerifyOutputBody']

/** The hash-chain check of the org's audit log; reads every chained event, so it is cached for 5 minutes. */
export const useAuditVerify = (org: number | undefined, enabled = true) =>
  useQuery({
    queryKey: keys.org(org, 'audit', 'verify'),
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/orgs/{org_id}/audit-events/verify', {
          params: { path: { org_id: org as number } },
        }),
      ),
    staleTime: 5 * 60_000,
    enabled: org !== undefined && enabled,
  })

// ── Instance-wide audit log (instance admins only) ───────────────────────────

/** The hash-chain check of `org`'s audit log, or of the instance-level events. */
export const useInstanceAuditVerify = (org: number | undefined, enabled = true) =>
  useQuery({
    queryKey: ['instance', 'audit', 'verify', org],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/instance/audit-events/verify', {
          params: { query: org ? { org_id: org } : {} },
        }),
      ),
    staleTime: 5 * 60_000,
    enabled,
  })

/** Every org's events plus instance-level ones; `org` narrows to one org. The API answers 404 to everyone else. */
export const useInstanceAuditEvents = (org: number | undefined, f: AuditFilters, enabled = true) =>
  useInfiniteQuery({
    queryKey: ['instance', 'audit', org, f],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET('/api/v1/instance/audit-events', {
          params: {
            query: {
              ...auditParams(f),
              ...(org ? { org_id: org } : {}),
              ...(pageParam ? { cursor: pageParam } : {}),
            },
          },
          querySerializer: { array: { style: 'form', explode: false } },
        }),
      ),
    initialPageParam: '',
    getNextPageParam: (last) => last.next_cursor || undefined,
    enabled,
  })

export async function exportInstanceAuditCsv(
  org: number | undefined,
  f: AuditFilters,
): Promise<Blob> {
  return unwrap(
    api.GET('/api/v1/instance/audit-events/export', {
      params: { query: { ...auditParams(f), ...(org ? { org_id: org } : {}) } },
      querySerializer: listComma,
      parseAs: 'blob',
    }),
  ) as unknown as Promise<Blob>
}

export const useInstanceOrgs = (enabled = true) =>
  useQuery({
    queryKey: ['instance', 'orgs'],
    queryFn: async () => (await unwrap(api.GET('/api/v1/instance/orgs'))).orgs,
    enabled,
  })

export const usePolicy = (org?: number) =>
  useQuery({
    queryKey: keys.org(org, 'policies'),
    queryFn: () => unwrap(api.GET('/api/v1/orgs/{org_id}/policies', path(org as number))),
    enabled: org !== undefined,
  })

export const updatePolicy = (org: number, body: Policy) =>
  withReauth(() => unwrap(api.PUT('/api/v1/orgs/{org_id}/policies', { ...path(org), body })))

// ── OAuth consent (served by internal/oauth, not part of the OpenAPI document) ─────────────────

export interface ConsentDetails {
  client: {
    client_id: string
    name: string
    logo_uri?: string
    client_uri?: string
    registration: 'cimd' | 'dcr' | string
    verified_host?: string
    redirect_host: string
    localhost_only: boolean
  }
  resource: string
  scopes: { scope: string; default: boolean }[]
  orgs: { id: number; name: string; available: boolean; reason?: string; scopes: string[] }[]
  durations_days: number[]
  default_duration_days: number
}
export interface ConsentDecision {
  request: string
  approve: boolean
  org_id: number
  scopes: string[]
  site_ids: number[] | null
  duration_days: number
  /** MCP toolsets the app may use; empty = all (authz.Restrictions). */
  toolsets?: string[]
}

async function oauthJson<T>(res: Response): Promise<T> {
  const body = (await res.json().catch(() => ({}))) as {
    error?: string
    error_description?: string
    detail?: string
    redirect_to?: string
  }
  // Redirectable authorization errors go back to the client (with error, state and iss).
  if (!res.ok && body.redirect_to) {
    window.location.assign(body.redirect_to)
    return new Promise<T>(() => {})
  }
  if (!res.ok) {
    throw new ApiError(
      res.status,
      body.error_description || body.detail || res.statusText,
      body.error,
    )
  }
  return body as T
}

/** GET /oauth/authorize/details?<authorize query> (session only). */
export const getConsentDetails = async (query: string) =>
  oauthJson<ConsentDetails>(
    await fetch(`/oauth/authorize/details?${query}`, {
      credentials: 'same-origin',
      headers: { Accept: 'application/json' },
    }),
  )

/** POST /oauth/authorize/decision → where to send the browser (code or access_denied). */
export const decideConsent = async (d: ConsentDecision) =>
  oauthJson<{ redirect_to: string }>(
    await fetch('/oauth/authorize/decision', {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: JSON.stringify(d),
    }),
  )

// ── Organization, trash, single sign-on ──────────────────────────────────────────────────────

export const createOrg = (name: string) => unwrap(api.POST('/api/v1/orgs', { body: { name } }))

export const renameOrg = (org: number, name: string) =>
  unwrap(api.PATCH('/api/v1/orgs/{org_id}', { ...path(org), body: { name } }))

export const deleteOrg = (org: number, confirmName: string) =>
  withReauth(() =>
    unwrapEmpty(
      api.DELETE('/api/v1/orgs/{org_id}', { ...path(org), body: { confirm_name: confirmName } }),
    ),
  )

export const restoreSite = (org: number, id: number) =>
  unwrapEmpty(
    api.POST('/api/v1/orgs/{org_id}/trash/{id}/restore', {
      params: { path: { org_id: org, id } },
    }),
  )

// Delete permanently (from the trash): Sensitive on the server, so a sign-in older than 10 minutes asks again.
export const purgeSite = (id: number, confirmName: string) =>
  withReauth(() =>
    unwrapEmpty(
      api.DELETE('/api/v1/sites/{id}', {
        params: { path: { id } },
        body: { confirm_name: confirmName },
      }),
    ),
  )

type Body<P extends keyof paths, M extends keyof paths[P]> =
  NonNullable<paths[P][M] extends { requestBody?: infer B } ? B : never> extends {
    content: { 'application/json': infer J }
  }
    ? J
    : never

export type SSOInput = Body<'/api/v1/orgs/{org_id}/sso', 'put'>

export const saveSSO = (org: number, body: SSOInput) =>
  withReauth(() => unwrap(api.PUT('/api/v1/orgs/{org_id}/sso', { ...path(org), body })))

export const testSSO = (org: number, body: Body<'/api/v1/orgs/{org_id}/sso/test', 'post'>) =>
  withReauth(() => unwrap(api.POST('/api/v1/orgs/{org_id}/sso/test', { ...path(org), body })))

export const removeSSO = (org: number) =>
  withReauth(() => unwrapEmpty(api.DELETE('/api/v1/orgs/{org_id}/sso', path(org))))

export const domainAction = (org: number, action: 'add' | 'verify' | 'remove', domain: string) =>
  withReauth<unknown>(() => {
    const at = { params: { path: { org_id: org, domain } } }
    if (action === 'add')
      return unwrap(api.POST('/api/v1/orgs/{org_id}/domains', { ...path(org), body: { domain } }))
    if (action === 'verify')
      return unwrap(api.POST('/api/v1/orgs/{org_id}/domains/{domain}/verify', at))
    return unwrapEmpty(api.DELETE('/api/v1/orgs/{org_id}/domains/{domain}', at))
  })

// ── Messages ─────────────────────────────────────────────────────────────────────────────────

/** "Try again in 3 minutes." from Retry-After; never says which part of a sign-in failed. */
export function retryText(e: ApiError): string {
  const s = e.retryAfter
  if (!s) return t('Try again in a few minutes.')
  if (s < 60) return t('Try again in {s} seconds.', { s })
  const m = Math.ceil(s / 60)
  return m === 1 ? t('Try again in {m} minute.', { m }) : t('Try again in {m} minutes.', { m })
}

/** User-facing text for an API error (what failed + how to fix it, §8). */
export function errorText(e: unknown, fallback = t('Something went wrong. Try again.')): string {
  if (!(e instanceof ApiError)) return e instanceof Error ? e.message : fallback
  switch (e.type) {
    case 'rate_limited':
      return t('Too many attempts. {retryText}', { retryText: retryText(e) })
    case 'last_owner':
      return t('An organization needs at least one owner. Make someone else an owner first.')
    case 'reauth_cancelled':
      return t('Not changed: you didn’t confirm your identity.')
    case 'session_required':
      return t('This needs a browser sign-in; API tokens can’t change accounts or credentials.')
    case 'mfa_required':
      return t(
        'This organization requires two-step verification. Set it up under Settings › Security.',
      )
  }
  if (e.status === 503) return e.message
  if (e.status === 403)
    return t('You can’t do this: {message}. Ask an owner of the organization.', {
      message: e.message,
    })
  return e.message
    ? `${e.message.charAt(0).toUpperCase()}${e.message.slice(1)}.`.replace(/\.\.$/, '.')
    : fallback
}
