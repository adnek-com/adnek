import { Link } from '@tanstack/react-router'
import { ChevronRight, Split } from 'lucide-react'
import { EmptyState } from '@/components/ui/empty-state'
import { type Area, OVERVIEW_CARDS } from '@/lib/areas'
import { screenLabel } from '@/lib/features'
import { dimensionValueLabel, middleTruncate } from '@/lib/format'
import { t } from '@/lib/i18n'
import { usePropKeys } from '../tracking/tracking-api'
import { BreakdownCard } from './breakdown'
import { MetricsPanel } from './metrics-panel'
import { useSite } from './site-context'
import { SiteToolbar } from './site-toolbar'

/** Property tabs on an event's detail page; more keys stay reachable in the Explorer. */
const MAX_PROP_TABS = 6

/**
 * §5.6 detail:
 `…/<area>/<dimension>/<value>`. Breadcrumb title, KPI strip + chart for that value,
 * and the breakdown cards relevant to it (its own dimension removed). The area stays highlighted.
 */
export function DetailPage({
  area,
  dimension,
  value,
}: {
  area: Area
  dimension: string
  value: string
}) {
  const { site, search } = useSite()
  // U-03: an event's custom properties as breakdown tabs (the keys it carried in the last 30 days).
  const propKeys = usePropKeys(dimension === 'event_name' ? site.id : undefined, value).data ?? []
  const propTabs = propKeys.slice(0, MAX_PROP_TABS).map((k) => `props.${k}`)
  if (!area.tabs.some((item) => item.id === dimension)) {
    return (
      <EmptyState title={t('Unknown report')}>
        {t("This link points to a dimension adnek doesn't know.")}
      </EmptyState>
    )
  }
  const filter = [{ dimension, op: 'eq' as const, values: [value] }]
  const label = dimensionValueLabel(dimension, value)
  const cards = OVERVIEW_CARDS.map((c) => ({
    ...c,
    tabs: c.tabs.filter((item) => item !== dimension),
  })).filter((c) => c.tabs.length > 0)
  return (
    <>
      <SiteToolbar
        title={label}
        crumbs={[
          {
            label: screenLabel(area.label, site),
            link: {
              to: '/sites/$siteId/$area',
              params: { siteId: String(site.id), area: area.id },
              search: { ...search, tab: dimension === area.tabs[0]?.id ? undefined : dimension },
            },
          },
          { label: middleTruncate(label, 40) },
        ]}
      />
      <div className="flex flex-col gap-4">
        <MetricsPanel kpis={area.kpis} extraFilters={filter} />
        {['page', 'entry_page', 'exit_page'].includes(dimension) && (
          <Link
            to="/sites/$siteId/transitions"
            params={{ siteId: String(site.id) }}
            search={
              {
                ...search,
                tab: undefined,
                sort: undefined,
                metric: undefined,
                page: value,
              } as never
            }
            className="hit-area inline-flex items-center gap-1.5 self-start rounded-sm text-body font-medium text-fg hover:underline"
          >
            <Split aria-hidden="true" className="size-4 text-fg-subtle" />
            {t('Transitions: where visitors came from and went next')}
            <ChevronRight aria-hidden="true" className="size-3.5" />
          </Link>
        )}
        {propTabs.length > 0 && (
          <BreakdownCard
            key={propTabs.join()}
            area="events"
            title={t('Properties')}
            tabs={propTabs}
            extraFilters={filter}
          />
        )}
        {/* ui-refinement-v3 §2.4/§5.4: detail pages are `12` rows (no viewport columns, no holes). */}
        {cards.map((c) => (
          <BreakdownCard key={c.area} {...c} extraFilters={filter} />
        ))}
      </div>
    </>
  )
}
