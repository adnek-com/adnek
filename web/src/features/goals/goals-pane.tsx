import { useQueries } from '@tanstack/react-query'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { Plus } from 'lucide-react'
import type * as React from 'react'
import { useEffect, useRef, useState } from 'react'
import { CollectionPage } from '@/components/settings/page'
import { Button } from '@/components/ui/button'
import { DataTable, type DataTableColumn, type SortState } from '@/components/ui/data-table'
import { EditorSheet, SaveSheet } from '@/components/ui/editor-sheet'
import { EmptyState } from '@/components/ui/empty-state'
import { Sparkline } from '@/components/ui/kpi-strip'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { useCurrentSite } from '@/features/settings/panes'
import { useMayManage } from '@/features/sites/site-general-pane'
import { type Query, type QueryResult, type Site, statsQuery, toRecords } from '@/lib/api/client'
import { dayKey, eachDay, ymd } from '@/lib/dates'
import { formatCount, formatDayRange, MISSING } from '@/lib/format'
import { t } from '@/lib/i18n'
import { resolvePeriod } from '@/lib/search-params'
import { GoalEditor } from './goal-editor'
import {
  type Goal,
  goalCommand,
  goalMetric,
  MATCH_TYPES,
  matchSummary,
  useGoals,
} from './goals-api'
import { formatMoney } from './goals-report'
import { conditionsSummary } from './prop-conditions'

type Status = 'active' | 'archived'
/** What the sheet shows: a goal id, a new goal, or nothing. */
type Opened = number | 'new' | null

/** Total and daily series of `goal:<id>:conversions` per goal id, from daily query results. */
export function conversionsByGoal(
  results: (QueryResult | undefined)[],
  days: string[],
  tz: string,
): Map<number, { total: number; series: number[] }> {
  const out = new Map<number, { total: number; series: number[] }>()
  for (const d of results) {
    if (!d) continue
    const recs = toRecords(d)
    const byDay = new Map(recs.map((r) => [dayKey(r.date, tz), r]))
    for (const c of d.columns ?? []) {
      const id = /^goal:(\d+):conversions$/.exec(c.id)?.[1]
      if (!id) continue
      const series = days.map((day) => Number(byDay.get(day)?.[c.id] ?? 0))
      const total = d.totals?.[c.id]
      out.set(Number(id), {
        total: total === undefined ? series.reduce((a, b) => a + b, 0) : Number(total),
        series,
      })
    }
  }
  return out
}

/**
 * Site › Goals (settings.md §7, T3): the goals table (Active · Archived), "New goal", and the goal
 * sheet (create / edit / archive, live preview). `?action=new` opens a new goal (⌘K, the Goals
 * report); `?action=edit:<id>` an existing one; `?status=archived` the archived filter.
 */
export function GoalsPane() {
  const site = useCurrentSite()
  // No website or app: the settings shell shows the shared state instead.
  if (!site) return null
  return <Goals key={site.id} site={site} />
}

