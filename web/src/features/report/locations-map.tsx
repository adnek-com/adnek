import { useQuery } from '@tanstack/react-query'
import { MapChart } from 'echarts/charts'
import { registerMap, use } from 'echarts/core'
import { useCallback, useMemo, useState } from 'react'
import { Card, CardFooter, CardHeader, CardTitle } from '@/components/ui/card'
import { Chart, type ChartOption } from '@/components/ui/chart'
import { EmptyState } from '@/components/ui/empty-state'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { toRecords, useStats } from '@/lib/api/client'
import { tokensFor } from '@/lib/chart-theme'
import { type FilterChip, serializeFilters } from '@/lib/filters'
import { countryName, dimensionValueLabel, formatMetric, formatPercent } from '@/lib/format'
import {
  escapeHtml,
  type GeoScope,
  hasRegionMap,
  isCountryScope,
  joinRows,
  mapFile,
  parseGeo,
  rampFor,
  scopeDimension,
} from '@/lib/geo'
import { lower, t, tr } from '@/lib/i18n'
import { useMoreContrast } from '@/lib/media'
import { toFraction, useMetricInfo } from '@/lib/metrics'
import type { SiteSearch } from '@/lib/search-params'
import { useIsDark } from '@/lib/theme'
import { cn } from '@/lib/utils'
import { useWithGoalKpis } from '../goals/goal-kpis'
import { NoDataEmpty } from './breakdown'
import { useSite, withChip } from './site-context'

use([MapChart])

const GEOIP_DOCS =
  'https://github.com/adnek-com/adnek/blob/main/docs/configuration.md#geoip-db-ip-lite'
// D5: plot 360 px, 280 px below a 64rem page container.
// The world is about 2:1: below 64rem the box takes that shape (no blank bands around the map).
const HEIGHT = 'aspect-2/1 @min-[64rem]/page:aspect-auto @min-[64rem]/page:h-90'
// design-system §3.2 links: --fg, underline in --border-input, --fg on hover.
const LINK = 'link text-fg'

/**
 * Fetches /geo/<file>.geojson once per session and registers it; resolves to the feature keys and
 * the width/height ratio of the (pre-projected) outline.
 */
export async function loadGeometry(file: string): Promise<{ keys: string[]; aspect: number }> {
  let g: { features: { properties: { iso: string }; geometry: { coordinates: unknown } | null }[] }
  try {
    const r = await fetch(`${import.meta.env.BASE_URL}geo/${file}.geojson`)
    if (!r.ok) throw new Error(`geo/${file}.geojson: HTTP ${r.status}`)
    g = await r.json()
  } catch (e) {
    console.error(e)
    throw new Error(t('The map outline didn’t download. Try again.'))
  }
  // Micro-states can round away to a null geometry at 1 km precision.
  g.features = g.features.filter((f) => f.geometry)
  registerMap(file, g as never)
  const b = [Infinity, Infinity, -Infinity, -Infinity]
  const walk = (c: unknown): void => {
    if (!Array.isArray(c)) return
    if (typeof c[0] === 'number') {
      const [x, y] = c as number[]
      b[0] = Math.min(b[0] as number, x as number)
      b[1] = Math.min(b[1] as number, y as number)
      b[2] = Math.max(b[2] as number, x as number)
      b[3] = Math.max(b[3] as number, y as number)
    } else for (const p of c) walk(p)
  }
  for (const f of g.features) walk(f.geometry?.coordinates)
  return {
    keys: g.features.map((f) => f.properties.iso),
    aspect: ((b[2] as number) - (b[0] as number)) / ((b[3] as number) - (b[1] as number)),
  }
}

/** The outline of `file`, fetched and registered once per session. */
export const useGeometry = (file: string) =>
  useQuery({
    queryKey: ['geo', file],
    queryFn: () => loadGeometry(file),
    staleTime: Number.POSITIVE_INFINITY,
    gcTime: Number.POSITIVE_INFINITY,
  })

/** Live width/height of an element (the map box), for fitting the outline without stretching. */
export function useBoxRatio() {
  const [ratio, setRatio] = useState(0)
  const ref = useCallback((el: HTMLDivElement | null) => {
    if (!el) return
    const ro = new ResizeObserver(([e]) => {
      const r = e?.contentRect
      if (r?.height) setRatio(r.width / r.height)
    })
    ro.observe(el)
    return () => ro.disconnect()
  }, [])
  return [ref, ratio] as const
}

