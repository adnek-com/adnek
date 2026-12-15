import { type ComponentType, createContext, useContext } from 'react'
import { type FactPart, FactRow, OverviewGroup, SettingsOverview } from '@/components/settings/page'
import { useGoals } from '@/features/goals/goals-api'
import {
  holds,
  type Member,
  type MeUser,
  type Policy,
  roleLabel,
  type ServiceAccount,
  type Token,
  useCurrentOrg,
  useInvitations,
  useMe,
  useMembers,
  useMyOAuthGrants,
  useMyTokens,
  usePasskeys,
  usePolicy,
  useServiceAccounts,
  useSessions,
} from '@/features/iam/api'
import { useAlerts, useChannels, useReports } from '@/features/notify/notify-api'
import { type Privacy, usePrivacy } from '@/features/privacy/privacy-api'
import { type Site, useSiteDetail } from '@/lib/api/client'
import { formatRelativeTime } from '@/lib/format'
import { lower, t, uiLanguage } from '@/lib/i18n'
import { currentLocale, localeSettings } from '@/lib/locale'
import { type Density, type ThemePreference, useDensity, useThemePreference } from '@/lib/theme'
import { VERSION } from './about'
import {
  type PaneAccess,
  paneBlock,
  paneById,
  type SettingsPane,
  settingsGroups,
  useCurrentSite,
  usePaneAccess,
  visiblePanes,
} from './panes'

const DAY = 86_400

// ── Facts (settings.md §3 T1): pure, so the wording is testable ─────────────────────────────

export function trackingFact(lastEventAt: string | null | undefined, now = Date.now()): FactPart[] {
  if (!lastEventAt) return [t('Waiting for the first event')]
  const secs = Math.max(0, (now - Date.parse(lastEventAt)) / 1000)
  if (secs >= 3 * DAY)
    return [
      {
        tone: 'attention',
        text: t('No events in {floor} days', { floor: Math.floor(secs / DAY) }),
      },
    ]
  return [{ tone: 'live', text: t('Receiving events') }, formatRelativeTime(secs)]
}

/** ponytail: counts only; "1,204 conversions in 30 days" needs a stats query per goal. */
export function goalsFact(goals: { archived: boolean }[]): FactPart[] {
  const active = goals.filter((g) => !g.archived).length
  const archived = goals.length - active
  if (goals.length === 0) return [t('None yet')]
  return [
    t('{count} active', { count: active }),
    ...(archived ? [t('{count} archived', { count: archived })] : []),
  ]
}

/** A collection's size; "None yet" when empty (one vocabulary for none, design-system D3). */
export const countFact = (
  n: number,
  key: '{count} alerts' | '{count} reports' | '{count} channels',
): FactPart[] => [n ? t(key, { count: n }) : t('None yet')]

const PRESET_NAMES: Record<string, string> = {
  standard: t('Standard'),
  cnil: t('CNIL exemption'),
  strict_eu: t('Strict EU'),
  custom: t('Custom'),
}

export function privacyFact(
  p: Pick<Privacy, 'retention_months' | 'respect_dnt'> & { preset?: string },
): FactPart[] {
  return [
    ...(p.preset ? [PRESET_NAMES[p.preset] ?? p.preset] : []),
    p.retention_months
      ? t('Data kept {retention_months} months', { retention_months: p.retention_months })
      : t('Data kept forever'),
    p.respect_dnt ? t('DNT/GPC honored') : t('DNT/GPC ignored'),
  ]
}

export function generalFact(site: Pick<Site, 'currency' | 'first_event_at'>): FactPart[] {
  const first = site.first_event_at
    ? t('first event {format}', {
        format: new Intl.DateTimeFormat(currentLocale().locale, { dateStyle: 'medium' }).format(
          new Date(site.first_event_at),
        ),
      })
    : t('no events yet')
  return [site.currency, first]
}

export function membersFact(
  members: Pick<Member, 'mfa' | 'disabled'>[],
  invited?: number,
): FactPart[] {
  const without = members.filter((m) => !m.mfa && !m.disabled).length
  return [
    t('{count} people', { count: members.length }),
    ...(invited ? [t('{count} invited', { count: invited })] : []),
    ...(without
      ? [
          {
            tone: 'attention' as const,
            text: t('{count} without 2-step verification', { count: without }),
          },
        ]
      : []),
  ]
}

export function serviceAccountsFact(sas: Pick<ServiceAccount, 'disabled'>[]): FactPart[] {
  if (sas.length === 0) return [t('None yet')]
  const disabled = sas.filter((s) => s.disabled).length
  return [
    t('{count} accounts', { count: sas.length }),
    ...(disabled ? [t('{count} disabled', { count: disabled })] : []),
  ]
}

export function policiesFact(p: Pick<Policy, 'mfa_required'>): FactPart[] {
  return p.mfa_required
    ? [{ tone: 'good', text: t('2-step verification required') }]
    : [t('2-step verification optional')]
}

