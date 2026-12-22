import {
  ArrowDown,
  ArrowUp,
  ChevronRight,
  type LucideIcon,
  MoreHorizontal,
  Search,
} from 'lucide-react'
import * as React from 'react'
import { shareOfTotal } from '@/lib/compare'
import { formatPercent } from '@/lib/format'
import { t } from '@/lib/i18n'
import { useMinWidth } from '@/lib/media'
import { cn } from '@/lib/utils'
import { IconButton } from './button'
import { EmptyState } from './empty-state'
import { Input } from './input'
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from './menu'
import { Skeleton } from './skeleton'
import { Tooltip } from './tooltip'

export interface DataTableColumn<T> {
  id: string
  header: string
  kind: 'dimension' | 'metric'
  /** Raw value used for sorting. */
  value: (row: T) => number | string
  /** Rendered cell; defaults to the raw value. */
  render?: (row: T) => React.ReactNode
  /** Full text for the tooltip/screen reader when the cell truncates. */
  title?: (row: T) => string
  /** Muted styling (e.g. "Direct / none"). */
  muted?: (row: T) => boolean
  /** First metric is emphasized (fg 500), others muted (§6 DataTable). */
  emphasis?: boolean
  sortable?: boolean
  className?: string
}

export interface RowAction<T> {
  label: string
  icon?: LucideIcon
  onSelect: (row: T) => void
  separatorBefore?: boolean
  destructive?: boolean
  /** Not offered for this row (e.g. "Sign out…" for this session). */
  hidden?: (row: T) => boolean
}

export interface SortState {
  id: string
  desc: boolean
}

export interface DataTableProps<T> {
  caption: string
  columns: DataTableColumn<T>[]
  rows: T[]
  rowId: (row: T) => string
  /** Share-of-total bar in the dimension cell + a share % column (T8: share of the period total). */
  share?: { value: (row: T) => number; total: number }
  /**
   * D14: what the share divides by, plural ("visitors") → header tooltip "Share of the period's
   * visitors". When the visible shares sum to more than 100.5 % the table adds the footnote
   * "A visitor can appear in several rows." on its own.
   */
  shareBase?: string
  /** Rows are the steps of one funnel (each reached by part of the previous): no overlap footnote. */
  steps?: boolean
  /** Totals row shown first (aggregate values, never summed rows). */
  totals?: Record<string, React.ReactNode>
  /** Click / Enter: filter in place. */
  onRowActivate?: (row: T) => void
  /** Shift+Enter: open detail. */
  onRowDetail?: (row: T) => void
  /** Row ⋯ menu (also right-click and the context-menu key); a function for per-row items. */
  rowActions?: RowAction<T>[] | ((row: T) => RowAction<T>[])
  /** The ⋯ shows on every row, not only on hover and focus (management lists where it is the way in). */
  rowActionsVisible?: boolean
  selectedIds?: ReadonlySet<string>
  sort?: SortState
  onSortChange?: (s: SortState) => void
  loading?: boolean
  loadingRows?: number
  error?: string
  onRetry?: () => void
  empty?: React.ReactNode
  footnote?: React.ReactNode
  /** Sticky header offset, e.g. "top-(--toolbar-h)". */
  stickyClassName?: string
  className?: string
  /** Settings tables (settings.md §4): 44 px rows, or 52 px when a cell has a second line. */
  rowHeight?: 'single' | 'double'
  /** The row whose sheet is open: `--selected` + the current tick (v3 §2.6), aria-current="true". */
  selectedId?: string
  /** Trailing chevron: the row opens a sheet (onRowActivate). Never with `rowActions`. */
  chevron?: boolean
  /**
   * Below 48rem render list rows instead of the table: primary line (the first dimension cell),
   * `secondary` line, `trailing` value or the chevron; the ⋯ menu stays. No horizontal scroll.
   */
  listRow?: {
    secondary?: (row: T) => React.ReactNode
    trailing?: (row: T) => React.ReactNode
  }
}

function compare(a: number | string, b: number | string): number {
  return typeof a === 'number' && typeof b === 'number' ? a - b : String(a).localeCompare(String(b))
}

/**
 * §6 DataTable: sortable, sticky header, bar-in-cell share, totals row, row ⋯ menu.
 * Keyboard: the body is one tab stop; ↑ ↓ / j k move the focused row (muted + inset ring),
 * Enter filters, Shift+Enter opens detail, the context-menu key or Shift+F10 opens the row menu.
 */
