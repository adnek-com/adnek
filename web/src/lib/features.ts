import { useQuery, useQueryClient } from '@tanstack/react-query'
import { Globe, Layers, LayoutGrid, type LucideIcon, Smartphone } from 'lucide-react'
import { useState } from 'react'
import { useMe } from '@/features/iam/api'
import { api, type Site, unwrap } from '@/lib/api/client'
import { t } from '@/lib/i18n'

/** Features: optional report areas a site switches on or off. */
export type FeatureId =
  | 'ecommerce'
  | 'subscriptions'
  | 'funnels'
  | 'behavior'
  | 'performance'
  | 'errors'
  | 'internal_search'
  | 'content'
  | 'forms'
  | 'media'
  | 'heatmaps'
  | 'insights'
  | 'app'
  | 'recordings'

export interface FeatureDef {
  id: FeatureId
  label: string
  /** One line in the Features pane: what turns on. */
  description: string
  /** Switching it changes the generated snippet (Settings › Tracking). */
  snippet?: string
}

/** Display order of the Features pane (= the API's). */
export const FEATURES: FeatureDef[] = [
  {
    id: 'ecommerce',
    label: t('Ecommerce'),
    description: t('Sales, products, categories and orders.'),
  },
  {
    id: 'subscriptions',
    label: t('Subscriptions'),
    description: t('New subscriptions, trials, MRR and churn per plan, under Conversions.'),
  },
  {
    id: 'funnels',
    label: t('Funnels'),
    description: t('Step-by-step conversion paths under Conversions.'),
  },
  {
    id: 'behavior',
    label: t('Behavior'),
    description: t(
      'Transitions and engagement; time-on-page heartbeat and scroll depth in the snippet.',
    ),
    snippet: 'data-heartbeat',
  },
  {
    id: 'performance',
    label: t('Performance'),
    description: t('Web Vitals of real visits (LCP, INP, CLS).'),
    snippet: 'data-vitals',
  },
  {
    id: 'errors',
    label: t('Errors'),
    description: t('Browser and server errors, grouped by cause.'),
    snippet: 'data-errors',
  },
  {
    id: 'internal_search',
    label: t('Internal search'),
    description: t('Keywords visitors search for on the website or in the app.'),
  },
  {
    id: 'content',
    label: t('Content tracking'),
    description: t('Views and clicks of marked banners and teasers.'),
    snippet: 'data-content',
  },
  {
    id: 'forms',
    label: t('Form analytics'),
    description: t(
      'Starts, submissions and the field where visitors give up; never what they type.',
    ),
    snippet: 'data-forms',
  },
  {
    id: 'media',
    label: t('Media analytics'),
    description: t('Plays, completion and time watched of videos, audio, YouTube and Vimeo.'),
    snippet: 'data-media',
  },
  {
    id: 'heatmaps',
    label: t('Heatmaps'),
    description: t(
      'Clicks, mouse moves and scroll reach of a sample of page loads, under Behavior.',
    ),
    snippet: 'data-heatmaps',
  },
  {
    id: 'insights',
    label: t('Insights'),
    description: t('What changed since the previous period.'),
  },
  {
    id: 'app',
    label: t('App'),
    description: t('Versions, installs and crashes of a mobile app.'),
  },
  {
    id: 'recordings',
    label: t('Recordings'),
    description: t(
      'Replays of sampled visits of visitors who consent, inputs masked (websites). Stored only while on.',
    ),
    snippet: 'data-recordings',
  },
]

export const featureById = (id: FeatureId) => FEATURES.find((m) => m.id === id) as FeatureDef

/** What a site is (terminology.md §2): the kind sets its noun, fields and URLs; it never changes. */
export type SiteKind = 'website' | 'app' | 'group'
type KindSource = { kind?: SiteKind }

export const siteKind = (site?: KindSource): SiteKind => site?.kind ?? 'website'

/** The item noun by kind: "Website", "App", "Group". */
export const kindLabel = (site?: KindSource): string =>
  ({ website: t('Website'), app: t('App'), group: t('Group') })[siteKind(site)]

/**
 * The name of the list of everything a person reads: "All websites and apps" only when the automatic
 * All group is readable (terminology.md D4), else "Websites and apps" (someone who reads some of them).
 */
export const scopeLabel = (sites?: { all?: boolean }[]) =>
  sites?.some((s) => s.all) ? t('All websites and apps') : t('Websites and apps')

/** Websites and apps only, no groups: what "All websites and apps · n" counts and groups contain. */
export const trackedSites = <S extends KindSource>(sites: S[] | undefined): S[] =>
  (sites ?? []).filter((s) => siteKind(s) !== 'group')

/** The kind's icon (switcher trigger, settings head); All websites and apps has the switcher entry's grid. */
export const kindIcon = (site?: KindSource & { all?: boolean }): LucideIcon =>
  site?.all ? LayoutGrid : { website: Globe, app: Smartphone, group: Layers }[siteKind(site)]

/** Purpose presets of "Add website": they seed the features once and are not stored. */
export type PresetId = 'blog' | 'shop' | 'saas' | 'landing'

export interface PresetDef {
  id: PresetId
  label: string
  description: string
}

/** The backend seeds each preset's features (internal/sites); the descriptions say which. */
export const PRESETS: PresetDef[] = [
  {
    id: 'blog',
    label: t('Blog or content'),
    description: t('Traffic, behavior, internal search and insights.'),
  },
  {
    id: 'shop',
    label: t('Online shop'),
    description: t('Adds ecommerce, funnels and Web Vitals.'),
  },
  {
    id: 'saas',
    label: t('Web app or SaaS'),
    description: t(
      'Adds funnels, Web Vitals and errors. User IDs need “Keep user IDs” in Privacy, a server key and consent.',
    ),
  },
  {
    id: 'landing',
    label: t('Landing pages'),
    description: t('Adds funnels; sources come first.'),
  },
]

