import { keepPreviousData, useQueries } from '@tanstack/react-query'
import { keys } from '@/lib/api/keys'
import { lower, t } from '@/lib/i18n'
import {
  api,
  type Query,
  type QueryResult,
  type Site,
  toRecords,
  unwrap,
  useCatalog,
} from './api/client'
import { AREAS, type Headline, METRICS, OVERVIEW_HEADLINE } from './areas'
import { checkComparability, type GoodDirection, goodDirectionOf } from './compare'
import { dayKey, eachDay, type Period, ymd } from './dates'
import { toApiFilters } from './filters'
import { dimensionValueLabel, formatCount, formatDayRange, formatWholePercent } from './format'
import { currentLocale } from './locale'
import { chipsOf, comparisonPeriod, resolvePeriod, type SiteSearch } from './search-params'

// ponytail: fixed thresholds; per-metric thresholds in the catalog, then a significance test.
export const NOTABLE = { pct: 0.1, pp: 5, floorCount: 100, floorVisitors: 200 }

export type NotableInput =
  | { kind: 'count'; current: number; previous: number }
  | {
      kind: 'top'
      currentTop: string
      previousTop: string
      /** Shares as fractions of the period's visitors. */
      currentShare: number
      previousShare: number
      currentVisitors: number
      previousVisitors: number
    }

/** navigation.md §6.2: a delta shows only when comparable, above the volume floor and big enough. */
export function isNotable(x: NotableInput, comparable: boolean): boolean {
  if (!comparable) return false
  if (x.kind === 'count') {
    if (x.current < NOTABLE.floorCount || x.previous < NOTABLE.floorCount) return false
    return Math.abs((x.current - x.previous) / x.previous) >= NOTABLE.pct
  }
  if (x.currentVisitors < NOTABLE.floorVisitors || x.previousVisitors < NOTABLE.floorVisitors)
    return false
  if (x.currentTop !== x.previousTop) return false
  return Math.abs(x.currentShare - x.previousShare) * 100 >= NOTABLE.pp
}

export interface IndexFigure {
  value: string
  qualifier?: string
  delta?: { text: string; direction: 'up' | 'down'; tone: 'good' | 'bad' | 'neutral' }
  /** Short screen-reader description (≤ 8 words). */
  description: string
  /** Tooltip: exact and previous values. */
  tooltip: string
  /** The row's own query is still pending (a skeleton, never "–"). */
  loading?: boolean
}

type Rec = Record<string, unknown> | undefined
export interface FigureInput {
  totals: Rec
  previousTotals: Rec
  /** Top row per dimension, current and previous period; `pending` while its query loads. */
  tops: Record<string, { current: Rec; previous: Rec; pending?: boolean }>
  comparable: boolean
  comparisonLabel: string
  locale?: string
  /** Catalog good_direction per metric (B1). */
  good?: Record<string, GoodDirection>
}

const n = (r: Rec, k: string) => Number(r?.[k] ?? 0)
const NOUN: Record<string, string> = {
  channel: 'channel',
  country: 'country',
  device_type: 'device',
}

/** Pure: query rows → one figure per ledger row ("overview" + area ids). */
export function buildFigures(input: FigureInput): Record<string, IndexFigure> {
  const percent = { format: (f: number) => formatWholePercent(f, input.locale) }
  const out: Record<string, IndexFigure> = {}
  const rows: [string, Headline][] = [
    ['overview', OVERVIEW_HEADLINE],
    ...AREAS.map((a) => [a.id, a.headline] as [string, Headline]),
  ]
  for (const [id, h] of rows) {
    if (h.kind === 'count') {
      const cur = n(input.totals, h.metric)
      const prev = n(input.previousTotals, h.metric)
      const label = METRICS[h.metric]?.label ?? h.metric
      const notable =
        input.previousTotals !== undefined &&
        isNotable({ kind: 'count', current: cur, previous: prev }, input.comparable)
      const change = prev > 0 ? (cur - prev) / prev : 0
      const good = goodDirectionOf(h.metric, input.good?.[h.metric])
      const up = change > 0
      out[id] = {
        // A counted zero is "0"; "–" is only for no data (design-system §4.8).
        value: input.totals ? formatCount(cur, 'compact', input.locale) : '',
        delta: notable
          ? {
              text: percent.format(Math.abs(change)),
              direction: up ? 'up' : 'down',
              tone: good === 'neutral' ? 'neutral' : (good === 'up') === up ? 'good' : 'bad',
            }
          : undefined,
        description: `${formatCount(cur, 'table', input.locale)} ${lower(label)}${notable ? `, ${up ? t('up {n} percent', { n: Math.round(Math.abs(change) * 100) }) : t('down {n} percent', { n: Math.round(Math.abs(change) * 100) })}` : ''}`,
        tooltip: `${label} ${formatCount(cur, 'table', input.locale)}.${input.previousTotals ? ` ${t('Previous period ({comparisonLabel}): {previousText}', { comparisonLabel: input.comparisonLabel, previousText: formatCount(prev, 'table', input.locale) })}.` : ''}`,
      }
    } else if (h.kind === 'top') {
      const top = input.tops[h.dimension]
      const total = n(input.totals, 'visitors')
      const prevTotal = n(input.previousTotals, 'visitors')
      const raw = String(top?.current?.[h.dimension] ?? '')
      const prevRaw = String(top?.previous?.[h.dimension] ?? '')
      const share = total ? n(top?.current, 'visitors') / total : 0
      const prevShare = prevTotal ? n(top?.previous, 'visitors') / prevTotal : 0
      const name = dimensionValueLabel(h.dimension, raw)
      // An unknown country has no code: its name ("Unknown") says what the share is of.
      const qualifier = h.dimension === 'country' && raw ? raw : name
      const notable =
        top?.previous !== undefined &&
        isNotable(
          {
            kind: 'top',
            currentTop: raw,
            previousTop: prevRaw,
            currentShare: share,
            previousShare: prevShare,
            currentVisitors: total,
            previousVisitors: prevTotal,
          },
          input.comparable,
        )
      const pp = Math.round((share - prevShare) * 100)
      const pct = percent.format(share)
      out[id] = {
        // A row shows its figure or nothing (no "–" while loading or without data).
        value: top?.current ? pct : '',
        qualifier: top?.current ? qualifier : undefined,
        loading: top?.pending,
        delta: notable
          ? { text: `${Math.abs(pp)}pp`, direction: pp > 0 ? 'up' : 'down', tone: 'neutral' }
          : undefined,
        description: top?.current
          ? t('Top {value} {name}, {round} percent of visitors{value2}', {
              value: NOUN[h.dimension] ?? h.dimension,
              name,
              round: Math.round(share * 100),
              value2: notable
                ? pp > 0
                  ? t(', up {abs} points', { abs: Math.abs(pp) })
                  : t(', down {abs} points', { abs: Math.abs(pp) })
                : '',
            })
          : t('No data'),
        tooltip: top?.current
          ? t('{name}: {pct} of visitors.{value}', {
              name,
              pct,
              value:
                prevRaw && prevRaw !== raw
                  ? ` ${t('Top was {value} in the previous period.', { value: dimensionValueLabel(h.dimension, prevRaw) })}`
                  : '',
            })
          : t('No data in this period'),
      }
    }
  }
  return out
}

