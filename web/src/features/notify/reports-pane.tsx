import { useNavigate, useSearch } from '@tanstack/react-router'
import { ArrowDown, ArrowUp, Plus, X } from 'lucide-react'
import { type RefObject, useEffect, useId, useRef, useState } from 'react'
import { CollectionPage, NoAccess } from '@/components/settings/page'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button, IconButton } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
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
import { CheckRow, Field, Input } from '@/components/ui/input'
import { RelTime } from '@/components/ui/rel-time'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { SwitchRow } from '@/components/ui/switch'
import { toast } from '@/components/ui/toast'
import { holds, useCurrentOrg, useMe } from '@/features/iam/api'
import { timeZoneOptions } from '@/features/sites/sites-api'
import { ApiError, type Site, useCatalog, useSites } from '@/lib/api/client'
import { lower, t } from '@/lib/i18n'
import { DeliveryLog, TargetsFieldset } from './common'
import {
  type Report,
  type ReportFields,
  type Section,
  useDeleteReport,
  useRecipients,
  useReportPreview,
  useReports,
  useSaveReport,
  useTestReport,
} from './notify-api'

type Opened = number | 'new' | null
type Cadence = ReportFields['period']

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)
const CADENCES: { value: Cadence; label: string }[] = [
  { value: 'daily', label: t('Daily') },
  { value: 'weekly', label: t('Weekly') },
  { value: 'monthly', label: t('Monthly') },
]
const HOURS = Array.from({ length: 24 }, (_, h) => ({
  value: String(h),
  label: `${String(h).padStart(2, '0')}:00`,
}))

/** "Weekly · Monday 08:00 Europe/Berlin" */
export function scheduleText(r: Pick<ReportFields, 'period' | 'send_hour' | 'timezone'>): string {
  const at = `${String(r.send_hour).padStart(2, '0')}:00 ${r.timezone}`
  if (r.period === 'weekly') return t('Weekly · Monday {at}', { at })
  if (r.period === 'monthly') return t('Monthly · 1st {at}', { at })
  return t('Daily · {at}', { at })
}

/** Organization › Scheduled reports (notifications.md §4, T3). */
export function ReportsPane() {
  const org = useCurrentOrg()
  if (!org) return <NoAccess pane={t('Scheduled reports')} reason={t('an organization')} />
  return <Reports key={org.id} orgId={org.id} perms={org.permissions} />
}

