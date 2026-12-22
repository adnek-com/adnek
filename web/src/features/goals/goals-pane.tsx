import { useQueries } from '@tanstack/react-query'
import { useNavigate, useSearch } from '@tanstack/react-router'
import { Plus } from 'lucide-react'
import type * as React from 'react'
import { type RefObject, useEffect, useId, useRef, useState } from 'react'
import { CollectionPage } from '@/components/settings/page'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { DataTable, type DataTableColumn, type SortState } from '@/components/ui/data-table'
import {
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Sheet,
  SheetContent,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field, Input, Label } from '@/components/ui/input'
import { Sparkline } from '@/components/ui/kpi-strip'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { useCurrentSite } from '@/features/settings/panes'
import { useMayManage } from '@/features/sites/site-general-pane'
import {
  ApiError,
  api,
  type Query,
  type QueryResult,
  type Site,
  toRecords,
  unwrap,
  useStats,
} from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { dayKey, eachDay, type Period, periods, ymd } from '@/lib/dates'
import { formatCount, formatDayRange, formatPercent, formatRatio, MISSING } from '@/lib/format'
import { t } from '@/lib/i18n'
import { currentLocale } from '@/lib/locale'
import { resolvePeriod } from '@/lib/search-params'
import { usePropKeys } from '../tracking/tracking-api'
import {
  type Goal,
  goalCommand,
  goalErrors,
  goalFilters,
  goalMetric,
  isVisitGoal,
  MATCH_TYPES,
  type MatchType,
  matchSummary,
  useDeleteGoal,
  useGoals,
  useSaveGoal,
} from './goals-api'
import { formatMoney } from './goals-report'
import {
  cleanConditions,
  conditionsError,
  conditionsSummary,
  type PropCondition,
  PropConditions,
} from './prop-conditions'

type Status = 'active' | 'archived'
/** What the sheet shows: a goal id, a new goal, or nothing. */
type Opened = number | 'new' | null

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)
const last30 = (tz: string): Period => periods(30, ymd(new Date(), tz)).current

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
      return {
        queryKey: keys.query(body),
        queryFn: () => unwrap(api.POST('/api/v1/query', { body })),
        staleTime: 60_000,
      }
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
          <EditorSheet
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

type EditorSheetProps = Omit<React.ComponentProps<typeof GoalEditor>, 'submitRef' | 'onCancel'> & {
  onClose: () => void
}

