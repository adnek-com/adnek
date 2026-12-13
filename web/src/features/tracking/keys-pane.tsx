import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { type FormEvent, useRef, useState } from 'react'
import { CollectionPage } from '@/components/settings/page'
import { ShowOnce } from '@/components/settings/show-once'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { DataTable, type DataTableColumn, type SortState } from '@/components/ui/data-table'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field, Input } from '@/components/ui/input'
import { toast } from '@/components/ui/toast'
import { errorText } from '@/features/iam/api'
import { ConfirmDialog, formatDate, RelTime } from '@/features/iam/common'
import { useCurrentSite } from '@/features/settings/panes'
import { trackingOrigin } from '@/features/settings/tracking-domain'
import { useMayManage } from '@/features/sites/site-general-pane'
import { api, type Site, unwrap } from '@/lib/api/client'
import type { components } from '@/lib/api/schema.gen'
import { isAppSite } from '@/lib/features'
import { t, tr } from '@/lib/i18n'
import { cn } from '@/lib/utils'

export type SiteKey = components['schemas']['Key']
type CreatedKey = components['schemas']['CreatedSiteKey']
type KeyFields = { name: string; allowed_origins: string[] }

const keysQuery = (siteId: number) => ['site-keys', siteId] as const

/** The publishable keys of a website or app, active first (the API's order). */
export function useSiteKeys(siteId: number | undefined) {
  return useQuery({
    queryKey: keysQuery(siteId as number),
    queryFn: () =>
      unwrap(api.GET('/api/v1/sites/{id}/keys', { params: { path: { id: siteId as number } } })),
    enabled: siteId !== undefined,
    select: (d) => d.keys ?? [],
  })
}

function useKeyMutations(siteId: number) {
  const qc = useQueryClient()
  // Not awaited: the new key shows at once, the list refreshes behind it.
  const onSuccess = () => void qc.invalidateQueries({ queryKey: keysQuery(siteId) })
  return {
    create: useMutation({
      mutationFn: (body: KeyFields): Promise<CreatedKey> =>
        unwrap(api.POST('/api/v1/sites/{id}/keys', { params: { path: { id: siteId } }, body })),
      onSuccess,
      // The plaintext key lives only in the dialog: never kept in the mutation cache after it closes.
      gcTime: 0,
    }),
    update: useMutation({
      mutationFn: ({ id, ...body }: KeyFields & { id: number }) =>
        unwrap(
          api.PATCH('/api/v1/sites/{id}/keys/{key_id}', {
            params: { path: { id: siteId, key_id: id } },
            body,
          }),
        ),
      onSuccess,
    }),
    revoke: useMutation({
      mutationFn: async (id: number) => {
        const res = await api.DELETE('/api/v1/sites/{id}/keys/{key_id}', {
          params: { path: { id: siteId, key_id: id } },
        })
        if (!res.response.ok) await unwrap(Promise.resolve(res)) // 204 has no body
      },
      onSuccess,
    }),
  }
}

/**
 * "https://a.example, https://b.example" → the list (commas or white space, no empties, no duplicates), normalised
 * like the API (sites.NormalizeKey): lower case, no trailing slash, no default port (:443 https, :80 http).
 */
export const parseOrigins = (s: string) => [
  ...new Set(
    s
      .split(/[\s,]+/)
      .map((o) =>
        o
          .trim()
          .replace(/\/$/, '')
          .toLowerCase()
          .replace(/^(https:\/\/[^/]+):443$|^(http:\/\/[^/]+):80$/, '$1$2'),
      )
      .filter(Boolean),
  ),
]