function Goals({ site }: { site: Site }) {
  const goals = useGoals(site.id)
  const canEdit = useMayManage('goals:write')
  const navigate = useNavigate()
  const search = useSearch({ strict: false }) as { action?: string; status?: string }
  const tz = site.timezone || 'UTC'
  const [status, setStatus] = useState<Status>(search.status === 'archived' ? 'archived' : 'active')
  const [query, setQuery] = useState('')
  const [sort, setSort] = useState<SortState>({ id: 'conversions', desc: true })
  const [open, setOpen] = useState<Opened>(null)
  /** A switch or close requested while the editor is dirty: the footer asks first. */
  const [pending, setPending] = useState<Opened | undefined>()
  const [focusId, setFocusId] = useState<number>()
  const [message, setMessage] = useState('')
  const dirty = useRef(false)
  const restore = useRef<HTMLElement | null>(null)
  const newButton = useRef<HTMLButtonElement>(null)

  const all = goals.data ?? []
  const counts = { active: all.filter((g) => !g.archived).length, archived: 0 }
  counts.archived = all.length - counts.active
  const q = query.trim().toLowerCase()
  const visible = all.filter(
    (g) =>
      g.archived === (status === 'archived') &&
      (!q || g.name.toLowerCase().includes(q) || g.match_value.toLowerCase().includes(q)),
  )
  const editing = typeof open === 'number' ? all.find((g) => g.id === open) : undefined

  // m3: conversions over the reports' default range (the Goals report without a chosen range shows
  // the same figure), ≤ 20 metrics per query. The footnote names the dates.
  const period = resolvePeriod(
    {},
    ymd(new Date(), tz),
    site.first_event_at ? ymd(new Date(site.first_event_at), tz) : undefined,
  ).period
  const chunks: Goal[][] = []
  for (let i = 0; i < all.length; i += 20) chunks.push(all.slice(i, i + 20))
  const stats = useQueries({
    queries: chunks.map((c) => {
      const body: Query = {
        site_ids: [site.id],
        timezone: tz,
        ...period,
        metrics: c.map((g) => goalMetric(g.id, 'conversions')),
        interval: 'day',
        totals: true,
      }
      return statsQuery(body)
    }),
  })
  const conv = conversionsByGoal(
    stats.map((s) => s.data),
    eachDay(period),
    tz,
  )
  const convPending = stats.some((s) => s.isPending)

  function go(item: Opened) {
    setPending(undefined)
    dirty.current = false
    setOpen(item)
  }
  function request(item: Opened) {
    if (item === open) return
    if (item !== null && document.activeElement instanceof HTMLElement)
      restore.current = document.activeElement
    if (dirty.current) setPending(item)
    else go(item)
  }

  // ⌘K "New goal" / the Goals report: ?action=new or ?action=edit:<id>; then the URL is cleaned.
  useEffect(() => {
    const a = search.action
    if (!a) return
    if (a.startsWith('edit:')) {
      if (!goals.data) return
      const g = goals.data.find((x) => x.id === Number(a.slice(5)))
      if (g) {
        setStatus(g.archived ? 'archived' : 'active')
        setOpen(g.id)
      }
    } else if (a === 'new' && canEdit) setOpen('new')
    navigate({ to: '/settings/$pane', params: { pane: 'goals' }, search: {}, replace: true })
  }, [search.action, goals.data, canEdit, navigate])

  // Focus after the sheet closes: the invoker, else the head action (settings.md §5.2).
  useEffect(() => {
    if (open !== null) return
    const el = restore.current
    restore.current = null
    if (el) (el.isConnected ? el : newButton.current)?.focus()
  }, [open])
  // After create: the new row; after archive: the next row.
  // biome-ignore lint/correctness/useExhaustiveDependencies: re-run when rows render.
  useEffect(() => {
    if (focusId === undefined) return
    const el = document
      .querySelector(`[data-goal="${focusId}"]`)
      ?.closest<HTMLElement>('tr, button')
    if (el) {
      el.focus()
      setFocusId(undefined)
    }
  }, [focusId, goals.data, status])

  function saved(g: Goal, created: boolean) {
    restore.current = null
    if (created) {
      setStatus('active')
      setQuery('')
    }
    setFocusId(g.id)
    go(null)
    const title = created ? t('{name} created', { name: g.name }) : t('Changes saved')
    setMessage(title)
    toast({
      title,
      description: created ? t('Its conversions include your stored history.') : undefined,
      tone: 'success',
      action: {
        label: t('View report'),
        onClick: () =>
          navigate({
            to: '/sites/$siteId/goals/$goalId',
            params: { siteId: String(site.id), goalId: String(g.id) },
          }),
      },
    })
  }

  function deleted(g: Goal) {
    restore.current = newButton.current
    go(null)
    const title = t('{name} deleted', { name: g.name })
    setMessage(title)
    toast({ title, tone: 'success' })
  }

  function archived(g: Goal, undo: () => void) {
    const i = visible.findIndex((x) => x.id === g.id)
    const next = visible[i + 1] ?? visible[i - 1]
    restore.current = null
    if (next) setFocusId(next.id)
    else restore.current = newButton.current
    go(null)
    const title = g.archived
      ? t('{name} archived', { name: g.name })
      : t('{name} restored', { name: g.name })
    setMessage(title)
    toast({ title, tone: 'success', action: { label: t('Undo'), onClick: undo } })
  }

  const columns: DataTableColumn<Goal>[] = [
    {
      id: 'name',
      header: t('Goal'),
      kind: 'dimension',
      value: (g) => g.name,
      render: (g) => (
        <span data-goal={g.id} className="font-medium">
          {g.name}
        </span>
      ),
    },
    {
      id: 'rule',
      header: t('Rule'),
      kind: 'dimension',
      value: matchSummary,
      title: matchSummary,
      render: (g) => <Rule goal={g} />,
    },
    {
      id: 'value',
      header: t('Value'),
      kind: 'metric',
      className: 'w-28',
      value: (g) => g.value ?? 0,
      render: (g) => (g.value ? formatMoney(g.value, site.currency) : MISSING),
    },
    {
      id: 'conversions',
      header: t('Conversions'),
      kind: 'metric',
      emphasis: true,
      className: 'w-52',
      value: (g) => conv.get(g.id)?.total ?? 0,
      render: (g) => <Conversions c={conv.get(g.id)} pending={convPending} />,
    },
  ]

  const emptyAll = status === 'active' && all.length === 0
  return (
    <CollectionPage<Status>
      title={t('Goals')}
      lede={t(
        'A goal counts visits that reach a page or send an event. Goals apply to all stored data, so reports show their history right away.',
      )}
      readOnly={!canEdit}
      action={
        canEdit && (
          <Button
            ref={newButton}
            variant="primary"
            aria-haspopup="dialog"
            onClick={() => request('new')}
          >
            <Plus aria-hidden="true" />
            {t('New goal')}
          </Button>
        )
      }
      search={{ value: query, onChange: setQuery, label: t('Find a goal'), rows: all.length }}
      filter={
        all.length > 0
          ? {
              value: status,
              onChange: setStatus,
              options: [
                { value: 'active', label: t('Active'), count: counts.active },
                { value: 'archived', label: t('Archived'), count: counts.archived },
              ],
            }
          : undefined
      }
      footnote={
        all.length > 0 &&
        t(
          'Conversions {from}, as in the Goals report. Archived goals are left out of reports and conversions; restore one to count it again.',
          { from: formatDayRange(period.from, period.to, { withYear: true }) },
        )
      }
      sheet={
        open !== null && (
          <DockedEditor
            key={open}
            site={site}
            goal={editing}
            confirm={pending !== undefined}
            onKeep={() => setPending(undefined)}
            onDiscard={() => go(pending ?? null)}
            dirtyRef={dirty}
            onClose={() => request(null)}
            onSaved={saved}
            onArchived={archived}
            onDeleted={deleted}
          />
        )
      }
    >
      <p aria-live="polite" className="sr-only">
        {message}
      </p>
      <DataTable
        caption={t('Goals of {name}', { name: site.name })}
        columns={columns}
        rows={visible}
        rowId={(g) => String(g.id)}
        rowHeight="single"
        sort={sort}
        onSortChange={setSort}
        chevron={canEdit}
        onRowActivate={canEdit ? (g) => request(g.id) : undefined}
        selectedId={typeof open === 'number' ? String(open) : undefined}
        loading={goals.isPending}
        loadingRows={3}
        error={goals.isError ? goals.error.message : undefined}
        onRetry={() => void goals.refetch()}
        listRow={{
          secondary: matchSummary,
          trailing: (g) => {
            const c = conv.get(g.id)
            return c ? formatCount(c.total) : null
          },
        }}
        empty={
          emptyAll ? (
            <EmptyState title={t('No goals yet')}>
              {t('A goal counts visits that reach a page or send an event.')}
            </EmptyState>
          ) : q ? (
            <EmptyState title={t('No goals match “{query}”', { query: query.trim() })} />
          ) : (
            <EmptyState
              title={status === 'archived' ? t('No archived goals') : t('No active goals')}
            />
          )
        }
      />
    </CollectionPage>
  )
}

