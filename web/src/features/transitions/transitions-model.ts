import {
  Bot,
  Download,
  ExternalLink,
  FileText,
  Globe,
  LogOut,
  type LucideIcon,
  Mail,
  Megaphone,
  MoreHorizontal,
  MoveRight,
  RotateCcw,
  Search,
  TextSearch,
  Users,
} from 'lucide-react'
import type { paths } from '@/lib/api/schema.gen'
import { dimensionValueLabel } from '@/lib/format'
import { t } from '@/lib/i18n'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
type Op = paths['/api/v1/sites/{id}/transitions']['post']
export type TransitionsQuery = Json<Op['requestBody']>
export type Transitions = Json<Op['responses']['200']>
export type TransitionGroup = Transitions['next'][number]

export type Side = 'previous' | 'next'

/** One row of a side: a page, a category or an "others" row. */
export interface FlowRow {
  id: string
  kind: TransitionGroup['kind'] | 'others'
  label: string
  /** Page path for page rows (they can become the focus). */
  page?: string
  count: number
  /** Of the focus page's pageviews, 0–1. */
  share: number
  icon: LucideIcon
  /** Category items (shown when expanded): referrer hosts, keywords, outlink hosts, files. */
  items: { value: string; count: number; share: number }[]
  /** Steps of the category not listed in items. */
  rest: number
}

export interface FlowSection {
  id: string
  label: string
  rows: FlowRow[]
}

// UX-14: one name per channel everywhere (lib/format dimensionValueLabel), as in Sources and the ledger.
const channel = (id: string, icon: LucideIcon) => ({
  label: dimensionValueLabel('channel', id),
  icon,
})
const CHANNELS: Record<string, { label: string; icon: LucideIcon }> = {
  search: channel('search', Search),
  social: channel('social', Users),
  // design-system §2: no sparkle icons, also not for AI.
  ai_assistant: channel('ai_assistant', Bot),
  other_websites: channel('other_websites', Globe),
  campaign: channel('campaign', Megaphone),
  email: channel('email', Mail),
  direct: channel('direct', MoveRight),
}

const KINDS: Record<string, { label: string; icon: LucideIcon }> = {
  site_search: { label: t('Internal search'), icon: TextSearch },
  outlink: { label: t('Outlinks'), icon: ExternalLink },
  download: { label: t('Downloads'), icon: Download },
  exit: { label: t('Exits'), icon: LogOut },
}

/** Name of a category row ("Search engines", "Exits"); used by the table's Type column too. */
export function categoryLabel(g: Pick<TransitionGroup, 'kind' | 'channel'>): string {
  if (g.kind === 'entrance') {
    const c = g.channel || 'direct'
    return CHANNELS[c]?.label ?? c.charAt(0).toUpperCase() + c.slice(1).replaceAll('_', ' ')
  }
  return KINDS[g.kind]?.label ?? t('Pages')
}

/**
 * Turns one side of the API result into labelled sections. Previous: Pages, Site search,
 * Entrances (by count). Next: Pages, Site search, Leaving (outlinks, downloads, exits by count).
 * Page rows keep the server order (count desc); the reload of the focus page is labelled.
 */
