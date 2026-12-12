import { useMemo } from 'react'
import { tokensFor } from '@/lib/chart-theme'
import { classBreaks, classOf, rampFor } from '@/lib/geo'
import { t } from '@/lib/i18n'
import { useMoreContrast } from '@/lib/media'
import { useIsDark } from '@/lib/theme'
import { cn } from '@/lib/utils'

/**
 * Sequential heatmap of one metric over two bucketed dimensions:
 * one hue (the map ramp), quantile classes, zero = --selected. An HTML table, so it is its own
 * accessible table view; each cell names its exact value. Row and column order come from the catalog.
 */
export function Heatmap({
  caption,
  rows,
  cols,
  rowLabel = (v) => v,
  colLabel = (v) => v,
  value,
  format,
  className,
}: {
  caption: string
  rows: string[]
  cols: string[]
  rowLabel?: (v: string) => string
  colLabel?: (v: string, i: number) => string
  /** The metric at (row, col); undefined = no data. */
  value: (row: string, col: string) => number | undefined
  format: (v: number) => string
  className?: string
}) {
  const dark = useIsDark()
  const item = tokensFor(dark, useMoreContrast())
  const all = useMemo(
    () => rows.flatMap((r) => cols.map((c) => value(r, c) ?? 0)),
    [rows, cols, value],
  )
  const breaks = useMemo(() => classBreaks(all.filter((v) => v > 0)), [all])
  const colors = useMemo(() => rampFor(breaks.length, dark), [breaks.length, dark])
  const fill = (v: number) => (v > 0 ? (colors[classOf(v, breaks)] ?? item.zero) : item.zero)
  return (
    <div className={cn('flex flex-col gap-3', className)}>
      <div className="overflow-x-auto">
        <table className="w-full min-w-[40rem] table-fixed border-separate border-spacing-0.5 text-caption tabular-nums">
          <caption className="sr-only">{caption}</caption>
          <thead>
            <tr>
              <th scope="col" className="w-24" />
              {cols.map((c, i) => (
                <th
                  key={c}
                  scope="col"
                  className="pb-1 text-left font-normal whitespace-nowrap text-fg-subtle"
                >
                  {/* Selective labels: every third column, the rest stay for screen readers. */}
                  <span className={i % 3 === 0 ? undefined : 'sr-only'}>{colLabel(c, i)}</span>
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((r) => (
              <tr key={r}>
                <th
                  scope="row"
                  className="pr-2 text-left font-normal whitespace-nowrap text-fg-muted"
                >
                  {rowLabel(r)}
                </th>
                {cols.map((c, i) => {
                  const v = value(r, c) ?? 0
                  const label = `${rowLabel(r)} ${colLabel(c, i)}: ${format(v)}`
                  return (
                    <td
                      key={c}
                      title={label}
                      aria-label={label}
                      className="h-6 rounded-xs forced-colors:border forced-colors:border-[CanvasText]"
                      style={{ background: fill(v) }}
                    />
                  )
                })}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {breaks.length > 0 && (
        <ul
          aria-label={t('Legend')}
          className="flex flex-wrap gap-x-4 gap-y-1 text-caption text-fg-muted tabular-nums"
        >
          {breaks.map((b, i) => (
            <li key={b} className="flex items-center gap-1.5">
              <span
                aria-hidden="true"
                className="size-3 rounded-xs forced-colors:border forced-colors:border-[CanvasText]"
                style={{ background: colors[i] }}
              />
              {i === 0
                ? t('up to {b}', { b: format(b) })
                : `${format(breaks[i - 1] as number)}–${format(b)}`}
            </li>
          ))}
          <li className="flex items-center gap-1.5">
            <span
              aria-hidden="true"
              className="size-3 rounded-xs border border-border"
              style={{ background: item.zero }}
            />
            {t('None')}
          </li>
        </ul>
      )}
    </div>
  )
}
