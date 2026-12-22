import { useShell } from '@/components/layout/shell-context'
import { holds, useCurrentOrg, useMe } from '@/features/iam/api'
import { type Site, useSites } from '@/lib/api/client'
import { kindLabel, trackedSites } from '@/lib/features'
import { t } from '@/lib/i18n'
import { getLastSite, resolveSite } from '@/lib/last-site'

export interface SettingsPane {
  id:
    | 'apps'
    | 'approvals'
    | 'overview'
    | 'general'
    | 'features'
    | 'tracking'
    | 'keys'
    | 'store'
    | 'setup'
    | 'goals'
    | 'dimensions'
    | 'alerts'
    | 'webhooks'
    | 'privacy'
    | 'gdpr'
    | 'org-general'
    | 'members'
    | 'service-accounts'
    | 'policies'
    | 'sso'
    | 'org-tokens'
    | 'ai-access'
    | 'audit'
    | 'reports'
    | 'channels'
    | 'org-privacy'
    | 'custom-channels'
    | 'data-export'
    | 'profile'
    | 'security'
    | 'tokens'
    | 'apps'
    | 'preferences'
    | 'about'
    | 'instance-audit'
  label: string
  group: 'all' | 'site' | 'org' | 'you' | 'instance' | 'adnek'
  /** settings.md §3: T1 overview, T2 form (+ aside), T3 collection, T4 long form + section nav. */
  template: 'overview' | 'form' | 'collection' | 'long'
  /** Device preferences apply instantly; server-written panes save (settings.md §6). */
  model: 'instant' | 'read-only' | 'server'
  /** ⌘K search terms (aliases, settings.md §2.3). */
  keywords: string[]
  /** Usable only when the current org grants this permission (a UI hint; the API decides). */
  perm?: string
  /** Usable only with a browser sign-in (account endpoints are session only). */
  session?: boolean
  /** Not listed at all without `perm` (instead of the no-access state). */
  hideWithoutPerm?: boolean
  /** Instance admins only; never listed for anyone else. */
  instanceAdmin?: boolean
  /** Listed for apps only (store notifications). */
  appOnly?: boolean
  /** An org pane that only means something once a website or app exists (reports, alert channels). */
  needsSite?: boolean
  /**
   * UX-09: panes of one section share a single ledger row (the section's label, linking to its first
   * visible pane) and show the section's panes as tabs under the head row. Deep links stay per pane.
   */
  section?: SectionId
  /** The tab label inside its section, when shorter than the pane label. */
  tab?: string
}

export type SectionId =
  | 'org'
  | 'tracking'
  | 'notifications'
  | 'privacy'
  | 'members'
  | 'security'
  | 'account'
  | 'api'

/** Section labels (settings.md §2.1, ≤ 15 ledger rows). */
export const SECTION_LABELS: Record<SectionId, string> = {
  org: t('General'),
  tracking: t('Tracking'),
  notifications: t('Notifications'),
  privacy: t('Privacy'),
  members: t('Members'),
  security: t('Security'),
  account: t('Account'),
  api: t('API & apps'),
}

/**
 * settings.md §2.1: built panes only (D3), grouped by whose setting it is. Panes the principal
 * can't use stay listed and render the no-access state. Deep links: /settings/<id>; the overview is
 * /settings.
 */
