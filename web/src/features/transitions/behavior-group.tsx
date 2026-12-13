import { Link, useRouterState } from '@tanstack/react-router'
import { NavGroupHeader, NavItem } from '@/components/ui/nav-item'
import { FORM_ALIASES } from '@/features/forms/forms-api'
import { MEDIA_ALIASES } from '@/features/media/media-api'
import { PerformanceNavItem } from '@/features/tracking/performance'
import { VisitsNavItem } from '@/features/visits/visits-nav-item'
import type { Site } from '@/lib/api/client'
import { hasFeature, useNavGroup } from '@/lib/features'
import { t } from '@/lib/i18n'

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
  group = false,
}: {
  site: Site
  current: boolean
  /** A group: Engagement only; no Transitions, Forms, Media, Performance or Visits log. */
  group?: boolean
  variant: 'column' | 'page'
  /** The ledger's row filter (phone Reports page), lower case. */
  filter: string
}) {
  const page = variant === 'page'
  const siteId = site.id
  // Transitions and Engagement are the behavior module, Performance its own;
  // the Visits log is core (the visitor-log switch governs it).
  const behavior = hasFeature(site, 'behavior')
  const performance = !group && hasFeature(site, 'performance')
  const forms = !group && hasFeature(site, 'forms')
  const media = !group && hasFeature(site, 'media')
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
      'retention',
      'cohorts',
      'returning users',
      ...FORM_ALIASES,
      ...MEDIA_ALIASES,
    ].some((x) => x.includes(filter))
  const inVisits = useRouterState({
    select: (s) => /^\/sites\/\d+\/(visits|performance)/.test(s.location.pathname),
  })
  const inEngagement = useRouterState({
    select: (s) => /^\/sites\/\d+\/engagement/.test(s.location.pathname),
  })
  const inRetention = useRouterState({
    select: (s) => /^\/sites\/\d+\/retention/.test(s.location.pathname),
  })
  const inForms = useRouterState({
    select: (s) => /^\/sites\/\d+\/forms/.test(s.location.pathname),
  })
  const inMedia = useRouterState({
    select: (s) => /^\/sites\/\d+\/media/.test(s.location.pathname),
  })
  const [groupOpen, toggle] = useNavGroup(
    'behavior',
    site,
    page ||
      Boolean(filter) ||
      current ||
      inVisits ||
      inEngagement ||
      inRetention ||
      inForms ||
      inMedia,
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
        {!group && behavior && (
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
        {/* Cohorts of consented visitors or user ids: core, on websites, apps and groups. */}
        <NavItem
          label={t('Retention')}
          current={inRetention}
          page={page}
          description={t('Who comes back, by cohort')}
          render={(p) => (
            <Link
              to="/sites/$siteId/retention"
              params={{ siteId: String(siteId) }}
              search={carry as never}
              {...p}
            />
          )}
        />
        {forms && (
          <NavItem
            label={t('Forms')}
            current={inForms}
            page={page}
            description={t('Starts, submissions, drop-off fields')}
            render={(p) => (
              <Link
                to="/sites/$siteId/forms"
                params={{ siteId: String(siteId) }}
                search={carry as never}
                {...p}
              />
            )}
          />
        )}
        {media && (
          <NavItem
            label={t('Media')}
            current={inMedia}
            page={page}
            description={t('Plays, completion, time watched')}
            render={(p) => (
              <Link
                to="/sites/$siteId/media"
                params={{ siteId: String(siteId) }}
                search={carry as never}
                {...p}
              />
            )}
          />
        )}
        {performance && <PerformanceNavItem siteId={siteId} page={page} />}
        {!group && <VisitsNavItem siteId={siteId} page={page} />}
      </div>
    </>
  )
}
