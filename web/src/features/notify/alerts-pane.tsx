import { useNavigate, useSearch } from '@tanstack/react-router'
import { Plus } from 'lucide-react'
import { type RefObject, useEffect, useId, useRef, useState } from 'react'
import { CollectionPage } from '@/components/settings/page'
import { Badge } from '@/components/ui/badge'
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
import { Select } from '@/components/ui/select'
import { toast } from '@/components/ui/toast'
import { useGoals } from '@/features/goals/goals-api'
import { useCurrentOrg, useMe } from '@/features/iam/api'
import { RelTime, SwitchRow } from '@/features/iam/common'
import { useSegments } from '@/features/segments/segments-api'
import { useCurrentSite } from '@/features/settings/panes'
import { useMayManage } from '@/features/sites/site-general-pane'
import { ApiError, type Site, useCatalog } from '@/lib/api/client'
import { errorMetricLabel, hasFeature } from '@/lib/features'
import { MISSING } from '@/lib/format'
import { t } from '@/lib/i18n'
import { currentLocale } from '@/lib/locale'
import { DeliveryLog, TargetsFieldset } from './common'
import {
  type Alert,
  type AlertKind,
  type AlertRule,
  alertErrors,
  CONDITIONS,
  type Condition,
  defaultMinChange,
  isChange,
  KIND_OPTIONS,
  kindOf,
  PERIODS,
  type Period,
  previewSummary,
  ruleText,
  suggestedName,
  useAlertPreview,
  useAlerts,
  useChannels,
  useDeleteAlert,
  useRecipients,
  useSaveAlert,
  useTestAlert,
} from './notify-api'

type Status = 'all' | 'firing' | 'paused'
type Opened = number | 'new' | null

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

/** Metric choices: catalog metrics, then conversions per goal. unit drives the threshold suffix. */
function useMetricOptions(site: Site) {
  const catalog = useCatalog()
  const goals = useGoals(site.id)
  const opts: { value: string; label: string; unit: string }[] = (catalog.data?.metrics ?? []).map(
    // Websites say Errors / Unhandled for the exception metrics (the Error spike sentence too).
    (m) => ({ value: m.id, label: errorMetricLabel(m.id, site) ?? m.name, unit: m.unit }),
  )
  for (const g of goals.data ?? []) {
    if (!g.archived)
      opts.push({
        value: `goal:${g.id}:conversions`,
        label: t('{name} · conversions', { name: g.name }),
        unit: 'count',
      })
  }
  return opts
}

export function metricLabel(opts: { value: string; label: string }[], id: string) {
  return opts.find((o) => o.value === id)?.label ?? id
}

/**
 * Site › Alerts (notifications.md §3, T3): the alerts table (All · Firing · Paused), "New alert",
 * and the alert sheet (rule sentence, segment, live preview, targets, test, deliveries).
 */
export function AlertsPane() {
  const site = useCurrentSite()
  // No website or app: the settings shell shows the shared state instead.
  if (!site) return null
  return <Alerts key={site.id} site={site} />
}