/** The goal sheet: `Sheet` + the editor; ⌘/Ctrl S submits. Docks inside a CollectionPage. */
function EditorSheet({ onClose, ...editor }: EditorSheetProps) {
  const submitRef = useRef<() => void>(() => {})
  return (
    <Sheet open onOpenChange={(o) => !o && onClose()}>
      <SheetContent
        onCloseAutoFocus={(e) => e.preventDefault()}
        onKeyDown={(e) => {
          if (e.key.toLowerCase() === 's' && (e.metaKey || e.ctrlKey) && !e.altKey) {
            e.preventDefault()
            submitRef.current()
          }
        }}
      >
        <GoalEditor {...editor} submitRef={submitRef} onCancel={onClose} />
      </SheetContent>
    </Sheet>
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
  const dirty = useRef(false)
  const [confirm, setConfirm] = useState(false)
  if (!open) return null
  const close = () => {
    setConfirm(false)
    dirty.current = false
    onOpenChange(false)
  }
  return (
    <EditorSheet
      key={goal?.id ?? 'new'}
      site={site}
      goal={goal}
      confirm={confirm}
      onKeep={() => setConfirm(false)}
      onDiscard={close}
      dirtyRef={dirty}
      onClose={() => (dirty.current ? setConfirm(true) : close())}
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

interface Form {
  name: string
  match_type: MatchType
  match_value: string
  value: string
  conditions: PropCondition[]
  value_mode: 'fixed' | 'event'
}

const formOf = (g?: Goal): Form => ({
  name: g?.name ?? '',
  match_type: g?.match_type ?? 'path_equals',
  match_value: g?.match_value ?? '',
  value: g?.value ? String(g.value) : '',
  conditions: g?.conditions ?? [],
  value_mode: g?.value_mode ?? 'fixed',
})

/** "€" for EUR: the amount 0 formatted in the site currency, without its digits and separators. */
const currencySymbol = (currency: string) =>
  formatMoney(0, currency).replace(/[\d\s.,]/g, '') || currency

/** The sheet body (settings.md §5.1, §5.4): fields, live preview, archive row, footer. */
function GoalEditor({
  site,
  goal,
  confirm,
  onKeep,
  onDiscard,
  dirtyRef,
  submitRef,
  onCancel,
  onSaved,
  onArchived,
  onDeleted,
}: {
  site: Site
  goal?: Goal
  confirm: boolean
  onKeep: () => void
  onDiscard: () => void
  dirtyRef: RefObject<boolean>
  submitRef: RefObject<() => void>
  onCancel: () => void
  onSaved: (g: Goal, created: boolean) => void
  onArchived: (g: Goal, undo: () => void) => void
  onDeleted: (g: Goal) => void
}) {
  const id = useId()
  const save = useSaveGoal(site.id)
  const remove = useDeleteGoal(site.id)
  const [deleting, setDeleting] = useState(false)
  const initial = formOf(goal)
  const [form, setForm] = useState(initial)
  const [submitted, setSubmitted] = useState(false)
  const dirty = JSON.stringify(form) !== JSON.stringify(initial)
  dirtyRef.current = dirty
  const isEvent = form.match_type === 'event_name'
  const condError = isEvent ? conditionsError(form.conditions) : undefined
  const allErrors = { ...goalErrors(form), ...(condError ? { conditions: condError } : {}) }
  const errors: Partial<Record<keyof typeof allErrors, string>> = submitted ? allErrors : {}
  const eventName = useDebounced(isEvent ? form.match_value.trim() : '', 400)
  const propKeys = usePropKeys(eventName ? site.id : undefined, eventName).data ?? []
  const server = save.error instanceof ApiError ? save.error : undefined
  const nameTaken = server?.status === 409
  const type = MATCH_TYPES.find((m) => m.value === form.match_type) ?? MATCH_TYPES[0]
  const set = (patch: Partial<Form>) => {
    save.reset()
    setForm((f) => ({ ...f, ...patch }))
  }
  const body = useRef<HTMLDivElement>(null)

  function submit() {
    setSubmitted(true)
    if (save.isPending) return
    if (!dirty && goal) return
    if (Object.keys(allErrors).length > 0) {
      setTimeout(() => body.current?.querySelector<HTMLElement>('[aria-invalid="true"]')?.focus())
      return
    }
    const value = form.value.trim() ? Number(form.value.replace(',', '.')) : 0
    save.mutate(
      {
        id: goal?.id,
        name: form.name.trim(),
        match_type: form.match_type,
        match_value: form.match_value.trim(),
        // 0 removes a value on update; on create an omitted value means none.
        ...(value || goal ? { value } : {}),
        // Event-only settings; changing to another type drops them on the server.
        ...(isEvent
          ? { conditions: cleanConditions(form.conditions), value_mode: form.value_mode }
          : {}),
      },
      { onSuccess: (g) => onSaved(g, !goal) },
    )
  }
  submitRef.current = submit

  function archive() {
    if (!goal) return
    const to = !goal.archived
    save.mutate(
      { id: goal.id, archived: to },
      { onSuccess: (g) => onArchived(g, () => save.mutate({ id: g.id, archived: !to })) },
    )
  }

  const matchError = errors.match_value
  const manual = form.match_type === 'manual'
  const matchHelp =
    {
      event_name: t('The name sent with the event, case-sensitive.'),
      path_matches: t('* stands for any characters, e.g. {example}. Case-sensitive.', {
        example: '/blog/*/comments',
      }),

      visit_duration: t('Seconds from the first to the last action of the visit.'),
      pages_per_visit: t('Counted at the visit’s pageview of that number.'),
      manual: goal
        ? t(
            'Call it on your website or in your app; {command} also sends revenue. Matomo’s {trackGoal} counts too.',
            {
              command: goalCommand(goal.id).replace(')', ', 9.9)'),
              trackGoal: `trackGoal(${goal.id})`,
            },
          )
        : t('The command shows the goal’s id once the goal is created.'),
    }[form.match_type as string] ??
    t('Without domain or query string, e.g. {example}. Case-sensitive.', { example: type?.example })
  // The live preview filters visits; visit goals have no such filter, a manual goal one only once it has an id.
  const preview = manual
    ? goal && { type: 'event_name' as MatchType, value: `goal:${goal.id}`, conditions: [] }
    : !isVisitGoal(form.match_type) &&
      form.match_type !== 'path_matches' && {
        type: form.match_type,
        value: form.match_value.trim(),
        conditions: isEvent ? cleanConditions(form.conditions) : [],
      }
  const showPreview =
    !allErrors.match_value && !condError && Boolean(site.first_event_at) && Boolean(preview)
  const created = goal
    ? new Intl.DateTimeFormat(currentLocale().locale, { dateStyle: 'medium' }).format(
        new Date(goal.created_at),
      )
    : undefined

  return (
    <div ref={body} className="contents">
      <DialogHeader>
        <DialogTitle>{goal ? goal.name : t('New goal')}</DialogTitle>
        <DialogDescription>
          {created ? t('Created {created} · ', { created }) : ''}
          {t('Counts visits, not events.')}
        </DialogDescription>
      </DialogHeader>
      {server && !nameTaken && <Banner tone="danger">{server.message}</Banner>}
      {remove.error && <Banner tone="danger">{remove.error.message}</Banner>}
      <Field
        label={t('Name')}
        error={errors.name ?? (nameTaken ? t('A goal with this name already exists.') : undefined)}
      >
        <Input
          value={form.name}
          maxLength={100}
          autoComplete="off"
          placeholder={t('e.g. Signed up')}
          onChange={(e) => set({ name: e.target.value })}
        />
      </Field>
      <fieldset className="flex min-w-0 flex-col gap-1.5">
        <legend className="mb-1.5 text-headline text-fg">{t('Counts a visit when')}</legend>
        <div className="grid grid-cols-[minmax(0,11rem)_minmax(0,1fr)] gap-2 max-sm:grid-cols-1">
          <Select
            aria-label={t('Match type')}
            value={form.match_type}
            onValueChange={(v) => set({ match_type: v as MatchType })}
            options={MATCH_TYPES.map((m) => ({ value: m.value, label: m.label }))}
          />
          {manual ? (
            // The command to copy (read-only): the goal's id is all a manual goal matches.
            <Input
              aria-label={t('Tracker command')}
              aria-describedby={`${id}-match`}
              readOnly
              value={goalCommand(goal?.id)}
              className="font-mono text-fg-muted"
              onFocus={(e) => e.currentTarget.select()}
            />
          ) : (
            <Input
              aria-label={type?.field ?? t('Value')}
              aria-invalid={matchError ? true : undefined}
              aria-describedby={`${id}-match`}
              value={form.match_value}
              maxLength={512}
              inputMode={isVisitGoal(form.match_type) ? 'numeric' : undefined}
              autoComplete="off"
              spellCheck={false}
              // v3 §2.10: sans "e.g." placeholders; mono only for the entered value.
              placeholder={type?.example && t('e.g. {example}', { example: type.example })}
              className={form.match_value ? 'font-mono' : undefined}
              onChange={(e) => set({ match_value: e.target.value })}
            />
          )}
        </div>
        <p
          id={`${id}-match`}
          role={matchError ? 'alert' : undefined}
          className={matchError ? 'text-callout text-danger' : 'text-callout text-fg-muted'}
        >
          {matchError ?? matchHelp}
        </p>
        {isEvent && (
          <PropConditions
            label={t('Property conditions')}
            conditions={form.conditions}
            onChange={(conditions) => set({ conditions })}
            keys={propKeys}
            error={errors.conditions}
          />
        )}
      </fieldset>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${id}-value`}>{t('Value per conversion')}</Label>
        <div className="flex flex-wrap gap-2">
          {isEvent && (
            <Select
              aria-label={t('Value source')}
              className="w-44"
              value={form.value_mode}
              onValueChange={(v) => set({ value_mode: v as Form['value_mode'] })}
              options={[
                { value: 'fixed', label: t('Fixed amount') },
                { value: 'event', label: t('The event’s value') },
              ]}
            />
          )}
          <div className="relative w-40">
            <span
              aria-hidden="true"
              className="pointer-events-none absolute top-1/2 left-2.5 -translate-y-1/2 text-body text-fg-muted"
            >
              {currencySymbol(site.currency)}
            </span>
            <Input
              id={`${id}-value`}
              value={form.value}
              inputMode="decimal"
              autoComplete="off"
              // m10: the example follows the region (en-DE "9,90").
              placeholder={t('e.g. {example}', { example: formatRatio(9.9) })}
              aria-invalid={errors.value ? true : undefined}
              aria-describedby={`${id}-value-help`}
              className="pl-8 tabular-nums"
              onChange={(e) => set({ value: e.target.value })}
            />
          </div>
        </div>
        <p
          id={`${id}-value-help`}
          role={errors.value ? 'alert' : undefined}
          className={errors.value ? 'text-callout text-danger' : 'text-callout text-fg-muted'}
        >
          {errors.value ??
            (manual
              ? t('Optional, in {currency}. Used when the command sends no revenue.', {
                  currency: site.currency,
                })
              : isEvent && form.value_mode === 'event'
                ? t(
                    'Revenue is the value sent with the event, e.g. {example}; the amount here counts when none is sent.',
                    { example: "adnek('event', 'purchase', { value: 49 })" },
                  )
                : t('Optional, in {currency}. Revenue in reports = conversions × value.', {
                    currency: site.currency,
                  }))}
        </p>
      </div>
      {showPreview && preview && (
        <Preview
          site={site}
          type={preview.type}
          value={preview.value}
          conditions={preview.conditions}
        />
      )}
      {goal && (
        <div className="mt-auto flex flex-wrap items-center justify-between gap-3 border-t pt-4">
          <p className="text-callout text-fg-muted">
            {dirty
              ? t('Save or discard your changes first.')
              : goal.archived
                ? t('Restoring counts it in reports again.')
                : t('Archiving hides it from reports; history is kept.')}
          </p>
          <span className="flex gap-2">
            <Button aria-disabled={dirty || undefined} onClick={() => !dirty && archive()}>
              {goal.archived ? t('Restore goal') : t('Archive goal')}
            </Button>
            {/* m9: only an archived goal can be deleted; archiving first keeps mistakes cheap. */}
            {goal.archived && (
              <Button className="text-danger" onClick={() => setDeleting(true)}>
                {t('Delete…')}
              </Button>
            )}
          </span>
        </div>
      )}
      <DialogFooter className="justify-between">
        {deleting && goal ? (
          <>
            <p role="status" className="text-callout text-fg">
              {t("Delete {name}? Its conversions leave every report. This can't be undone.", {
                name: goal.name,
              })}
            </p>
            <span className="flex gap-3">
              <Button autoFocus onClick={() => setDeleting(false)}>
                {t('Cancel')}
              </Button>
              <Button
                variant="danger"
                loading={remove.isPending}
                onClick={() => remove.mutate(goal.id, { onSuccess: () => onDeleted(goal) })}
              >
                {t('Delete goal')}
              </Button>
            </span>
          </>
        ) : confirm ? (
          <>
            <p role="status" className="text-callout text-fg">
              {t('Discard changes?')}
            </p>
            <span className="flex gap-3">
              <Button autoFocus onClick={onKeep}>
                {t('Keep editing')}
              </Button>
              <Button variant="danger" onClick={onDiscard}>
                {t('Discard')}
              </Button>
            </span>
          </>
        ) : (
          <>
            <p className="text-caption text-fg-subtle pointer-coarse:invisible">
              {isMac ? '⌘S' : t('Ctrl S')} {t('saves')}
            </p>
            <span className="flex gap-3">
              <Button onClick={onCancel}>{t('Cancel')}</Button>
              <Button
                variant="primary"
                disabled={Boolean(goal) && !dirty}
                loading={save.isPending}
                aria-keyshortcuts="Control+S Meta+S"
                onClick={submit}
              >
                {goal ? t('Save changes') : t('Create goal')}
              </Button>
            </span>
          </>
        )}
      </DialogFooter>
    </div>
  )
}

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const item = setTimeout(() => setV(value), ms)
    return () => clearTimeout(item)
  }, [value, ms])
  return v
}

/** "Would have matched 184 visits in the last 30 days · 0.8 % of 23,040" + the daily line. */
function Preview({
  site,
  type,
  value,
  conditions,
}: {
  site: Site
  type: MatchType
  value: string
  conditions: PropCondition[]
}) {
  const tz = site.timezone || 'UTC'
  const rule = useDebounced(JSON.stringify({ type, value, conditions }), 400)
  const {
    type: item,
    value: v,
    conditions: cs,
  } = JSON.parse(rule) as {
    type: MatchType
    value: string
    conditions: PropCondition[]
  }
  const period = last30(tz)
  const base = { site_ids: [site.id], timezone: tz, ...period }
  const filters = v ? goalFilters(item, v, cs) : undefined
  const matched = useStats(
    filters
      ? {
          ...base,
          metrics: ['visits'],
          interval: 'day',
          totals: true,
          filters,
        }
      : undefined,
  )

  const all = useStats({ ...base, metrics: ['visits'] })
  const series = matched.data ? dailyVisits(matched.data, eachDay(period), tz) : undefined
  const n = series === undefined ? undefined : Number(matched.data?.totals?.visits ?? sum(series))
  const total = Number(all.data?.rows?.[0]?.[0] ?? 0)
  return (
    <div className="flex flex-col gap-1 rounded-md bg-subtle p-3">
      <p className="text-callout text-fg-muted">{t('Would have matched in the last 30 days')}</p>
      <p aria-live="polite" className="text-body text-fg tabular-nums">
        {n === undefined || matched.isFetching ? (
          <span className="text-fg-muted">{t('Counting…')}</span>
        ) : (
          <>
            <span className="text-title2">
              {formatCount(n)} {n === 1 ? t('visit') : t('visits')}
            </span>
            {total > 0 && (
              <span className="text-callout text-fg-muted">
                {t('· {percent} of {total}', {
                  percent: formatPercent(n / total),
                  total: formatCount(total),
                })}
              </span>
            )}
          </>
        )}
      </p>
      {series && series.length > 1 && <Line values={series} />}
    </div>
  )
}

const sum = (xs: number[]) => xs.reduce((a, b) => a + b, 0)

/** Daily `visits` of a result, zero-filled. */
function dailyVisits(d: QueryResult, days: string[], tz: string): number[] {
  const byDay = new Map(toRecords(d).map((r) => [dayKey(r.date, tz), Number(r.visits ?? 0)]))
  return days.map((day) => byDay.get(day) ?? 0)
}

/** A 2 px teal line of a daily series, full width (decorative; the number carries the meaning). */
function Line({ values }: { values: number[] }) {
  const max = Math.max(...values) || 1
  const pts = values
    .map((v, i) => `${(i / (values.length - 1)) * 100},${22 - (v / max) * 20}`)
    .join(' ')
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 100 24"
      preserveAspectRatio="none"
      className="mt-1 h-6 w-full overflow-visible"
    >
      <polyline
        points={pts}
        fill="none"
        stroke="var(--series-1)"
        strokeWidth={2}
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
    </svg>
  )
}
