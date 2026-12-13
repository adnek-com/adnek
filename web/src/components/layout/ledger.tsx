import { Link, useRouter, useRouterState } from '@tanstack/react-router'
import { ChevronLeft } from 'lucide-react'
import { useEffect, useRef, useState } from 'react'
import { NavGroupHeader, NavItem } from '@/components/ui/nav-item'
import { AppGroup } from '@/features/app/app-group'
import { BotsGroup } from '@/features/bots/bots-group'
import { DashboardsNavItem } from '@/features/dashboards/dashboards-nav-item'
import { isEcommerceView } from '@/features/ecommerce/ecommerce-api'
import { EcommerceGroup } from '@/features/ecommerce/ecommerce-group'
import { ExploreGroup } from '@/features/explore/explore-group'
import { ConversionsGroup } from '@/features/goals/conversions-group'
import { useGoals } from '@/features/goals/goals-api'
import { holds, useCurrentOrg } from '@/features/iam/api'
import { usePrivacy } from '@/features/privacy/privacy-api'
import { RealtimeNavItem } from '@/features/realtime/realtime-nav-item'
import { rowLabel, sectionPanes, settingsGroups, usePaneAccess } from '@/features/settings/panes'
import { useCustomDimensions } from '@/features/tracking/tracking-api'
import { BehaviorGroup } from '@/features/transitions/behavior-group'
import type { Site } from '@/lib/api/client'
import { AREAS } from '@/lib/areas'
import {
  type FeatureId,
  hasFeature,
  scopeLabel,
  screenLabel,
  trackedSites,
  useNavGroup,
} from '@/lib/features'
import { formatDayRange, formatRelativeTime } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useIndexFigures } from '@/lib/index-figures'
import { type SiteSearch, validateSiteSearch } from '@/lib/search-params'
import { cn } from '@/lib/utils'
import { SiteSwitcher } from './site-switcher'

/** Traffic areas that are feature modules; the others are core. */
const AREA_MODULE: Record<string, FeatureId> = { search: 'internal_search', content: 'content' }

/**
 * Which index the ledger shows for a path. Only /sites/<id>/… is a site's reports; /sites and
 * /sites/new are org scope (ui-review: Add site marked Overview as current).
 */
export function ledgerMode(pathname: string, hasSite: boolean): 'settings' | 'reports' | 'sites' {
  if (pathname.startsWith('/settings')) return 'settings'
  return hasSite && /^\/sites\/\d+(\/|$)/.test(pathname) ? 'reports' : 'sites'
}
const LAST_REPORT = 'adnek_last_report'

/** Keeps range, comparison and filters when moving between areas; drops per-page state. */
const carry = (s: Record<string, unknown>) => ({
  ...s,
  tab: undefined,
  sort: undefined,
  metric: undefined,
  page: undefined,
})

/**
 * navigation.md §3–§6 + Refinement v2 (V2.2): the ledger column (≥ 768). The aside stretches the
 * full grid height and draws the edge hairline from below the 52 px band; its inner column is
 * sticky-bottom (never its own scroller) and at least one viewport tall, so the colophon sits at the
 * bottom. `data-notable` widens the delta column for every row when any row is notable.
 */
