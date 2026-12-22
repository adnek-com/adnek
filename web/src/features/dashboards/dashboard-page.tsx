import { Link, useBlocker, useNavigate, useParams } from '@tanstack/react-router'
import {
  Copy,
  Globe2,
  Link2,
  Lock,
  MoreHorizontal,
  Pencil,
  Plus,
  Settings2,
  Trash2,
  Users,
} from 'lucide-react'
import { memo, useEffect, useMemo, useRef, useState } from 'react'
import { Banner } from '@/components/ui/banner'
import { Button, buttonVariants, IconButton } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
  Sheet,
  SheetContent,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field, Input } from '@/components/ui/input'
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from '@/components/ui/menu'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { useCan } from '@/features/iam/api'
import { useSite, withChip } from '@/features/report/site-context'
import { SiteToolbar } from '@/features/report/site-toolbar'
import { useComparability } from '@/features/report/use-comparability'
import { copyText } from '@/lib/clipboard'
import { lower, t } from '@/lib/i18n'
import { useMediaQuery } from '@/lib/media'
import { useMetricInfo } from '@/lib/metrics'
import { compareModeOf } from '@/lib/search-params'
import { useSingleKeys } from '@/lib/shortcuts'
import { cn } from '@/lib/utils'
import { dashboardBlocks, ExportMenuItems, fileStem } from '../export/export'
import { DashboardGrid } from './dashboard-grid'
import {
  type Dashboard,
  useDashboard,
  useDeleteDashboard,
  useDuplicateDashboard,
  useUpdateDashboard,
  useWidgetData,
  type Widget,
  type WidgetScope,
} from './dashboards-api'
import { bottom, settle } from './grid'
import { ShareDialog } from './share-dialog'
import { useAutosave } from './use-autosave'
import { WidgetFields } from './widget-fields'
import { newWidget, newWidgetId, typeDef, WIDGET_TYPES, widgetTitle } from './widget-types'
import { WidgetBody, type WidgetEnv } from './widget-view'

type SaveState = 'saved' | 'saving' | 'error'

/** /sites/:id/dashboards/:dashboardId (dashboards.md §5–§7). */
export function DashboardPage() {
  const { dashboardId } = useParams({ from: '/_app/sites/$siteId/dashboards/$dashboardId' })
  const q = useDashboard(Number(dashboardId))
  if (q.isPending)
    return (
      <div aria-busy="true" className="flex flex-col gap-4 pt-4">
        <Skeleton className="h-8 w-56" />
        <Skeleton className="h-40 rounded-lg" />
      </div>
    )
  if (q.isError)
    return q.error.message === 'dashboard not found' ? (
      <EmptyState size="page" title={t('Dashboard not found')} action={<BackToList />}>
        {t('It was deleted, or it is someone else’s private dashboard.')}
      </EmptyState>
    ) : (
      <EmptyState
        error
        title={t("This dashboard couldn't load")}
        onRetry={() => q.refetch()}
        details={q.error.message}
        link={<BackToList />}
      />
    )
  return <DashboardView key={q.data.id} dashboard={q.data} />
}

function BackToList() {
  const { site } = useSite()
  return (
    <Link
      to="/sites/$siteId/dashboards"
      params={{ siteId: String(site.id) }}
      className={buttonVariants({ variant: 'secondary', size: 'sm' })}
    >
      {t('All dashboards')}
    </Link>
  )
}

/** The widget env of the app: the page's period and comparison, row clicks add filters. */
export function useAppWidgetEnv(): { env: WidgetEnv; scope: WidgetScope } {
  const ctx = useSite()
  const info = useMetricInfo(ctx.site.org_id)
  // Widgets carry no visit filter of their own: the dashboard's filters and the site's visits.
  const comparability = useComparability()
  return useMemo(
    () => ({
      env: {
        period: ctx.period,
        comparison: ctx.comparison,
        timezone: ctx.timezone,
        today: ctx.today,
        info,
        comparability,
        onFilter: (dimension: string, value: string) =>
          ctx.setChips(withChip(ctx.chips, { dimension, op: 'is', values: [value] })),
      },
      scope: {
        siteId: ctx.site.id,
        period: ctx.period,
        comparison: ctx.comparison,
        filters: ctx.base.filters,
      },
    }),
    [ctx, info, comparability],
  )
}

