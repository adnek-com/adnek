import type { Query, Site } from './api/client'
import { FIRST_RUN_RANGE, firstRunPreset, presets } from './calendar'
import { previousPeriod } from './compare'
import { type Period, ymd } from './dates'
import {
  type ApiFilter,
  type FilterChip,
  FilterSyntaxError,
  parseFilters,
  toApiFilters,
} from './filters'
import { t } from './i18n'

/**
 * URL state of every site page (design-system §5.4–§5.6). Defaults are omitted from the URL.
 * `f` is the Matomo segment syntax of lib/filters.ts.
 */
export interface SiteSearch {
  range?: string
  from?: string
  to?: string
  compare?: 'year' | 'off'
  /** Custom comparison range (§5.4 "Custom…"); only without `compare`. */
  cfrom?: string
  cto?: string
  f?: string
  metric?: string
  tab?: string
  sort?: string
  /** Locations map scope: europe | DE … (absent = world). */
  geo?: string
}

/** Search carried to another site page: range, comparison and filters stay; per-page state goes. */
export const carrySiteSearch = (s: SiteSearch) => ({
  ...s,
  tab: undefined,
  sort: undefined,
  metric: undefined,
  page: undefined,
})

export const DEFAULT_RANGE = '30d'
const DAY = /^\d{4}-\d{2}-\d{2}$/
const str = (v: unknown) => (typeof v === 'string' && v !== '' ? v : undefined)

export function validateSiteSearch(s: Record<string, unknown>): SiteSearch {
  const out: SiteSearch = {}
  const from = str(s.from)
  const to = str(s.to)
  if (from && to && DAY.test(from) && DAY.test(to) && from <= to) {
    out.from = from
    out.to = to
  } else if (str(s.range)) out.range = str(s.range) // the default depends on the site: setPeriod omits it
  if (s.compare === 'year' || s.compare === 'off') out.compare = s.compare
  const cfrom = str(s.cfrom)
  const cto = str(s.cto)
  if (!out.compare && cfrom && cto && DAY.test(cfrom) && DAY.test(cto) && cfrom <= cto) {
    out.cfrom = cfrom
    out.cto = cto
  }
  for (const k of ['f', 'metric', 'tab', 'sort', 'geo'] as const) {
    const v = str(s[k])
    if (v) out[k] = v
  }
  return out
}

/**
 * The range without `range`/`from`/`to` in the URL: "Last 30 days" (complete days), or — while the
 * site's first event lies inside it, or none is known yet — the same 30 days including today (T5).
 */
export function defaultRangeKey(today: string, firstEventDay?: string): string {
  const d = presets(today).find((x) => x.key === DEFAULT_RANGE)
  return !firstEventDay || (d && firstEventDay >= d.from) ? FIRST_RUN_RANGE : DEFAULT_RANGE
}

/** The current period and the preset key it came from (undefined for a custom range). */
export function resolvePeriod(
  s: SiteSearch,
  today: string,
  firstEventDay?: string,
): { period: Period; presetKey?: string } {
  if (s.from && s.to) return { period: { from: s.from, to: s.to } }
  const list = [...presets(today), firstRunPreset(today)]
  const p =
    list.find((x) => x.key === (s.range ?? defaultRangeKey(today, firstEventDay))) ??
    list.find((x) => x.key === DEFAULT_RANGE)
  if (!p) throw new Error('missing default preset')
  return { period: { from: p.from, to: p.to }, presetKey: p.key }
}

const shiftYear = (day: string) =>
  `${Number(day.slice(0, 4)) - 1}${day.slice(4)}`.replace('-02-29', '-02-28')

/** Compare modes of the compare menu (§5.4); `custom` = `cfrom`/`cto` in the URL. */
export type CompareMode = 'previous' | 'year' | 'custom' | 'off'

export function compareModeOf(s: SiteSearch): CompareMode {
  return s.compare ?? (s.cfrom && s.cto ? 'custom' : 'previous')
}

/** URL patch for a compare mode; `custom` needs the range. Defaults are omitted. */
export function comparePatch(
  mode: CompareMode,
  custom?: Period,
): Pick<SiteSearch, 'compare' | 'cfrom' | 'cto'> {
  if (mode === 'custom' && custom) return { compare: undefined, cfrom: custom.from, cto: custom.to }
  return {
    compare: mode === 'year' || mode === 'off' ? mode : undefined,
    cfrom: undefined,
    cto: undefined,
  }
}

/** Comparison period for the compare mode (§5.4); undefined when comparison is off. */
export function comparisonPeriod(
  period: Period,
  compare: SiteSearch['compare'],
  custom?: Pick<SiteSearch, 'cfrom' | 'cto'>,
): Period | undefined {
  if (compare === 'off') return undefined
  if (!compare && custom?.cfrom && custom.cto) return { from: custom.cfrom, to: custom.cto }
  if (compare === 'year') return { from: shiftYear(period.from), to: shiftYear(period.to) }
  return previousPeriod(period.from, period.to)
}

/** Parses `f`; a malformed value yields no chips plus the error text (never a crash). */
export function chipsOf(s: SiteSearch): { chips: FilterChip[]; error?: string } {
  if (!s.f) return { chips: [] }
  try {
    return { chips: parseFilters(s.f) }
  } catch (e) {
    return { chips: [], error: e instanceof FilterSyntaxError ? e.message : t('Invalid filter') }
  }
}

/** `sort=pageviews.asc` ↔ { id, desc }. */
export function parseSort(v: string | undefined): { id: string; desc: boolean } | undefined {
  if (!v) return undefined
  const [id, dir] = v.split('.')
  return id ? { id, desc: dir !== 'asc' } : undefined
}

/** What a site page derives from its site and URL: SiteProvider's values, and the route loaders'. */
export interface SiteState {
  timezone: string
  period: Period
  presetKey?: string
  /** The range key the URL leaves out. */
  defaultKey: string
  /** Undefined when comparison is off. */
  comparison?: Period
  chips: FilterChip[]
  filterError?: string
  /** site_ids + timezone + filters for every query of the page. */
  base: Pick<Query, 'site_ids' | 'timezone' | 'filters'>
}

/** Today in the site's time zone. */
export const siteToday = (site: Pick<Site, 'timezone'>, now = new Date()) =>
  ymd(now, site.timezone || 'UTC')

/** Pure, so a route loader and the page derive the same period and filters, and their queries one key. */
export function siteState(
  site: Pick<Site, 'id' | 'timezone' | 'first_event_at'>,
  search: SiteSearch,
  today: string,
): SiteState {
  const timezone = site.timezone || 'UTC'
  const firstEventDay = site.first_event_at
    ? ymd(new Date(site.first_event_at), timezone)
    : undefined
  const { period, presetKey } = resolvePeriod(search, today, firstEventDay)
  const { chips, error } = chipsOf(search)
  let filters: ApiFilter[] = []
  let filterError = error
  try {
    filters = toApiFilters(chips)
  } catch (e) {
    filterError = e instanceof Error ? e.message : String(e)
  }
  return {
    timezone,
    period,
    presetKey,
    defaultKey: defaultRangeKey(today, firstEventDay),
    comparison: comparisonPeriod(period, search.compare, search),
    chips,
    filterError,
    base: { site_ids: [site.id], timezone, ...(filters.length ? { filters } : {}) },
  }
}
