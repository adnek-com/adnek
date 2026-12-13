import { Link } from '@tanstack/react-router'
import { Plus } from 'lucide-react'
import { useId, useRef, useState } from 'react'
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
import { Field, Input } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { toast } from '@/components/ui/toast'
import { SwitchRow } from '@/features/iam/common'
import { useCurrentSite } from '@/features/settings/panes'
import { useMayManage } from '@/features/sites/site-general-pane'
import { ApiError, type Site } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import {
  type CustomDimension,
  type DimensionScope,
  PROP_KEY,
  SCOPES,
  useCustomDimensions,
  useDeleteCustomDimension,
  usePropKeys,
  useSaveCustomDimension,
} from './tracking-api'

type Status = 'active' | 'inactive'
type Opened = number | 'new' | null

/**
 * Site › Custom dimensions: name the custom props a site already
 * sends and say whether they describe an action or the whole visit. Reports: Traffic › Custom dimensions.
 */
export function DimensionsPane() {
  const site = useCurrentSite()
  if (!site) {
    return (
      <CollectionPage title={t('Custom dimensions')}>
        <EmptyState title={t('No websites or apps yet')} />
      </CollectionPage>
    )
  }
  return <Dimensions key={site.id} site={site} />
}

function Dimensions({ site }: { site: Site }) {
  const dims = useCustomDimensions(site.id)
  const canEdit = useMayManage('sites:manage')
  const [status, setStatus] = useState<Status>('active')
  const [sort, setSort] = useState<SortState>({ id: 'name', desc: false })
  const [open, setOpen] = useState<Opened>(null)
  const newButton = useRef<HTMLButtonElement>(null)
  const all = dims.data ?? []
  const active = all.filter((d) => d.active).length
  const visible = all.filter((d) => d.active === (status === 'active'))
  const editing = typeof open === 'number' ? all.find((d) => d.id === open) : undefined

  const columns: DataTableColumn<CustomDimension>[] = [
    {
      id: 'name',
      header: t('Dimension'),
      kind: 'dimension',
      value: (d) => d.name,
      render: (d) => <span className="font-medium">{d.name}</span>,
    },
    {
      id: 'key',
      header: t('Property key'),
      kind: 'dimension',
      value: (d) => d.key,
      render: (d) => <span className="font-mono text-callout">{d.key}</span>,
    },
    {
      id: 'scope',
      header: t('Scope'),
      kind: 'dimension',
      className: 'w-32',
      value: (d) => d.scope,
      render: (d) => SCOPES.find((s) => s.value === d.scope)?.label ?? d.scope,
    },
  ]

  return (
    <CollectionPage<Status>
      title={t('Custom dimensions')}
      lede={t(
        'Name the custom properties your website or app sends with its events and pageviews. Reports show them under Traffic › Custom dimensions, including past data.',
      )}
      readOnly={!canEdit}
      action={
        canEdit && (
          <Button
            ref={newButton}
            variant="primary"
            aria-haspopup="dialog"
            onClick={() => setOpen('new')}
          >
            <Plus aria-hidden="true" />
            {t('New dimension')}
          </Button>
        )
      }
      filter={
        all.length > 0
          ? {
              value: status,
              onChange: setStatus,
              options: [
                { value: 'active', label: t('Active'), count: active },
                { value: 'inactive', label: t('Inactive'), count: all.length - active },
              ],
            }
          : undefined
      }
      footnote={
        all.length > 0 && (
          <>
            {t('Send values with')}{' '}
            <code className="font-mono">{"adnek('event', name, { props })"}</code>
            {t('or Matomo’s')} <code className="font-mono">dimensionN</code>.{' '}
            <Link
              to="/sites/$siteId/$area"
              params={{ siteId: String(site.id), area: 'dimensions' }}
              className="text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
            >
              {t('Open the report')}
            </Link>
          </>
        )
      }
      sheet={
        open !== null && (
          <Sheet open onOpenChange={(o) => !o && setOpen(null)}>
            <SheetContent>
              <Editor
                key={open}
                site={site}
                dim={editing}
                onClose={() => {
                  setOpen(null)
                  newButton.current?.focus()
                }}
              />
            </SheetContent>
          </Sheet>
        )
      }
    >
      <DataTable
        caption={t('Custom dimensions of {name}', { name: site.name })}
        columns={columns}
        rows={visible}
        rowId={(d) => String(d.id)}
        rowHeight="single"
        sort={sort}
        onSortChange={setSort}
        chevron={canEdit}
        onRowActivate={canEdit ? (d) => setOpen(d.id) : undefined}
        selectedId={typeof open === 'number' ? String(open) : undefined}
        loading={dims.isPending}
        loadingRows={3}
        error={dims.isError ? dims.error.message : undefined}
        onRetry={() => void dims.refetch()}
        listRow={{ secondary: (d) => `${d.key} · ${d.scope}` }}
        empty={
          all.length === 0 ? (
            <EmptyState title={t('No custom dimensions yet')}>
              {t('Send a property such as')} <code className="font-mono">plan</code>{' '}
              {t('with your events, then name it here.')}
            </EmptyState>
          ) : (
            <EmptyState
              title={
                status === 'inactive' ? t('No inactive dimensions') : t('No active dimensions')
              }
            />
          )
        }
      />
    </CollectionPage>
  )
}

interface Form {
  name: string
  key: string
  scope: DimensionScope
  description: string
  active: boolean
}