/** Whether two widgets differ only in their place on the grid (the body doesn't depend on it). */
const sameSpec = (a: Widget, b: Widget) =>
  Object.keys({ ...a, ...b }).every(
    (k) => 'xywh'.includes(k) || a[k as keyof Widget] === b[k as keyof Widget],
  )

/**
 * One widget's body with its own query (so widgets load, fail and retry independently). Memoised:
 * dragging and toolbar state re-render the grid, not the charts.
 */
export const LiveWidget = memo(
  LiveBody,
  (a, b) => a.scope === b.scope && a.env === b.env && sameSpec(a.widget, b.widget),
)

function LiveBody({ widget, scope, env }: { widget: Widget; scope: WidgetScope; env: WidgetEnv }) {
  const q = useWidgetData(scope, widget)
  return (
    <WidgetBody
      widget={widget}
      data={q.data}
      loading={widget.type !== 'text' && q.isPending}
      error={q.isError ? q.error.message : undefined}
      onRetry={() => q.refetch()}
      env={env}
    />
  )
}

function DashboardView({ dashboard }: { dashboard: Dashboard }) {
  const ctx = useSite()
  const navigate = useNavigate()
  const { env, scope } = useAppWidgetEnv()
  const update = useUpdateDashboard(ctx.site.id)
  const del = useDeleteDashboard(ctx.site.id)
  const dup = useDuplicateDashboard(ctx.site.id)
  const canShare = useCan('shares:manage')
  const canShareOrg = useCan('dashboards:write')
  const [editing, setEditing] = useState(false)
  const tablet = useMediaQuery('(min-width: 768px)')
  const [draft, setDraft] = useState<Widget[]>(dashboard.widgets)
  const [save, setSave] = useState<SaveState>('saved')
  const [adding, setAdding] = useState(false)
  const [configuring, setConfiguring] = useState<string>()
  const [dialog, setDialog] = useState<'rename' | 'delete' | 'share'>()
  const dirty = useRef(false)
  const editRef = useRef<HTMLButtonElement>(null)
  const widgets = editing ? draft : dashboard.widgets
  const info = env.info
  const titleOf = (w: Widget) => widgetTitle(w, (id) => info(id).label)

  // Autosave (dashboards.md §6): 600 ms after the last change, optimistic. The promise (not mutate's
  // callbacks, which die with the page) reports a save that fails after the user has left (WEBB-3).
  const mounted = useRef(true)
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  useAutosave(draft, dirty, (widgets) =>
    update.mutateAsync({ id: dashboard.id, widgets }).then(
      () => setSave('saved'),
      () =>
        mounted.current
          ? setSave('error')
          : toast({
              title: t("Your layout changes to {name} weren't saved.", { name: dashboard.name }),
              tone: 'error',
            }),
    ),
  )
  // Leaving while saving is safe (the save is flushed, a failure toasted); after a failed one the draft would be lost.
  const blocker = useBlocker({
    shouldBlockFn: ({ current, next }) => save === 'error' && current.pathname !== next.pathname,
    enableBeforeUnload: () => dirty.current || save !== 'saved',
    withResolver: true,
  })

  const change = (next: Widget[]) => {
    dirty.current = true
    setSave('saving')
    setDraft(next)
  }

  function startEditing() {
    setDraft(dashboard.widgets)
    setSave('saved')
    setEditing(true)
  }
  function stopEditing() {
    setEditing(false)
    setConfiguring(undefined)
    requestAnimationFrame(() => editRef.current?.focus())
  }

  function remove(w: Widget) {
    const before = draft
    change(settle(draft.filter((x) => x.id !== w.id)))
    setConfiguring(undefined)
    toast({
      title: t('{name} removed', { name: titleOf(w) }),
      tone: 'info',
      duration: 8000,
      action: { label: t('Undo'), onClick: () => change(before) },
    })
  }

  function duplicateWidget(w: Widget) {
    const id = newWidgetId()
    change(settle([...draft, { ...w, id, y: w.y + w.h }], { id, dir: 'up' }))
  }

  useSingleKeys(dashboard.editable && !editing ? { e: startEditing } : {})

  const compare = compareModeOf(ctx.search)
  const actions = editing ? (
    <>
      <p aria-live="polite" className="text-callout text-fg-muted max-md:sr-only">
        {save === 'saving' ? t('Saving…') : save === 'error' ? '' : t('All changes saved')}
      </p>
      {save === 'error' && (
        <Button
          variant="ghost"
          size="sm"
          onClick={() =>
            update.mutate(
              { id: dashboard.id, widgets: draft },
              { onSuccess: () => setSave('saved') },
            )
          }
        >
          {t("Couldn't save · Retry")}
        </Button>
      )}
      <Button variant="secondary" onClick={() => setAdding(true)}>
        <Plus aria-hidden="true" />
        {t('Add widget')}
      </Button>
      <Button variant="primary" onClick={stopEditing} disabled={save === 'saving'}>
        {t('Done')}
      </Button>
    </>
  ) : (
    <>
      {dashboard.editable && (
        <Button ref={editRef} variant="ghost" onClick={startEditing} title={t('Edit (E)')}>
          <Pencil aria-hidden="true" />
          {t('Edit')}
        </Button>
      )}
      <Menu modal={false}>
        <MenuTrigger
          className={cn(buttonVariants({ variant: 'ghost' }), 'px-2 data-[state=open]:bg-muted')}
        >
          {t('Share')}
        </MenuTrigger>
        <MenuContent align="end">
          {/* §3: one Share menu: Copy link · Share with organization · Public link. */}
          <MenuItem onSelect={() => copyText(window.location.href, t('Link'))}>
            <Link2 aria-hidden="true" />
            {t('Copy link')}
          </MenuItem>
          {dashboard.editable &&
            (dashboard.visibility === 'org' || (dashboard.mine && canShareOrg)) && (
              <MenuItem
                onSelect={() =>
                  update.mutate(
                    {
                      id: dashboard.id,
                      visibility: dashboard.visibility === 'org' ? 'private' : 'org',
                    },
                    {
                      onSuccess: (d) =>
                        toast({
                          title:
                            d.visibility === 'org'
                              ? t('Shared with your organization')
                              : t('Now only you can see it'),
                          tone: 'success',
                        }),
                      onError: (e) =>
                        toast({
                          title: t("Couldn't change sharing"),
                          description: e.message,
                          tone: 'error',
                        }),
                    },
                  )
                }
              >
                {dashboard.visibility === 'org' ? (
                  <Lock aria-hidden="true" />
                ) : (
                  <Users aria-hidden="true" />
                )}
                {dashboard.visibility === 'org' ? t('Make private') : t('Share with organization')}
              </MenuItem>
            )}
          {/* A public link needs an org-wide dashboard, where everyone who may revoke it sees it. */}
          {canShare && dashboard.visibility === 'org' && (
            <MenuItem onSelect={() => setDialog('share')}>
              <Globe2 aria-hidden="true" />
              {t('Public link…')}
            </MenuItem>
          )}
          {/* distribution.md §3: key metrics, charts and top lists as a print PDF. */}
          {dashboardBlocks(dashboard.widgets).length > 0 && (
            <ExportMenuItems
              exp={{
                name: fileStem(
                  'adnek',
                  ctx.site.domain,
                  dashboard.name,
                  ctx.period.from,
                  ctx.period.to,
                ),
                pdf: {
                  siteId: ctx.site.id,
                  request: () => ({
                    title: `${dashboard.name} · ${ctx.site.name}`,
                    ...ctx.period,
                    ...(scope.filters?.length ? { filters: scope.filters } : {}),
                    ...(ctx.comparison
                      ? { compare_from: ctx.comparison.from, compare_to: ctx.comparison.to }
                      : {}),
                    blocks: dashboardBlocks(dashboard.widgets).slice(0, 20),
                  }),
                },
              }}
            />
          )}
        </MenuContent>
      </Menu>
      {/* ⋯ in its own group, apart from the text actions. */}
      <span aria-hidden="true" className="mx-1 h-5 w-px bg-border" />
      <Menu modal={false}>
        <MenuTrigger asChild>
          <IconButton label={t('More dashboard actions')} variant="ghost">
            <MoreHorizontal aria-hidden="true" />
          </IconButton>
        </MenuTrigger>
        <MenuContent align="end">
          {dashboard.editable && (
            <MenuItem onSelect={() => setDialog('rename')}>
              <Pencil aria-hidden="true" />
              {t('Rename…')}
            </MenuItem>
          )}
          <MenuItem
            onSelect={async () => {
              try {
                const d = await dup.mutateAsync(dashboard.id)
                toast({ title: t('“{name}” created', { name: d.name }), tone: 'success' })
                navigate({
                  to: '/sites/$siteId/dashboards/$dashboardId',
                  params: { siteId: String(ctx.site.id), dashboardId: String(d.id) },
                  search: (s) => s,
                })
              } catch (e) {
                toast({
                  title: t("Couldn't duplicate"),
                  description: (e as Error).message,
                  tone: 'error',
                })
              }
            }}
          >
            <Copy aria-hidden="true" />
            {t('Duplicate')}
          </MenuItem>
          {dashboard.editable && (
            <>
              <MenuSeparator />
              <MenuItem destructive onSelect={() => setDialog('delete')}>
                <Trash2 aria-hidden="true" />
                {t('Delete…')}
              </MenuItem>
            </>
          )}
        </MenuContent>
      </Menu>
    </>
  )

  const configured = draft.find((w) => w.id === configuring)
  return (
    <>
      <SiteToolbar
        title={dashboard.name}
        // Phones: the name alone (the breadcrumb would leave it no room beside the actions).
        crumbs={
          tablet
            ? [
                {
                  label: t('Dashboards'),
                  link: {
                    to: '/sites/$siteId/dashboards',
                    params: { siteId: String(ctx.site.id) },
                    search: {},
                  },
                },
                { label: dashboard.name },
              ]
            : undefined
        }
        actions={actions}
        share={false}
      />
      {dashboard.site_id === null && (
        <p className="-mt-2 mb-3 text-callout text-fg-muted">
          {t('All websites and apps · showing {name}', { name: ctx.site.name })}
        </p>
      )}
      {widgets.length === 0 ? (
        editing ? (
          <button
            type="button"
            onClick={() => setAdding(true)}
            className="flex min-h-48 w-full flex-col items-center justify-center gap-2 rounded-lg border border-dashed border-border-strong text-body text-fg-muted hover:bg-muted hover:text-fg"
          >
            <Plus aria-hidden="true" className="size-5" />
            {t('Add your first widget')}
          </button>
        ) : (
          // D8: "Edit" in the head row is the way in; the empty state doesn't repeat it.
          <EmptyState size="page" title={t('No widgets yet')}>
            {dashboard.editable
              ? t('Choose Edit to add key metrics, charts, top lists and notes.')
              : t('Its owner hasn’t added widgets yet.')}
          </EmptyState>
        )
      ) : (
        <DashboardGrid
          widgets={widgets}
          editing={editing}
          title={titleOf}
          body={(w) => <LiveWidget widget={w} scope={scope} env={env} />}
          onLayout={(next) => change(next)}
          onConfigure={(w) => setConfiguring(w.id)}
          onRemove={remove}
          menu={(w) => (
            <Menu modal={false}>
              <MenuTrigger asChild>
                <IconButton
                  label={t('{name} actions', { name: titleOf(w) })}
                  variant="ghost"
                  size="icon-sm"
                >
                  <MoreHorizontal aria-hidden="true" />
                </IconButton>
              </MenuTrigger>
              <MenuContent align="end">
                <MenuItem onSelect={() => setConfiguring(w.id)}>
                  <Settings2 aria-hidden="true" />
                  {t('Configure…')}
                </MenuItem>
                <MenuItem onSelect={() => duplicateWidget(w)}>
                  <Copy aria-hidden="true" />
                  {t('Duplicate')}
                </MenuItem>
                <MenuSeparator />
                <MenuItem destructive onSelect={() => remove(w)}>
                  <Trash2 aria-hidden="true" />
                  {t('Remove')}
                </MenuItem>
              </MenuContent>
            </Menu>
          )}
        />
      )}
      {adding && (
        <AddWidgetDialog
          scope={scope}
          env={env}
          onClose={() => setAdding(false)}
          onAdd={(w) => {
            const placed = { ...w, x: 0, y: bottom(draft) }
            change(settle([...draft, placed]))
            setAdding(false)
            toast({ title: t('{name} added', { name: titleOf(w) }), tone: 'success' })
          }}
        />
      )}
      <Sheet open={Boolean(configured)} onOpenChange={(o) => !o && setConfiguring(undefined)}>
        {configured && (
          <SheetContent variant="overlay" aria-describedby={undefined}>
            <DialogHeader>
              <DialogTitle>
                {t('Configure {label}', { label: lower(typeDef(configured.type).label) })}
              </DialogTitle>
            </DialogHeader>
            <WidgetFields
              widget={configured}
              orgId={ctx.site.org_id}
              onChange={(w) => change(draft.map((x) => (x.id === w.id ? w : x)))}
            />
            <DialogFooter>
              <Button variant="secondary" onClick={() => remove(configured)}>
                {t('Remove')}
              </Button>
              <Button variant="primary" onClick={() => setConfiguring(undefined)}>
                {t('Done')}
              </Button>
            </DialogFooter>
          </SheetContent>
        )}
      </Sheet>
      <ConfirmDialog
        open={blocker.status === 'blocked'}
        onOpenChange={(o) => !o && blocker.reset?.()}
        title={t('Discard unsaved changes in {dirtyLabel}?', { dirtyLabel: dashboard.name })}
        description={t('Your edits haven’t been saved.')}
        confirm={t('Discard')}
        onConfirm={async () => blocker.proceed?.()}
      />
      {dialog === 'rename' && (
        <RenameDialog
          name={dashboard.name}
          onClose={() => setDialog(undefined)}
          onSave={(name) =>
            update.mutateAsync({ id: dashboard.id, name }).then(() => setDialog(undefined))
          }
        />
      )}
      <Dialog open={dialog === 'delete'} onOpenChange={(o) => !o && setDialog(undefined)}>
        <DialogContent role="alertdialog">
          <DialogHeader>
            <DialogTitle>{t('Delete “{name}”?', { name: dashboard.name })}</DialogTitle>
            <DialogDescription>
              {dashboard.visibility === 'org'
                ? t('Everyone in your organization loses it, and its public links stop working.')
                : t('Its public links stop working.')}{' '}
              {t("This can't be undone.")}
            </DialogDescription>
          </DialogHeader>
          <DialogFooter>
            <Button variant="secondary" onClick={() => setDialog(undefined)}>
              {t('Cancel')}
            </Button>
            <Button
              variant="danger"
              disabled={del.isPending}
              onClick={async () => {
                try {
                  await del.mutateAsync(dashboard.id)
                  toast({ title: t('“{name}” deleted', { name: dashboard.name }), tone: 'success' })
                  navigate({
                    to: '/sites/$siteId/dashboards',
                    params: { siteId: String(ctx.site.id) },
                    search: (s) => s,
                  })
                } catch (e) {
                  toast({
                    title: t("Couldn't delete"),
                    description: (e as Error).message,
                    tone: 'error',
                  })
                }
              }}
            >
              {t('Delete dashboard')}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
      {canShare && (
        <ShareDialog
          dashboard={dashboard}
          siteId={ctx.site.id}
          open={dialog === 'share'}
          onOpenChange={(o) => setDialog(o ? 'share' : undefined)}
          initial={{
            presetKey: ctx.presetKey,
            from: ctx.period.from,
            to: ctx.period.to,
            compare: compare === 'year' ? 'year' : compare === 'off' ? 'off' : 'previous',
            f: ctx.search.f,
          }}
        />
      )}
    </>
  )
}