const TOP_DIMENSIONS = ['channel', 'country', 'device_type']

/**
 * navigation.md §12: 4 queries per period (+ the previous period's daily visitors for the
 * coverage check), over POST /api/v1/query with the page's filters; cached, previous data kept.
 */
export function useIndexFigures(site: Site | undefined, search: SiteSearch) {
  const tz = site?.timezone || 'UTC'
  const today = ymd(new Date(), tz)
  // Same period rules as the site's pages (site-context), so ledger, switcher and KPIs agree (B17).
  const firstEventDay = site?.first_event_at ? ymd(new Date(site.first_event_at), tz) : undefined
  const { period } = resolvePeriod(search, today, firstEventDay)
  const comparison = comparisonPeriod(period, search.compare, search)
  let filters: Query['filters'] = []
  try {
    filters = toApiFilters(chipsOf(search).chips)
  } catch {
    // Unsupported operator: the page shows the error; the ledger uses no filters.
  }
  const scope = (p: Period) => ({
    site_ids: site ? [site.id] : [],
    timezone: tz,
    ...p,
    ...(filters?.length ? { filters } : {}),
  })
  const bodies: Query[] = []
  for (const p of comparison ? [period, comparison] : [period]) {
    bodies.push({ ...scope(p), metrics: ['visitors', 'pageviews', 'events'] })
    for (const d of TOP_DIMENSIONS) {
      bodies.push({ ...scope(p), metrics: ['visitors'], dimensions: [d], limit: 1 })
    }
  }
  if (comparison) bodies.push({ ...scope(comparison), metrics: ['visitors'], interval: 'day' })
  const catalog = useCatalog()
  const results = useQueries({
    queries: bodies.map((body) => ({
      queryKey: keys.query(body),
      queryFn: () => unwrap(api.POST('/api/v1/query', { body })),
      enabled: Boolean(site),
      staleTime: 60_000,
      placeholderData: keepPreviousData,
    })),
  })
  const first = (i: number): Rec => {
    const d = results[i]?.data as QueryResult | undefined
    return d ? toRecords(d)[0] : undefined
  }
  const per = 1 + TOP_DIMENSIONS.length
  const daily = comparison ? (results[per * 2]?.data as QueryResult | undefined) : undefined
  let comparable = false
  if (comparison && daily) {
    const withData = new Set(
      toRecords(daily)
        .filter((r) => Number(r.visitors ?? 0) > 0)
        .map((r) => dayKey(r.date, tz)),
    )
    comparable = checkComparability({
      previousFrom: comparison.from,
      // T2a (B3): no previous period before the site's first event.
      firstEventDay,
      previousTo: comparison.to,
      previousDaysWithData: eachDay(comparison).filter((d) => withData.has(d)).length,
    }).ok
  }
  const comparisonLabel = comparison ? formatDayRange(comparison.from, comparison.to) : ''
  const figures = buildFigures({
    totals: first(0),
    previousTotals: comparison ? first(per) : undefined,
    tops: Object.fromEntries(
      TOP_DIMENSIONS.map((d, i) => [
        d,
        {
          current: first(1 + i),
          previous: comparison ? first(per + 1 + i) : undefined,
          pending: results[1 + i]?.isPending,
        },
      ]),
    ),
    comparable,
    comparisonLabel,
    locale: currentLocale().locale,
    good: Object.fromEntries(
      (catalog.data?.metrics ?? []).map((m) => [m.id, m.good_direction as GoodDirection]),
    ),
  })
  return {
    figures,
    /** Newest fetch time of the figures (ms epoch), for "Updated 12 s ago". */
    updatedAt: Math.max(0, ...results.map((r) => r.dataUpdatedAt)),
    loading: results[0]?.isPending ?? true,
    fetching: results.some((r) => r.isFetching),
    error: results.some((r) => r.isError),
    retry: () => {
      for (const r of results) if (r.isError) r.refetch()
    },
    period,
    comparison,
    comparable,
    filterCount: chipsOf(search).chips.length,
  }
}
