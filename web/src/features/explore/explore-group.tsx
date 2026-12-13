import { Link } from '@tanstack/react-router'
import { NavGroupHeader, NavItem } from '@/components/ui/nav-item'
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

const ROWS = [
  {
    id: 'explore',
    label: t('Explorer'),
    description: t('Any metric by any dimension'),
    aliases: ['custom reports', 'explorer', 'report builder', 'pivot'],
  },
  {
    id: 'insights',
    label: t('Insights'),
    description: t('What changed since the previous period'),
    aliases: ['insights', 'movers', 'movers and shakers', 'what changed', 'changes'],
  },
] as const

/** navigation.md §10 / design-system §5.2: the Explore group; tools, so no figures (headline `none`). */
export function ExploreGroup({
  site,
  current,
  variant,
  filter,
}: {
  site: Site
  /** The current area segment of the URL (explore, insights, …). */
  current?: string
  variant: 'column' | 'page'
  /** The ledger's row filter (phone Reports page), lower case. */
  filter: string
}) {
  const page = variant === 'page'
  const siteId = site.id
  // Insights is a module; Explorer is core.
  const rows = ROWS.filter(
    (r) =>
      (r.id !== 'insights' || hasFeature(site, 'insights')) &&
      (!filter || [r.label.toLowerCase(), 'explore', ...r.aliases].some((x) => x.includes(filter))),
  )
  const here = rows.some((r) => r.id === current)
  const [groupOpen, toggle] = useNavGroup('explore', site, page || Boolean(filter) || here)
  if (rows.length === 0) return null
  return (
    <>
      {!page && (
        <NavGroupHeader
          label={t('Explore')}
          expanded={groupOpen}
          notable={0}
          onToggle={toggle}
          controls={`ledger-explore-${variant}`}
        />
      )}
      <div id={`ledger-explore-${variant}`} hidden={!groupOpen} className="flex flex-col gap-0.5">
        {rows.map((r) => (
          <NavItem
            key={r.id}
            label={r.label}
            current={current === r.id}
            page={page}
            description={r.description}
            render={(p) => (
              <Link
                to={r.id === 'explore' ? '/sites/$siteId/explore' : '/sites/$siteId/insights'}
                params={{ siteId: String(siteId) }}
                search={carry as never}
                {...p}
              />
            )}
          />
        ))}
      </div>
    </>
  )
}