export const SETTINGS_PANES: SettingsPane[] = [
  {
    id: 'overview',
    label: t('All settings'),
    group: 'all',
    template: 'overview',
    model: 'read-only',
    keywords: ['Administration', 'Preferences', 'Settings'],
  },
  {
    id: 'general',
    label: t('General'),
    group: 'site',
    template: 'form',
    model: 'server',
    keywords: ['Site', 'Domain', 'Time zone', 'Currency', 'Rename site', 'Delete website'],
  },
  {
    // the site's feature modules and site type.
    id: 'features',
    label: t('Features'),
    group: 'site',
    template: 'form',
    model: 'server',
    keywords: [
      'Modules',
      'Ecommerce',
      'Funnels',
      'Behavior',
      'Performance',
      'Web Vitals',
      'Internal search',
      'Content tracking',
      'Insights',
      'Site type',
      'Profile',
    ],
  },
  {
    id: 'tracking',
    section: 'tracking',
    label: t('Tracking & snippets'),
    // A first tab never repeats the section title (the h1).
    tab: t('Installation'),
    group: 'site',
    template: 'form',
    model: 'read-only',
    keywords: ['Tracking code', 'Snippet', 'Install', 'Script', 'Opt-out'],
  },
  {
    id: 'keys',
    section: 'tracking',
    label: t('Publishable keys'),
    tab: t('Keys'),
    group: 'site',
    template: 'collection',
    model: 'server',
    keywords: ['Publishable key', 'Key', 'adkw', 'Allowed origins', 'Revoke key', 'SDK key'],
  },
  {
    id: 'store',
    section: 'tracking',
    label: t('Store notifications'),
    tab: t('Stores'),
    group: 'site',
    template: 'collection',
    model: 'server',
    appOnly: true,
    keywords: [
      'App Store Server Notifications',
      'Google Play',
      'Real-time developer notifications',
      'Pub/Sub',
      'Subscriptions',
      'In-app purchases',
    ],
  },
  {
    // U-04: one place with the state of a multi-host setup; each item links to the pane that sets it.
    id: 'setup',
    section: 'tracking',
    label: t('Setup checklist'),
    group: 'site',
    template: 'form',
    model: 'read-only',
    keywords: [
      'Checklist',
      'Subdomains',
      'Allowed hosts',
      'Tracking host',
      'Consent',
      'User IDs',
      'Dropped events',
      'No data',
    ],
  },
  {
    id: 'goals',
    label: t('Goals'),
    group: 'site',
    template: 'collection',
    model: 'server',
    keywords: ['Conversions', 'Objectives', 'Revenue'],
  },
  {
    id: 'dimensions',
    section: 'tracking',
    label: t('Custom dimensions'),
    group: 'site',
    template: 'collection',
    model: 'server',
    keywords: ['Custom variables', 'Custom properties', 'Props', 'dimensionN', 'Visit scope'],
  },
  {
    id: 'alerts',
    section: 'notifications',
    label: t('Alerts'),
    group: 'site',
    template: 'collection',
    model: 'server',
    keywords: ['Notifications', 'Thresholds', 'New alert', 'Slack', 'Teams', 'Webhook'],
  },
  {
    id: 'webhooks',
    section: 'notifications',
    label: t('Webhooks'),
    group: 'site',
    template: 'collection',
    model: 'server',
    keywords: [
      'Event webhooks',
      'Goal reached',
      'Orders',
      'Zapier',
      'CRM',
      'Slack',
      'Integrations',
    ],
  },
  {
    id: 'privacy',
    section: 'privacy',
    label: t('Privacy'),
    tab: t('Rules'),
    group: 'site',
    template: 'form',
    model: 'server',
    keywords: [
      'Data retention',
      'Do Not Track',
      'GPC',
      'Exclude IP',
      'Allowed hosts',
      'GDPR',
      'Compliance preset',
      'Consent',
      'CNIL',
    ],
  },
  {
    id: 'gdpr',
    section: 'privacy',
    label: t('GDPR tools'),
    group: 'site',
    template: 'form',
    model: 'server',
    keywords: ['Data subject', 'Right to erasure', 'Delete visitor', 'Export visitor', 'DSAR'],
    perm: 'privacy:gdpr',
  },
  {
    id: 'org-general',
    section: 'org',
    label: t('General'),
    tab: t('Organization'),
    group: 'org',
    template: 'form',
    model: 'server',
    keywords: [
      'Organization',
      'Organization name',
      'Rename organization',
      'Delete organization',
      'Trash',
      'Restore website',
    ],
    perm: 'org:read',
  },
  {
    // "Recognize visitors across websites and apps" (privacy-and-compliance.md §5).
    id: 'org-privacy',
    label: t('Privacy'),
    group: 'org',
    template: 'form',
    model: 'server',
    keywords: [
      'Recognize visitors across websites and apps',
      'Cross-site visitors',
      'Shared visitor identity',
      'Journeys',
      'Data controller',
      'Website groups',
    ],
    perm: 'org:read',
  },
  {
    // Ordered rules that name visits' custom channel (custom_channel), first match wins.
    id: 'custom-channels',
    section: 'org',
    label: t('Custom channels'),
    group: 'org',
    template: 'collection',
    model: 'server',
    keywords: [
      'Channel groupings',
      'Channel rules',
      'Attribution',
      'UTM',
      'Influencer',
      'Paid social',
    ],
    perm: 'org:read',
  },
  {
    // The daily raw data export to the org's S3-compatible bucket (data-export.md).
    id: 'data-export',
    label: t('Data export'),
    group: 'org',
    template: 'form',
    model: 'server',
    keywords: [
      'Raw data',
      'Warehouse',
      'S3',
      'Bucket',
      'BigQuery',
      'Snowflake',
      'NDJSON',
      'Export events',
    ],
    perm: 'org:manage',
    hideWithoutPerm: true,
  },
  {
    id: 'members',
    section: 'members',
    label: t('Members'),
    tab: t('People'),
    group: 'org',
    template: 'collection',
    model: 'server',
    keywords: [
      'Users',
      'Roles',
      'Permissions',
      'Invite',
      'Invitations',
      'Team',
      'Remove member',
      'Site access',
    ],
    perm: 'members:read',
  },
  {
    id: 'service-accounts',
    section: 'members',
    label: t('Service accounts'),
    group: 'org',
    template: 'collection',
    model: 'server',
    keywords: ['Service tokens', 'CI', 'Integrations', 'AI agents', 'Bots'],
    perm: 'service_accounts:manage',
  },
  {
    id: 'policies',
    section: 'security',
    tab: t('Policies'),
    label: t('Security policies'),
    group: 'org',
    template: 'form',
    model: 'server',
    keywords: [
      'Require two-step verification',
      'MFA',
      '2FA',
      'Session timeout',
      'Token lifetime',
      'MCP',
    ],
    perm: 'members:manage',
  },
  {
    // OIDC connection, verified domains, "Require single sign-on".
    id: 'sso',
    section: 'security',
    label: t('Single sign-on'),
    group: 'org',
    template: 'form',
    model: 'server',
    keywords: [
      'SSO',
      'OIDC',
      'OpenID Connect',
      'SAML',
      'Entra ID',
      'Azure AD',
      'Okta',
      'Google Workspace',
      'Keycloak',
      'Domains',
      'JIT',
    ],
    perm: 'members:manage',
    session: true,
  },
  {
    id: 'org-tokens',
    section: 'members',
    tab: t('API tokens'),
    label: t('All API tokens'),
    group: 'org',
    template: 'collection',
    model: 'server',
    keywords: ['Organization tokens', 'Service tokens', 'Revoke token', 'PAT'],
    perm: 'tokens:manage',
    hideWithoutPerm: true,
  },
  {
    // MCP concept §6.8: connected apps, agents, their activity, Revoke all.
    id: 'ai-access',
    section: 'security',
    label: t('AI access'),
    group: 'org',
    template: 'form',
    model: 'server',
    keywords: [
      'MCP',
      'AI agents',
      'Connect an agent',
      'Claude',
      'Connected apps',
      'OAuth',
      'Revoke all',
      'Agent groups',
    ],
    perm: 'tokens:manage',
    hideWithoutPerm: true,
  },
  {
    id: 'audit',
    section: 'security',
    label: t('Audit log'),
    group: 'org',
    template: 'collection',
    model: 'read-only',
    keywords: ['Activity log', 'Security log', 'History', 'Who changed', 'Sign-ins', 'Export CSV'],
    perm: 'audit:read',
    hideWithoutPerm: true,
  },
  {
    id: 'reports',
    section: 'notifications',
    label: t('Scheduled reports'),
    group: 'org',
    template: 'collection',
    model: 'server',
    keywords: ['Email reports', 'Digest', 'Weekly report', 'New scheduled report', 'CSV'],
    perm: 'org:read',
    needsSite: true,
  },
  {
    id: 'channels',
    section: 'notifications',
    tab: t('Channels'),
    label: t('Notification channels'),
    group: 'org',
    template: 'collection',
    model: 'server',
    keywords: ['Slack', 'Microsoft Teams', 'Webhook', 'Notifications', 'Signing secret'],
    perm: 'org:read',
    needsSite: true,
  },
  {
    id: 'profile',
    section: 'account',
    label: t('Profile'),
    group: 'you',
    template: 'form',
    model: 'server',
    keywords: ['Name', 'Email', 'Account'],
    session: true,
  },
  {
    id: 'security',
    section: 'account',
    label: t('Sign-in & security'),
    group: 'you',
    template: 'long',
    model: 'server',
    keywords: [
      'Security',
      'Password',
      'Passkeys',
      'Two-step verification',
      '2FA',
      'Authenticator',
      'Recovery codes',
      'Sessions',
      'Sign out everywhere',
    ],
    session: true,
  },
  {
    id: 'tokens',
    section: 'api',
    label: t('API tokens'),
    group: 'you',
    template: 'collection',
    model: 'server',
    keywords: ['Personal access token', 'PAT', 'API key'],
    session: true,
  },
  {
    id: 'apps',
    section: 'api',
    label: t('Connected apps'),
    group: 'you',
    template: 'collection',
    model: 'server',
    keywords: ['OAuth', 'MCP', 'MCP clients', 'Claude', 'AI assistants', 'Disconnect app'],
    session: true,
  },
  {
    // MCP approvals and agent proposals waiting for me (MCP concept §6.7).
    id: 'approvals',
    section: 'api',
    label: t('Approvals'),
    group: 'you',
    template: 'collection',
    model: 'server',
    keywords: ['Approve', 'Proposals', 'Agent inbox', 'MCP', 'AI agents', 'Confirm change'],
    session: true,
  },
  {
    id: 'preferences',
    label: t('Preferences'),
    group: 'you',
    template: 'form',
    model: 'instant',
    keywords: [
      'Appearance',
      'Theme',
      'Dark mode',
      'Light mode',
      'Density',
      'Language',
      'Locale',
      'Region format',
      'Keyboard',
      'Shortcuts',
    ],
  },
  {
    id: 'instance-audit',
    label: t('Audit log'),
    group: 'instance',
    template: 'collection',
    model: 'read-only',
    keywords: [
      'Instance audit log',
      'All organizations',
      'Activity log',
      'Instance admin',
      'Export CSV',
    ],
    session: true,
    instanceAdmin: true,
    hideWithoutPerm: true,
  },
  {
    id: 'about',
    label: t('About'),
    group: 'adnek',
    template: 'form',
    model: 'read-only',
    keywords: ['Version', 'License', 'API', 'MCP', 'Docs'],
  },
]

