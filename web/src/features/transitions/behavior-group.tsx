import { Link, useRouterState } from '@tanstack/react-router'
import { NavGroupHeader, NavItem } from '@/components/ui/nav-item'
import { PerformanceNavItem } from '@/features/tracking/performance'
import { VisitsNavItem } from '@/features/visits/visits-nav-item'
import type { Site } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import { hasModule, useNavGroup } from '@/lib/modules'

/** Same carry rule as the ledger: keep range, comparison and filters; drop per-page state. */
const carry = (s: Record<string, unknown>) => ({
  ...s,
  tab: undefined,
  sort: undefined,
  metric: undefined,
})

/** navigation.md §10: the Behavior group; Transitions has no figure (headline `none`). */
export function BehaviorGroup({
  site,
  current,
  variant,
  filter,
  rollup = false,
}: {
  site: Site
  current: boolean
  /** A roll-up: Engagement only; no Transitions, Performance or Visits log. */
  rollup?: boolean
  variant: 'column' | 'page'
  /** The ledger's row filter (phone Reports page), lower case. */
  filter: string
}) {
  const page = variant === 'page'
  const siteId = site.id
  // Transitions and Engagement are the behavior module, Performance its own;
  // the Visits log is core (the visitor-log switch governs it).
  const behavior = hasModule(site, 'behavior')
  const performance = !rollup && hasModule(site, 'performance')
  const visible =
    !filter ||
    [
      'transitions',
      'behavior',
      'behaviour',
      'paths',
      'next page',
      'previous page',
      'visits log',
      'visitor log',
      'visitor profile',
      'performance',
      'web vitals',
      'page speed',
      'engagement',
      'time of day',
      'new vs returning',
      'returning visitors',
      'visit duration',
    ].some((x) => x.includes(filter))
  const inVisits = useRouterState({
    select: (s) => /^\/sites\/\d+\/(visits|performance)/.test(s.location.pathname),
  })
  const inEngagement = useRouterState({
    select: (s) => /^\/sites\/\d+\/engagement/.test(s.location.pathname),
  })
  const [groupOpen, toggle] = useNavGroup(
    'behavior',
    site,
    page || Boolean(filter) || current || inVisits || inEngagement,
  )
  if (!visible) return null
  return (
    <>
      {!page && (
        <NavGroupHeader
          label={t('Behavior')}
          expanded={groupOpen}
          notable={0}
          onToggle={toggle}
          controls={`ledger-behavior-${variant}`}
        />
      )}
      <div id={`ledger-behavior-${variant}`} hidden={!groupOpen} className="flex flex-col gap-0.5">
        {!rollup && behavior && (
          <NavItem
            label={t('Transitions')}
            current={current}
            page={page}
            description={t('Previous and next pages')}
            render={(p) => (
              <Link
                to="/sites/$siteId/transitions"
                params={{ siteId: String(siteId) }}
                search={carry as never}
                {...p}
              />
            )}
          />
        )}
        {/* time of day, new vs returning, visit buckets. */}
        {behavior && (
          <NavItem
            label={t('Engagement')}
            current={inEngagement}
            page={page}
            description={t('Time of day, new vs returning, visit length')}
            render={(p) => (
              <Link
                to="/sites/$siteId/engagement"
                params={{ siteId: String(siteId) }}
                search={carry as never}
                {...p}
              />
            )}
          />
        )}
        {performance && <PerformanceNavItem siteId={siteId} page={page} />}
        {!rollup && <VisitsNavItem siteId={siteId} page={page} />}
      </div>
    </>
  )
}