export function Ledger({ sites, site }: { sites: Site[]; site?: Site }) {
  const ref = useRef<HTMLDivElement>(null)
  const [notable, setNotable] = useState(false)
  useEffect(() => {
    const el = ref.current
    if (!el || typeof ResizeObserver !== 'function') return
    const ro = new ResizeObserver(() => el.style.setProperty('--ix-h', `${el.offsetHeight}px`))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  const location = useRouterState({ select: (s) => s.location })
  const mode = ledgerMode(location.pathname, Boolean(site))
  const inSettings = mode === 'settings'
  // "‹ Localhost" in settings returns to the last report view, search included.
  useEffect(() => {
    if (ledgerMode(location.pathname, true) === 'reports') {
      try {
        sessionStorage.setItem(LAST_REPORT, location.href)
      } catch {
        // Storage blocked: the back row goes to the site's Overview.
      }
    }
  }, [location])
  return (
    <aside
      id="ledger"
      tabIndex={-1}
      aria-label={t('Reports')}
      data-notable={(notable && !inSettings) || undefined}
      className="relative z-(--z-sidebar) self-stretch bg-background outline-none after:absolute after:top-(--toolbar-h) after:right-0 after:bottom-0 after:w-px after:bg-border forced-colors:after:bg-[CanvasText]"
    >
      <div
        ref={ref}
        className="sticky top-[min(0px,calc(100dvh-var(--ix-h,0px)))] flex min-h-dvh flex-col px-(--ix-pad-x) pb-6"
      >
        <div className="flex min-h-(--toolbar-h) items-center gap-1 pl-2">
          {/* The name grows past the column (the toolbar row has no rule there) up to half a rem before
              the content edge, so "All websites and apps" is never cut at ≥ 1024 px; longer names truncate. */}
          <SiteSwitcher
            sites={sites}
            current={site}
            className="max-w-[calc(var(--ix-w)+var(--gutter)-var(--ix-pad-x)-1rem)] shrink-0"
          />
        </div>
        {inSettings ? (
          <SettingsIndex site={site} pathname={location.pathname} />
        ) : site && mode === 'reports' ? (
          <ReportIndex site={site} sites={sites} variant="column" onNotable={setNotable} />
        ) : (
          <SitesIndex sites={sites} pathname={location.pathname} />
        )}
      </div>
    </aside>
  )
}

/**
 * The report list with figures. `column` = the ledger; `page` = the phone Reports tab
 * (44 px rows, full delta column). `filter` narrows rows by label and alias.
 */
export function ReportIndex({
  site,
  sites = [],
  variant,
  filter = '',
  onNotable,
}: {
  site: Site
  sites?: Site[]
  variant: 'column' | 'page'
  filter?: string
  onNotable?: (any: boolean) => void
}) {
  const location = useRouterState({ select: (s) => s.location })
  const search = validateSiteSearch(location.search as Record<string, unknown>) as SiteSearch
  const ix = useIndexFigures(site, search)
  const siteId = String(site.id)
  const areaNow = location.pathname.match(/^\/sites\/\d+\/([^/]+)/)?.[1]
  const page = variant === 'page'
  const q = filter.trim().toLowerCase()
  const match = (label: string, aliases: string[] = []) =>
    !q || [label, ...aliases].some((x) => x.toLowerCase().includes(q))
  const perms = useCurrentOrg()?.permissions ?? []
  // No switch, shown when used: Custom dimensions with ≥ 1 active
  // dimension, User IDs when the privacy switch is on.
  const dims = useCustomDimensions(site.kind === 'group' ? undefined : site.id).data
  const userIds = usePrivacy(site.kind === 'group' ? undefined : site.id).data?.user_id_enabled
  const shown = (id: string) =>
    id === 'dimensions'
      ? site.kind === 'group' || Boolean(dims?.some((d) => d.active))
      : id === 'users'
        ? site.kind === 'group' || Boolean(userIds)
        : !AREA_MODULE[id] || hasFeature(site, AREA_MODULE[id])
  const areas = AREAS.filter(
    (a) =>
      shown(a.id) &&
      match(screenLabel(a.label, site), [a.label, ...a.aliases]) &&
      (!a.perm || holds(perms, a.perm)),
  )
  const inTraffic = areas.some((a) => a.id === areaNow)
  const [groupOpen, toggleTraffic] = useNavGroup('traffic', site, page || Boolean(q) || inTraffic)
  const notable = areas.filter((a) => ix.figures[a.id]?.delta).length
  const [goalsDelta, setGoalsDelta] = useState(false)
  const [salesDelta, setSalesDelta] = useState(false)
  const anyVisibleDelta =
    Boolean(ix.figures.overview?.delta) || (groupOpen && notable > 0) || goalsDelta || salesDelta
  const ecommerceView = location.pathname.match(/^\/sites\/\d+\/ecommerce(?:\/([^/]+))?/)?.[1]
  useEffect(() => onNotable?.(anyVisibleDelta), [anyVisibleDelta, onNotable])
  const footId = `ledger-foot-${variant}`
  const row = (id: string) => {
    const f = ix.figures[id]
    return {
      value: f?.value,
      qualifier: f?.qualifier,
      delta: f?.delta,
      description: f?.description,
      tooltip: f?.tooltip,
      loading: ix.loading,
      dim: ix.fetching && !ix.loading,
      page,
    }
  }
  const days = ix.comparison
    ? Math.round((Date.parse(ix.period.to) - Date.parse(ix.period.from)) / 86_400_000) + 1
    : 0
  // hig-audit §10.2 #1: when there is no comparison the page banner says why; the colophon keeps
  // period · freshness · time zone only.
  const compareText =
    ix.comparison && ix.comparable
      ? search.compare === 'year'
        ? ` ${t('vs same period last year')}`
        : search.cfrom
          ? ` ${t('vs {range}', { range: formatDayRange(ix.comparison.from, ix.comparison.to, { withYear: true }) })}`
          : ` ${t('vs previous {days} days', { days })}`
      : ''
  const ago = ix.updatedAt ? formatRelativeTime((Date.now() - ix.updatedAt) / 1000) : ''
  return (
    <>
      <nav
        aria-label={t('Reports')}
        aria-describedby={footId}
        className="mt-1 flex flex-col gap-0.5"
      >
        {match('Overview', ['Dashboard']) && (
          <NavItem
            label={t('Overview')}
            current={areaNow === undefined}
            {...row('overview')}
            render={(p) => (
              <Link
                to="/sites/$siteId"
                params={{ siteId }}
                search={carry as never}
                activeOptions={{ exact: true }}
                {...p}
              />
            )}
          />
        )}
        {site.kind !== 'group' && match('Realtime', ['Live', 'Visitors now', 'Real-time']) && (
          <RealtimeNavItem siteId={site.id} current={areaNow === 'realtime'} page={page} />
        )}
        {match('Dashboards', ['Dashboard', 'Widgets', 'Widgetize']) && (
          <DashboardsNavItem siteId={site.id} current={areaNow === 'dashboards'} page={page} />
        )}
        {/* An app's first question is its health (mobile-apps-ui.md §2): App leads the groups. */}
        <AppGroup site={site} search={search} period={ix.period} variant={variant} filter={q} />
        {!page && (
          <NavGroupHeader
            label={t('Traffic')}
            expanded={groupOpen}
            notable={notable}
            summary={ix.figures.pages?.value}
            onToggle={toggleTraffic}
            controls={`ledger-traffic-${variant}`}
          />
        )}
        <div id={`ledger-traffic-${variant}`} hidden={!groupOpen} className="flex flex-col gap-0.5">
          {areas.map((a) => (
            <NavItem
              key={a.id}
              label={screenLabel(a.label, site)}
              current={areaNow === a.id}
              {...row(a.id)}
              render={(p) => (
                <Link
                  to="/sites/$siteId/$area"
                  params={{ siteId, area: a.id }}
                  search={carry as never}
                  {...p}
                />
              )}
            />
          ))}
        </div>
        <BehaviorGroup
          site={site}
          current={areaNow === 'transitions'}
          variant={variant}
          filter={q}
          group={site.kind === 'group'}
        />
        {/* A group has no goals or orders of its own; its funnels have steps on its members. */}
        <ConversionsGroup
          site={site}
          search={search}
          period={ix.period}
          comparison={ix.comparison}
          comparable={ix.comparable}
          current={areaNow === 'goals'}
          funnelsCurrent={areaNow === 'funnels'}
          subscriptionsCurrent={areaNow === 'subscriptions'}
          experimentsCurrent={areaNow === 'experiments'}
          variant={variant}
          filter={q}
          onDelta={setGoalsDelta}
        />
        {site.kind !== 'group' && (
          <EcommerceGroup
            site={site}
            search={search}
            period={ix.period}
            comparison={ix.comparison}
            comparable={ix.comparable}
            current={
              areaNow !== 'ecommerce'
                ? undefined
                : ecommerceView && isEcommerceView(ecommerceView)
                  ? ecommerceView
                  : ''
            }
            variant={variant}
            filter={q}
            onDelta={setSalesDelta}
          />
        )}
        {site.kind === 'website' && (
          <BotsGroup site={site} current={areaNow} variant={variant} filter={q} />
        )}
        <ExploreGroup site={site} current={areaNow} variant={variant} filter={q} />
        {/* Closing group (v2): a rule, All websites and apps (only with ≥ 2), Settings. In the flow. */}
        <hr className="mx-2 my-3 border-border" />
        {trackedSites(sites).length >= 2 &&
          match(scopeLabel(sites), ['Websites', 'Apps', 'Sites']) && (
            <NavItem
              label={scopeLabel(sites)}
              value={String(trackedSites(sites).length)}
              description={t('{count} websites and apps', { count: trackedSites(sites).length })}
              current={Boolean(site.all)}
              page={page}
              render={(p) => <Link to="/sites" activeOptions={{ exact: true }} {...p} />}
            />
          )}
        {match('Settings', ['Administration', 'Preferences']) && (
          <NavItem
            label={t('Settings')}
            tooltip={t('Settings (Ctrl+,)')}
            page={page}
            render={(p) => <Link to="/settings" activeOptions={{ exact: true }} {...p} />}
          />
        )}
      </nav>
      {/* B22: explicit lines (period / freshness · time zone), never an orphaned fragment. */}
      <p
        id={footId}
        className={cn(
          'border-t px-2 pt-3 text-caption text-fg-subtle *:block',
          page ? 'mt-6' : 'mt-auto',
        )}
      >
        {ix.error ? (
          <>
            {t('Figures unavailable.')}
            <button
              type="button"
              onClick={ix.retry}
              className="hit-area underline underline-offset-2 hover:text-fg"
            >
              {t('Retry')}
            </button>
          </>
        ) : (
          <>
            <span className="font-medium text-fg-muted">
              {formatDayRange(ix.period.from, ix.period.to, { withYear: true })}
            </span>
            {compareText && <span>{compareText.trim()}</span>}
            <span>
              {ago ? t('Updated {ago} · ', { ago }) : ''}
              {site.timezone || 'UTC'}
              {ix.filterCount
                ? ix.filterCount > 1
                  ? t(' · {filterCount} filters', { filterCount: ix.filterCount })
                  : t(' · {filterCount} filter', { filterCount: ix.filterCount })
                : ''}
            </span>
          </>
        )}
      </p>
    </>
  )
}

/**
 * Settings mode (settings.md §2.1): back to the last report, All settings (the overview), then the
 * panes by scope with counts where cheap. No figures.
 */
function SettingsIndex({ site, pathname }: { site?: Site; pathname: string }) {
  const router = useRouter()
  const access = usePaneAccess()
  const counts = usePaneCounts(site)
  let back: string | undefined
  try {
    back = sessionStorage.getItem(LAST_REPORT) ?? undefined
  } catch {
    back = undefined
  }
  return (
    <nav aria-label={t('Settings')} className="mt-1 flex flex-col gap-0.5">
      {site && (
        <Link
          to="/sites/$siteId"
          params={{ siteId: String(site.id) }}
          onClick={(e) => {
            if (!back) return
            e.preventDefault()
            router.history.push(back)
          }}
          className="flex min-h-(--nav-item-h) items-center gap-1 rounded-md px-2 text-body text-fg-muted hover:bg-muted hover:text-fg focus-visible:-outline-offset-2"
        >
          <ChevronLeft aria-hidden="true" className="size-4" />
          {/* hig-audit §10.2 #2: the site is already named by the switcher and the group header. */}
          {t('Reports')}
        </Link>
      )}
      <NavItem
        label={t('All settings')}
        current={pathname === '/settings' || pathname === '/settings/'}
        render={(props) => <Link to="/settings" activeOptions={{ exact: true }} {...props} />}
      />
      {settingsGroups(site, access).map((g) => (
        <div key={g.id} className="flex flex-col gap-0.5">
          <p className="mt-4.5 mb-0.5 flex min-h-7 min-w-0 items-center gap-1 px-2 text-headline text-fg-subtle">
            {'kind' in g && g.kind ? (
              <>
                <span className="shrink-0">{g.kind}</span>
                <span aria-hidden="true">·</span>
                <span className="truncate text-fg-muted">{g.label}</span>
              </>
            ) : (
              g.label
            )}
          </p>
          {g.panes.map((p) => {
            // D3: an empty module reads "None yet", as in the report ledger and the overview. A
            // section row (UX-09) holds several panes, so it shows no single count.
            const n = p.section
              ? undefined
              : counts[p.id] === 0
                ? t('None yet')
                : counts[p.id]?.toString()
            const ids = p.section ? sectionPanes(p.section, site, access).map((x) => x.id) : [p.id]
            return (
              <NavItem
                key={p.id}
                label={rowLabel(p)}
                value={n}
                description={n}
                current={ids.some((id) => pathname === `/settings/${id}`)}
                render={(props) => <Link to="/settings/$pane" params={{ pane: p.id }} {...props} />}
              />
            )
          })}
        </div>
      ))}
    </nav>
  )
}

/** Value-column counts from the panes' own queries; section rows (UX-09) show none, so only Goals. */
function usePaneCounts(site: Site | undefined) {
  const goals = useGoals(site?.id).data
  return { goals: goals?.filter((g) => !g.archived).length } as Record<string, number | undefined>
}

/**
 * On /sites and /sites/new (v3 D3): the table is the only site list, so the ledger holds All sites
 * (current) and Settings. ponytail: facets (Needs attention, Ecommerce, per org) need a `?facet=`
 * filter on the All sites table first (P1).
 */
function SitesIndex({ sites, pathname }: { sites: Site[]; pathname: string }) {
  return (
    <nav aria-label={t('Websites and apps')} className="mt-1 flex flex-col gap-0.5">
      <NavItem
        label={scopeLabel(sites)}
        current={pathname === '/sites' || pathname.startsWith('/sites/')}
        value={String(trackedSites(sites).length)}
        render={(p) => <Link to="/sites" activeOptions={{ exact: true }} {...p} />}
      />
      <hr className="mx-2 my-3 border-border" />
      <NavItem
        label={t('Settings')}
        tooltip={t('Settings (Ctrl+,)')}
        render={(p) => <Link to="/settings" activeOptions={{ exact: true }} {...p} />}
      />
    </nav>
  )
}
