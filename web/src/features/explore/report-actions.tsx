import { useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuLabel,
  MenuSeparator,
  MenuTrigger,
} from '@/components/ui/menu'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { toast } from '@/components/ui/toast'
import {
  useDashboards,
  useUpdateDashboard,
  type Widget,
} from '@/features/dashboards/dashboards-api'
import { errorText, useCan } from '@/features/iam/api'
import { t } from '@/lib/i18n'
import {
  type CustomReport,
  type ReportDefinition,
  useDeleteReport,
  useSaveReport,
} from './explore-api'

/** Head-row actions: Saved reports menu, Pin to dashboard, Save. */
export function ReportActions({
  siteId,
  reports,
  current,
  def,
  onOpen,
  onSaved,
  onDeleted,
}: {
  siteId: number
  reports: CustomReport[]
  current?: CustomReport
  def: ReportDefinition
  onOpen: (r: CustomReport) => void
  onSaved: (r: CustomReport) => void
  onDeleted: () => void
}) {
  const [saving, setSaving] = useState<'new' | 'update' | null>(null)
  const del = useDeleteReport()
  const dashboards = useDashboards(siteId)
  const update = useUpdateDashboard(siteId)
  const navigate = useNavigate()
  const widget = widgetFor(def)
  const pinnable = dashboards.data?.filter((d) => d.editable) ?? []
  async function pin(id: number) {
    const d = pinnable.find((x) => x.id === id)
    if (!d || !widget) return
    const y = Math.max(0, ...d.widgets.map((w) => w.y + w.h))
    try {
      await update.mutateAsync({ id, widgets: [...d.widgets, { ...widget, y }] })
      toast({
        title: t('Pinned to “{name}”', { name: d.name }),
        tone: 'success',
        action: {
          label: t('Open'),
          onClick: () =>
            navigate({
              to: '/sites/$siteId/dashboards/$dashboardId',
              params: { siteId: String(siteId), dashboardId: String(id) },
            }),
        },
      })
    } catch (e) {
      toast({ title: t("Couldn't pin the report"), description: errorText(e), tone: 'error' })
    }
  }
  async function remove(r: CustomReport) {
    try {
      await del.mutateAsync(r.id)
      toast({ title: t('Deleted “{name}”', { name: r.name }), tone: 'success' })
      onDeleted()
    } catch (e) {
      toast({ title: t("Couldn't delete the report"), description: errorText(e), tone: 'error' })
    }
  }
  return (
    <>
      <Menu>
        <MenuTrigger asChild>
          <Button variant="ghost" aria-label={t('Saved reports')}>
            {/* Phones: a short label keeps the page title readable. */}
            <span className="md:hidden">{t('Open')}</span>
            <span className="max-md:hidden">{t('Saved reports')}</span>
          </Button>
        </MenuTrigger>
        <MenuContent align="end" className="min-w-64">
          {reports.length === 0 && <MenuLabel>{t('No saved reports yet')}</MenuLabel>}
          {reports.map((r) => (
            <MenuItem key={r.id} onSelect={() => onOpen(r)}>
              <span className="flex-1 truncate">{r.name}</span>
              <span className="text-caption text-fg-subtle">
                {r.visibility === 'org' ? t('Shared') : t('Only me')}
              </span>
            </MenuItem>
          ))}
          {current?.editable && (
            <>
              <MenuSeparator />
              <MenuItem destructive onSelect={() => remove(current)}>
                {t('Delete “{name}”', { name: current.name })}
              </MenuItem>
            </>
          )}
        </MenuContent>
      </Menu>
      {widget && pinnable.length > 0 && (
        <Menu>
          <MenuTrigger asChild>
            <Button variant="ghost">{t('Pin to dashboard')}</Button>
          </MenuTrigger>
          <MenuContent align="end" className="min-w-56">
            {pinnable.map((d) => (
              <MenuItem key={d.id} onSelect={() => pin(d.id)}>
                {d.name}
              </MenuItem>
            ))}
          </MenuContent>
        </Menu>
      )}
      {current?.editable ? (
        <Menu>
          <MenuTrigger asChild>
            <Button>{t('Save')}</Button>
          </MenuTrigger>
          <MenuContent align="end">
            <MenuItem onSelect={() => setSaving('update')}>
              {t('Save “{name}”', { name: current.name })}
            </MenuItem>
            <MenuItem onSelect={() => setSaving('new')}>{t('Save as new report…')}</MenuItem>
          </MenuContent>
        </Menu>
      ) : (
        <Button onClick={() => setSaving('new')}>{t('Save…')}</Button>
      )}
      <Dialog open={saving !== null} onOpenChange={(o) => !o && setSaving(null)}>
        {saving && (
          <SaveDialog
            siteId={siteId}
            def={def}
            current={saving === 'update' ? current : undefined}
            onDone={(r) => {
              setSaving(null)
              if (r) onSaved(r)
            }}
          />
        )}
      </Dialog>
    </>
  )
}

