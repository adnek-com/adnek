import { Link } from '@tanstack/react-router'
import { NavGroupHeader, NavItem } from '@/components/ui/nav-item'
import type { Site } from '@/lib/api/client'
import { useNavGroup } from '@/lib/features'
import { t } from '@/lib/i18n'
import { AI_ALIASES, BOTS_ALIASES } from './bots-api'

/** Same carry rule as the ledger: keep range, comparison and filters; drop per-page state. */
const carry = (s: Record<string, unknown>) => ({
  ...s,
  tab: undefined,
  sort: undefined,
  metric: undefined,
})

const ROWS = [
  {
    id: 'ai-traffic',
    label: t('AI traffic'),
    description: t('AI assistants, agents and AI crawlers'),
    aliases: AI_ALIASES,
  },
  {
    id: 'bots',
    label: t('Bots'),
    description: t('Crawlers, previews, monitors and scripts'),
    aliases: BOTS_ALIASES,
  },
] as const

/** The Bots & AI group of a website: traffic that is not a person reading; core, no figures. */
export function BotsGroup({
  site,
  current,
  variant,
  filter,
}: {
  site: Site
  /** The current area segment of the URL. */
  current?: string
  variant: 'column' | 'page'
  /** The ledger's row filter (phone Reports page), lower case. */
  filter: string
}) {
  const page = variant === 'page'
  const rows = ROWS.filter(
    (r) => !filter || [r.label.toLowerCase(), ...r.aliases].some((x) => x.includes(filter)),
  )
  const here = rows.some((r) => r.id === current)
  const [groupOpen, toggle] = useNavGroup('bots', site, page || Boolean(filter) || here)
  if (rows.length === 0) return null
  return (
    <>
      {!page && (
        <NavGroupHeader
          label={t('Bots & AI')}
          expanded={groupOpen}
          notable={0}
          onToggle={toggle}
          controls={`ledger-bots-${variant}`}
        />
      )}
      <div id={`ledger-bots-${variant}`} hidden={!groupOpen} className="flex flex-col gap-0.5">
        {rows.map((r) => (
          <NavItem
            key={r.id}
            label={r.label}
            current={current === r.id}
            page={page}
            description={r.description}
            render={(p) => (
              <Link
                to={r.id === 'bots' ? '/sites/$siteId/bots' : '/sites/$siteId/ai-traffic'}
                params={{ siteId: String(site.id) }}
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