export function buildSide(side: Side, groups: TransitionGroup[], focus: string): FlowSection[] {
  const pages: FlowRow[] = []
  const search: FlowRow[] = []
  const other: FlowRow[] = []
  for (const g of groups) {
    if (g.kind === 'page') {
      for (const it of g.items) {
        const reload = it.value === focus
        pages.push({
          id: `page:${it.value}`,
          kind: 'page',
          label: reload ? t('Same page (reload)') : it.value,
          page: reload ? undefined : it.value,
          count: it.count,
          share: it.share,
          icon: reload ? RotateCcw : FileText,
          items: [],
          rest: 0,
        })
      }
      if (g.others > 0) {
        pages.push({
          id: 'others:page',
          kind: 'others',
          label: t('{count} other pages', { count: g.others_count }),
          count: g.others,
          share: g.share - g.items.reduce((s, i) => s + i.share, 0),
          icon: MoreHorizontal,
          items: [],
          rest: 0,
        })
      }
      continue
    }
    const meta = g.kind === 'entrance' ? CHANNELS[g.channel || 'direct'] : KINDS[g.kind]
    const row: FlowRow = {
      id: `${g.kind}:${g.channel ?? ''}`,
      kind: g.kind,
      label: categoryLabel(g),
      count: g.count,
      share: g.share,
      icon: meta?.icon ?? Globe,
      items: g.items,
      rest: g.others,
    }
    ;(g.kind === 'site_search' ? search : other).push(row)
  }
  other.sort((a, b) => b.count - a.count)
  const sections: FlowSection[] = [
    { id: 'pages', label: t('Pages'), rows: pages },
    { id: 'search', label: t('Internal search'), rows: search },
    { id: 'other', label: side === 'previous' ? t('Entrances') : t('Leaving'), rows: other },
  ]
  return sections.filter((s) => s.rows.length > 0)
}

/**
 * The walked path (§4 Trail): going back to a page in the trail cuts it there; a new page is
 * appended; at most `max` crumbs, oldest dropped.
 */
export function nextTrail(trail: string[], page: string, max = 8): string[] {
  const i = trail.indexOf(page)
  if (i >= 0) return trail.slice(0, i + 1)
  return [...trail, page].slice(-max)
}

/** Vertical extent of each row's ribbon at the focus bar: stacked in row order, thickness = share × height. */
export function stackRibbons(
  rows: { id: string; share: number }[],
  top: number,
  height: number,
): Map<string, { y: number; t: number }> {
  const out = new Map<string, { y: number; t: number }>()
  let y = top
  for (const r of rows) {
    const item = Math.max(0, r.share) * height
    out.set(r.id, { y, t: item })
    y += item
  }
  return out
}

/**
 * A ribbon whose top edge runs from (x0, y0) to (x1, y1), t0 thick at x0 and t1 thick at x1, as a
 * closed SVG path with horizontal tangents at both ends. Bands are at least 2 px thick so thin
 * steps stay visible; the numbers carry the exact value.
 */
export function ribbonPath(
  x0: number,
  y0: number,
  t0: number,
  x1: number,
  y1: number,
  t1: number,
): string {
  const w0 = Math.max(t0, 2)
  const w1 = Math.max(t1, 2)
  const mx = (x0 + x1) / 2
  const r = (n: number) => Math.round(n * 10) / 10
  return [
    `M${r(x0)},${r(y0)}`,
    `C${r(mx)},${r(y0)} ${r(mx)},${r(y1)} ${r(x1)},${r(y1)}`,
    `L${r(x1)},${r(y1 + w1)}`,
    `C${r(mx)},${r(y1 + w1)} ${r(mx)},${r(y0 + w0)} ${r(x0)},${r(y0 + w0)}`,
    'Z',
  ].join(' ')
}

/** Flat rows for the table view: category items become their own rows, plus the rest. */
export function tableRows(sections: FlowSection[]): {
  id: string
  step: string
  type: string
  page?: string
  count: number
  share: number
}[] {
  const out: ReturnType<typeof tableRows> = []
  for (const s of sections) {
    for (const r of s.rows) {
      const type = r.kind === 'page' || r.kind === 'others' ? t('Page') : r.label
      if (r.items.length === 0) {
        out.push({ id: r.id, step: r.label, type, page: r.page, count: r.count, share: r.share })
        continue
      }
      for (const it of r.items) {
        out.push({
          id: `${r.id}:${it.value}`,
          step: it.value,
          type,
          count: it.count,
          share: it.share,
        })
      }
      if (r.rest > 0) {
        const share = r.share - r.items.reduce((n, i) => n + i.share, 0)
        out.push({ id: `${r.id}:rest`, step: t('Others'), type, count: r.rest, share })
      }
    }
  }
  return out
}