/**
 * URL patch for a click on a map region (maps.md §1): the filter chip, as a table row click; a
 * country with admin-1 geometry also drills in (scope + Regions tab), all in one history entry.
 */
export function clickPatch(
  chips: FilterChip[],
  dimension: string,
  code: string,
): Partial<SiteSearch> {
  const f = serializeFilters(withChip(chips, { dimension, op: 'is', values: [code] }))
  return dimension === 'country' && hasRegionMap(code)
    ? { f, geo: code, tab: 'region', sort: undefined }
    : { f }
}

/** URL patch for a scope change; going up from a country drops the chips the drill-down added. */
export function scopePatch(
  chips: FilterChip[],
  from: GeoScope,
  to: GeoScope,
  tab: string | undefined,
): Partial<SiteSearch> {
  const geo = to === 'world' ? undefined : to
  if (!isCountryScope(from)) return { geo }
  const kept = chips.filter(
    (c) =>
      !(c.dimension === 'country' && c.values.length === 1 && c.values[0] === from) &&
      !(c.dimension === 'region' && c.values.every((v) => v.startsWith(`${from}-`))),
  )
  return {
    geo,
    f: serializeFilters(kept) || undefined,
    tab: tab === 'region' ? undefined : tab,
    sort: undefined,
  }
}

/**
 * Locations choropleth: scope switch, metric, map, legend, unknown note.
 * Lazy chunk: MapChart and the geometry never reach the main bundle.
 */