/** The sheet body: name, key, scope, description, active; delete for an existing dimension. */
function Editor({
  site,
  dim,
  onClose,
}: {
  site: Site
  dim?: CustomDimension
  onClose: () => void
}) {
  const id = useId()
  const save = useSaveCustomDimension(site.id)
  const remove = useDeleteCustomDimension(site.id)
  // U-03: suggest the keys the website or app sent lately that no other dimension names yet.
  const named = new Set((useCustomDimensions(site.id).data ?? []).map((d) => d.key))
  const suggestions = (usePropKeys(site.id).data ?? []).filter(
    (k) => !named.has(k) || k === dim?.key,
  )
  const [deleting, setDeleting] = useState(false)
  const [submitted, setSubmitted] = useState(false)
  const initial: Form = {
    name: dim?.name ?? '',
    key: dim?.key ?? '',
    scope: dim?.scope ?? 'action',
    description: dim?.description ?? '',
    active: dim?.active ?? true,
  }
  const [form, setForm] = useState(initial)
  const dirty = (Object.keys(initial) as (keyof Form)[]).some((k) => form[k] !== initial[k])
  const set = (patch: Partial<Form>) => {
    save.reset()
    setForm((f) => ({ ...f, ...patch }))
  }
  const errors = {
    name: form.name.trim() ? undefined : 'Enter a name.',
    key: PROP_KEY.test(form.key.trim())
      ? undefined
      : 'Letters, digits, _ . or -, at most 64 characters.',
  }
  const server = save.error instanceof ApiError ? save.error : undefined

  function submit() {
    setSubmitted(true)
    if (errors.name || errors.key || save.isPending) return
    save.mutate(
      {
        id: dim?.id,
        name: form.name.trim(),
        key: form.key.trim(),
        scope: form.scope,
        description: form.description.trim(),
        active: form.active,
      },
      {
        onSuccess: (d) => {
          toast({ title: dim ? t('Changes saved') : `${d.name} created`, tone: 'success' })
          onClose()
        },
      },
    )
  }

  return (
    <form
      className="contents"
      onSubmit={(e) => {
        e.preventDefault()
        submit()
      }}
    >
      <DialogHeader>
        <DialogTitle>{dim ? dim.name : t('New custom dimension')}</DialogTitle>
        <DialogDescription>
          {t('Reads a property your website or app already sends; past data is included.')}
        </DialogDescription>
      </DialogHeader>
      {server && server.status !== 409 && <Banner tone="danger">{server.message}</Banner>}
      {remove.error && <Banner tone="danger">{remove.error.message}</Banner>}
      <Field label={t('Name')} error={submitted ? errors.name : undefined}>
        <Input
          value={form.name}
          maxLength={100}
          autoComplete="off"
          placeholder={t('e.g. Plan')}
          onChange={(e) => set({ name: e.target.value })}
        />
      </Field>
      <Field
        label={t('Property key')}
        helper={t('The key sent by the tracker, e.g. plan, or dimension1 from Matomo.')}
        error={
          (submitted ? errors.key : undefined) ??
          (server?.status === 409
            ? t('A dimension with this name or key already exists.')
            : undefined)
        }
      >
        <Input
          value={form.key}
          maxLength={64}
          autoComplete="off"
          spellCheck={false}
          autoCapitalize="off"
          placeholder={t('e.g. plan')}
          className={form.key ? 'font-mono' : undefined}
          list={`${id}-keys`}
          onChange={(e) => set({ key: e.target.value })}
        />
      </Field>
      <datalist id={`${id}-keys`}>
        {suggestions.map((k) => (
          <option key={k} value={k} />
        ))}
      </datalist>

      <div className="flex flex-col gap-1.5">
        <span className="text-headline text-fg">{t('Scope')}</span>
        <SegmentedControl<DimensionScope>
          label={t('Scope')}
          value={form.scope}
          onValueChange={(v) => set({ scope: v })}
          options={SCOPES.map((s) => ({ value: s.value, label: s.label }))}
          className="self-start"
        />
        <p className="text-callout text-fg-muted">
          {SCOPES.find((s) => s.value === form.scope)?.description}
        </p>
      </div>
      <Field label={t('Description')} helper={t('Optional. Shown with the report.')}>
        <Input
          value={form.description}
          maxLength={500}
          autoComplete="off"
          onChange={(e) => set({ description: e.target.value })}
        />
      </Field>
      <SwitchRow
        id={`${id}-active`}
        bare
        label={t('Show in reports')}
        description={t('Inactive dimensions are hidden; their data stays.')}
        checked={form.active}
        onChange={(v) => set({ active: v })}
      />
      <DialogFooter className="justify-between">
        {deleting && dim ? (
          <>
            <p role="status" className="text-callout text-fg">
              {t('Delete {name}? The stored values stay with the events.', { name: dim.name })}
            </p>
            <span className="flex gap-3">
              <Button type="button" autoFocus onClick={() => setDeleting(false)}>
                {t('Cancel')}
              </Button>
              <Button
                type="button"
                variant="danger"
                loading={remove.isPending}
                onClick={() =>
                  remove.mutate(dim.id, {
                    onSuccess: () => {
                      toast({ title: `${dim.name} deleted`, tone: 'success' })
                      onClose()
                    },
                  })
                }
              >
                {t('Delete')}
              </Button>
            </span>
          </>
        ) : (
          <>
            <span>
              {dim && (
                <Button type="button" className="text-danger" onClick={() => setDeleting(true)}>
                  {t('Delete…')}
                </Button>
              )}
            </span>
            <span className="flex gap-3">
              <Button type="button" onClick={onClose}>
                {t('Cancel')}
              </Button>
              <Button
                type="submit"
                variant="primary"
                disabled={Boolean(dim) && !dirty}
                loading={save.isPending}
              >
                {dim ? t('Save changes') : t('Create dimension')}
              </Button>
            </span>
          </>
        )}
      </DialogFooter>
    </form>
  )
}