export const paneById = (id: string) => SETTINGS_PANES.find((p) => p.id === id)

/** settings.md §2.2: old pane ids keep working. */
export const PANE_REDIRECTS: Record<
  string,
  { pane: SettingsPane['id']; hash?: string; search?: Record<string, string> }
> = {
  invitations: { pane: 'members', search: { status: 'invited' } },
  appearance: { pane: 'preferences', hash: 'appearance' },
  language: { pane: 'preferences', hash: 'language' },
  keyboard: { pane: 'preferences', hash: 'keyboard' },
  'site-groups': { pane: 'org-privacy' },
}

export interface PaneAccess {
  /** Permissions in the current org. */
  perms: readonly string[]
  session: boolean
  orgName?: string
  /** users.is_instance_admin (GET /me). */
  instanceAdmin?: boolean
  /** Websites and apps in the current org (groups not counted); undefined while loading. */
  siteCount?: number
}

/** Why the principal can't use a pane: a token sign-in, a missing permission, or nothing. */
export function paneBlock(p: SettingsPane, access?: PaneAccess): 'session' | 'perm' | undefined {
  if (p.session && !access?.session) return 'session'
  if (p.perm && !(access && holds(access.perms, p.perm))) return 'perm'
  if (p.instanceAdmin && !access?.instanceAdmin) return 'perm'
  return undefined
}