export default function LocationsMap({ kpis }: { kpis: string[] }) {
  const { base, period, search, setSearch, chips, site } = useSite()
  // The KPI strip's metrics (incl. Conversions with goals): the map follows the pressed KPI.
  const metrics = useWithGoalKpis(kpis, site.id)
  const info = useMetricInfo()
  const dark = useIsDark()
  const contrast = useMoreContrast()
  const x1 = tokensFor(dark, contrast)
  const scope = parseGeo(search.geo)
  const file = mapFile(scope)
  const dimension = scopeDimension(scope)
  const metric = metrics.includes(search.metric ?? '') ? (search.metric as string) : metrics[0]
  const def = info(metric ?? 'visitors')
  const scopeName = isCountryScope(scope)
    ? countryName(scope)
    : scope === 'europe'
      ? t('Europe')
      : ''

  const geometry = useGeometry(file)
  const filters = [
    ...(base.filters ?? []),
    ...(isCountryScope(scope)
      ? [{ dimension: 'country', op: 'eq' as const, values: [scope] }]
      : []),
  ]
  const q = useStats({
    site_ids: base.site_ids,
    timezone: base.timezone,
    ...period,
    filters,
    metrics: [def.id],
    dimensions: [dimension],
    sort: [{ field: def.id, desc: true }],
    limit: 500,
    totals: true,
  })
  const rows = useMemo(() => (q.data ? toRecords(q.data) : []), [q.data])
  const total = Number(q.data?.totals?.[def.id] ?? 0)
  const join = useMemo(
    () =>
      geometry.data
        ? joinRows(geometry.data.keys, rows, dimension, def.id, scope === 'europe')
        : undefined,
    [geometry.data, rows, dimension, def.id, scope],
  )
  const { unit, label: metricLabel } = def
  const additive = unit === 'count'
  const fmt = useMemo(
    () => ({
      label: (code: string) =>
        dimension === 'region' ? dimensionValueLabel('region', code) : countryName(code),
      value: (v: number) => formatMetric(toFraction(unit, v), unit, 'table'),
      share: (v: number) =>
        unit === 'count' && total > 0
          ? t('{share} of {label}', { share: formatPercent(v / total), label: lower(metricLabel) })
          : '',
    }),
    [unit, metricLabel, dimension, total],
  )
  const { label, value } = fmt
  const noGeoIP =
    !isCountryScope(scope) && rows.length > 0 && rows.every((r) => !r[dimension]) && total > 0

  function activate(code: string) {
    const d = join?.data.find((x) => x.name === code)
    if (d && d.value > 0) setSearch(clickPatch(chips, dimension, code))
  }
  function setScope(next: GeoScope) {
    if (next !== scope) setSearch(scopePatch(chips, scope, next, search.tab))
  }

  const [boxRef, ratio] = useBoxRatio()
  const aspect = geometry.data?.aspect ?? 2
  const classes = join?.breaks.length ?? 0
  const colors = useMemo(() => rampFor(classes, dark), [classes, dark])
  const land = tokensFor(dark, contrast).noData
  const option = useMemo(() => {
    if (!join) return undefined
    const fill = (cls: number) => (cls < 0 ? land : (colors[cls] as string))
    return {
      tooltip: {
        trigger: 'item',
        formatter: (p: { name: string; value?: number }) => {
          const v = Number(p.value ?? 0)
          const row = (k: string, val: string) =>
            `<div style="display:flex;gap:16px;justify-content:space-between"><span style="color:${x1.fgMuted}">${escapeHtml(k)}</span><span style="font-weight:500;font-variant-numeric:tabular-nums">${escapeHtml(val)}</span></div>`
          return [
            `<div style="font-weight:600;margin-bottom:2px">${escapeHtml(fmt.label(p.name))}</div>`,
            v > 0
              ? row(metricLabel, fmt.value(v))
              : `<div style="color:${x1.fgMuted}">${t('No data')}</div>`,
            v > 0 && fmt.share(v)
              ? `<div style="color:${x1.fgMuted}">${escapeHtml(fmt.share(v))}</div>`
              : '',
          ].join('')
        },
      },
      series: [
        {
          type: 'map',
          map: file,
          nameProperty: 'iso',
          aspectScale: 1,
          // Fit by the longer side; setting all four box edges would stretch the outline.
          left: 'center',
          top: 'middle',
          ...(aspect > ratio ? { width: '98%' } : { height: '98%' }),
          roam: false,
          selectedMode: false,
          label: { show: false },
          itemStyle: {
            areaColor: land,
            borderColor: contrast ? x1.border : x1.surface,
            borderWidth: contrast ? 1 : 0.5,
          },
          emphasis: { label: { show: false }, itemStyle: { borderColor: x1.fg, borderWidth: 1.5 } },
          data: join.data.map((d) => ({
            name: d.name,
            value: d.value,
            itemStyle: { areaColor: fill(d.cls) },
            emphasis: { itemStyle: { areaColor: fill(d.cls) } },
          })),
        },
      ],
    } as unknown as ChartOption
  }, [join, colors, land, x1, contrast, file, fmt, metricLabel, aspect, ratio])

  const top = join?.data.filter((d) => d.value > 0).slice(0, 3) ?? []
  const summary = t('Map of {label} by {dimension}, {scopeName}. {value}', {
    label: lower(def.label),
    dimension,
    scopeName: scopeName || t('World'),
    value: top.length
      ? `Top: ${top.map((d) => `${label(d.name)} ${value(d.value)}`).join(', ')}.`
      : 'No data.',
  })
  // Shares that round to "0 %" aren't worth a line.
  const visible = (v: number) => (v >= 0.005 ? v : 0)
  const unknownShare = visible(additive && total > 0 && join ? join.unknown / total : 0)
  const unmappedShare = visible(additive && total > 0 && join ? join.unmapped / total : 0)

  const options = [
    { value: 'world', label: t('World') },
    { value: 'europe', label: t('Europe') },
    ...(isCountryScope(scope) ? [{ value: scope, label: scopeName }] : []),
  ]

  return (
    <Card>
      <CardHeader>
        {/* B34: "Map", not the selected scope (the segmented control already says it). */}
        <CardTitle>{t('Map')}</CardTitle>
        <div className="flex flex-wrap items-center gap-2">
          <SegmentedControl
            label={t('Map scope')}
            value={scope}
            onValueChange={setScope}
            options={options}
          />
          <Select
            aria-label={t('Map metric')}
            value={def.id}
            onValueChange={(m) => setSearch({ metric: m === metrics[0] ? undefined : m })}
            options={metrics.map((m) => ({ value: m, label: info(m).label }))}
            className="w-auto min-w-36"
          />
        </div>
      </CardHeader>
      <div className="flex-1 px-(--card-p) pt-3 pb-(--card-p)">
        {geometry.isPending || q.isPending ? (
          <Skeleton className={cn('w-full rounded-lg', HEIGHT)} />
        ) : geometry.isError || q.isError ? (
          <EmptyState
            error
            title={geometry.isError ? t("This map couldn't load.") : t("Locations couldn't load.")}
            className={cn('px-0', HEIGHT)}
            onRetry={() => (geometry.isError ? geometry.refetch() : q.refetch())}
            details={(geometry.error ?? q.error)?.message}
          />
        ) : noGeoIP ? (
          <EmptyState
            title={t('Location data needs a GeoIP database')}
            className={cn('px-0', HEIGHT)}
            link={
              <a href={GEOIP_DOCS} target="_blank" rel="noreferrer" className={LINK}>
                {t('Set up GeoIP')}
              </a>
            }
          >
            {t('Visits recorded without it stay unknown.')}
          </EmptyState>
        ) : total === 0 && !join?.withValue ? (
          <div className={cn('[&>*]:px-0', HEIGHT)}>
            <NoDataEmpty />
          </div>
        ) : (
          option &&
          join && (
            <div ref={boxRef} className={cn('w-full', HEIGHT)}>
              <Chart
                option={option}
                label={summary}
                pointCount={join.withValue}
                describePoint={(i) => {
                  const d = join.data[i]
                  if (!d) return ''
                  const sh = fmt.share(d.value)
                  return `${label(d.name)}: ${value(d.value)} ${lower(metricLabel)}${sh ? `, ${sh}` : ''}`
                }}
                onPointActivate={(i) => {
                  const d = join.data[i]
                  if (d) activate(d.name)
                }}
                className="h-full"
              />
            </div>
          )
        )}
      </div>
      {/* D5: legend, coverage note and attribution share one pinned footer. */}
      <CardFooter className="flex-col items-start gap-2 text-caption font-normal text-fg-muted">
        {option && join && !noGeoIP && (
          <Legend
            breaks={join.breaks}
            colors={colors}
            land={land}
            format={value}
            integer={unit === 'count'}
          />
        )}
        {join && !noGeoIP && (unknownShare > 0 || unmappedShare > 0) && (
          <p>
            {[
              unknownShare > 0 &&
                t('{unknownShare} of {label} have no known {dimension}', {
                  unknownShare: formatPercent(unknownShare),
                  label: lower(def.label),
                  dimension,
                }),
              unmappedShare > 0 &&
                t('{unmappedShare} are in places not drawn on this map', {
                  unmappedShare: formatPercent(unmappedShare),
                }),
            ]
              .filter(Boolean)
              .join(' · ')}
            . {t('The table lists them.')}
          </p>
        )}
        <p className="text-fg-subtle">
          {tr('IP geolocation by {link}', {
            link: (
              <a href="https://db-ip.com" target="_blank" rel="noreferrer" className={LINK}>
                DB-IP
              </a>
            ),
          })}
        </p>
      </CardFooter>
    </Card>
  )
}

