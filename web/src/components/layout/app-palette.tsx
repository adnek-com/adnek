import { useQueryClient } from '@tanstack/react-query'
import { useNavigate, useRouterState } from '@tanstack/react-router'
import {
  Activity,
  Bell,
  Bot,
  Bug,
  CalendarDays,
  ClipboardList,
  Code,
  Filter,
  Fingerprint,
  Keyboard,
  KeyRound,
  LayoutDashboard,
  LayoutGrid,
  Link2,
  LogOut,
  Mail,
  Monitor,
  Moon,
  MousePointerClick,
  PanelLeft,
  Play,
  Plus,
  Repeat,
  Rows3,
  Settings,
  ShieldCheck,
  ShoppingCart,
  Smartphone,
  Split,
  Sun,
  Target,
  UserPlus,
  Users,
  Video,
  Workflow,
} from 'lucide-react'
import { useState } from 'react'
import { CommandPalette, type PaletteItem } from '@/components/ui/command-palette'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { toast } from '@/components/ui/toast'
import { ECOMMERCE_VIEWS, type EcommerceView } from '@/features/ecommerce/ecommerce-api'
import { useCan } from '@/features/iam/api'
import { usePaneAccess, visiblePanes } from '@/features/settings/panes'
import { fetchSnippet } from '@/features/tracking/tracking-api'
import type { Site } from '@/lib/api/client'
import { AREAS } from '@/lib/areas'
import { copyText } from '@/lib/clipboard'
import { type FeatureId, hasFeature, kindIcon, scopeLabel, screenLabel } from '@/lib/features'
import { t } from '@/lib/i18n'
import { recentSites } from '@/lib/last-site'
import {
  clickShortcutTarget,
  SHORTCUTS,
  setSingleKeysEnabled,
  singleKeysEnabled,
} from '@/lib/shortcuts'
import { getDensity, getThemePreference, setDensity, setThemePreference } from '@/lib/theme'

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

