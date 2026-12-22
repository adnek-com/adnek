import { ChevronDown, ChevronRight } from 'lucide-react'
import { type ReactNode, useEffect, useRef } from 'react'
import { Delta } from '@/components/ui/delta'
import { type Comparability, computeDelta } from '@/lib/compare'
import { formatCount, formatDuration, formatPercent } from '@/lib/format'
import { t, tr } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { type FunnelResult, STEP_FILL, stepName, stepRule, unitWord } from './funnels-api'

type Step = FunnelResult['steps'][number]
/** What the bars need of a step. */
type Figures = { steps: Pick<Step, 'count' | 'from_first' | 'median_seconds_to_next'>[] }

/** Bar width of a step: its share of step 1, at least a 2 px sliver when anyone reached it. */
function width(count: number, first: number): string {
  if (!first || !count) return '0%'
  return `max(2px, ${(count / first) * 100}%)`
}

/**
 * the funnel as horizontal step bars (one series colour on a `--muted`
 * track, v3 §2.9), with the drop-off
 * sentence between two steps as a button that opens `dropOff(i)` (the panel after step i).
 */
export function FunnelBars({
  result,
  previous,
  unit,
  goalName,
  siteName,
  comparisonLabel = '',
  comparability,
  open,
  onToggle,
  dropOff,
  compact = false,
  animate = false,
}: {
  result: Figures
  previous?: Figures
  unit: string
  goalName?: (id: number) => string | undefined
  /** A group's funnel: the name of a step's website or app. */
  siteName?: (id: number) => string | undefined
  comparisonLabel?: string
  /** T2: whether the comparison period may be compared (site's first event). */
  comparability?: Comparability
  /** Index of the step whose drop-off panel is open (the gap after it). */
  open?: number
  onToggle?: (i: number) => void
  dropOff?: (i: number) => ReactNode
  /** The builder preview: thin bars, no drop-off buttons, no deltas. */
  compact?: boolean
  /** Grow the bars in (first render of a report only; design-system §3.8). */
  animate?: boolean
}) {
  const steps = result.steps
  const list = useRef<HTMLOListElement>(null)
  // Mount only: refetches keep this component, so they never re-animate.
  // biome-ignore lint/correctness/useExhaustiveDependencies: the entrance runs once, on mount.
  useEffect(() => {
    if (!animate || window.matchMedia('(prefers-reduced-motion: reduce)').matches) return
    const css = getComputedStyle(document.documentElement)
    const duration = Number.parseFloat(css.getPropertyValue('--duration-chart')) || 300
    const easing = css.getPropertyValue('--ease-out').trim() || 'ease-out'
    list.current?.querySelectorAll<HTMLElement>('[data-bar]').forEach((el, i) => {
      el.animate([{ transform: 'scaleX(0)' }, { transform: 'scaleX(1)' }], {
        duration,
        easing,
        delay: i * 30,
        fill: 'backwards',
      })
    })
  }, [])
  const first = steps[0]?.count ?? 0
  return (
    <ol ref={list} aria-label={t('Funnel steps')} className="@container/funnel flex flex-col">
      {steps.map((s, i) => {
        const name = stepName(s as Step, goalName)
        const rule = stepRule(s as Step, goalName, siteName)
        const prev = previous?.steps[i]
        const delta =
          prev && comparability && !compact
            ? i === 0
              ? computeDelta({
                  current: s.count,
                  previous: prev.count,
                  unit: 'count',
                  comparability,
                })
              : computeDelta({
                  current: s.from_first,
                  previous: prev.from_first,
                  unit: 'percent',
                  comparability,
                })
            : undefined
        const before = steps[i - 1]
        const panelId = `funnel-gap-${i - 1}`
        return (
          // biome-ignore lint/suspicious/noArrayIndexKey: a step is its position; results never reorder.
          <li key={i} className="flex flex-col">
            {before && !compact && (
              <div className="flex flex-col py-1 @3xl/funnel:pl-[calc(3.5rem+min(14rem,30%))]">
                {onToggle ? (
                  <button
                    type="button"
                    aria-expanded={open === i - 1}
                    aria-controls={open === i - 1 ? panelId : undefined}
                    onClick={() => onToggle(i - 1)}
                    className="hit-area inline-flex min-h-8 w-fit items-center gap-1.5 rounded-sm text-callout text-fg-muted hover:text-fg pointer-coarse:min-h-11"
                  >
                    <GapText
                      before={before.count}
                      after={s.count}
                      median={before.median_seconds_to_next}
                    />
                    <span className="sr-only">
                      {t('after step {i};', { i })} {open === i - 1 ? t('hide') : t('show')}{' '}
                      {t('where they went')}
                    </span>
                    {open === i - 1 ? (
                      <ChevronDown aria-hidden="true" className="size-3.5" />
                    ) : (
                      <ChevronRight aria-hidden="true" className="size-3.5" />
                    )}
                  </button>
                ) : (
                  <p className="text-callout text-fg-muted">
                    <GapText
                      before={before.count}
                      after={s.count}
                      median={before.median_seconds_to_next}
                    />
                  </p>
                )}
                {open === i - 1 && dropOff && (
                  <div id={panelId} className="mt-2 mb-1">
                    {dropOff(i - 1)}
                  </div>
                )}
              </div>
            )}
            <div
              className={cn(
                'grid items-center gap-x-3',
                compact
                  ? 'grid-cols-[1.25rem_minmax(0,1fr)_auto] gap-y-1 py-1'
                  : 'grid-cols-[2rem_minmax(0,1fr)_auto] gap-y-1.5 py-1.5 @3xl/funnel:grid-cols-[2rem_minmax(0,min(14rem,30%))_minmax(0,1fr)_5.5rem_4.5rem_5.5rem]',
              )}
            >
              <span
                aria-hidden="true"
                className="text-callout font-medium text-fg-subtle tabular-nums"
              >
                {i + 1}
              </span>
              <span className={cn('min-w-0', !compact && '@max-3xl/funnel:col-span-2')}>
                <span className="block truncate text-body font-medium text-fg" title={name}>
                  {name}
                </span>
                {!compact && (
                  <span className="block truncate text-caption text-fg-subtle" title={rule}>
                    {rule}
                  </span>
                )}
                <span className="sr-only">
                  {t(', step {n}: {count} {unit}, {percent} of entered', {
                    n: i + 1,
                    count: formatCount(s.count),
                    unit: unitWord(unit),
                    percent: formatPercent(i === 0 ? 1 : s.from_first),
                  })}
                </span>
              </span>
              <span
                aria-hidden="true"
                className={cn(
                  'relative block overflow-hidden rounded-sm bg-muted',
                  compact
                    ? 'col-start-2 h-3'
                    : 'h-6 @max-3xl/funnel:col-start-2 @max-3xl/funnel:row-start-2',
                )}
              >
                <span
                  data-bar
                  className={cn('absolute inset-y-0 left-0 origin-left rounded-e-sm', STEP_FILL)}
                  style={{ width: width(s.count, first) }}
                />
              </span>
              <span
                aria-hidden="true"
                className={cn(
                  'text-right text-body text-fg tabular-nums',
                  !compact && '@max-3xl/funnel:row-start-2 @max-3xl/funnel:col-start-3',
                )}
              >
                {formatCount(s.count)}
                {!compact && (
                  <span className="text-callout text-fg-muted @3xl/funnel:hidden">
                    {' '}
                    · {formatPercent(i === 0 ? 1 : s.from_first)}
                  </span>
                )}
              </span>
              {!compact && (
                <>
                  <span
                    aria-hidden="true"
                    className="text-right text-callout text-fg-muted tabular-nums @max-3xl/funnel:hidden"
                  >
                    {formatPercent(i === 0 ? 1 : s.from_first)}
                  </span>
                  <span className="flex justify-end @max-3xl/funnel:hidden">
                    {delta && (
                      <Delta
                        delta={delta}
                        comparisonLabel={comparisonLabel}
                        previousText={
                          i === 0 ? formatCount(prev?.count) : formatPercent(prev?.from_first ?? 0)
                        }
                      />
                    )}
                  </span>
                </>
              )}
            </div>
          </li>
        )
      })}
    </ol>
  )
}

/** "41% continued · 1,363 left" */
function GapText({
  before,
  after,
  median,
}: {
  before: number
  after: number
  /** Median seconds to the next step; null below 5 tries. */
  median?: number | null
}) {
  return (
    <>
      <span className="text-fg">
        {t('{percent} continued', { percent: formatPercent(before ? after / before : 0) })}
      </span>
      <span aria-hidden="true"> · </span>
      {tr('{span}{count} left', {
        span: <span className="sr-only">, </span>,
        count: formatCount(Math.max(0, before - after)),
      })}
      {median != null && (
        <>
          <span aria-hidden="true"> · </span>
          {tr('{span}median {median}', {
            span: <span className="sr-only">, </span>,
            median: formatDuration(median),
          })}
        </>
      )}
    </>
  )
}