/** HTML legend (maps.md §3): class swatches with value ranges, then "No data". */
export function Legend({
  breaks,
  colors,
  land,
  format,
  integer = false,
}: {
  breaks: number[]
  colors: string[]
  land: string
  format: (v: number) => string
  /** Counts: a class starts one above the previous edge ("up to 27 · 28–98"), never on it. */
  integer?: boolean
}) {
  const range = (i: number, b: number) => {
    const prev = breaks[i - 1] as number
    const from = integer && Number.isInteger(prev) ? prev + 1 : prev
    return from === b ? format(b) : `${format(from)}–${format(b)}`
  }
  const swatch = 'size-3 shrink-0 rounded-xs forced-colors:border forced-colors:border-[CanvasText]'
  return (
    <ul
      aria-label={t('Legend')}
      className="flex flex-wrap gap-x-4 gap-y-1 text-caption text-fg-muted tabular-nums"
    >
      {breaks.map((b, i) => (
        <li key={b} className="flex items-center gap-1.5">
          <span aria-hidden="true" className={swatch} style={{ background: colors[i] }} />
          {i === 0 ? t('up to {b}', { b: format(b) }) : range(i, b)}
        </li>
      ))}
      <li className="flex items-center gap-1.5">
        <span
          aria-hidden="true"
          className={cn(swatch, 'border border-border')}
          style={{ background: land }}
        />
        {t('No data')}
      </li>
    </ul>
  )
}