export type NavGroupId =
  | 'traffic'
  | 'behavior'
  | 'conversions'
  | 'ecommerce'
  | 'app'
  | 'explore'
  | 'bots'

/**
 * Navigation groups open by default, from the kind and the features (the group holding the current
 * page is always open): apps lead with App, shops with sales, funnels with conversions.
 */
export function defaultOpenGroups(site?: KindSource & Pick<Site, 'features'>): NavGroupId[] {
  if (!site) return ['traffic', 'behavior']
  if (siteKind(site) === 'app') return ['app', 'traffic']
  if (hasFeature(site, 'ecommerce')) return ['conversions', 'ecommerce']
  if (hasFeature(site, 'funnels')) return ['traffic', 'conversions']
  return ['traffic', 'behavior']
}

/**
 * Whether a feature is on for the website, app or group (a group, All websites and apps included,
 * has its own features in Settings › Features).
 */
export const hasFeature = (
  site: (KindSource & Pick<Site, 'features'>) | undefined,
  id: FeatureId,
): boolean => !site || (site.features ?? []).includes(id)

/** First path segment under /sites/<id>/ → the feature whose report it is (core areas have none). */
const PATH_FEATURE: Record<string, FeatureId> = {
  ecommerce: 'ecommerce',
  subscriptions: 'subscriptions',
  funnels: 'funnels',
  transitions: 'behavior',
  paths: 'behavior',
  engagement: 'behavior',
  performance: 'performance',
  errors: 'errors',
  insights: 'insights',
  search: 'internal_search',
  content: 'content',
  forms: 'forms',
  media: 'media',
  heatmaps: 'heatmaps',
  app: 'app',
}

/** The feature a site report path belongs to, if any. */
export const featureOfPath = (pathname: string): FeatureId | undefined =>
  PATH_FEATURE[pathname.match(/^\/sites\/\d+\/([^/]+)/)?.[1] ?? '']

/** An app: screens are pageviews with app:// URLs (mobile-apps.md §5). */
export const isAppSite = (site?: KindSource): boolean => siteKind(site) === 'app'

/**
 * Websites say errors where apps say exceptions and crashes (errors.md §10): Errors, Unhandled, Error-free visits.
 * By metric id, so catalog names are covered too; undefined where the catalog or local label stands.
 */
export function errorMetricLabel(metric: string, site?: KindSource): string | undefined {
  if (!site || siteKind(site) !== 'website') return undefined
  if (metric === 'exceptions') return t('Errors')
  if (metric === 'crashes') return t('Unhandled')
  if (metric === 'crash_free_visits') return t('Error-free visits')
  return undefined
}

let screenWords: Map<string, string> | undefined

/**
 * App sites say "screen" where websites say "page" (mobile-apps.md §2): same reports, other
 * nouns. Maps an already translated label; anything else passes through unchanged.
 */
export function screenLabel(label: string, site?: KindSource): string {
  if (!isAppSite(site)) return label
  screenWords ??= new Map([
    [t('Pages'), t('Screens')],
    [t('Pageviews'), t('Screen views')],
    [t('Entry pages'), t('Entry screens')],
    [t('Exit pages'), t('Exit screens')],
    [t('Titles'), t('Screen names')],
    [t('Hosts'), t('App IDs')],
    [t('Page'), t('Screen')],
    [t('Entry page'), t('Entry screen')],
    [t('Exit page'), t('Exit screen')],
    [t('Page title'), t('Screen name')],
    [t('Host'), t('App ID')],
    [t('Avg. time on page'), t('Avg. time on screen')],
    [t('Total with a pageview'), t('Total with a screen view')],
    [t('Search pages…'), t('Search screens…')],
    [t('From the entry page'), t('From the entry screen')],
    [t('From a page'), t('From a screen')],
    [t('To a page'), t('To a screen')],
    [t('End page'), t('End screen')],
    [t('Page sequences, step by step'), t('Screen sequences, step by step')],
    [t('Error group'), t('Crash group')],
  ])
  return screenWords.get(label) ?? label
}

/** An area (or Overview card) with its title and tab labels in the site's nouns. */
export const screenArea = <A extends { label: string; tabs: { label: string }[] }>(
  area: A,
  site?: KindSource,
): A =>
  isAppSite(site)
    ? {
        ...area,
        label: screenLabel(area.label, site),
        tabs: area.tabs.map((x) => ({ ...x, label: screenLabel(x.label, site) })),
      }
    : area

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
 * Open state of a ledger group: the user's choice per kind and group
 * (server-side, so it follows them; localStorage only as an instant cache against flicker), else the
 * default from the kind and features. `pinned` (the group holds the current page, or a filter is typed) forces it open.
 */
export function useNavGroup(
  group: NavGroupId,
  site: (KindSource & Pick<Site, 'features'>) | undefined,
  pinned = false,
): [open: boolean, toggle: () => void] {
  const key = `${siteKind(site)}:${group}`
  const qc = useQueryClient()
  const { session, prefs } = useNavPrefs()
  const [local, setLocal] = useState<Record<string, boolean>>({})
  const server = prefs.data?.nav_groups?.[key]
  const open = local[key] ?? server ?? readCache(key) ?? defaultOpenGroups(site).includes(group)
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