export function securityFact(
  user: Pick<MeUser, 'totp' | 'passkeys'>,
  passkeys?: number,
  sessions?: number,
): FactPart[] {
  const on = user.totp || user.passkeys
  return [
    on ? { tone: 'good', text: t('2-step on') } : { tone: 'attention', text: t('2-step off') },
    ...(passkeys !== undefined ? [t('{count} passkeys', { count: passkeys })] : []),
    ...(sessions !== undefined ? [t('{count} sessions', { count: sessions })] : []),
  ]
}

export function tokensFact(tokens: Pick<Token, 'expires_at'>[], now = Date.now()): FactPart[] {
  if (tokens.length === 0) return [t('None yet')]
  const days = tokens
    .map((item) => (item.expires_at ? (Date.parse(item.expires_at) - now) / 1000 / DAY : Infinity))
    .filter((d) => d >= 0 && d <= 14)
  const soon =
    days.length === 1
      ? t('1 expires in {count} days', { count: Math.max(1, Math.ceil(days[0] ?? 0)) })
      : t('{length} expire within 14 days', { length: days.length })
  return [
    t('{count} tokens', { count: tokens.length }),
    ...(days.length ? [{ tone: 'attention' as const, text: soon }] : []),
  ]
}

export function appsFact(grants: { client_name: string }[]): FactPart[] {
  const names = [...new Set(grants.map((g) => g.client_name))]
  return [names.length ? names.join(', ') : t('None yet')]
}

export function preferencesFact(
  theme: ThemePreference,
  density: Density,
  region: string,
): FactPart[] {
  const item = { system: t('System theme'), light: t('Light theme'), dark: t('Dark theme') }[theme]
  const lang = uiLanguage()
  const name = new Intl.DisplayNames([lang], { type: 'language' }).of(lang) ?? lang
  return [
    item,
    density === 'compact' ? t('Compact') : t('Comfortable'),
    region ? `${name} (${region})` : name,
  ]
}

/** §3 T1: "Sign in with your account" for token sign-ins; the row stays a link. */
export const NO_ACCESS: Record<'session' | 'perm', FactPart[]> = {
  session: [t('Sign in with your account')],
  perm: [t('Needs admin access')],
}

// ── The page ─────────────────────────────────────────────────────────────────────────────────

/** A fact that needs the reader: ⚠ or ✕ (v3 D4). */
export const needsAttention = (fact: FactPart[] | undefined) =>
  fact?.some((p) => typeof p !== 'string' && (p.tone === 'attention' || p.tone === 'broken')) ??
  false

/** Inside "Needs attention": a row renders only when its fact needs attention. */
const AttentionOnly = createContext(false)

/**
 * /settings at every width (settings.md §3 T1, v3 D4): "Needs attention" (only ⚠/✕ rows; absent
 * when there are none), then one card per scope in one stack: site, org, You.
 */
export function SettingsOverviewPage() {
  const site = useCurrentSite()
  const access = usePaneAccess()
  const me = useMe().data
  const org = useCurrentOrg()
  const groups = settingsGroups(site, access)
  const role = org?.role ? lower(roleLabel(org.role)) : undefined
  const context: Record<string, string | undefined> = {
    site: site ? `${site.domain} · ${site.timezone || 'UTC'}` : undefined,
    org: role
      ? /^[aeiou]/.test(role)
        ? t('you are an {role}', { role })
        : t('you are a {role}', { role })
      : undefined,
    you: access?.session
      ? me?.user?.email
      : me?.token_name && t('token “{token_name}”', { token_name: me.token_name }),
    instance: t('you are an instance admin'),
    adnek: t('self-hosted'),
  }
  const shown = groups.filter((g) => g.id !== 'site' || site)
  // Every pane the principal sees, section members included: any of them can need attention.
  const panes = visiblePanes(site, access).filter((p) => shown.some((g) => g.id === p.group))
  // UX-09: the overview is a status page, not a second copy of the ledger: per scope only the
  // facts worth a glance (tracking, privacy, people, sign-in). Rows listed under Needs attention
  // are not repeated below.
  const card = (id: string) => {
    const g = shown.find((x) => x.id === id)
    const rows = panes.filter((p) => p.group === id && STATUS.includes(p.id))
    return (
      g &&
      rows.length > 0 && (
        // A card whose rows all moved to Needs attention would hold only its context line: hidden.
        <OverviewGroup
          key={g.id}
          name={g.label}
          context={context[g.id]}
          className="hidden has-[li]:block"
        >
          {rows.map((p) => (
            <PaneRow key={p.id} pane={p} access={access} site={site} />
          ))}
        </OverviewGroup>
      )
    )
  }
  return (
    <SettingsOverview
      title={t('Settings')}
      lede={
        site
          ? t(
              'Everything that changes how {name} is tracked, who can see it, and how adnek looks for you.',
              { name: site.name },
            )
          : t(
              'Everything that changes how your websites and apps are tracked, who can see them, and how adnek looks for you.',
            )
      }
      attention={
        // Hidden until a row renders (the rows' queries decide); no extra state or fetches.
        <AttentionOnly.Provider value>
          <OverviewGroup name={t('Needs attention')} className="hidden has-[li]:block">
            {panes.map((p) => (
              <PaneRow key={p.id} pane={p} access={access} site={site} />
            ))}
          </OverviewGroup>
        </AttentionOnly.Provider>
      }
      cards={[card('site'), card('org'), card('you')]}
    />
  )
}