/**
 * The ledger's settings groups: the current site's name, the organization (hidden when the
 * principal holds no permission there), You, Instance (instance admins only), adnek. Every built pane
 * stays listed (D3).
 */
export function settingsGroups(site?: Site, access?: PaneAccess) {
  return [
    // `kind` names the level next to the name (ledger head), so "Demo shop" and "Demo" read as website and org.
    {
      id: 'site',
      label: site?.name ?? t('Website or app'),
      kind: site?.name ? kindLabel(site) : undefined,
    },
    {
      id: 'org',
      label: access?.orgName ?? t('Organization'),
      kind: access?.orgName ? t('Organization') : undefined,
    },
    { id: 'you', label: t('You') },
    { id: 'instance', label: t('Instance') },
    { id: 'adnek', label: 'adnek' },
  ]
    .filter((g) => g.id !== 'org' || (access?.perms.length ?? 0) > 0)
    .map((g) => ({
      ...g,
      panes: visiblePanes(site, access).filter(
        (p) =>
          p.group === g.id &&
          // UX-09: one row per section, held by its first visible pane.
          (!p.section || sectionPanes(p.section, site, access)[0]?.id === p.id),
      ),
    }))
    .filter((g) => g.panes.length > 0)
}

/**
 * The panes the principal sees listed (no hidden ones; groups only General and Features). Nothing to
 * configure is not listed: no site panes without a website or app, no cross-site recognition below two.
 */