function Reports({ orgId, perms }: { orgId: number; perms: string[] }) {
  const reports = useReports(orgId)
  const sites = useSites()
  const orgSites = (sites.data ?? []).filter((s) => s.org_id === orgId)
  const canCreate = holds(perms, 'alerts:write')
  const navigate = useNavigate()
  const search = useSearch({ strict: false }) as { action?: string }
  const [query, setQuery] = useState('')
  const [sort, setSort] = useState<SortState>({ id: 'name', desc: false })
  const [open, setOpen] = useState<Opened>(null)
  const [pending, setPending] = useState<Opened | undefined>()
  const [message, setMessage] = useState('')
  const dirty = useRef(false)
  const submitRef = useRef<() => void>(() => {})
  const restore = useRef<HTMLElement | null>(null)
  const newButton = useRef<HTMLButtonElement>(null)

  const all = reports.data ?? []
  const q = query.trim().toLowerCase()
  const visible = all.filter((r) => !q || r.name.toLowerCase().includes(q))
  const editing = typeof open === 'number' ? all.find((r) => r.id === open) : undefined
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
  useEffect(() => {
    if (search.action !== 'new') return
    if (canCreate) setOpen('new')
    navigate({ to: '/settings/$pane', params: { pane: 'reports' }, search: {}, replace: true })
  }, [search.action, canCreate, navigate])
  useEffect(() => {
    if (open !== null) return
    const el = restore.current
    restore.current = null
    if (el) (el.isConnected ? el : newButton.current)?.focus()
  }, [open])

  const siteNames = (r: Report) => {
    const names = r.site_ids.map(
      (id) => orgSites.find((s) => s.id === id)?.name ?? t('Website {id}', { id }),
    )
    return names.length > 2
      ? t('{count} websites and apps', { count: names.length })
      : names.join(', ')
  }
  const columns: DataTableColumn<Report>[] = [
    {
      id: 'name',
      header: t('Report'),
      kind: 'dimension',
      value: (r) => r.name,
      render: (r) => (
        <span className="flex min-w-0 flex-col">
          <span className="font-medium">{r.name}</span>
          <span className="truncate text-callout text-fg-muted">{scheduleText(r)}</span>
        </span>
      ),
    },
    { id: 'sites', header: t('Websites and apps'), kind: 'dimension', value: siteNames },
    {
      id: 'recipients',
      header: t('Recipients'),
      kind: 'metric',
      className: 'w-28',
      value: (r) => r.member_ids.length,
      render: (r) => `${r.member_ids.length} ${r.member_ids.length === 1 ? 'person' : 'people'}`,
    },
    {
      id: 'sent',
      header: t('Last sent'),
      kind: 'metric',
      className: 'w-32',
      value: (r) => (r.last_sent_at ? Date.parse(r.last_sent_at) : 0),
      render: (r) => <RelTime iso={r.last_sent_at} />,
    },
    {
      id: 'status',
      header: t('Status'),
      kind: 'dimension',
      className: 'w-28',
      value: (r) => (r.enabled ? 'Enabled' : 'Paused'),
      render: (r) => (
        <Badge variant={r.enabled ? 'success' : 'neutral'}>
          {r.enabled ? t('Enabled') : t('Paused')}
        </Badge>
      ),
    },
  ]
  return (
    <CollectionPage
      title={t('Scheduled reports')}
      lede={t(
        'Email a summary of your websites and apps to members every day, week or month. Only aggregated figures are sent.',
      )}
      readOnly={!canCreate}
      action={
        canCreate && (
          <Button
            ref={newButton}
            variant="primary"
            aria-haspopup="dialog"
            onClick={() => request('new')}
          >
            <Plus aria-hidden="true" />
            {t('New report')}
          </Button>
        )
      }
      search={{ value: query, onChange: setQuery, label: t('Find a report'), rows: all.length }}
      footnote={
        all.length > 0 &&
        t(
          'Recipients must be members with a verified email who can read every website and app of the report; others are skipped and listed in the delivery log.',
        )
      }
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
              <ReportEditor
                key={open}
                orgId={orgId}
                report={editing}
                sites={orgSites}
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
        caption={t('Scheduled reports')}
        columns={columns}
        rows={visible}
        rowId={(r) => String(r.id)}
        rowHeight="double"
        sort={sort}
        onSortChange={setSort}
        chevron
        onRowActivate={(r) => request(r.id)}
        selectedId={typeof open === 'number' ? String(open) : undefined}
        loading={reports.isPending}
        loadingRows={3}
        error={reports.isError ? reports.error.message : undefined}
        onRetry={() => void reports.refetch()}
        listRow={{ secondary: scheduleText }}
        empty={
          all.length === 0 ? (
            <EmptyState title={t('No scheduled reports')}>
              {t('Send a summary of your websites and apps by email every day, week or month.')}
            </EmptyState>
          ) : (
            <EmptyState title={t('No reports match')} />
          )
        }
      />
    </CollectionPage>
  )
}

interface Form {
  name: string
  site_ids: number[]
  sections: Section[]
  period: Cadence
  send_hour: number
  timezone: string
  csv: boolean
  pdf: boolean
  member_ids: number[]
  enabled: boolean
}

const DEFAULT_SECTIONS: Section[] = [
  { kind: 'kpis', metrics: ['visitors', 'visits', 'pageviews', 'bounce_rate'] },
  { kind: 'top', dimension: 'page', metrics: ['pageviews'], limit: 10 },
  { kind: 'top', dimension: 'channel', metrics: ['visits'], limit: 5 },
]

function formOf(r: Report | undefined, sites: Site[], me?: number): Form {
  return {
    name: r?.name ?? '',
    site_ids: r?.site_ids ?? (sites[0] ? [sites[0].id] : []),
    sections: r?.sections ?? DEFAULT_SECTIONS,
    period: r?.period ?? 'weekly',
    send_hour: r?.send_hour ?? 8,
    timezone: r?.timezone ?? sites[0]?.timezone ?? 'UTC',
    csv: r?.csv ?? false,
    pdf: r?.pdf ?? false,
    member_ids: r?.member_ids ?? (me ? [me] : []),
    enabled: r?.enabled ?? true,
  }
}

export function reportErrors(f: Form) {
  const e: Partial<Record<'name' | 'sites' | 'sections' | 'members', string>> = {}
  if (!f.name.trim()) e.name = 'Enter a name.'
  if (f.site_ids.length === 0) e.sites = t('Choose at least one website or app.')
  if (f.sections.length === 0) e.sections = t('Add at least one section.')
  else if (f.sections.some((s) => s.metrics.length === 0 || (s.kind === 'top' && !s.dimension)))
    e.sections = t('Every section needs a metric, and top lists a dimension.')
  if (f.member_ids.length === 0) e.members = t('Choose at least one recipient.')
  return e
}