function Alerts({ site }: { site: Site }) {
  const alerts = useAlerts(site.id)
  const canEdit = useMayManage('alerts:write')
  const org = useCurrentOrg()
  const channels = useChannels(org?.id)
  const metrics = useMetricOptions(site)
  const navigate = useNavigate()
  const search = useSearch({ strict: false }) as { action?: string }
  const [status, setStatus] = useState<Status>('all')
  const [query, setQuery] = useState('')
  const [sort, setSort] = useState<SortState>({ id: 'name', desc: false })
  const [open, setOpen] = useState<Opened>(null)
  const [pending, setPending] = useState<Opened | undefined>()
  const [message, setMessage] = useState('')
  const dirty = useRef(false)
  const submitRef = useRef<() => void>(() => {})
  const restore = useRef<HTMLElement | null>(null)
  const newButton = useRef<HTMLButtonElement>(null)

  const all = alerts.data ?? []
  const counts = {
    all: all.length,
    firing: all.filter((a) => a.enabled && a.state === 'firing').length,
    paused: all.filter((a) => !a.enabled).length,
  }
  const q = query.trim().toLowerCase()
  const visible = all.filter(
    (a) =>
      (status === 'all' ||
        (status === 'paused' ? !a.enabled : a.enabled && a.state === 'firing')) &&
      (!q || a.name.toLowerCase().includes(q)),
  )
  const editing = typeof open === 'number' ? all.find((a) => a.id === open) : undefined
  const chans = channels.data?.channels ?? []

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
  // ⌘K "New alert": ?action=new.
  useEffect(() => {
    if (search.action !== 'new') return
    if (canEdit) setOpen('new')
    navigate({ to: '/settings/$pane', params: { pane: 'alerts' }, search: {}, replace: true })
  }, [search.action, canEdit, navigate])
  useEffect(() => {
    if (open !== null) return
    const el = restore.current
    restore.current = null
    if (el) (el.isConnected ? el : newButton.current)?.focus()
  }, [open])

  const rule = (a: Alert) =>
    ruleText(
      a,
      metricLabel(metrics, a.metric),
      metrics.find((m) => m.value === a.metric)?.unit === 'percent',
    )
  const columns: DataTableColumn<Alert>[] = [
    {
      id: 'name',
      header: t('Alert'),
      kind: 'dimension',
      value: (a) => a.name,
      render: (a) => (
        <span className="flex min-w-0 flex-col">
          <span className="font-medium">{a.name}</span>
          <span className="truncate text-callout text-fg-muted">{rule(a)}</span>
        </span>
      ),
    },
    {
      id: 'status',
      header: t('Status'),
      kind: 'dimension',
      value: (a) => (!a.enabled ? 'paused' : a.state),
      render: (a) => <AlertStatus a={a} />,
    },
    {
      id: 'channels',
      header: t('Notifies'),
      kind: 'dimension',
      value: (a) => targetSummary(a, chans),
      render: (a) => {
        const item = targetSummary(a, chans)
        // §4.8 missing value: "–" in --fg-subtle, never an empty cell.
        return item ? (
          <span className="text-callout">{item}</span>
        ) : (
          <span className="text-fg-subtle">{MISSING}</span>
        )
      },
    },
    {
      id: 'fired',
      header: t('Last fired'),
      kind: 'metric',
      className: 'w-36',
      value: (a) => (a.last_fired_at ? Date.parse(a.last_fired_at) : 0),
      render: (a) => <RelTime iso={a.last_fired_at} />,
    },
  ]

  return (
    <CollectionPage<Status>
      title={t('Alerts')}
      empty={
        alerts.isSuccess &&
        all.length === 0 && (
          <EmptyState size="page" title={t('No alerts yet')}>
            {t('An alert emails or posts when a number crosses a line you set.')}
          </EmptyState>
        )
      }
      lede={t(
        'Get an email or a post when a number of {name} crosses a line you set. Each alert sends once when it starts and once when it is back to normal.',
        { name: site.name },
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
            {t('New alert')}
          </Button>
        )
      }
      search={{ value: query, onChange: setQuery, label: t('Find an alert'), rows: all.length }}
      filter={
        all.length > 0
          ? {
              value: status,
              onChange: setStatus,
              options: [
                { value: 'all', label: t('All'), count: counts.all },
                { value: 'firing', label: t('Firing'), count: counts.firing },
                { value: 'paused', label: t('Paused'), count: counts.paused },
              ],
            }
          : undefined
      }
      footnote={t(
        'Alerts check complete periods in the time zone of the website or app, about 10 minutes after the period ends.',
      )}
      sheet={
        open !== null && (
          <Sheet open onOpenChange={(o) => !o && request(null)}>
            <SheetContent
              onCloseAutoFocus={(e) => e.preventDefault()}
              onKeyDown={(e) => {
                if (e.key.toLowerCase() === 's' && (e.metaKey || e.ctrlKey) && !e.altKey) {
                  e.preventDefault()
                  submitRef.current()
                }
              }}
            >
              <AlertEditor
                key={open}
                site={site}
                orgId={org?.id ?? site.org_id}
                alert={editing}
                metrics={metrics}
                confirm={pending !== undefined}
                onKeep={() => setPending(undefined)}
                onDiscard={() => go(pending ?? null)}
                dirtyRef={dirty}
                submitRef={submitRef}
                onCancel={() => request(null)}
                onDone={(title) => {
                  go(null)
                  setMessage(title)
                  toast({ title, tone: 'success' })
                }}
              />
            </SheetContent>
          </Sheet>
        )
      }
    >
      <p aria-live="polite" className="sr-only">
        {message}
      </p>
      <DataTable
        caption={t('Alerts of {name}', { name: site.name })}
        columns={columns}
        rows={visible}
        rowId={(a) => String(a.id)}
        rowHeight="double"
        sort={sort}
        onSortChange={setSort}
        chevron={canEdit}
        onRowActivate={canEdit ? (a) => request(a.id) : undefined}
        selectedId={typeof open === 'number' ? String(open) : undefined}
        loading={alerts.isPending}
        loadingRows={3}
        error={alerts.isError ? alerts.error.message : undefined}
        onRetry={() => void alerts.refetch()}
        listRow={{ secondary: rule, trailing: (a) => <AlertStatus a={a} /> }}
        empty={
          all.length === 0 ? (
            <EmptyState title={t('No alerts yet')}>
              {t('An alert emails or posts when a number crosses a line you set.')}
            </EmptyState>
          ) : (
            <EmptyState title={t('No alerts match')} />
          )
        }
      />
    </CollectionPage>
  )
}