export function DataTable<T>({
  caption,
  columns,
  rows,
  rowId,
  share,
  shareBase,
  steps = false,
  totals,
  onRowActivate,
  onRowDetail,
  rowActions: rowActionsProp,
  rowActionsVisible = false,
  selectedIds,
  sort: sortProp,
  onSortChange,
  loading = false,
  loadingRows = 10,
  error,
  onRetry,
  empty,
  footnote,
  stickyClassName = 'top-(--toolbar-h)',
  className,
  rowHeight,
  selectedId,
  chevron = false,
  listRow,
}: DataTableProps<T>) {
  // Container rule: a table in a narrow card or widget becomes the list as on a phone.
  const [measure, wide] = useMinWidth<HTMLDivElement>(48)
  const rowActions = chevron ? undefined : rowActionsProp
  const actionsFor = (row: T): RowAction<T>[] =>
    typeof rowActions === 'function' ? rowActions(row) : (rowActions ?? [])
  const hasActions = typeof rowActions === 'function' || !!rowActions?.length
  const rowH =
    rowHeight === 'double'
      ? 'h-(--set-row-2)'
      : rowHeight === 'single'
        ? 'h-(--set-row)'
        : 'h-(--row-h)'
  const firstMetric = columns.find((c) => c.kind === 'metric')
  const [sortState, setSortState] = React.useState<SortState | undefined>(
    firstMetric ? { id: firstMetric.id, desc: true } : undefined,
  )
  const sort = sortProp ?? sortState
  const sorted = React.useMemo(() => {
    const col = columns.find((c) => c.id === sort?.id)
    if (!col || !sort) return rows
    return [...rows].sort((a, b) => compare(col.value(a), col.value(b)) * (sort.desc ? -1 : 1))
  }, [rows, columns, sort])

  const [active, setActive] = React.useState(0)
  const [menuFor, setMenuFor] = React.useState<string | null>(null)
  const rowRefs = React.useRef<(HTMLElement | null)[]>([])
  React.useEffect(() => {
    if (active >= sorted.length) setActive(Math.max(0, sorted.length - 1))
  }, [sorted.length, active])

  function setSort(id: string) {
    const next = { id, desc: sort?.id === id ? !sort.desc : true }
    if (onSortChange) onSortChange(next)
    else setSortState(next)
  }

  function focusRow(i: number) {
    const n = Math.min(Math.max(i, 0), sorted.length - 1)
    setActive(n)
    rowRefs.current[n]?.focus()
  }

  function onKeyDown(e: React.KeyboardEvent, row: T, i: number) {
    // Keys inside a cell control (an inline pop-up, a link) belong to that control.
    if (e.target !== e.currentTarget) return
    switch (e.key) {
      case 'ArrowDown':
      case 'j':
        e.preventDefault()
        focusRow(i + 1)
        break
      case 'ArrowUp':
      case 'k':
        e.preventDefault()
        focusRow(i - 1)
        break
      case 'Home':
        e.preventDefault()
        focusRow(0)
        break
      case 'End':
        e.preventDefault()
        focusRow(sorted.length - 1)
        break
      case 'Enter':
        e.preventDefault()
        if (e.shiftKey) onRowDetail?.(row)
        else onRowActivate?.(row)
        break
      case 'ContextMenu':
        e.preventDefault()
        if (actionsFor(row).length) setMenuFor(rowId(row))
        break
      case 'F10':
        if (e.shiftKey && actionsFor(row).length) {
          e.preventDefault()
          setMenuFor(rowId(row))
        }
        break
    }
  }

  const metricCols = columns.filter((c) => c.kind === 'metric')
  const shareHeader = t('Share|portion')

  if (error) {
    // v3 §2.7: the copy names the object; the technical text only in the collapsed details.
    return (
      <EmptyState error title={t("This table couldn't load")} onRetry={onRetry} details={error} />
    )
  }

  // v3 §2.7: zero rows ⇒ the inline empty state, without a header row.
  const emptyState = empty ?? <EmptyState title={t('No data for this period')} />
  if (!loading && rows.length === 0)
    return (
      <div ref={measure} className={cn('w-full', className)}>
        {emptyState}
      </div>
    )

  // D14: shares of one period total that add up past 100 % (a visitor in several rows).
  const overlap =
    share &&
    !steps &&
    !loading &&
    sorted.reduce((sum, r) => sum + shareOfTotal(share.value(r), share.total), 0) > 1.005
  const notes = (footnote || overlap) && !loading && (
    <p className="mt-auto border-t px-(--card-p) py-3 text-callout text-fg-muted">
      {footnote}
      {footnote && overlap ? ' ' : null}
      {overlap ? t('A visitor can appear in several rows.') : null}
    </p>
  )

  if (listRow && !wide) {
    const primary = columns.find((c) => c.kind === 'dimension') ?? columns[0]
    return (
      <div ref={measure} className={cn('w-full', className)}>
        <ul aria-label={caption} aria-busy={loading || undefined}>
          {loading
            ? ['s1', 's2', 's3', 's4', 's5'].map((k) => (
                <li
                  key={k}
                  className="flex min-h-(--set-row-2) items-center border-b px-(--card-p) last:border-0"
                >
                  <Skeleton className="h-4 w-full" />
                </li>
              ))
            : sorted.map((row, i) => {
                const id = rowId(row)
                const current = selectedId === id
                const body = (
                  <>
                    <span className="flex min-w-0 flex-1 flex-col">
                      <span className="truncate text-body font-medium text-fg">
                        {primary?.render ? primary.render(row) : String(primary?.value(row) ?? '')}
                      </span>
                      {listRow.secondary && (
                        <span className="truncate text-callout text-fg-muted">
                          {listRow.secondary(row)}
                        </span>
                      )}
                    </span>
                    {listRow.trailing && (
                      <span className="shrink-0 text-callout text-fg-muted tabular-nums">
                        {listRow.trailing(row)}
                      </span>
                    )}
                    {chevron && (
                      <ChevronRight aria-hidden="true" className="size-4 shrink-0 text-fg-subtle" />
                    )}
                  </>
                )
                const line =
                  'flex min-h-11 min-w-0 flex-1 items-center gap-3 py-2 pl-(--card-p) text-left'
                return (
                  <li
                    key={id}
                    data-row-id={id}
                    aria-current={current || undefined}
                    className={cn(
                      'group flex items-center gap-2 border-b pr-2 last:border-0',
                      !hasActions && 'pr-(--card-p)',
                      current ? 'current-tick bg-selected' : 'hover:bg-muted',
                    )}
                  >
                    {onRowActivate ? (
                      <button
                        type="button"
                        ref={(el) => {
                          rowRefs.current[i] = el
                        }}
                        onClick={() => onRowActivate(row)}
                        className={cn(line, 'focus-visible:-outline-offset-2')}
                      >
                        {body}
                      </button>
                    ) : (
                      <div className={line}>{body}</div>
                    )}
                    {actionsFor(row).some((a) => !a.hidden?.(row)) ? (
                      <RowMenu
                        label={t('Actions for {c0Title}', { c0Title: c0Title(columns, row) })}
                        actions={actionsFor(row)}
                        row={row}
                        open={menuFor === id}
                        onOpenChange={(o) => setMenuFor(o ? id : null)}
                        onClosed={() => rowRefs.current[i]?.focus()}
                        tabbable
                        visible={rowActionsVisible}
                      />
                    ) : hasActions ? (
                      // A row without actions (a revoked key) keeps the ⋯ slot: trailing values align.
                      <span
                        data-slot="row-actions"
                        aria-hidden="true"
                        className="size-7 shrink-0"
                      />
                    ) : null}
                  </li>
                )
              })}
        </ul>
        {notes}
      </div>
    )
  }

  return (
    // Container rule (WEBB-13): narrow tables (phones, narrow cards) scroll only when enlarged text cannot
    // fit (WCAG 1.4.10 exempts data tables), never the page; wide ones keep the sticky header, which a
    // scroller would break. Columns hide by the table's width: `@max-3xl/table:hidden`, never `max-md:`.
    <div
      ref={measure}
      className={cn(
        '@container/table flex w-full flex-1 flex-col',
        !wide && 'overflow-x-auto',
        className,
      )}
    >
      <table
        className={cn(
          'w-full table-fixed border-collapse text-body',
          // v3 §2.5: one inset. The first and last cells sit at --card-p; columns keep 12 px gaps.
          '[&_tr>:first-child]:pl-(--card-p) [&_tr>:last-child]:pr-(--card-p)',
          // The ⋯ overlays the last cell; on touch it is always shown, so the value keeps clear.
          hasActions && 'pointer-coarse:[&_tr>:last-child]:pr-[calc(var(--card-p)+2.75rem)]',
          hasActions && rowActionsVisible && '[&_tr>:last-child]:pr-[calc(var(--card-p)+2.25rem)]',
        )}
        aria-busy={loading || undefined}
      >
        <caption className="sr-only">{caption}</caption>
        <thead className={cn('z-10 bg-subtle', wide && 'sticky', stickyClassName)}>
          <tr>
            {columns.map((c) => {
              const isSorted = sort?.id === c.id
              const ariaSort = isSorted ? (sort?.desc ? 'descending' : 'ascending') : 'none'
              const sortable = c.sortable !== false
              return (
                <th
                  key={c.id}
                  scope="col"
                  aria-sort={sortable ? ariaSort : undefined}
                  className={cn(
                    // §5.13.5: a column header never wraps (UX-12: "Avg. time on page", German
                    // "Produktansichten"). A metric column is at least 6rem and as wide as its header
                    // plus the padding and the sort arrow.
                    'h-8 px-3 text-headline whitespace-nowrap text-fg-muted',
                    c.kind === 'metric' ? 'text-right' : 'text-left',
                    c.className,
                  )}
                  style={
                    c.kind === 'metric' && !/(^|\s)w-/.test(c.className ?? '')
                      ? { width: `max(6rem, calc(${c.header.length}ch + 2.5rem))` }
                      : undefined
                  }
                >
                  {sortable ? (
                    <button
                      type="button"
                      onClick={() => setSort(c.id)}
                      className={cn(
                        'hit-area inline-flex items-center gap-1 rounded-sm hover:text-fg',
                        c.kind === 'metric' && 'flex-row-reverse',
                        isSorted && 'text-fg',
                      )}
                    >
                      {c.header}
                      {isSorted &&
                        (sort?.desc ? (
                          <ArrowDown aria-hidden="true" className="size-3" />
                        ) : (
                          <ArrowUp aria-hidden="true" className="size-3" />
                        ))}
                    </button>
                  ) : (
                    c.header
                  )}
                </th>
              )
            })}
            {share && (
              <th
                scope="col"
                className="h-8 px-3 text-right text-headline whitespace-nowrap text-fg-muted"
                // As wide as its header, so the header ends on the values' right edge (never overflows).
                style={{ width: `max(4rem, calc(${shareHeader.length}ch + 1.5rem))` }}
              >
                {shareBase ? (
                  <Tooltip content={t('Share of the period’s {shareBase}', { shareBase })}>
                    <span
                      // biome-ignore lint/a11y/noNoninteractiveTabindex: the tooltip must be reachable by keyboard.
                      tabIndex={0}
                      className="rounded-sm underline decoration-dotted underline-offset-4"
                    >
                      {shareHeader}
                    </span>
                  </Tooltip>
                ) : (
                  shareHeader
                )}
              </th>
            )}
            {chevron && (
              <th scope="col" className="w-10">
                <span className="sr-only">{t('Open')}</span>
              </th>
            )}
          </tr>
        </thead>
        <tbody>
          {totals && !loading && (
            <tr className="border-b">
              {columns.map((c) => (
                <td
                  key={c.id}
                  className={cn(
                    rowH,
                    'px-3 font-medium',
                    c.kind === 'metric' ? 'text-right tabular-nums' : 'text-fg',
                    // Same responsive hiding (e.g. `@max-3xl/table:hidden`) as the header and body cells.
                    c.className,
                  )}
                >
                  {totals[c.id] ?? (c.kind === 'dimension' ? t('Total') : '')}
                </td>
              ))}
              {share && (
                <td className="px-3 text-right text-callout text-fg-subtle tabular-nums">
                  {formatPercent(1)}
                </td>
              )}
              {chevron && <td />}
            </tr>
          )}
          {loading
            ? Array.from({ length: loadingRows }, (_, i) => (
                // One cell per column with the column's own classes (e.g. `@max-3xl/table:hidden`): the
                // skeleton is the final layout, so the header keeps its widths at every size.
                // biome-ignore lint/suspicious/noArrayIndexKey: static placeholder rows.
                <tr key={i} className="border-b last:border-0">
                  {columns.map((c, j) => (
                    <td key={c.id} className={cn(rowH, 'px-3', c.className)}>
                      <Skeleton
                        className={cn('h-4', j === 0 ? 'w-full' : 'ml-auto w-10 max-w-full')}
                      />
                    </td>
                  ))}
                  {share && (
                    <td className="px-3">
                      <Skeleton className="ml-auto h-4 w-8 max-w-full" />
                    </td>
                  )}
                  {chevron && <td />}
                </tr>
              ))
            : sorted.map((row, i) => {
                const id = rowId(row)
                const selected = selectedIds?.has(id) ?? false
                const current = selectedId === id
                const shareValue = share ? shareOfTotal(share.value(row), share.total) : 0
                const interactive = Boolean(onRowActivate)
                // v3 §2.5: the ⋯ overlays the last cell at the trailing inset; no reserved column.
                const menu =
                  actionsFor(row).length > 0 ? (
                    <span className="absolute top-1/2 right-(--card-p) -translate-y-1/2">
                      <RowMenu
                        label={t('Actions for {c0Title}', { c0Title: c0Title(columns, row) })}
                        actions={actionsFor(row)}
                        row={row}
                        open={menuFor === id}
                        onOpenChange={(o) => setMenuFor(o ? id : null)}
                        onClosed={() => rowRefs.current[i]?.focus()}
                        visible={rowActionsVisible}
                      />
                    </span>
                  ) : null
                const lastCol = columns[columns.length - 1]
                return (
                  <tr
                    key={id}
                    data-row-id={id}
                    ref={(el) => {
                      rowRefs.current[i] = el
                    }}
                    tabIndex={i === active ? 0 : -1}
                    // The row's gestures, announced with the row (the ⋯ menu offers the same actions by name).
                    aria-keyshortcuts={
                      interactive ? (onRowDetail ? 'Enter Shift+Enter' : 'Enter') : undefined
                    }
                    data-selected={selected || undefined}
                    aria-current={current || undefined}
                    onFocus={() => setActive(i)}
                    onKeyDown={(e) => onKeyDown(e, row, i)}
                    onClick={(e) => {
                      if ((e.target as HTMLElement).closest('button,a')) return
                      if (e.shiftKey) onRowDetail?.(row)
                      else onRowActivate?.(row)
                    }}
                    onContextMenu={(e) => {
                      if (!actionsFor(row).length) return
                      e.preventDefault()
                      setMenuFor(id)
                    }}
                    className={cn(
                      'group border-b last:border-0 hover:bg-muted focus-visible:bg-muted focus-visible:-outline-offset-2',
                      interactive && 'cursor-pointer',
                      (selected || current) && 'bg-selected hover:bg-selected',
                      current && '*:first:current-tick',
                    )}
                  >
                    {columns.map((c) => {
                      const content = c.render ? c.render(row) : String(c.value(row))
                      if (c.kind === 'dimension') {
                        const isFirstDim = c === columns.find((x) => x.kind === 'dimension')
                        return (
                          <th
                            key={c.id}
                            scope="row"
                            className={cn(
                              'relative px-3 text-left font-normal',
                              rowHeight === 'double' ? 'py-1.5' : 'pt-2 pb-2.5',
                              rowH,
                              c.className,
                            )}
                          >
                            <span
                              title={c.title?.(row)}
                              className={cn(
                                rowHeight === 'double'
                                  ? 'flex min-w-0 flex-col *:truncate'
                                  : // One line at every width (equal row heights); the full text is the title.
                                    'block truncate',
                                c.muted?.(row) ? 'text-fg-muted' : 'text-fg',
                                selected && 'font-medium',
                              )}
                            >
                              {content}
                              {selected && <span className="sr-only"> {t('(selected)')}</span>}
                            </span>
                            {!share && c === lastCol && menu}
                            {share && isFirstDim && (
                              <span
                                aria-hidden="true"
                                className={cn(
                                  'pointer-events-none absolute right-3 bottom-1 h-1',
                                  c === columns[0] ? 'left-(--card-p)' : 'left-3',
                                )}
                              >
                                <span
                                  className="relative block h-full rounded-xs"
                                  style={{
                                    width: `${shareValue * 100}%`,
                                    background: `color-mix(in oklch, var(--series-1) var(--bar-fill-opacity), transparent)`,
                                  }}
                                >
                                  {shareValue > 0 && (
                                    <span className="absolute top-0 right-0 h-full w-px bg-series-1" />
                                  )}
                                </span>
                              </span>
                            )}
                          </th>
                        )
                      }
                      return (
                        <td
                          key={c.id}
                          className={cn(
                            rowH,
                            'relative px-3 text-right tabular-nums',
                            c.emphasis || c === metricCols[0]
                              ? 'font-medium text-fg'
                              : 'text-fg-muted',
                            c.className,
                          )}
                        >
                          {content}
                          {!share && c === lastCol && menu}
                        </td>
                      )
                    })}
                    {share && (
                      <td className="relative px-3 text-right text-callout text-fg-subtle tabular-nums">
                        {formatPercent(shareValue)}
                        {menu}
                      </td>
                    )}
                    {chevron && (
                      <td className="pr-3 text-right">
                        <ChevronRight
                          aria-hidden="true"
                          className="ml-auto size-4 text-fg-subtle"
                        />
                      </td>
                    )}
                  </tr>
                )
              })}
        </tbody>
      </table>
      {notes}
    </div>
  )
}

