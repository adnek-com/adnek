import { ArrowDownRight, ArrowUpRight, ChevronDown } from 'lucide-react'
import type * as React from 'react'
import { useId } from 'react'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { Skeleton } from './skeleton'
import { Tooltip } from './tooltip'

/** navigation.md §4 ledger row: label · value (+ qualifier) · notable delta. */
export const navItemClass = (current: boolean, page = false) =>
  cn(
    // v2 V2.2: figures end on one edge 20 px from the hairline (12 column + 8 padding); the delta
    // column is 0 wide unless the ledger has a notable row.
    'grid grid-cols-[max-content_minmax(0,1fr)_var(--ix-delta-w)] items-baseline rounded-md px-2 py-1.5',
    'hover:bg-muted focus-visible:-outline-offset-2',
    page ? 'min-h-11 [--ix-delta-w:2.75rem]' : 'min-h-(--nav-item-h)',
    // v3 D1 / §2.6: "you are here" = the ink tick + 600 label + --fg value. No fill, border or radius.
    current &&
      'current-tick [&_[data-label]]:font-semibold [&_[data-value]]:font-medium [&_[data-value]]:text-fg',
  )

const toneClass = { good: 'text-success', bad: 'text-danger', neutral: 'text-fg-muted' } as const

export interface NavDelta {
  text: string
  direction: 'up' | 'down'
  tone: 'good' | 'bad' | 'neutral'
}

/**
 * Ledger row. With a `description`, the accessible name is the label only: the visible figures are
 * aria-hidden and the description (a hidden node, so it never joins the name or the text: B20) is
 * referenced by aria-describedby. Without one, the visible value is the row's only count node.
 * `render` supplies the link element (router <Link>).
 */
export function NavItem({
  label,
  current = false,
  value,
  qualifier,
  delta,
  description,
  tooltip,
  loading = false,
  dim = false,
  page = false,
  live,
  render,
}: {
  label: string
  current?: boolean
  value?: string
  qualifier?: string
  delta?: NavDelta
  description?: string
  tooltip?: string
  loading?: boolean
  /** Refetching: old figures stay at 60 %. */
  dim?: boolean
  /** Phone Reports page: 44 px rows, full delta column. */
  page?: boolean
  /** Realtime row: a 6 px dot before the value; pulses while live (never under reduced motion). */
  live?: 'on' | 'stale'
  render: (props: {
    className: string
    'aria-current'?: 'page'
    'aria-describedby'?: string
    children: React.ReactNode
  }) => React.ReactElement
}) {
  const id = useId()
  const Arrow = delta?.direction === 'up' ? ArrowUpRight : ArrowDownRight
  const children = (
    <>
      <span data-label className="text-body text-fg">
        {label}
      </span>
      <span
        data-value
        aria-hidden={description || loading ? true : undefined}
        className={cn(
          'flex min-w-0 justify-end gap-1 overflow-hidden pl-2 text-callout text-fg-muted tabular-nums transition-opacity duration-150 motion-reduce:duration-0',
          dim && 'opacity-60',
        )}
      >
        {loading ? (
          // A zero-width space keeps the text baseline, so the row does not grow while loading.
          <span className="relative inline-block w-10">
            {'​'}
            <Skeleton className="absolute inset-x-0 top-0.5 h-3.5 rounded-sm" />
          </span>
        ) : (
          <>
            {qualifier && <span className="min-w-0 truncate text-fg-subtle">{qualifier}</span>}
            {live && (
              <span
                className={cn(
                  'size-1.5 shrink-0 self-center rounded-full forced-colors:bg-[CanvasText]',
                  live === 'on' ? 'bg-success motion-safe:animate-pulse-soft' : 'bg-fg-subtle',
                )}
              />
            )}
            {value && <span className="shrink-0">{value}</span>}
          </>
        )}
      </span>
      <span
        aria-hidden="true"
        className={cn(
          'inline-flex items-center justify-end gap-0.5 overflow-hidden text-caption font-medium tabular-nums',
          delta && toneClass[delta.tone],
        )}
      >
        {delta && (
          <>
            <Arrow className="size-2.5 shrink-0" strokeWidth={2} />
            <span className={page ? undefined : 'md:max-lg:hidden'}>{delta.text}</span>
          </>
        )}
      </span>
      {description && (
        <span id={id} hidden>
          {description}
        </span>
      )}
    </>
  )
  const el = render({
    className: navItemClass(current, page),
    'aria-current': current ? 'page' : undefined,
    'aria-describedby': description ? id : undefined,
    children,
  })
  return tooltip && !loading ? (
    <Tooltip content={tooltip} side="right">
      {el}
    </Tooltip>
  ) : (
    el
  )
}

/**
 * Collapsible group header; when collapsed it reports "n notable", else the group's headline figure
 * (`summary`), so collapsing hides nothing important. Both are part of
 * the button name.
 */
export function NavGroupHeader({
  label,
  expanded,
  onToggle,
  controls,
  notable = 0,
  summary,
}: {
  label: string
  expanded: boolean
  onToggle: () => void
  controls: string
  notable?: number
  /** Headline figure of the group (e.g. revenue), shown while collapsed. */
  summary?: string
}) {
  return (
    <button
      type="button"
      aria-expanded={expanded}
      aria-controls={controls}
      onClick={onToggle}
      // v3: 20 px above (18 + the list's 2 px gap), 4 px below (2 + 2).
      className="group/gh mt-4.5 mb-0.5 flex min-h-7 w-full items-center gap-1 rounded-md px-2 text-left text-headline text-fg-subtle hover:text-fg focus-visible:-outline-offset-2"
    >
      <span>{label}</span>
      {/* v2: chevron 4 px after the label, hidden at rest, shown on hover/focus and while collapsed. */}
      <ChevronDown
        aria-hidden="true"
        className={cn(
          'size-3 shrink-0',
          expanded
            ? 'opacity-0 group-hover/gh:opacity-100 group-focus-visible/gh:opacity-100'
            : '-rotate-90',
        )}
      />
      {!expanded && notable > 0 && (
        <span className="ml-auto text-caption text-fg-muted">
          {t('{notable} notable', { notable })}
        </span>
      )}
      {!expanded && notable === 0 && summary && (
        <span className="mr-(--ix-delta-w) ml-auto text-callout font-normal text-fg-muted tabular-nums">
          {summary}
        </span>
      )}
    </button>
  )
}