function RenameDialog({
  name,
  onClose,
  onSave,
}: {
  name: string
  onClose: () => void
  onSave: (name: string) => Promise<unknown>
}) {
  const [value, setValue] = useState(name)
  const [error, setError] = useState<string>()
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent>
        <form
          className="flex flex-col gap-4"
          onSubmit={async (e) => {
            e.preventDefault()
            try {
              await onSave(value.trim())
            } catch (err) {
              setError((err as Error).message)
            }
          }}
        >
          <DialogHeader>
            <DialogTitle>{t('Rename dashboard')}</DialogTitle>
          </DialogHeader>
          <Field label={t('Name')} error={error}>
            <Input
              value={value}
              maxLength={100}
              required
              autoFocus
              onChange={(e) => setValue(e.target.value)}
            />
          </Field>
          <DialogFooter>
            <Button variant="secondary" type="button" onClick={onClose}>
              {t('Cancel')}
            </Button>
            <Button variant="primary" type="submit" disabled={!value.trim()}>
              {t('Save')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}

/** Add widget (dashboards.md §6): type picker, the type's fields, a live preview. */
function AddWidgetDialog({
  scope,
  env,
  onAdd,
  onClose,
}: {
  scope: WidgetScope
  env: WidgetEnv
  onAdd: (w: Widget) => void
  onClose: () => void
}) {
  const [widget, setWidget] = useState<Widget>(() => newWidget('kpi'))
  const { site } = useSite()
  const title = widgetTitle(widget, (id) => env.info(id).label)

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent size="lg" aria-describedby={undefined}>
        <DialogHeader>
          <DialogTitle>{t('Add widget')}</DialogTitle>
        </DialogHeader>
        <div className="grid gap-6 md:grid-cols-[13rem_minmax(0,1fr)]">
          <fieldset className="flex flex-col gap-1">
            <legend className="mb-2 text-headline text-fg">{t('Type')}</legend>
            {WIDGET_TYPES.map((item) => {
              const Icon = item.icon
              const checked = widget.type === item.type
              return (
                <label
                  key={item.type}
                  className={cn(
                    'flex cursor-pointer items-start gap-2.5 rounded-md border px-2.5 py-2 has-focus-visible:outline-2 has-focus-visible:outline-ring',
                    checked
                      ? 'border-border-strong bg-selected'
                      : 'border-transparent hover:bg-muted',
                  )}
                >
                  <input
                    type="radio"
                    name="widget-type"
                    value={item.type}
                    checked={checked}
                    onChange={() => setWidget({ ...newWidget(item.type), id: widget.id })}
                    className="sr-only"
                  />
                  <Icon aria-hidden="true" className="mt-0.5 size-4 shrink-0 text-fg-muted" />
                  <span className="flex flex-col">
                    <span className={cn('text-body text-fg', checked && 'font-semibold')}>
                      {item.label}
                    </span>
                    <span className="text-caption text-fg-muted">{item.description}</span>
                  </span>
                </label>
              )
            })}
          </fieldset>
          <div className="flex min-w-0 flex-col gap-4">
            <WidgetFields widget={widget} orgId={site.org_id} onChange={setWidget} />

            <section aria-label={t('Preview')} className="flex flex-col gap-1.5">
              <span className="text-headline text-fg">{t('Preview')}</span>
              <div className="flex h-64 flex-col rounded-lg border bg-card">
                <p className="truncate px-(--card-p) pt-3 text-headline text-fg">{title}</p>
                <div className="flex min-h-0 flex-1 flex-col px-(--card-p) pt-2 pb-(--card-p)">
                  <LiveWidget widget={widget} scope={scope} env={{ ...env, onFilter: undefined }} />
                </div>
              </div>
            </section>
          </div>
        </div>
        {widget.type === 'goals' && (
          <Banner tone="info">{t('Shows the active goals; add goals in Settings › Goals.')}</Banner>
        )}
        <DialogFooter>
          <Button variant="secondary" onClick={onClose}>
            {t('Cancel')}
          </Button>
          <Button variant="primary" onClick={() => onAdd(widget)}>
            {t('Add widget')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
