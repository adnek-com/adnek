import { useQuery, useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { useMe } from '@/features/iam/api'
import { api, type Site, unwrap } from '@/lib/api/client'
import { t } from '@/lib/i18n'

/** Feature modules: optional report areas a site switches on or off. */
export type ModuleId =
  | 'ecommerce'
  | 'funnels'
  | 'behavior'
  | 'performance'
  | 'search'
  | 'content'
  | 'insights'

export interface ModuleDef {
  id: ModuleId
  label: string
  /** One line in the Features pane: what turns on. */
  description: string
  /** Switching it changes the generated snippet (Settings › Tracking). */
  snippet?: string
}

/** Display order of the Features pane (= the API's). */
export const MODULES: ModuleDef[] = [
  {
    id: 'ecommerce',
    label: t('Ecommerce'),
    description: t('Sales, products, categories and orders.'),
  },
  {
    id: 'funnels',
    label: t('Funnels'),
    description: t('Step-by-step conversion paths under Conversions.'),
  },
  {
    id: 'behavior',
    label: t('Behavior'),
    description: t('Transitions and engagement; time-on-page heartbeat in the snippet.'),
    snippet: 'data-heartbeat',
  },
  {
    id: 'performance',
    label: t('Performance'),
    description: t('Web Vitals of real visits (LCP, INP, CLS).'),
    snippet: 'data-vitals',
  },
  {
    id: 'search',
    label: t('Site search'),
    description: t('Keywords visitors search for on the site.'),
  },
  {
    id: 'content',
    label: t('Content tracking'),
    description: t('Views and clicks of marked banners and teasers.'),
    snippet: 'data-content',
  },
  {
    id: 'insights',
    label: t('Insights'),
    description: t('What changed since the previous period.'),
  },
]

export const moduleById = (id: ModuleId) => MODULES.find((m) => m.id === id) as ModuleDef

export type ProfileId = 'website' | 'shop' | 'saas' | 'landing'
export type NavGroupId = 'traffic' | 'behavior' | 'conversions' | 'ecommerce' | 'explore'

export interface ProfileDef {
  id: ProfileId
  label: string
  description: string
  modules: ModuleId[]
  /** Navigation groups open by default (the group holding the current page is always open). */
  open: NavGroupId[]
}

/** Mirrors internal/sites/modules.go Profiles. */
export const PROFILES: ProfileDef[] = [
  {
    id: 'website',
    label: t('Website or blog'),
    description: t('Traffic, behavior, site search and insights.'),
    modules: ['behavior', 'search', 'insights'],
    open: ['traffic', 'behavior'],
  },
  {
    id: 'shop',
    label: t('Online shop'),
    description: t('Adds ecommerce, funnels and Web Vitals.'),
    modules: ['ecommerce', 'funnels', 'behavior', 'performance', 'search', 'insights'],
    open: ['conversions', 'ecommerce'],
  },
  {
    id: 'saas',
    label: t('SaaS or web app'),
    description: t('Adds funnels and Web Vitals; user IDs fit well.'),
    modules: ['funnels', 'behavior', 'performance', 'search', 'insights'],
    open: ['traffic', 'conversions'],
  },
  {
    id: 'landing',
    label: t('Landing pages or campaigns'),
    description: t('Adds funnels; sources come first.'),
    modules: ['funnels', 'behavior', 'search', 'insights'],
    open: ['traffic', 'conversions'],
  },
]

export const profileOf = (site?: Pick<Site, 'profile'>): ProfileDef =>
  PROFILES.find((p) => p.id === site?.profile) ?? (PROFILES[0] as ProfileDef)

/**
 * Whether a module is on for the site. A roll-up shows what its members can (its own groups decide),
 * so every module counts as on.
 */
export const hasModule = (
  site: Pick<Site, 'modules' | 'rollup'> | undefined,
  id: ModuleId,
): boolean => !site || Boolean(site.rollup) || (site.modules ?? []).includes(id)

/** First path segment under /sites/<id>/ → the module whose report it is (core areas have none). */
const PATH_MODULE: Record<string, ModuleId> = {
  ecommerce: 'ecommerce',
  funnels: 'funnels',
  transitions: 'behavior',
  engagement: 'behavior',
  performance: 'performance',
  insights: 'insights',
  search: 'search',
  content: 'content',
}

/** The module a site report path belongs to, if any. */
export const moduleOfPath = (pathname: string): ModuleId | undefined =>
  PATH_MODULE[pathname.match(/^\/sites\/\d+\/([^/]+)/)?.[1] ?? '']

const PREFS_KEY = ['me', 'preferences'] as const
const cacheKey = (k: string) => `adnek_nav_${k}`

function readCache(k: string): boolean | undefined {
  try {
    const v = localStorage.getItem(cacheKey(k))
    return v === 'open' ? true : v === 'closed' ? false : undefined
  } catch {
    return undefined
  }
}

function writeCache(k: string, open: boolean) {
  try {
    localStorage.setItem(cacheKey(k), open ? 'open' : 'closed')
  } catch {
    // Storage blocked: the server copy still applies after the next load.
  }
}

/** The signed-in user's server-side preferences (browser sessions only; tokens have none). */
function useNavPrefs() {
  const session = useMe().data?.credential_type === 'session'
  return {
    session,
    prefs: useQuery({
      queryKey: PREFS_KEY,
      queryFn: () => unwrap(api.GET('/api/v1/me/preferences')),
      enabled: session,
      staleTime: Number.POSITIVE_INFINITY,
      retry: false,
    }),
  }
}

/**
 * Open state of a ledger group: the user's choice per profile and group
 * (server-side, so it follows them; localStorage only as an instant cache against flicker), else the
 * profile's default. `pinned` (the group holds the current page, or a filter is typed) forces it open.
 */
export function useNavGroup(
  group: NavGroupId,
  site: Pick<Site, 'profile'> | undefined,
  pinned = false,
): [open: boolean, toggle: () => void] {
  const profile = profileOf(site)
  const key = `${profile.id}:${group}`
  const qc = useQueryClient()
  const { session, prefs } = useNavPrefs()
  const [local, setLocal] = useState<Record<string, boolean>>({})
  const server = prefs.data?.nav_groups?.[key]
  const open = local[key] ?? server ?? readCache(key) ?? profile.open.includes(group)
  if (server !== undefined && readCache(key) !== server) writeCache(key, server)
  const toggle = () => {
    const next = !open
    setLocal((l) => ({ ...l, [key]: next }))
    writeCache(key, next)
    if (!session) return
    qc.setQueryData(PREFS_KEY, (d: { nav_groups?: Record<string, boolean> } | undefined) => ({
      ...d,
      nav_groups: { ...d?.nav_groups, [key]: next },
    }))
    void api.PATCH('/api/v1/me/preferences', { body: { nav_groups: { [key]: next } } })
  }
  return [open || pinned, toggle]
}