function c0Title<T>(columns: DataTableColumn<T>[], row: T): string {
  const c = columns.find((x) => x.kind === 'dimension')
  return c ? (c.title?.(row) ?? String(c.value(row))) : 'row'
}

/** Row ⋯ menu: visible on hover and focus, always on touch; focus returns to the row. */
function RowMenu<T>({
  label,
  actions,
  row,
  open,
  onOpenChange,
  onClosed,
  tabbable = false,
  visible = false,
}: {
  label: string
  actions: RowAction<T>[]
  row: T
  open: boolean
  onOpenChange: (open: boolean) => void
  onClosed: () => void
  /** List rows: the ⋯ button is its own tab stop (tables use Shift+F10 on the row). */
  tabbable?: boolean
  /** Always shown, not only on hover and focus. */
  visible?: boolean
}) {
  const shown = actions.filter((a) => !a.hidden?.(row))
  if (shown.length === 0) return null
  return (
    <Menu open={open} onOpenChange={onOpenChange}>
      <MenuTrigger asChild>
        <IconButton
          label={label}
          tooltip={false}
          size="icon-sm"
          tabIndex={tabbable ? 0 : -1}
          className={cn(
            'border bg-card hover:bg-muted',
            !visible &&
              'opacity-0 group-focus-within:opacity-100 group-hover:opacity-100 data-[state=open]:opacity-100 pointer-coarse:opacity-100',
          )}
        >
          <MoreHorizontal aria-hidden="true" />
        </IconButton>
      </MenuTrigger>
      <MenuContent
        align="end"
        onCloseAutoFocus={(e) => {
          e.preventDefault()
          onClosed()
        }}
      >
        {shown.map((a) => (
          <React.Fragment key={a.label}>
            {a.separatorBefore && <MenuSeparator />}
            <MenuItem destructive={a.destructive} onSelect={() => a.onSelect(row)}>
              {a.icon && <a.icon aria-hidden="true" />}
              {a.label}
            </MenuItem>
          </React.Fragment>
        ))}
      </MenuContent>
    </Menu>
  )
}