/** Client mirror of the API's origin rule (sites.NormalizeKey): scheme and host, no path, query or user. */
export const validOrigin = (o: string) => /^https?:\/\/[^/?#@\s]+$/.test(o)

/** Shown in place of a key: prefix and the last four characters. */
export const keyDisplay = (k: Pick<SiteKey, 'last4'>) => `adkw_…${k.last4}`

/**
 * Site › Tracking › Publishable keys (errors.md §4.1, §10): the keys that identify the snippets and apps sending
 * events. Create shows the key once; edit changes name and allowed origins; revoke asks first. Editing needs
 * sites:manage; without it the list is read-only.
 */
export function KeysPane() {
  const site = useCurrentSite()
  if (!site) {
    return (
      <CollectionPage title={t('Publishable keys')}>
        <EmptyState title={t('No websites or apps yet')} />
      </CollectionPage>
    )
  }
  return <Keys key={site.id} site={site} />
}

type Opened = { mode: 'new' } | { mode: 'edit'; key: SiteKey }

function Keys({ site }: { site: Site }) {
  const keys = useSiteKeys(site.id)
  const canEdit = useMayManage('sites:manage')
  const { revoke } = useKeyMutations(site.id)
  const [sort, setSort] = useState<SortState>({ id: 'status', desc: false })
  const [open, setOpen] = useState<Opened>()
  const [revoking, setRevoking] = useState<SiteKey>()
  const newButton = useRef<HTMLButtonElement>(null)
  const all = keys.data ?? []

  const columns: DataTableColumn<SiteKey>[] = [
    {
      id: 'name',
      header: t('Key'),
      kind: 'dimension',
      value: (k) => k.name,
      title: (k) => `${k.name} (${keyDisplay(k)})`,
      render: (k) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate">{k.name}</span>
          <span className="truncate font-mono text-callout text-fg-muted">{keyDisplay(k)}</span>
        </span>
      ),
    },
    {
      id: 'origins',
      header: t('Allowed origins'),
      kind: 'dimension',
      sortable: false,
      className: 'max-lg:hidden',
      value: (k) => k.allowed_origins.join(' '),
      title: (k) => k.allowed_origins.join(', '),
      render: (k) =>
        k.allowed_origins.length ? (
          <span className="truncate font-mono text-callout">{k.allowed_origins.join(', ')}</span>
        ) : (
          <span className="text-fg-muted">{t('Any origin')}</span>
        ),
    },
    {
      id: 'created',
      header: t('Created'),
      kind: 'metric',
      // Plain like Last used: a date is emphasised only while the list is sorted by it.
      className: cn(
        'w-32 text-left max-md:hidden',
        sort.id !== 'created' && 'font-normal text-fg-muted',
      ),
      value: (k) => Date.parse(k.created_at),
      render: (k) => formatDate(k.created_at),
    },
    {
      id: 'last_used',
      header: t('Last used'),
      kind: 'metric',
      emphasis: sort.id === 'last_used',
      className: 'w-32 text-left max-md:hidden',
      value: (k) => (k.last_used_at ? Date.parse(k.last_used_at) : 0),
      render: (k) => <RelTime iso={k.last_used_at} />,
    },
    {
      id: 'status',
      header: t('Status'),
      kind: 'metric',
      className: 'w-32 text-left',
      value: (k) => (k.revoked_at ? 1 : 0),
      render: (k) => <Status k={k} />,
    },
  ]

  return (
    <CollectionPage
      title={t('Publishable keys')}
      lede={t(
        'Keys identify the snippets and apps that send events to {name}. They are public: they go into page source and app code. Server-side tracking uses an API token with the ingest permission instead.',
        { name: site.name },
      )}
      readOnly={!canEdit}
      action={
        canEdit && (
          <Button
            ref={newButton}
            variant="primary"
            aria-haspopup="dialog"
            onClick={() => setOpen({ mode: 'new' })}
          >
            <Plus aria-hidden="true" />
            {t('New key')}
          </Button>
        )
      }
      footnote={
        all.length > 0 &&
        t(
          'Revoked keys stop working within 30 seconds. Events without any key are accepted until you turn that off in Privacy.',
        )
      }
    >
      <DataTable
        caption={t('Publishable keys of {name}', { name: site.name })}
        columns={columns}
        rows={all}
        rowId={(k) => String(k.id)}
        rowHeight="double"
        sort={sort}
        onSortChange={setSort}
        rowActionsVisible
        rowActions={
          canEdit
            ? [
                {
                  label: t('Edit…'),
                  hidden: (k) => Boolean(k.revoked_at),
                  onSelect: (k) => setOpen({ mode: 'edit', key: k }),
                },
                {
                  label: t('Revoke…'),
                  destructive: true,
                  hidden: (k) => Boolean(k.revoked_at),
                  onSelect: setRevoking,
                },
              ]
            : undefined
        }
        loading={keys.isPending}
        loadingRows={2}
        error={keys.isError ? errorText(keys.error) : undefined}
        onRetry={() => void keys.refetch()}
        listRow={{
          // The key cell already shows adkw_…last4.
          secondary: (k) => k.allowed_origins.join(', ') || t('Any origin'),
          trailing: (k) => <Status k={k} />,
        }}
        empty={<EmptyState title={t('No publishable keys yet')} />}
      />
      {open && (
        <KeyDialog
          site={site}
          editing={open.mode === 'edit' ? open.key : undefined}
          onClose={() => {
            setOpen(undefined)
            newButton.current?.focus()
          }}
        />
      )}
      <ConfirmDialog
        open={!!revoking}
        onOpenChange={(o) => !o && setRevoking(undefined)}
        title={t('Revoke “{name}”?', { name: revoking?.name })}
        description={t(
          'Snippets and apps using this key stop sending within 30 seconds. This can’t be undone.',
        )}
        confirm={t('Revoke key')}
        onConfirm={async () => {
          if (!revoking) return
          await revoke.mutateAsync(revoking.id)
          toast({ title: t('“{name}” revoked', { name: revoking.name }), tone: 'success' })
        }}
      />
    </CollectionPage>
  )
}