function AlertStatus({ a }: { a: Alert }) {
  if (!a.enabled)
    return (
      <span>
        <Badge>{t('Paused')}</Badge>
      </span>
    )
  if (a.state === 'firing')
    return (
      <span className="text-callout font-medium text-danger">
        <span aria-hidden="true">▲ </span>
        {t('Firing')}
        {a.last_fired_at && (
          <span className="font-normal">
            {t('since {format}', {
              format: new Intl.DateTimeFormat(currentLocale().locale, {
                day: 'numeric',
                month: 'short',
              }).format(new Date(a.last_fired_at)),
            })}
          </span>
        )}
      </span>
    )
  return (
    <span className="text-callout text-fg-muted">
      <span aria-hidden="true">● </span>
      {t('Normal')}
    </span>
  )
}

function targetSummary(a: Alert, chans: { id: number; name: string }[]): string {
  const parts: string[] = []
  const m = a.channels.member_ids?.length ?? 0
  if (m) parts.push(t('Email {count}', { count: m }))
  for (const id of a.channels.channel_ids ?? []) {
    parts.push(chans.find((c) => c.id === id)?.name ?? t('Channel {id}', { id }))
  }
  return parts.length > 3
    ? `${parts.slice(0, 2).join(' · ')} +${parts.length - 2}`
    : parts.join(' · ')
}

interface Form {
  name: string
  metric: string
  condition: Condition
  threshold: string
  minChange: string
  weeks: string
  period: Period
  filter: string
  members: number[]
  channels: number[]
  enabled: boolean
}

const formOf = (a: Alert | undefined, me?: number): Form => ({
  name: a?.name ?? '',
  metric: a?.metric ?? 'visits',
  condition: a?.condition ?? 'below',
  threshold: a ? String(a.threshold) : '',
  minChange: a?.min_change ? String(a.min_change) : '10',
  weeks: String(a?.baseline_weeks || 6),
  period: a?.period ?? 'day',
  filter: a?.filter ?? '',
  members: a?.channels.member_ids ?? (me ? [me] : []),
  channels: a?.channels.channel_ids ?? [],
  enabled: a?.enabled ?? true,
})

const sameForm = (a: Form, b: Form) => JSON.stringify(a) === JSON.stringify(b)

function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const item = setTimeout(() => setV(value), ms)
    return () => clearTimeout(item)
  }, [value, ms])
  return v
}