/** The dashboard widget a definition maps to (breakdown or time series); undefined when none fits. */
export function widgetFor(d: ReportDefinition): Widget | undefined {
  const dims = d.dimensions ?? []
  const id = Math.random().toString(36).slice(2, 10)
  if (!d.interval && dims.length === 1) {
    return {
      id,
      type: 'breakdown',
      x: 0,
      y: 0,
      w: 6,
      h: 6,
      dimension: dims[0],
      metrics: d.metrics.slice(0, 3),
      limit: Math.min(50, Math.max(5, d.limit || 10)),
    }
  }
  if ((d.interval === 'day' || d.interval === 'week' || d.interval === 'month') && !dims.length) {
    return {
      id,
      type: 'timeseries',
      x: 0,
      y: 0,
      w: 8,
      h: 4,
      metrics: d.metrics.slice(0, 1),
      interval: d.interval,
    }
  }
  return undefined
}

function SaveDialog({
  siteId,
  def,
  current,
  onDone,
}: {
  siteId: number
  def: ReportDefinition
  current?: CustomReport
  onDone: (r?: CustomReport) => void
}) {
  const canShare = useCan('dashboards:write')
  const save = useSaveReport(siteId)
  const [name, setName] = useState(current?.name ?? '')
  const [visibility, setVisibility] = useState<'private' | 'org'>(
    (current?.visibility as 'private' | 'org' | undefined) ?? 'private',
  )
  async function submit(e: React.FormEvent) {
    e.preventDefault()
    if (!name.trim()) return
    try {
      const r = await save.mutateAsync({
        id: current?.id,
        name: name.trim(),
        definition: { ...current?.definition, ...def },
        visibility,
      })
      toast({ title: t('Report “{name}” saved', { name: r.name }), tone: 'success' })
      onDone(r)
    } catch {
      // shown in the banner below
    }
  }
  return (
    <DialogContent aria-describedby={undefined}>
      <DialogHeader>
        <DialogTitle>
          {current ? t('Save “{name}”', { name: current.name }) : t('Save report')}
        </DialogTitle>
      </DialogHeader>
      <form onSubmit={submit} className="flex flex-col gap-4" noValidate>
        <Field label={t('Name')}>
          <Input value={name} onChange={(e) => setName(e.target.value)} maxLength={100} autoFocus />
        </Field>
        <div className="flex flex-col gap-1.5">
          <span className="text-headline text-fg">{t('Visible to')}</span>
          <SegmentedControl
            label={t('Visible to')}
            value={visibility}
            onValueChange={setVisibility}
            options={[
              { value: 'private', label: t('Only me') },
              { value: 'org', label: t('Organization') },
            ]}
          />
          {visibility === 'org' && !canShare && (
            <p className="text-callout text-fg-muted">
              {t('Sharing needs the dashboards:write permission; saving may be refused.')}
            </p>
          )}
        </div>
        <p className="text-callout text-fg-muted">
          {t(
            'The report keeps its metrics, grouping, chart and filter; it shows the date range you pick when you open it.',
          )}
        </p>
        {save.isError && <Banner tone="danger">{errorText(save.error)}</Banner>}
        <DialogFooter>
          <Button type="button" onClick={() => onDone()}>
            {t('Cancel')}
          </Button>
          <Button type="submit" variant="primary" loading={save.isPending} disabled={!name.trim()}>
            {t('Save report')}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  )
}