/** Site panes, and org panes about websites and apps: nothing to configure while there is none. */
export const needsSite = (p: SettingsPane) => p.group === 'site' || Boolean(p.needsSite)

export function visiblePanes(site?: Site, access?: PaneAccess) {
  const count = access?.siteCount
  return SETTINGS_PANES.filter(
    (p) =>
      !(p.hideWithoutPerm && paneBlock(p, access)) &&
      !(p.appOnly && site?.kind !== 'app') &&
      !(needsSite(p) && count === 0) &&
      !(p.id === 'org-privacy' && count !== undefined && count < 2) &&
      // A group is never tracked: only its General, Features and Setup checklist (its members) panes apply.
      !(
        site?.kind === 'group' &&
        p.group === 'site' &&
        !['general', 'features', 'setup'].includes(p.id)
      ),
  )
}

/** A section's visible panes in order: its tabs. */
export function sectionPanes(section: SectionId, site?: Site, access?: PaneAccess) {
  return visiblePanes(site, access).filter((p) => p.section === section)
}

/** The ledger row label of a pane: its section's when it holds one. */
export const rowLabel = (p: SettingsPane) => (p.section ? SECTION_LABELS[p.section] : p.label)

/** Which panes the signed-in principal can use (from GET /me). */
export function usePaneAccess(): PaneAccess | undefined {
  const me = useMe().data
  const org = useCurrentOrg()
  const sites = useSites().data
  if (!me) return undefined
  return {
    perms: org?.permissions ?? [],
    session: me.credential_type === 'session',
    orgName: org?.name,
    instanceAdmin: me.user?.instance_admin ?? false,
    siteCount: sites && trackedSites(sites).length,
  }
}

/** The site the site panes act on: the shell's, else the last viewed, else the first. */
export function useCurrentSite(): Site | undefined {
  const sites = useSites()
  const shell = useShell()
  return shell?.site ?? resolveSite(sites.data ?? [], getLastSite(), true)
}

const LAST_PANE = 'adnek_settings_pane'

/** ⌘, target: the last viewed pane (old ids map to their new pane), else the overview. */
export function lastPane(): SettingsPane['id'] {
  try {
    const id = localStorage.getItem(LAST_PANE) ?? ''
    return paneById(PANE_REDIRECTS[id]?.pane ?? id)?.id ?? 'overview'
  } catch {
    return 'overview'
  }
}

export function rememberPane(id: string): void {
  try {
    localStorage.setItem(LAST_PANE, id)
  } catch {
    // Storage blocked: ⌘, opens the overview.
  }
}

/** UI hint only (the API decides); optimistic while /me loads, so editors don't flash read-only. */
export function useMayManage(perm: string): boolean {
  const access = usePaneAccess()
  return !access || holds(access.perms, perm)
}