/** §5.7 ⌘K: Go to (reports with Matomo aliases, sites, settings) and Actions. */
export function AppPalette({
  open,
  onOpenChange,
  sites,
  site,
  onShortcuts,
  onToggleLedger,
  ledgerHidden,
}: {
  open: boolean
  onOpenChange: (o: boolean) => void
  sites: Site[]
  site?: Site
  onShortcuts: () => void
  onToggleLedger: () => void
  ledgerHidden: boolean
}) {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const paneAccess = usePaneAccess()
  const canCreateSite = useCan('sites:create')
  const location = useRouterState({ select: (s) => s.location })
  const onSitePage = location.pathname.startsWith('/sites/') && site
  const siteId = site ? String(site.id) : undefined
  const keep = (s: Record<string, unknown>) => ({
    ...s,
    tab: undefined,
    sort: undefined,
    metric: undefined,
  })
  const range = (key: string) => () =>
    navigate({
      to: '.',
      search: ((s: Record<string, unknown>) => ({
        ...s,
        range: key === '30d' ? undefined : key,
        from: undefined,
        to: undefined,
      })) as never,
    })

  const scopeName: Record<string, string> = {
    site: site?.name ?? t('Website or app'),
    org: t('Organization'),
    you: t('You'),
    adnek: 'adnek',
  }
  const recentIds = recentSites()
  const recent = (recentIds.length ? recentIds : sites.map((s) => s.id)).slice(0, 5)
  const items: PaletteItem[] = [
    ...(siteId
      ? [
          {
            id: 'overview',
            label: t('Overview'),
            group: 'Go to' as const,
            icon: LayoutDashboard,
            keywords: ['Dashboard', 'Visitors overview'],
            onSelect: () =>
              navigate({ to: '/sites/$siteId', params: { siteId }, search: keep as never }),
          },
          {
            id: 'realtime',
            label: t('Realtime'),
            group: 'Go to' as const,
            icon: Activity,
            keywords: ['Live', 'Visitors now', 'Real-time', 'Visitor log'],
            onSelect: () => navigate({ to: '/sites/$siteId/realtime', params: { siteId } }),
          },
          {
            id: 'dashboards',
            label: t('Dashboards'),
            group: 'Go to' as const,
            icon: LayoutDashboard,
            keywords: ['Dashboard', 'Widgets', 'Custom dashboard'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/dashboards',
                params: { siteId },
                search: keep as never,
              }),
          },
          {
            id: 'goals',
            label: t('Goals'),
            group: 'Go to' as const,
            icon: Target,
            keywords: ['Conversions', 'Objectives'],
            onSelect: () =>
              navigate({ to: '/sites/$siteId/goals', params: { siteId }, search: keep as never }),
          },
          ...(site?.visitor_log_enabled
            ? [
                {
                  id: 'visits',
                  label: t('Visits log'),
                  group: 'Go to' as const,
                  icon: Users,
                  keywords: ['Visitor log', 'Visitor profile', 'Sessions'],
                  onSelect: () =>
                    navigate({
                      to: '/sites/$siteId/visits',
                      params: { siteId },
                      search: keep as never,
                    }),
                },
              ]
            : []),
          ...(site?.visitor_log_enabled && hasFeature(site, 'recordings')
            ? [
                {
                  id: 'recordings',
                  label: t('Recordings'),
                  group: 'Go to' as const,
                  icon: Video,
                  keywords: ['Session recordings', 'Session replay', 'Replays'],
                  onSelect: () =>
                    navigate({
                      to: '/sites/$siteId/recordings',
                      params: { siteId },
                      search: keep as never,
                    }),
                },
              ]
            : []),
          {
            id: 'transitions',
            label: t('Transitions'),
            group: 'Go to' as const,
            icon: Split,
            keywords: ['Behavior', 'Next page', 'Previous page', 'Paths', 'Flow', 'Exit pages'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/transitions',
                params: { siteId },
                search: ((s: Record<string, unknown>) => ({
                  ...keep(s),
                  page: undefined,
                })) as never,
              }),
          },
          {
            id: 'paths',
            label: t('Paths'),
            group: 'Go to' as const,
            icon: Workflow,
            keywords: ['Behavior', 'User flow', 'Users flow', 'Sankey', 'Journey', 'Path analysis'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/paths',
                params: { siteId },
                search: keep as never,
              }),
          },
          {
            id: 'funnels',
            label: t('Funnels'),
            group: 'Go to' as const,
            icon: Filter,
            keywords: ['Conversion funnel', 'Drop-off', 'Steps', 'Checkout path'],
            onSelect: () =>
              navigate({ to: '/sites/$siteId/funnels', params: { siteId }, search: keep as never }),
          },
          {
            id: 'new-funnel',
            label: t('New funnel'),
            group: 'Actions' as const,
            icon: Plus,
            keywords: ['Add funnel', 'Create funnel'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/funnels',
                params: { siteId },
                search: ((s: Record<string, unknown>) => ({
                  ...keep(s),
                  action: 'new',
                })) as never,
              }),
          },
          {
            id: 'subscriptions',
            label: t('Subscriptions'),
            group: 'Go to' as const,
            icon: Repeat,
            keywords: ['MRR', 'Trials', 'Churn', 'Renewals', 'Plans'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/subscriptions',
                params: { siteId },
                search: keep as never,
              }),
          },
          // Feature modules that are off stay findable with a hint.
          {
            id: 'engagement',
            label: t('Engagement'),
            group: 'Go to' as const,
            icon: Split,
            keywords: ['Behavior', 'Time of day', 'New vs returning', 'Visit duration'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/engagement',
                params: { siteId },
                search: keep as never,
              }),
          },
          {
            id: 'retention',
            label: t('Retention'),
            group: 'Go to' as const,
            icon: Split,
            keywords: ['Cohorts', 'Returning users', 'Week 1 retention', 'Churn'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/retention',
                params: { siteId },
                search: keep as never,
              }),
          },
          // Bots & AI: core, websites only.
          ...(site?.kind === 'website'
            ? [
                {
                  id: 'ai-traffic',
                  label: t('AI traffic'),
                  group: 'Go to' as const,
                  icon: Bot,
                  keywords: ['ChatGPT', 'GPTBot', 'AI assistants', 'AI crawlers', 'Agents', 'LLM'],
                  onSelect: () =>
                    navigate({
                      to: '/sites/$siteId/ai-traffic',
                      params: { siteId },
                      search: keep as never,
                    }),
                },
                {
                  id: 'bots',
                  label: t('Bots'),
                  group: 'Go to' as const,
                  icon: Bot,
                  keywords: ['Crawlers', 'Googlebot', 'Spiders', 'SEO', 'Server logs'],
                  onSelect: () =>
                    navigate({
                      to: '/sites/$siteId/bots',
                      params: { siteId },
                      search: keep as never,
                    }),
                },
              ]
            : []),
          {
            id: 'performance',
            label: t('Performance'),
            group: 'Go to' as const,
            icon: Activity,
            keywords: ['Web Vitals', 'Page speed', 'LCP', 'INP', 'CLS'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/performance',
                params: { siteId },
                search: keep as never,
              }),
          },
          {
            id: 'errors',
            label: t('Errors'),
            group: 'Go to' as const,
            icon: Bug,
            keywords: ['Exceptions', 'Error groups', 'Stack trace', 'Unhandled', 'Crashes'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/errors',
                params: { siteId },
                search: keep as never,
              }),
          },
          {
            id: 'heatmaps',
            label: t('Heatmaps'),
            group: 'Go to' as const,
            icon: MousePointerClick,
            keywords: ['Clicks', 'Click map', 'Scroll map', 'Mouse moves', 'Page overlay'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/heatmaps',
                params: { siteId },
                search: keep as never,
              }),
          },
          {
            id: 'forms',
            label: t('Forms'),
            group: 'Go to' as const,
            icon: ClipboardList,
            keywords: ['Form analytics', 'Form abandonment', 'Fields', 'Drop-off', 'Conversion'],
            onSelect: () =>
              navigate({ to: '/sites/$siteId/forms', params: { siteId }, search: keep as never }),
          },
          {
            id: 'media',
            label: t('Media'),
            group: 'Go to' as const,
            icon: Play,
            keywords: ['Video', 'Audio', 'YouTube', 'Vimeo', 'Plays', 'Completion'],
            onSelect: () =>
              navigate({ to: '/sites/$siteId/media', params: { siteId }, search: keep as never }),
          },
          {
            id: 'insights',
            label: t('Insights'),
            group: 'Go to' as const,
            icon: Activity,
            keywords: ['Movers and shakers', 'What changed', 'Changes'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/insights',
                params: { siteId },
                search: keep as never,
              }),
          },
          // the app module (off: listed with the hint).
          {
            id: 'app-versions',
            label: t('App versions'),
            group: 'Go to' as const,
            icon: Smartphone,
            keywords: ['App', 'Versions', 'Installs', 'Updates', 'Adoption', 'Platforms'],
            onSelect: () =>
              navigate({ to: '/sites/$siteId/app', params: { siteId }, search: keep as never }),
          },
          {
            id: 'app-installs',
            label: t('Installs & updates'),
            group: 'Go to' as const,
            icon: Smartphone,
            keywords: ['App', 'Installs', 'Updates', 'Downloads', 'Releases'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/app/installs',
                params: { siteId },
                search: keep as never,
              }),
          },
          {
            id: 'app-crashes',
            label: t('Crashes'),
            group: 'Go to' as const,
            icon: Smartphone,
            keywords: ['App', 'Exceptions', 'Errors', 'Stack trace', 'Crash-free'],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/app/crashes',
                params: { siteId },
                search: keep as never,
              }),
          },
          // the ecommerce module (off: listed with the hint).
          ...(site
            ? [
                {
                  id: 'ecommerce-sales',
                  label: t('Ecommerce'),
                  group: 'Go to' as const,
                  icon: ShoppingCart,
                  keywords: ['Sales', 'Shop', 'Revenue', 'Abandoned carts', 'Conversion'],
                  onSelect: () =>
                    navigate({
                      to: '/sites/$siteId/ecommerce',
                      params: { siteId },
                      search: keep as never,
                    }),
                },
                ...(Object.keys(ECOMMERCE_VIEWS) as EcommerceView[]).map((v) => ({
                  id: `ecommerce-${v}`,
                  label: ECOMMERCE_VIEWS[v].title,
                  group: 'Go to' as const,
                  icon: ShoppingCart,
                  keywords: ['Ecommerce', 'Shop', v === 'orders' ? 'Order log' : 'Product report'],
                  onSelect: () =>
                    navigate({
                      to: '/sites/$siteId/ecommerce/$view',
                      params: { siteId, view: v },
                      search: keep as never,
                    }),
                })),
              ]
            : []),
          ...AREAS.map((a) => ({
            id: `area-${a.id}`,
            label: screenLabel(a.label, site),
            group: 'Go to' as const,
            icon: a.icon,
            keywords: [...a.aliases, ...a.tabs.map((item) => item.label)],
            onSelect: () =>
              navigate({
                to: '/sites/$siteId/$area',
                params: { siteId, area: a.id },
                search: keep as never,
              }),
          })),
        ]
      : []),
    {
      id: 'all-sites',
      label: scopeLabel(sites),
      group: 'Go to',
      icon: LayoutGrid,
      keywords: ['Websites', 'Apps', 'Sites', 'Groups'],
      onSelect: () => navigate({ to: '/sites' }),
    },
    // Sites: the 5 recent until you type (then all).
    ...sites.map((s) => ({
      id: `site-${s.id}`,
      label: t('Switch to {name}', { name: s.name }),
      group: 'Go to' as const,
      icon: kindIcon(s),
      keywords: [s.domain, 'Switch website or app'],
      searchOnly: !recent.includes(s.id),
      onSelect: () => navigate({ to: '/sites/$siteId', params: { siteId: String(s.id) } }),
    })),
    // settings.md §2.3: the overview, then one entry per pane, named with its scope (B21: two
    // panes are called "General").
    // Only panes that apply (visiblePanes): none for a website or app while there is none.
    ...visiblePanes(site, paneAccess).map((p) => ({
      id: `settings-${p.id}`,
      label:
        p.id === 'overview' ? t('Settings') : `${scopeName[p.group] ?? t('Settings')} › ${p.label}`,
      group: 'Go to' as const,
      icon: Settings,
      keywords: [`Settings ${p.label}`, ...p.keywords],
      onSelect: () =>
        p.id === 'overview'
          ? navigate({ to: '/settings' })
          : navigate({ to: '/settings/$pane', params: { pane: p.id } }),
    })),
    ...(canCreateSite
      ? [
          {
            id: 'add-website',
            label: t('Add website'),
            group: 'Actions' as const,
            icon: Plus,
            keywords: ['New website', 'Create website', 'Site'],
            onSelect: () => navigate({ to: '/sites/new' }),
          },
          {
            id: 'add-app',
            label: t('Add app'),
            group: 'Actions' as const,
            icon: Plus,
            keywords: ['New app', 'Create app', 'Mobile'],
            onSelect: () => navigate({ to: '/sites/new', search: { kind: 'app' } }),
          },
        ]
      : []),
    // Settings actions open their pane with ?action=…; the pane starts the flow on arrival.
    ...(
      [
        ['invite', t('Invite people'), 'members', UserPlus, [t('Add member'), t('Invitation')]],
        ['new', t('New goal'), 'goals', Target, [t('Add goal'), t('Conversion')]],
        [
          'new',
          t('New alert'),
          'alerts',
          Bell,
          [t('Add alert'), t('Threshold'), t('Notification')],
        ],
        ['new', t('New scheduled report'), 'reports', Mail, [t('Email report'), t('Digest')]],
        ['new', t('Create token'), 'tokens', KeyRound, [t('API token'), t('API key'), 'PAT']],
        ['add-passkey', t('Add passkey'), 'security', Fingerprint, [t('Security key'), 'WebAuthn']],
        ['totp', t('Set up authenticator'), 'security', ShieldCheck, ['2FA', 'TOTP', 'MFA']],
        ['sign-out-others', t('Sign out other sessions'), 'security', LogOut, [t('Sessions')]],
      ] as const
    )
      .filter(([, , pane]) => visiblePanes(site, paneAccess).some((p) => p.id === pane))
      .map(([action, label, pane, icon, keywords]) => ({
        id: `settings-action-${pane}-${action}`,
        label,
        group: 'Actions' as const,
        // v3: create actions carry the Plus icon.
        icon: action === 'new' ? Plus : icon,
        keywords: [...keywords],
        onSelect: () => navigate({ to: '/settings/$pane', params: { pane }, search: { action } }),
      })),
    ...(site
      ? [
          {
            id: 'copy-snippet',
            label: t('Copy tracking snippet'),
            group: 'Actions' as const,
            icon: Code,
            keywords: ['Tracking code', 'Install', 'Script'],
            onSelect: () =>
              void fetchSnippet(queryClient, site.id).then((s) => copyText(s, t('Snippet'))),
          },
        ]
      : []),
    ...(onSitePage
      ? [
          {
            id: 'r-7d',
            label: t('Last 7 days'),
            group: 'Actions' as const,
            icon: CalendarDays,
            onSelect: range('7d'),
          },
          {
            id: 'r-30d',
            label: t('Last 30 days'),
            group: 'Actions' as const,
            icon: CalendarDays,
            onSelect: range('30d'),
          },
          {
            id: 'r-90d',
            label: t('Last 90 days'),
            group: 'Actions' as const,
            icon: CalendarDays,
            onSelect: range('90d'),
          },
          {
            id: 'r-month',
            label: t('This month'),
            group: 'Actions' as const,
            icon: CalendarDays,
            onSelect: range('month'),
          },
          {
            id: 'cmp-year',
            label: t('Compare to last year'),
            group: 'Actions' as const,
            icon: CalendarDays,
            onSelect: () =>
              navigate({
                to: '.',
                search: ((s: Record<string, unknown>) => ({ ...s, compare: 'year' })) as never,
              }),
          },
          {
            id: 'filter',
            label: t('Add filter'),
            group: 'Actions' as const,
            icon: Filter,
            shortcut: 'F',
            keywords: ['Segment'],
            onSelect: () => setTimeout(() => clickShortcutTarget('filter'), 50),
          },
        ]
      : []),
    {
      id: 'copy-link',
      label: t('Copy link to this view'),
      group: 'Actions',
      icon: Link2,
      keywords: ['Share'],
      onSelect: () => void copyText(window.location.href, t('Link')),
    },
    // Refinement v2: instant appearance commands with an Undo toast (R10).
    ...(
      [
        ['system', t('Use system appearance'), Monitor],
        ['light', t('Light appearance'), Sun],
        ['dark', t('Dark appearance'), Moon],
      ] as const
    ).map(([value, label, icon]) => ({
      id: `theme-${value}`,
      label,
      group: 'Actions' as const,
      icon,
      keywords: ['Theme', 'Dark mode', 'Light mode', 'Appearance'],
      onSelect: () => {
        const before = getThemePreference()
        setThemePreference(value)
        toast({
          title: t('Appearance: {value}', {
            value: value === 'system' ? t('System') : value === 'light' ? t('Light') : t('Dark'),
          }),
          action: { label: t('Undo'), onClick: () => setThemePreference(before) },
        })
      },
    })),
    ...(
      [
        ['compact', t('Compact density')],
        ['comfortable', t('Comfortable density')],
      ] as const
    ).map(([value, label]) => ({
      id: `density-${value}`,
      label,
      group: 'Actions' as const,
      icon: Rows3,
      keywords: ['Density', 'Rows'],
      onSelect: () => {
        const before = getDensity()
        setDensity(value)
        toast({
          title: value === 'compact' ? t('Density: Compact') : t('Density: Comfortable'),
          action: { label: t('Undo'), onClick: () => setDensity(before) },
        })
      },
    })),
    {
      id: 'single-keys',
      label: singleKeysEnabled()
        ? t('Turn off single-key shortcuts')
        : t('Turn on single-key shortcuts'),
      group: 'Actions',
      icon: Keyboard,
      keywords: ['Shortcuts', 'Keyboard'],
      onSelect: () => {
        const next = !singleKeysEnabled()
        setSingleKeysEnabled(next)
        toast({
          title: next ? t('Single-key shortcuts on') : t('Single-key shortcuts off'),
          action: { label: t('Undo'), onClick: () => setSingleKeysEnabled(!next) },
        })
      },
    },
    {
      id: 'ledger',
      label: ledgerHidden ? t('Show reports') : t('Hide reports'),
      group: 'Actions',
      icon: PanelLeft,
      shortcut: isMac ? '⌘\\' : 'Ctrl \\',
      keywords: ['Sidebar', 'Index', 'Ledger'],
      onSelect: onToggleLedger,
    },
    {
      id: 'shortcuts',
      label: t('Keyboard shortcuts'),
      group: 'Actions',
      icon: Keyboard,
      shortcut: '?',
      onSelect: onShortcuts,
    },
  ]
  const gated = items.map((it) => {
    const m = moduleOfItem(it.id)
    if (!m || !site || hasFeature(site, m)) return it
    return {
      ...it,
      hint: t('Off — turn on in Features'),
      onSelect: () => navigate({ to: '/settings/$pane', params: { pane: 'features' } }),
    }
  })
  return <CommandPalette open={open} onOpenChange={onOpenChange} items={gated} />
}