/**
 * D18: table search for the CardHeader's trailing slot, only from 10 rows. `/` focuses it (the shell
 * dispatches `adnek:table-search` before it falls back to the palette).
 */
export function TableSearch({
  value,
  onChange,
  placeholder,
  rowCount,
}: {
  value: string
  onChange: (v: string) => void
  placeholder: string
  rowCount: number
}) {
  const ref = React.useRef<HTMLInputElement>(null)
  // Keep the field while a query narrows the rows below 10.
  const shown = rowCount >= 10 || value !== ''
  React.useEffect(() => {
    if (!shown) return
    const onFocusSearch = (e: Event) => {
      e.preventDefault()
      ref.current?.focus()
    }
    window.addEventListener('adnek:table-search', onFocusSearch)
    return () => window.removeEventListener('adnek:table-search', onFocusSearch)
  }, [shown])
  if (!shown) return null
  return (
    <span className="relative inline-flex w-56 max-w-full">
      <Search
        aria-hidden="true"
        className="pointer-events-none absolute top-1/2 left-2 size-3.5 -translate-y-1/2 text-fg-subtle"
      />
      <Input
        ref={ref}
        type="search"
        aria-label={placeholder.replace(/…$/, '')}
        placeholder={placeholder}
        value={value}
        onChange={(e) => onChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Escape' && value) {
            e.preventDefault()
            onChange('')
          }
        }}
        aria-keyshortcuts="/"
        className="min-h-(--control-h-sm) pl-7 text-callout"
      />
    </span>
  )
}