/** The sheet body (notifications.md §3.2). */
function AlertEditor({
  site,
  orgId,
  alert,
  metrics,
  confirm,
  onKeep,
  onDiscard,
  dirtyRef,
  submitRef,
  onCancel,
  onDone,
}: {
  site: Site
  orgId: number
  alert?: Alert
  metrics: { value: string; label: string; unit: string }[]
  confirm: boolean
  onKeep: () => void
  onDiscard: () => void
  dirtyRef: RefObject<boolean>
  submitRef: RefObject<() => void>
  onCancel: () => void
  onDone: (title: string) => void
}) {
  const id = useId()
  const me = useMe().data?.user?.id
  const recipients = useRecipients(orgId, site.id)
  const channels = useChannels(orgId)
  const segments = useSegments(site.id)
  const save = useSaveAlert(site.id)
  const del = useDeleteAlert(site.id)
  const test = useTestAlert(site.id)
  const [initial] = useState(() => formOf(alert, me))
  const [form, setForm] = useState(initial)
  const [submitted, setSubmitted] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [testResult, setTestResult] = useState('')
  const dirty = !sameForm(form, initial)
  dirtyRef.current = dirty
  const allErrors = alertErrors(form)
  const errors = submitted ? allErrors : {}
  const server = save.error instanceof ApiError ? save.error : undefined
  const unit = metrics.find((m) => m.value === form.metric)?.unit ?? 'count'
  const percent = unit === 'percent'
  const set = (patch: Partial<Form>) => {
    save.reset()
    setForm((f) => ({ ...f, ...patch }))
  }
  const body = useRef<HTMLDivElement>(null)
  const metricName = metricLabel(metrics, form.metric)
  const kind = kindOf(form.condition)
  // Error alerts are offered where errors are tracked: the errors feature, or an app's crashes.
  const errorsOn = site.kind !== 'group' && (hasFeature(site, 'errors') || hasFeature(site, 'app'))
  // A name the sheet filled in (the Error spike preset, new error groups) follows the alert type until edited.
  const [autoName, setAutoName] = useState('')
  const suggest = (name: string) => {
    setAutoName(name)
    return { name: suggestedName(form.name, autoName, name) }
  }
  function setKind(k: AlertKind) {
    if (k === kind) return
    if (k === 'unusual')
      set({
        condition: 'unusual',
        threshold: '3',
        minChange: defaultMinChange(unit),
        ...suggest(''),
      })
    else if (k === 'stopped') set({ condition: 'tracking_stopped', threshold: '6', ...suggest('') })
    // The server takes a known metric but reads none for new error groups.
    else if (k === 'errors')
      set({
        condition: 'new_error_group',
        metric: 'exceptions',
        threshold: '0',
        filter: '',
        ...suggest(t('New error groups')),
      })
    else set({ condition: 'below', threshold: '', ...suggest('') })
  }
  // The rule as the API takes it: tracking stops ignores metric, period and filter; only unusual has a baseline.
  const rule = () => ({
    metric: form.metric,
    filter: kind === 'stopped' || kind === 'errors' ? '' : form.filter.trim(),
    period: kind === 'stopped' ? ('hour' as const) : form.period,
    condition: form.condition,
    threshold: Number(form.threshold.replace(',', '.')),
    baseline_weeks: kind === 'unusual' ? Number(form.weeks) : 0,
    min_change: kind === 'unusual' ? Number(form.minChange.replace(',', '.')) : 0,
  })
  const sentence = ruleText(
    { condition: form.condition, threshold: Number(form.threshold) || 0, period: form.period },
    metricName,
    percent,
    (n) => (form.threshold.trim() ? String(n) : '…'),
  )

  function submit() {
    setSubmitted(true)
    if (save.isPending) return
    if (!dirty && alert) return
    if (Object.keys(allErrors).length > 0) {
      setTimeout(() =>
        body.current
          ?.querySelector<HTMLElement>('[aria-invalid="true"], [data-invalid] input')
          ?.focus(),
      )
      return
    }
    save.mutate(
      {
        id: alert?.id,
        name: form.name.trim(),
        ...rule(),
        channels: { member_ids: form.members, channel_ids: form.channels },
        enabled: form.enabled,
      },
      {
        onSuccess: (a) =>
          onDone(alert ? t('Changes saved') : t('{name} created', { name: a.name })),
      },
    )
  }
  submitRef.current = submit

  const debounced = useDebounced(JSON.stringify(rule()), 400)
  const previewRule: AlertRule | undefined =
    allErrors.metric || allErrors.threshold || allErrors.minChange
      ? undefined
      : (JSON.parse(debounced) as AlertRule)
  // Unusual shows its sensitivity error under its own field.
  const thresholdError = kind === 'unusual' ? undefined : errors.threshold
  const changeSuffix =
    unit === 'percent' ? 'pp' : unit === 'seconds' ? 's' : unit === 'currency' ? site.currency : ''
  const segmentMatch = (segments.data ?? []).find((s) => s.filter === form.filter.trim())
  const [asText, setAsText] = useState(false)
  const suffix = isChange(form.condition)
    ? percent
      ? 'pp'
      : '%'
    : unit === 'percent'
      ? '%'
      : unit === 'seconds'
        ? 's'
        : unit === 'currency'
          ? site.currency
          : ''

  return (
    <div ref={body} className="contents">
      <DialogHeader>
        <DialogTitle>{alert ? alert.name : t('New alert')}</DialogTitle>
        <DialogDescription>{sentence}</DialogDescription>
      </DialogHeader>
      {server && server.status !== 409 && <Banner tone="danger">{server.message}</Banner>}
      {!alert && errorsOn && (
        <p className="flex flex-wrap items-center gap-2 text-callout text-fg-muted">
          {t('Start from')}
          <Button
            size="sm"
            onClick={() =>
              set({
                ...suggest(t('Error spike')),
                condition: 'unusual',
                metric: 'exceptions',
                threshold: '3',
                minChange: '10',
                filter: '',
              })
            }
          >
            {t('Error spike')}
          </Button>
        </p>
      )}
      <Field label={t('Name')} error={errors.name}>
        <Input
          value={form.name}
          maxLength={100}
          autoComplete="off"
          placeholder={t('e.g. Traffic drop')}
          onChange={(e) => set({ name: e.target.value })}
        />
      </Field>
      <fieldset className="flex min-w-0 flex-col gap-1.5">
        <legend className="mb-1.5 text-headline text-fg">{t('When')}</legend>
        <Select
          aria-label={t('Alert type')}
          value={kind}
          onValueChange={(v) => setKind(v as AlertKind)}
          options={KIND_OPTIONS.filter(
            (o) => o.value !== 'errors' || errorsOn || kind === 'errors',
          )}
        />
        {kind === 'errors' ? (
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-body text-fg-muted">{t('Check every')}</span>
            <div className="w-28">
              <Select
                aria-label={t('Period')}
                value={form.period}
                onValueChange={(v) => set({ period: v as Period })}
                options={PERIODS}
              />
            </div>
          </div>
        ) : kind === 'stopped' ? (
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-body text-fg-muted">{t('No events for')}</span>
            <div className="w-28">
              <Input
                aria-label={t('Hours without events')}
                aria-invalid={errors.threshold ? true : undefined}
                aria-describedby={`${id}-thr`}
                inputMode="numeric"
                autoComplete="off"
                value={form.threshold}
                placeholder={t('e.g. {example}', { example: 6 })}
                className="tabular-nums"
                onChange={(e) => set({ threshold: e.target.value })}
              />
            </div>
            <span className="text-body text-fg-muted">{t('hours')}</span>
          </div>
        ) : (
          <div className="flex flex-wrap items-center gap-2">
            <div className="min-w-44 flex-1">
              <Select
                aria-label={t('Metric')}
                value={form.metric}
                onValueChange={(v) => set({ metric: v })}
                options={metrics.map((m) => ({ value: m.value, label: m.label }))}
              />
            </div>
            {kind === 'threshold' && (
              <>
                <div className="w-32">
                  <Select
                    aria-label={t('Condition')}
                    value={form.condition}
                    onValueChange={(v) => set({ condition: v as Condition })}
                    options={CONDITIONS}
                  />
                </div>
                <div className="relative w-28">
                  <Input
                    aria-label={t('Threshold')}
                    aria-invalid={errors.threshold ? true : undefined}
                    aria-describedby={`${id}-thr`}
                    inputMode="decimal"
                    autoComplete="off"
                    value={form.threshold}
                    placeholder={t('e.g. {example}', { example: 100 })}
                    className={suffix ? 'pr-9 tabular-nums' : 'tabular-nums'}
                    onChange={(e) => set({ threshold: e.target.value })}
                  />
                  {suffix && (
                    <span
                      aria-hidden="true"
                      className="pointer-events-none absolute top-1/2 right-2.5 -translate-y-1/2 text-callout text-fg-muted"
                    >
                      {suffix}
                    </span>
                  )}
                </div>
              </>
            )}
            <span className="text-body text-fg-muted">
              {isChange(form.condition) ? t('vs previous') : t('per')}
            </span>
            <div className="w-28">
              <Select
                aria-label={t('Period')}
                value={form.period}
                onValueChange={(v) => set({ period: v as Period })}
                options={PERIODS}
              />
            </div>
          </div>
        )}
        <p
          id={`${id}-thr`}
          role={thresholdError ? 'alert' : undefined}
          className={thresholdError ? 'text-callout text-danger' : 'text-callout text-fg-muted'}
        >
          {thresholdError ??
            (kind === 'errors'
              ? t(
                  'Sends the error groups first seen in each complete period, and resolved groups that came back. Ignored groups never alert.',
                )
              : kind === 'stopped'
                ? t(
                    'Alerts once when the website or app sends no events at all for this many hours, and once when events arrive again. Choose more hours than your quietest stretch, such as the night.',
                  )
                : kind === 'unusual'
                  ? t(
                      'Compares each period with the same weekday (and hour) of recent weeks and alerts when the value leaves its usual range, in either direction.',
                    )
                  : t(
                      'Complete periods in the time zone of the website or app. A rise or fall compares with the period before.',
                    ))}
        </p>
      </fieldset>
      {kind === 'unusual' && (
        <div className="flex flex-col gap-1.5">
          <div className="grid grid-cols-3 items-start gap-3">
            <Field label={t('Sensitivity')} error={errors.threshold}>
              <Input
                inputMode="decimal"
                autoComplete="off"
                value={form.threshold}
                placeholder={t('e.g. {example}', { example: 3 })}
                className="tabular-nums"
                onChange={(e) => set({ threshold: e.target.value })}
              />
            </Field>
            <Field label={t('Minimum change')} error={errors.minChange}>
              <Input
                inputMode="decimal"
                autoComplete="off"
                value={form.minChange}
                placeholder={t('e.g. {example}', { example: 10 })}
                className="tabular-nums"
                onChange={(e) => set({ minChange: e.target.value })}
              />
            </Field>
            <Field label={t('Compare with')}>
              <Select
                value={form.weeks}
                onValueChange={(v) => set({ weeks: v })}
                options={[4, 5, 6, 7, 8].map((w) => ({
                  value: String(w),
                  label: t('last {count} weeks', { count: w }),
                }))}
              />
            </Field>
          </div>
          <p className="text-callout text-fg-muted">
            {changeSuffix
              ? t(
                  'A higher sensitivity alerts less often (3 is a good start). Changes smaller than the minimum change ({unit}) never alert, so small numbers stay quiet.',
                  { unit: changeSuffix },
                )
              : t(
                  'A higher sensitivity alerts less often (3 is a good start). Changes smaller than the minimum change never alert, so small numbers stay quiet.',
                )}
          </p>
        </div>
      )}
      {kind !== 'stopped' && kind !== 'errors' && (
        <div className="flex flex-col gap-1.5">
          <Label htmlFor={`${id}-seg`}>{t('Only for')}</Label>
          <Select
            id={`${id}-seg`}
            value={segmentMatch ? String(segmentMatch.id) : form.filter.trim() ? 'custom' : 'all'}
            onValueChange={(v) => {
              if (v === 'all') set({ filter: '' })
              else if (v !== 'custom') {
                const s = segments.data?.find((x) => String(x.id) === v)
                if (s) set({ filter: s.filter })
              }
            }}
            options={[
              { value: 'all', label: t('All visits') },
              ...(segments.data ?? []).map((s) => ({ value: String(s.id), label: s.name })),
              ...(form.filter.trim() && !segmentMatch
                ? [{ value: 'custom', label: t('Custom filter') }]
                : []),
            ]}
          />
          {/* The raw syntax hides behind "Edit as text" unless the filter is already custom. */}
          {asText || (form.filter.trim() && !segmentMatch) ? (
            <>
              <Input
                aria-label={t('Filter in segment syntax')}
                className={form.filter ? 'font-mono' : undefined}
                spellCheck={false}
                autoComplete="off"
                placeholder={t('e.g. country==DE;device_type==mobile')}
                value={form.filter}
                onChange={(e) => set({ filter: e.target.value })}
              />
              <p className="text-callout text-fg-muted">
                {t('The same syntax as the report filters.')}
              </p>
            </>
          ) : (
            <Button
              variant="ghost"
              size="sm"
              className="-ml-2 self-start"
              onClick={() => setAsText(true)}
            >
              {t('Edit as text')}
            </Button>
          )}
        </div>
      )}
      {kind !== 'errors' && (
        <Preview siteId={site.id} rule={previewRule} period={form.period} kind={kind} />
      )}
      <TargetsFieldset
        recipients={recipients.data ?? []}
        loading={recipients.isPending}
        channels={channels.data?.channels ?? []}
        members={form.members}
        channelIds={form.channels}
        onMembers={(members) => set({ members })}
        onChannels={(channels) => set({ channels })}
        error={errors.targets}
        meId={me}
      />
      <div className="rounded-md border">
        <SwitchRow
          id={`${id}-enabled`}
          label={t('Enabled')}
          description={t('Paused alerts keep their settings and history.')}
          checked={form.enabled}
          onChange={(enabled) => set({ enabled })}
        />
      </div>
      {alert && <DeliveryLog orgId={site.org_id} alertId={alert.id} />}
      {testResult && (
        <p role="status" className="text-callout text-fg">
          {testResult}
        </p>
      )}
      {alert && (
        <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-4">
          {deleting ? (
            <>
              <p role="status" className="text-callout text-fg">
                {t('Delete {name}? Its delivery log goes too.', { name: alert.name })}
              </p>
              <span className="flex gap-3">
                <Button autoFocus onClick={() => setDeleting(false)}>
                  {t('Cancel')}
                </Button>
                <Button
                  variant="danger"
                  loading={del.isPending}
                  onClick={() =>
                    del.mutate(alert.id, {
                      onSuccess: () => onDone(t('{name} deleted', { name: alert.name })),
                    })
                  }
                >
                  {t('Delete alert')}
                </Button>
              </span>
            </>
          ) : (
            <>
              <p className="text-callout text-fg-muted">
                {t('Send test sends the latest period to every target now.')}
              </p>
              <span className="flex gap-3">
                <Button
                  loading={test.isPending}
                  aria-disabled={dirty || undefined}
                  onClick={() => {
                    if (dirty) {
                      setTestResult(t('Save your changes first; the test uses the saved alert.'))
                      return
                    }
                    test.mutate(alert.id, {
                      onSuccess: (ds) => {
                        const ok = ds.filter((d) => d.status === 'sent').length
                        setTestResult(
                          ds.length === 1
                            ? t('Test sent to {ok} of {length} target.{value}', {
                                ok,
                                length: ds.length,
                                value:
                                  ok < ds.length ? ' See Recent deliveries for the reason.' : '',
                              })
                            : t('Test sent to {ok} of {length} targets.{value}', {
                                ok,
                                length: ds.length,
                                value:
                                  ok < ds.length ? ' See Recent deliveries for the reason.' : '',
                              }),
                        )
                      },
                      onError: (e) =>
                        setTestResult(
                          t('Couldn’t send the test: {message}', { message: e.message }),
                        ),
                    })
                  }}
                >
                  {t('Send test')}
                </Button>
                <Button className="text-danger" onClick={() => setDeleting(true)}>
                  {t('Delete alert…')}
                </Button>
              </span>
            </>
          )}
        </div>
      )}
      <DialogFooter className="justify-between">
        {confirm ? (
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
                disabled={Boolean(alert) && !dirty}
                loading={save.isPending}
                aria-keyshortcuts="Control+S Meta+S"
                onClick={submit}
              >
                {alert ? t('Save changes') : t('Create alert')}
              </Button>
            </span>
          </>
        )}
      </DialogFooter>
    </div>
  )
}