/** The feature module a palette entry belongs to, if any. */
function moduleOfItem(id: string): FeatureId | undefined {
  if (id.startsWith('ecommerce-')) return 'ecommerce'
  if (id.startsWith('app-')) return 'app'
  return (
    {
      transitions: 'behavior',
      paths: 'behavior',
      engagement: 'behavior',
      performance: 'performance',
      errors: 'errors',
      insights: 'insights',
      funnels: 'funnels',
      'new-funnel': 'funnels',
      subscriptions: 'subscriptions',
      'area-search': 'internal_search',
      'area-content': 'content',
      forms: 'forms',
      media: 'media',
    } as Record<string, FeatureId>
  )[id]
}

/** "?" sheet: the one shortcut map, with the WCAG 2.1.4 switch for single-key shortcuts. */
export function ShortcutsDialog({
  open,
  onOpenChange,
}: {
  open: boolean
  onOpenChange: (o: boolean) => void
}) {
  const [single, setSingle] = useState(singleKeysEnabled)
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>{t('Keyboard shortcuts')}</DialogTitle>
          <DialogDescription>
            {t('Single-key shortcuts never fire while you type in a field.')}
          </DialogDescription>
        </DialogHeader>
        <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-body">
          {SHORTCUTS.map((s) => (
            <div key={s.keys} className="contents">
              <dt>
                <kbd className="rounded-xs bg-subtle px-1.5 py-0.5 font-mono text-caption text-fg-muted">
                  {s.keys}
                </kbd>
              </dt>
              <dd className="text-fg">{s.label}</dd>
            </div>
          ))}
        </dl>
        <label className="mt-4 flex min-h-(--control-h) items-center gap-2 text-body">
          <input
            type="checkbox"
            checked={single}
            onChange={(e) => {
              setSingle(e.target.checked)
              setSingleKeysEnabled(e.target.checked)
            }}
            className="size-4 accent-(--primary)"
          />
          {t('Use single-key shortcuts (f, d, [, ], t, c, g …)')}
        </label>
      </DialogContent>
    </Dialog>
  )
}