function Status({ k }: { k: SiteKey }) {
  return k.revoked_at ? (
    <span className="text-fg-muted">{t('Revoked')}</span>
  ) : (
    <span>{t('Active')}</span>
  )
}

/** New key (form, then the key once) or edit (name, allowed origins). */
function KeyDialog({
  site,
  editing,
  onClose,
}: {
  site: Site
  editing?: SiteKey
  onClose: () => void
}) {
  const [created, setCreated] = useState<CreatedKey>()
  return (
    <Dialog
      open
      // The key exists only in this dialog: ShowOnce closes it (asking first if never copied).
      onOpenChange={(o) => !o && !created && onClose()}
    >
      <DialogContent size="md" fullScreen hideClose={!!created}>
        {created ? (
          <ShowOnce
            secret={created.key}
            title={t('Key created')}
            what={t('key')}
            step={2}
            stepCount={2}
            warning={t(
              'This is the only time the key is shown. It isn’t secret: it goes into your page or app.',
            )}
            usage={<KeyUsage site={site} keyText={created.key} />}
            onDone={onClose}
          />
        ) : (
          <KeyForm site={site} editing={editing} onCancel={onClose} onCreated={setCreated} />
        )}
      </DialogContent>
    </Dialog>
  )
}

/** Where the key goes: the snippet's data-api for websites, the SDK's key option for apps. */
function KeyUsage({ site, keyText }: { site: Site; keyText: string }) {
  if (isAppSite(site)) return t('Use it as the key in your app SDK.')
  const origin = trackingOrigin(site)
  const endpoint = site.tracking_host ? `${origin}/e` : `${origin}/api/event`
  return tr('Use it as {attr} in the snippet, or as the key in your app SDK.', {
    attr: <code className="font-mono break-all">{`data-api="${endpoint}?key=${keyText}"`}</code>,
  })
}

function KeyForm({
  site,
  editing,
  onCancel,
  onCreated,
}: {
  site: Site
  editing?: SiteKey
  onCancel: () => void
  onCreated: (k: CreatedKey) => void
}) {
  const { create, update } = useKeyMutations(site.id)
  const [name, setName] = useState(editing?.name ?? '')
  const [origins, setOrigins] = useState(editing?.allowed_origins.join(', ') ?? '')
  const [tried, setTried] = useState(false)
  const save = editing ? update : create
  const list = parseOrigins(origins)
  const bad = list.find((o) => !validOrigin(o))
  const errors = {
    name: name.trim() ? undefined : t('Name the key, e.g. “Website snippet” or “iOS app”.'),
    origins: bad
      ? t('“{origin}” is not an origin such as https://www.example.com.', { origin: bad })
      : list.length > 20
        ? t('At most 20 origins.')
        : undefined,
  }

  function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (errors.name || errors.origins || save.isPending) return
    const body = { name: name.trim(), allowed_origins: list }
    if (editing)
      update.mutate(
        { id: editing.id, ...body },
        {
          onSuccess: () => {
            toast({ title: t('Changes saved'), tone: 'success' })
            onCancel()
          },
        },
      )
    else create.mutate(body, { onSuccess: onCreated })
  }

  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-5">
      <DialogHeader step={editing ? undefined : 1} stepCount={editing ? undefined : 2}>
        <DialogTitle>{editing ? editing.name : t('New publishable key')}</DialogTitle>
        <DialogDescription>
          {t(
            'One key per integration, e.g. the website snippet or an app, so each can be revoked alone.',
          )}
        </DialogDescription>
      </DialogHeader>
      {save.error && <Banner tone="danger">{errorText(save.error)}</Banner>}
      <Field label={t('Name')} error={tried ? errors.name : undefined}>
        <Input
          value={name}
          maxLength={100}
          autoComplete="off"
          autoFocus
          placeholder={t('e.g. Website snippet')}
          onChange={(e) => setName(e.target.value)}
        />
      </Field>
      <Field
        label={t('Allowed origins')}
        helper={t(
          'Optional. Browsers may use the key only from these origins; apps and servers send no origin and are always accepted. Empty: any origin.',
        )}
        error={tried ? errors.origins : undefined}
      >
        <Input
          value={origins}
          autoComplete="off"
          spellCheck={false}
          autoCapitalize="off"
          placeholder={t('e.g. https://{domain}', { domain: site.domain })}
          className={origins ? 'font-mono' : undefined}
          onChange={(e) => setOrigins(e.target.value)}
        />
      </Field>
      <DialogFooter>
        <Button type="button" onClick={onCancel}>
          {t('Cancel')}
        </Button>
        <Button type="submit" variant="primary" loading={save.isPending}>
          {editing ? t('Save changes') : t('Create key')}
        </Button>
      </DialogFooter>
    </form>
  )
}