/** "Would have fired 3 times in the last 30 days" + the series and the fire points (§3.2 field 4). */
function Preview({
  siteId,
  rule,
  period,
  kind,
}: {
  siteId: number
  rule: AlertRule | undefined
  period: Period
  kind: AlertKind
}) {
  const p = useAlertPreview(siteId, rule)
  const summary = p.data && kind !== 'stopped' ? previewSummary(p.data, period) : undefined
  return (
    <div className="flex flex-col gap-1 rounded-md bg-subtle p-3">
      <p className="text-callout text-fg-muted">{t('Preview')}</p>
      <p aria-live="polite" className="text-body text-fg">
        {!rule ? (
          <span className="text-fg-muted">
            {t('Complete the rule to see how often it would fire.')}
          </span>
        ) : p.isFetching ? (
          <span className="text-fg-muted">{t('Checking…')}</span>
        ) : p.isError ? (
          <span className="text-danger">{p.error.message}</span>
        ) : kind === 'stopped' && p.data ? (
          p.data.last_event_at ? (
            <>
              <span className="font-medium">{t('Last event')}</span>{' '}
              <RelTime iso={p.data.last_event_at} />
            </>
          ) : (
            <span className="text-fg-muted">
              {t('No events yet. The alert starts watching after the first event.')}
            </span>
          )
        ) : summary ? (
          <>
            <span className="font-medium">{summary.headline}</span>
            {summary.when && <span className="text-callout text-fg-muted"> {summary.when}</span>}
          </>
        ) : null}
      </p>
      {p.data && p.data.points.length > 1 && <Line points={p.data.points} />}
    </div>
  )
}

/** Series line (series-1 teal) with fire points as danger dots; decorative (the text carries it). */
function Line({ points }: { points: { value: number; fired: boolean }[] }) {
  const max = Math.max(...points.map((p) => p.value)) || 1
  const x = (i: number) => (i / (points.length - 1)) * 100
  const y = (v: number) => 22 - (v / max) * 20
  return (
    <svg
      aria-hidden="true"
      viewBox="0 0 100 24"
      preserveAspectRatio="none"
      className="mt-1 h-8 w-full overflow-visible"
    >
      <polyline
        points={points.map((p, i) => `${x(i)},${y(p.value)}`).join(' ')}
        fill="none"
        stroke="var(--series-1)"
        strokeWidth={2}
        strokeLinejoin="round"
        vectorEffect="non-scaling-stroke"
      />
      {points.map((p, i) =>
        p.fired ? (
          <line
            // biome-ignore lint/suspicious/noArrayIndexKey: points are positional.
            key={i}
            x1={x(i)}
            x2={x(i)}
            y1={y(p.value)}
            y2={y(p.value)}
            stroke="var(--danger)"
            strokeWidth={6}
            strokeLinecap="round"
            vectorEffect="non-scaling-stroke"
          />
        ) : null,
      )}
    </svg>
  )
}