function ReportEditor({
  orgId,
  report,
  sites,
  confirm,
  onKeep,
  onDiscard,
  dirtyRef,
  submitRef,
  onCancel,
  onDone,
}: {
  orgId: number
  report?: Report
  sites: Site[]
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
  const recipients = useRecipients(orgId)
  const save = useSaveReport(orgId)
  const del = useDeleteReport(orgId)
  const test = useTestReport(orgId)
  const preview = useReportPreview(orgId)
  const [initial] = useState(() => formOf(report, sites, me))
  const [form, setForm] = useState(initial)
  const [submitted, setSubmitted] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [status, setStatus] = useState('')
  const dirty = JSON.stringify(form) !== JSON.stringify(initial)
  dirtyRef.current = dirty
  const editable = !report || report.editable
  const allErrors = reportErrors(form)
  const errors = submitted ? allErrors : {}
  const server = save.error instanceof ApiError ? save.error : undefined
  const body = useRef<HTMLDivElement>(null)
  const set = (patch: Partial<Form>) => {
    save.reset()
    setForm((f) => ({ ...f, ...patch }))
  }
  const fields = (): ReportFields => ({ ...form, name: form.name.trim() })

  function submit() {
    setSubmitted(true)
    if (save.isPending || !editable) return
    if (!dirty && report) return
    if (Object.keys(allErrors).length > 0) {
      setTimeout(() =>
        body.current
          ?.querySelector<HTMLElement>('[aria-invalid="true"], [data-invalid] input')
          ?.focus(),
      )
      return
    }
    save.mutate(
      { id: report?.id, ...fields() },
      {
        onSuccess: (r) =>
          onDone(report ? t('Changes saved') : t('{name} created', { name: r.name })),
      },
    )
  }
  submitRef.current = submit

  return (
    <div ref={body} className="contents">
      <DialogHeader>
        <DialogTitle>{report ? report.name : t('New scheduled report')}</DialogTitle>
        <DialogDescription>{scheduleText(form)}</DialogDescription>
      </DialogHeader>
      {!editable && (
        <Banner tone="info">
          {t(
            'You can view this report. Changing it needs alerts permission on all its websites and apps.',
          )}
        </Banner>
      )}
      {server && <Banner tone="danger">{server.message}</Banner>}
      <Field label={t('Name')} error={errors.name}>
        <Input
          value={form.name}
          maxLength={100}
          autoComplete="off"
          placeholder={t('e.g. Monday digest')}
          onChange={(e) => set({ name: e.target.value })}
        />
      </Field>
      <fieldset className="flex min-w-0 flex-col" data-invalid={errors.sites ? true : undefined}>
        <legend className="mb-1 text-headline text-fg">{t('Websites and apps')}</legend>
        {sites.map((s) => (
          <CheckRow
            key={s.id}
            id={`${id}-s${s.id}`}
            label={s.name}
            description={s.domain}
            checked={form.site_ids.includes(s.id)}
            onChange={(on) =>
              set({
                site_ids: on ? [...form.site_ids, s.id] : form.site_ids.filter((x) => x !== s.id),
              })
            }
          />
        ))}
        {errors.sites && (
          <p role="alert" className="text-callout text-danger">
            {errors.sites}
          </p>
        )}
      </fieldset>
      <fieldset className="flex min-w-0 flex-col gap-2">
        <legend className="mb-1 text-headline text-fg">{t('Schedule')}</legend>
        <SegmentedControl
          label={t('Frequency')}
          value={form.period}
          onValueChange={(period) => set({ period })}
          options={CADENCES}
        />
        <div className="grid grid-cols-[7rem_minmax(0,1fr)] gap-2">
          <Select
            aria-label={t('Send at')}
            value={String(form.send_hour)}
            onValueChange={(v) => set({ send_hour: Number(v) })}
            options={HOURS}
          />
          <Combobox
            label={t('Time zone')}
            value={form.timezone}
            onValueChange={(timezone) => set({ timezone })}
            options={timeZoneOptions(form.timezone)}
            searchPlaceholder={t('Find a time zone…')}
            emptyText={t('No time zone matches')}
          />
        </div>
        <p className="text-callout text-fg-muted">
          {t(
            'Daily reports cover yesterday. Weekly reports cover Monday–Sunday and send on Monday. Monthly reports cover the previous month and send on the 1st.',
          )}
        </p>
      </fieldset>
      <SectionsEditor
        sections={form.sections}
        onChange={(sections) => set({ sections })}
        error={errors.sections}
      />
      <TargetsFieldset
        legend={t('Recipients')}
        recipients={recipients.data ?? []}
        loading={recipients.isPending}
        members={form.member_ids}
        onMembers={(member_ids) => set({ member_ids })}
        error={errors.members}
        meId={me}
      />
      <div className="rounded-md border">
        <SwitchRow
          id={`${id}-csv`}
          label={t('Attach CSV files')}
          description={t('One file per section and per website or app.')}
          checked={form.csv}
          onChange={(csv) => set({ csv })}
        />
        <SwitchRow
          id={`${id}-pdf`}
          label={t('Attach PDF')}
          description={t(
            'Every website, app and section in one print-ready file, with a trend chart.',
          )}
          checked={form.pdf}
          onChange={(pdf) => set({ pdf })}
        />
        <SwitchRow
          id={`${id}-enabled`}
          label={t('Enabled')}
          description={t('Paused reports keep their settings.')}
          checked={form.enabled}
          onChange={(enabled) => set({ enabled })}
        />
      </div>
      <section aria-labelledby={`${id}-pv`} className="flex flex-col gap-2">
        <div className="flex items-center justify-between gap-3">
          <h3 id={`${id}-pv`} className="text-headline text-fg">
            {t('Email preview')}
          </h3>
          <Button
            size="sm"
            loading={preview.isPending}
            onClick={() => {
              setSubmitted(true)
              if (Object.keys(allErrors).length === 0) preview.mutate(fields())
            }}
          >
            {preview.data ? t('Refresh preview') : t('Show preview')}
          </Button>
        </div>
        {preview.isError && <p className="text-callout text-danger">{preview.error.message}</p>}
        {preview.data ? (
          <iframe
            title={t('Email preview')}
            sandbox=""
            srcDoc={preview.data.html}
            // Emails are designed on white in both themes.
            className="h-[480px] w-full rounded-md border bg-(--n-0)"
          />
        ) : (
          <p className="text-callout text-fg-muted">
            {t('Renders the email for the latest complete period with real figures.')}
          </p>
        )}
      </section>
      {report && <DeliveryLog orgId={orgId} reportId={report.id} />}
      {status && (
        <p role="status" className="text-callout text-fg">
          {status}
        </p>
      )}
      {report && (
        <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-4">
          {deleting ? (
            <>
              <p role="status" className="text-callout text-fg">
                {t('Delete {name}? Recipients stop getting it.', { name: report.name })}
              </p>
              <span className="flex gap-3">
                <Button autoFocus onClick={() => setDeleting(false)}>
                  {t('Cancel')}
                </Button>
                <Button
                  variant="danger"
                  loading={del.isPending}
                  onClick={() =>
                    del.mutate(report.id, {
                      onSuccess: () => onDone(t('{name} deleted', { name: report.name })),
                    })
                  }
                >
                  {t('Delete report')}
                </Button>
              </span>
            </>
          ) : (
            <>
              <p className="text-callout text-fg-muted">
                {t('Send test now emails the latest period to you only.')}
              </p>
              <span className="flex gap-3">
                <Button
                  loading={test.isPending}
                  onClick={() =>
                    test.mutate(report.id, {
                      onSuccess: (d) =>
                        setStatus(
                          d.status === 'sent'
                            ? t('Test sent to {target}.', { target: d.target })
                            : t('Couldn’t send the test: {error}', { error: d.error }),
                        ),
                      onError: (e) =>
                        setStatus(t('Couldn’t send the test: {message}', { message: e.message })),
                    })
                  }
                >
                  {t('Send test now')}
                </Button>
                {editable && (
                  <Button className="text-danger" onClick={() => setDeleting(true)}>
                    {t('Delete report…')}
                  </Button>
                )}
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
              <Button onClick={onCancel}>{editable ? t('Cancel') : t('Close')}</Button>
              {editable && (
                <Button
                  variant="primary"
                  disabled={Boolean(report) && !dirty}
                  loading={save.isPending}
                  aria-keyshortcuts="Control+S Meta+S"
                  onClick={submit}
                >
                  {report ? t('Save changes') : t('Create report')}
                </Button>
              )}
            </span>
          </>
        )}
      </DialogFooter>
    </div>
  )
}

/** Ordered sections with Move up / Move down / Remove buttons (N5: no drag-only reordering). */
function SectionsEditor({
  sections,
  onChange,
  error,
}: {
  sections: Section[]
  onChange: (s: Section[]) => void
  error?: string
}) {
  const catalog = useCatalog()
  const metrics = (catalog.data?.metrics ?? []).map((m) => ({ value: m.id, label: m.name }))
  const dims = (catalog.data?.dimensions ?? [])
    .filter((d) => d.sensitivity !== 'visitor')
    .map((d) => ({ value: d.id, label: d.name }))
  const name = (s: Section) =>
    s.kind === 'kpis'
      ? t('Key figures')
      : t('Top {dimension}', {
          dimension: lower(dims.find((d) => d.value === s.dimension)?.label ?? s.dimension ?? ''),
        })
  const update = (i: number, patch: Partial<Section>) =>
    onChange(sections.map((s, j) => (j === i ? { ...s, ...patch } : s)))
  const move = (i: number, d: -1 | 1) => {
    const next = [...sections]
    const [s] = next.splice(i, 1)
    next.splice(i + d, 0, s as Section)
    onChange(next)
  }
  return (
    <fieldset className="flex min-w-0 flex-col gap-2" data-invalid={error ? true : undefined}>
      <legend className="mb-1 text-headline text-fg">{t('Sections')}</legend>
      <ol className="flex flex-col gap-2">
        {sections.map((s, i) => (
          // biome-ignore lint/suspicious/noArrayIndexKey: sections are positional.
          <li key={i} className="flex flex-col gap-2 rounded-md border p-3">
            <div className="flex items-center justify-between gap-2">
              <span className="text-body font-medium">{name(s)}</span>
              <span className="flex gap-1">
                <IconButton
                  label={t('Move {name} up', { name: name(s) })}
                  size="icon-sm"
                  disabled={i === 0}
                  onClick={() => move(i, -1)}
                >
                  <ArrowUp aria-hidden="true" />
                </IconButton>
                <IconButton
                  label={t('Move {name} down', { name: name(s) })}
                  size="icon-sm"
                  disabled={i === sections.length - 1}
                  onClick={() => move(i, 1)}
                >
                  <ArrowDown aria-hidden="true" />
                </IconButton>
                <IconButton
                  label={t('Remove {name}', { name: name(s) })}
                  size="icon-sm"
                  onClick={() => onChange(sections.filter((_, j) => j !== i))}
                >
                  <X aria-hidden="true" />
                </IconButton>
              </span>
            </div>
            {s.kind === 'top' ? (
              <div className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_5rem] gap-2 max-sm:grid-cols-1">
                <Select
                  aria-label={t('Dimension')}
                  value={s.dimension}
                  onValueChange={(dimension) => update(i, { dimension })}
                  options={dims}
                />
                <Select
                  aria-label={t('Metric')}
                  value={s.metrics[0]}
                  onValueChange={(m) => update(i, { metrics: [m] })}
                  options={metrics}
                />
                <Select
                  aria-label={t('Rows')}
                  value={String(s.limit || 10)}
                  onValueChange={(v) => update(i, { limit: Number(v) })}
                  options={['5', '10', '25'].map((v) => ({ value: v, label: v }))}
                />
              </div>
            ) : (
              <fieldset className="flex flex-wrap gap-x-4">
                <legend className="sr-only">{t('Metrics of {name}', { name: name(s) })}</legend>
                {metrics.map((m) => (
                  <label key={m.value} className="flex min-h-11 items-center gap-2 text-body">
                    <input
                      type="checkbox"
                      className="size-4 accent-(--primary)"
                      checked={s.metrics.includes(m.value)}
                      disabled={!s.metrics.includes(m.value) && s.metrics.length >= 8}
                      onChange={(e) =>
                        update(i, {
                          metrics: e.target.checked
                            ? [...s.metrics, m.value]
                            : s.metrics.filter((x) => x !== m.value),
                        })
                      }
                    />
                    {m.label}
                  </label>
                ))}
              </fieldset>
            )}
          </li>
        ))}
      </ol>
      <div className="flex gap-2">
        <Button
          size="sm"
          disabled={sections.length >= 10}
          onClick={() => onChange([...sections, { kind: 'kpis', metrics: ['visitors', 'visits'] }])}
        >
          <Plus aria-hidden="true" />
          {t('Key figures')}
        </Button>
        <Button
          size="sm"
          disabled={sections.length >= 10}
          onClick={() =>
            onChange([
              ...sections,
              { kind: 'top', dimension: 'page', metrics: ['pageviews'], limit: 10 },
            ])
          }
        >
          <Plus aria-hidden="true" />
          {t('Top list')}
        </Button>
      </div>
      {error && (
        <p role="alert" className="text-callout text-danger">
          {error}
        </p>
      )}
    </fieldset>
  )
}
