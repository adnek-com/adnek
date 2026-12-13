import { Link } from '@tanstack/react-router'
import { EmptyState } from '@/components/ui/empty-state'
import { AreaReport } from '@/features/report/area-report'
import { useSite } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import type { Area } from '@/lib/areas'
import { t, tr } from '@/lib/i18n'
import { useCustomDimensions } from './tracking-api'

/**
 * Traffic › Custom dimensions: the area report with one tab per active custom
 * dimension of the site. Action-scoped tabs count actions (props.<key>), visit-scoped ones visits
 * (visit_props.<key>, so bounce rate and visit duration work there too).
 */
export function CustomDimensionsReport({ area }: { area: Area }) {
  const { site } = useSite()
  const dims = useCustomDimensions(site.id)
  const active = (dims.data ?? []).filter((d) => d.active)
  if (dims.isPending) return <SiteToolbar title={area.label} />
  if (active.length === 0) {
    return (
      <>
        <SiteToolbar title={area.label} />
        <EmptyState size="page" title={t('No custom dimensions yet')}>
          {tr(
            'Name a property your website or app sends, such as a plan or a page category, in {link}. Its report includes past data.',
            {
              link: (
                <Link
                  to="/settings/$pane"
                  params={{ pane: 'dimensions' }}
                  className="text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
                >
                  {t('Settings › Custom dimensions')}
                </Link>
              ),
            },
          )}
        </EmptyState>
      </>
    )
  }
  const tabs = active.map((d) => ({
    id: d.dimension,
    label: d.name,
    // Visit scope: visit-level metrics too; action scope: per-action counts.
    metrics:
      d.scope === 'visit'
        ? ['visits', 'visitors', 'bounce_rate', 'avg_visit_duration']
        : ['visitors', 'pageviews', 'events'],
  }))
  return <AreaReport area={{ ...area, tabs }} />
}