type DockedEditorProps = Omit<React.ComponentProps<typeof GoalEditor>, 'submitRef' | 'onCancel'> & {
  onClose: () => void
}

/** The goal sheet docked inside the CollectionPage, which asks about unsaved changes itself. */
function DockedEditor({ onClose, ...editor }: DockedEditorProps) {
  const submitRef = useRef<() => void>(() => {})
  return (
    <SaveSheet onClose={onClose} submitRef={submitRef} onCloseAutoFocus={(e) => e.preventDefault()}>
      <GoalEditor {...editor} submitRef={submitRef} onCancel={onClose} />
    </SaveSheet>
  )
}

/**
 * The goal editor sheet on its own (ui-refinement-v3 D9): the Goals report's "New goal" opens it in
 * place. Closing with unsaved changes asks first; a save toasts and closes. `onSaved` runs after.
 */
export function GoalEditorSheet({
  site,
  goal,
  open,
  onOpenChange,
  onSaved,
  onDeleted,
}: {
  site: Site
  goal?: Goal
  open: boolean
  onOpenChange: (open: boolean) => void
  onSaved?: (goal: Goal, created: boolean) => void
  /** After a delete (the toast is shown here); e.g. leave the deleted goal's report. */
  onDeleted?: () => void
}) {
  if (!open) return null
  const close = () => onOpenChange(false)
  return (
    <EditorSheet
      key={goal?.id ?? 'new'}
      onClose={close}
      onCloseAutoFocus={(e) => e.preventDefault()}
    >
      {(shell) => (
        <GoalEditor
          {...shell}
          site={site}
          goal={goal}
          onSaved={(g, created) => {
            close()
            toast({
              title: created ? t('{name} created', { name: g.name }) : t('Changes saved'),
              description: created ? t('Its conversions include your stored history.') : undefined,
              tone: 'success',
              // m8: no "View report": this sheet opens on the Goals report, so it is already in view.
            })
            onSaved?.(g, created)
          }}
          onDeleted={(g) => {
            close()
            toast({ title: t('{name} deleted', { name: g.name }), tone: 'success' })
            onDeleted?.()
          }}
          onArchived={(g, undo) => {
            close()
            toast({
              title: g.archived
                ? t('{name} archived', { name: g.name })
                : t('{name} restored', { name: g.name }),
              tone: 'success',
              action: { label: t('Undo'), onClick: undo },
            })
          }}
        />
      )}
    </EditorSheet>
  )
}

function Rule({ goal }: { goal: Goal }) {
  const item = MATCH_TYPES.find((m) => m.value === goal.match_type)
  const manual = goal.match_type === 'manual'
  return (
    <>
      <span className="text-callout">
        {manual ? t('Tracker command') : (item?.label ?? goal.match_type)}{' '}
      </span>
      <span className="font-mono text-callout text-fg">
        {manual ? goalCommand(goal.id) : goal.match_value}
      </span>
      {goal.match_type === 'visit_duration' && (
        <span className="text-callout"> {t('seconds')}</span>
      )}
      {goal.conditions?.length ? (
        <span className="text-callout"> · {conditionsSummary(goal.conditions)}</span>
      ) : null}
    </>
  )
}

function Conversions({
  c,
  pending,
}: {
  c?: { total: number; series: number[] }
  pending: boolean
}) {
  if (!c) return pending ? <Skeleton className="ml-auto h-3 w-20" /> : MISSING
  return (
    <span className="inline-flex items-center justify-end gap-3">
      <Sparkline values={c.series} className="block" />
      {formatCount(c.total)}
    </span>
  )
}
