import { useNavigate } from '@tanstack/react-router'
import { Copy, ExternalLink, Filter, FilterX, PanelRightOpen, Split, UserRound } from 'lucide-react'
import type { RowAction } from '@/components/ui/data-table'
import { areaOfDimension } from '@/lib/areas'
import { copyText } from '@/lib/clipboard'
import { isAppSite } from '@/lib/features'
import { t } from '@/lib/i18n'
import { useSite, withChip } from './site-context'

type Row = Record<string, unknown>

/** URL a row value points to, when it is one (pages, referrers, URLs). */
function urlOf(dimension: string, value: string, domain: string): string | undefined {
  if (!value) return undefined
  if (dimension === 'page' || dimension === 'entry_page' || dimension === 'exit_page')
    return `https://${domain}${value.startsWith('/') ? '' : '/'}${value}`
  if (dimension === 'referrer_host' || dimension === 'host') return `https://${value}`
  if (dimension === 'url') return value.startsWith('http') ? value : `https://${value}`
  return undefined
}

/**
 * §5.6 gestures for one dimension: click = filter in place, Shift+Enter = detail, and the row ⋯
 * menu. Every filter change is one history entry (setChips → navigate).
 */
export function useRowGestures(dimension: string) {
  const { chips, setChips, site, search } = useSite()
  const navigate = useNavigate()
  const area = areaOfDimension(dimension)
  const raw = (r: Row) => String(r[dimension] ?? '')

  const filterBy = (r: Row, op: 'is' | 'is_not' = 'is') =>
    setChips(withChip(chips, { dimension, op, values: [raw(r)] }))
  const openDetail = (r: Row) => {
    if (!area || !raw(r)) return
    navigate({
      to: '/sites/$siteId/$area/$dimension/$value',
      params: { siteId: String(site.id), area: area.id, dimension, value: raw(r) },
      search: { ...search, tab: undefined, sort: undefined, metric: undefined },
    })
  }

  const actions: RowAction<Row>[] = [
    ...(area ? [{ label: t('Open detail'), icon: PanelRightOpen, onSelect: openDetail }] : []),
    // Pages: walk the path from this page.
    ...(['page', 'entry_page', 'exit_page'].includes(dimension)
      ? [
          {
            label: t('Transitions'),
            icon: Split,
            hidden: (r: Row) => !raw(r),
            onSelect: (r: Row) =>
              navigate({
                to: '/sites/$siteId/transitions',
                params: { siteId: String(site.id) },
                search: {
                  ...search,
                  tab: undefined,
                  sort: undefined,
                  metric: undefined,
                  page: raw(r),
                } as never,
              }),
          },
        ]
      : []),
    // User IDs: every visit of the user, from all devices (P-08; the visits log's user panel).
    ...(dimension === 'user_id' && site.kind !== 'group'
      ? [
          {
            label: t('User profile'),
            icon: UserRound,
            hidden: (r: Row) => !raw(r),
            onSelect: (r: Row) =>
              navigate({
                to: '/sites/$siteId/visits',
                params: { siteId: String(site.id) },
                search: {
                  ...search,
                  tab: undefined,
                  sort: undefined,
                  metric: undefined,
                  user: raw(r),
                } as never,
              }),
          },
        ]
      : []),
    { label: t('Filter by'), icon: Filter, onSelect: (r) => filterBy(r) },
    { label: t('Exclude'), icon: FilterX, onSelect: (r) => filterBy(r, 'is_not') },
    {
      label: t('Copy value'),
      icon: Copy,
      separatorBefore: true,
      onSelect: (r) => void copyText(raw(r)),
    },
  ]
  // App screens have no web address.
  if (
    !isAppSite(site) &&
    ['page', 'entry_page', 'exit_page', 'referrer_host', 'host', 'url'].includes(dimension)
  ) {
    actions.push({
      label: t('Open URL'),
      icon: ExternalLink,
      onSelect: (r) => {
        const url = urlOf(dimension, raw(r), site.domain)
        if (url) window.open(url, '_blank', 'noopener,noreferrer')
      },
    })
  }
  return { actions, onRowActivate: (r: Row) => filterBy(r), onRowDetail: openDetail }
}