function PaneRow({ pane, access, site }: { pane: SettingsPane; access?: PaneAccess; site?: Site }) {
  const only = useContext(AttentionOnly)
  if (!access) return only ? null : <FactRow pane={pane.id} label={pane.label} loading />
  const block = paneBlock(pane, access)
  if (block)
    return only ? null : <FactRow pane={pane.id} label={pane.label} fact={NO_ACCESS[block]} />
  const Row = ROWS[pane.id]
  if (Row) return <Row site={site} />
  return only ? null : <FactRow pane={pane.id} label={pane.label} />
}

type RowProps = { site?: Site }
const row = (id: SettingsPane['id'], fact: FactPart[] | undefined) => (
  <PaneFact id={id} fact={fact} />
)

/** The status rows of the overview cards (UX-09). */
const STATUS: SettingsPane['id'][] = [
  'general',
  'tracking',
  'privacy',
  'members',
  'policies',
  'security',
]

function PaneFact({ id, fact }: { id: SettingsPane['id']; fact: FactPart[] | undefined }) {
  const only = useContext(AttentionOnly)
  if (only !== needsAttention(fact)) return null
  return <FactRow pane={id} label={paneById(id)?.label ?? id} fact={fact} loading={!fact} />
}

// One component per row, so each fact's query runs only where the principal may use the pane.

function GeneralRow({ site }: RowProps) {
  const d = useSiteDetail(site?.id).data ?? site
  return row('general', d && generalFact(d))
}
function TrackingRow({ site }: RowProps) {
  const d = useSiteDetail(site?.id).data
  return row('tracking', d && trackingFact(d.last_event_at))
}
function GoalsRow({ site }: RowProps) {
  const g = useGoals(site?.id).data
  return row('goals', g && goalsFact(g))
}
function AlertsRow({ site }: RowProps) {
  const a = useAlerts(site?.id).data
  return row('alerts', a && countFact(a.length, '{count} alerts'))
}
function ReportsRow() {
  const r = useReports(useCurrentOrg()?.id).data
  return row('reports', r && countFact(r.length, '{count} reports'))
}
function ChannelsRow() {
  const c = useChannels(useCurrentOrg()?.id).data
  return row('channels', c && countFact(c.channels?.length ?? 0, '{count} channels'))
}
function PrivacyRow({ site }: RowProps) {
  const p = usePrivacy(site?.id).data
  return row('privacy', p && privacyFact(p))
}
function MembersRow() {
  const org = useCurrentOrg()
  const members = useMembers(org?.id).data
  const invites = useInvitations(org?.id, holds(org?.permissions ?? [], 'members:manage')).data
  return row('members', members && membersFact(members, invites?.length))
}
function ServiceAccountsRow() {
  const sas = useServiceAccounts(useCurrentOrg()?.id).data
  return row('service-accounts', sas && serviceAccountsFact(sas))
}
function PoliciesRow() {
  const p = usePolicy(useCurrentOrg()?.id).data
  return row('policies', p && policiesFact(p))
}
function ProfileRow() {
  const user = useMe().data?.user
  return row(
    'profile',
    user && [
      user.email,
      ...(user.email_verified ? [] : [{ tone: 'attention' as const, text: t('Not verified') }]),
    ],
  )
}
function SecurityRow() {
  const user = useMe().data?.user
  const passkeys = usePasskeys().data
  const sessions = useSessions().data
  return row('security', user && securityFact(user, passkeys?.length, sessions?.length))
}
function TokensRow() {
  const item = useMyTokens().data
  return row('tokens', item && tokensFact(item))
}
function AppsRow() {
  const g = useMyOAuthGrants().data
  return row('apps', g && appsFact(g))
}
function PreferencesRow() {
  const theme = useThemePreference()
  const density = useDensity()
  return row('preferences', preferencesFact(theme, density, localeSettings().region))
}
function AboutRow() {
  return row('about', [`Version ${VERSION}`])
}

const ROWS: Partial<Record<SettingsPane['id'], ComponentType<RowProps>>> = {
  general: GeneralRow,
  tracking: TrackingRow,
  goals: GoalsRow,
  alerts: AlertsRow,
  privacy: PrivacyRow,
  members: MembersRow,
  'service-accounts': ServiceAccountsRow,
  policies: PoliciesRow,
  reports: ReportsRow,
  channels: ChannelsRow,
  profile: ProfileRow,
  security: SecurityRow,
  tokens: TokensRow,
  apps: AppsRow,
  preferences: PreferencesRow,
  about: AboutRow,
}
