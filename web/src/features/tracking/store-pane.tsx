import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { type FormEvent, useState } from 'react'
import { CollectionPage } from '@/components/settings/page'
import { ShowOnce } from '@/components/settings/show-once'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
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
import { RelTime } from '@/components/ui/rel-time'
import { toast } from '@/components/ui/toast'
import { errorText } from '@/features/iam/api'
import { useCurrentSite } from '@/features/settings/panes'
import { useMayManage } from '@/features/sites/site-general-pane'
import { api, type Site, unwrap, unwrapEmpty } from '@/lib/api/client'
import type { components } from '@/lib/api/schema.gen'
import { t } from '@/lib/i18n'

type Endpoint = components['schemas']['StoreEndpoint']
type Store = 'apple' | 'google'
/** One row per store; `endpoint` is undefined until it is turned on. */
type Row = { store: Store; endpoint?: Endpoint }

const STORES: Store[] = ['apple', 'google']
const storeName = (s: Store) => (s === 'apple' ? t('App Store') : t('Google Play'))
const endpointsQuery = (siteId: number) => ['store-endpoints', siteId] as const

function useStoreEndpoints(siteId: number) {
  return useQuery({
    queryKey: endpointsQuery(siteId),
    queryFn: () =>
      unwrap(api.GET('/api/v1/sites/{id}/store-endpoints', { params: { path: { id: siteId } } })),
    select: (d) => d.endpoints ?? [],
  })
}

type PutBody = { enabled?: boolean; service_account?: string; new_url?: boolean }

function useStoreMutations(siteId: number) {
  const qc = useQueryClient()
  const onSuccess = () => void qc.invalidateQueries({ queryKey: endpointsQuery(siteId) })
  return {
    put: useMutation({
      mutationFn: ({ store, ...body }: PutBody & { store: Store }) =>
        unwrap(
          api.PUT('/api/v1/sites/{id}/store-endpoints/{store}', {
            params: { path: { id: siteId, store } },
            body,
          }),
        ),
      onSuccess,
      gcTime: 0, // the URL with its token lives only in the dialog
    }),
    remove: useMutation({
      mutationFn: (store: Store) =>
        unwrapEmpty(
          api.DELETE('/api/v1/sites/{id}/store-endpoints/{store}', {
            params: { path: { id: siteId, store } },
          }),
        ),
      onSuccess,
    }),
  }
}

/**
 * App › Tracking › Store notifications: the App Store and Google Play send subscription changes to a secret URL
 * per store, which adnek turns into subscription events. Turning on shows the URL once; it can be replaced, paused
 * and deleted. Editing needs sites:manage.
 */
export function StorePane() {
  const site = useCurrentSite()
  if (site?.kind !== 'app') {
    return (
      <CollectionPage title={t('Store notifications')}>
        <EmptyState title={t('Store notifications are for apps')} />
      </CollectionPage>
    )
  }
  return <Stores key={site.id} site={site} />
}

type Opened = { mode: 'on' | 'new-url' | 'edit'; row: Row }

function Stores({ site }: { site: Site }) {
  const list = useStoreEndpoints(site.id)
  const canEdit = useMayManage('sites:manage')
  const { put, remove } = useStoreMutations(site.id)
  const [open, setOpen] = useState<Opened>()
  const [deleting, setDeleting] = useState<Row>()
  const rows: Row[] = STORES.map((store) => ({
    store,
    endpoint: list.data?.find((e) => e.store === store),
  }))
  // Saved before the service account was required: the server refuses every notification until one is set.
  const noAccount = rows.find(
    (r) => r.store === 'google' && r.endpoint && !r.endpoint.service_account,
  )

  const columns: DataTableColumn<Row>[] = [
    {
      id: 'store',
      header: t('Store'),
      kind: 'dimension',
      sortable: false,
      value: (r) => storeName(r.store),
    },
    {
      id: 'status',
      header: t('Status'),
      kind: 'dimension',
      sortable: false,
      className: 'w-32',
      value: (r) => status(r),
      render: (r) => (
        <span className={r.endpoint?.enabled ? undefined : 'text-fg-muted'}>{status(r)}</span>
      ),
    },
    {
      id: 'last',
      header: t('Last notification'),
      kind: 'metric',
      sortable: false,
      className: 'w-40 text-left',
      value: (r) => (r.endpoint?.last_received_at ? Date.parse(r.endpoint.last_received_at) : 0),
      render: (r) => (r.endpoint ? <RelTime iso={r.endpoint.last_received_at} /> : null),
    },
  ]

  return (
    <CollectionPage
      title={t('Store notifications')}
      lede={t(
        'The App Store and Google Play send subscription changes of {name} to a secret URL: starts, trials, renewals, cancellations and refunds become subscription events. Google Play sends no amounts.',
        { name: site.name },
      )}
      readOnly={!canEdit}
      footnote={t(
        'Sandbox and test notifications are confirmed under Last notification and not counted.',
      )}
    >
      {noAccount && (
        <Banner
          tone="warning"
          action={
            canEdit && (
              <Button size="sm" onClick={() => setOpen({ mode: 'edit', row: noAccount })}>
                {t('Service account…')}
              </Button>
            )
          }
        >
          {t(
            'Google Play notifications are refused: enter the service account of the Pub/Sub push subscription.',
          )}
        </Banner>
      )}
      <DataTable
        caption={t('Store notifications of {name}', { name: site.name })}
        columns={columns}
        rows={rows}
        rowId={(r) => r.store}
        rowActionsVisible
        rowActions={
          canEdit
            ? [
                {
                  label: t('Turn on…'),
                  hidden: (r) => Boolean(r.endpoint),
                  onSelect: (r) => setOpen({ mode: 'on', row: r }),
                },
                {
                  label: t('Pause'),
                  hidden: (r) => !r.endpoint?.enabled,
                  onSelect: (r) => void toggle(r, false),
                },
                {
                  label: t('Resume'),
                  hidden: (r) => !r.endpoint || r.endpoint.enabled,
                  onSelect: (r) => void toggle(r, true),
                },
                {
                  label: t('Service account…'),
                  hidden: (r) => !r.endpoint || r.store !== 'google',
                  onSelect: (r) => setOpen({ mode: 'edit', row: r }),
                },
                {
                  label: t('New URL…'),
                  hidden: (r) => !r.endpoint,
                  onSelect: (r) => setOpen({ mode: 'new-url', row: r }),
                },
                {
                  label: t('Delete…'),
                  destructive: true,
                  hidden: (r) => !r.endpoint,
                  onSelect: setDeleting,
                },
              ]
            : undefined
        }
        loading={list.isPending}
        loadingRows={2}
        error={list.isError ? errorText(list.error) : undefined}
        onRetry={() => void list.refetch()}
        listRow={{ trailing: (r) => status(r) }}
      />
      {open && <StoreDialog site={site} opened={open} onClose={() => setOpen(undefined)} />}
      <ConfirmDialog
        open={!!deleting}
        onOpenChange={(o) => !o && setDeleting(undefined)}
        title={t('Delete the {store} URL?', { store: deleting ? storeName(deleting.store) : '' })}
        description={t(
          'Notifications sent to it are refused from now on. Turning it on again gives a new URL.',
        )}
        confirm={t('Delete URL')}
        onConfirm={async () => {
          if (!deleting) return
          await remove.mutateAsync(deleting.store)
          toast({ title: t('URL deleted'), tone: 'success' })
        }}
      />
    </CollectionPage>
  )

  async function toggle(r: Row, enabled: boolean) {
    try {
      await put.mutateAsync({ store: r.store, enabled })
      toast({ title: enabled ? t('Resumed') : t('Paused'), tone: 'success' })
    } catch (e) {
      toast({ title: errorText(e), tone: 'error' })
    }
  }
}

function status(r: Row) {
  if (!r.endpoint) return t('Off')
  return r.endpoint.enabled ? t('On') : t('Paused')
}

/** Turn on / new URL (a short form, then the URL once) or the Google service account. */
function StoreDialog({
  site,
  opened,
  onClose,
}: {
  site: Site
  opened: Opened
  onClose: () => void
}) {
  const { put } = useStoreMutations(site.id)
  const { store, endpoint } = opened.row
  const [account, setAccount] = useState(endpoint?.service_account ?? '')
  const [url, setUrl] = useState<string>()
  const [tried, setTried] = useState(false)
  const google = store === 'google'
  // Google requires the service account: any Google token for the URL would pass without it.
  const askAccount = google && opened.mode !== 'new-url'
  const trimmed = account.trim()
  const badAccount = askAccount && (trimmed === '' ? tried : !/^[^\s@]+@[^\s@]+$/.test(trimmed))

  function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (badAccount || (askAccount && trimmed === '') || put.isPending) return
    const body: PutBody & { store: Store } = { store }
    if (google) body.service_account = account.trim()
    if (opened.mode === 'new-url') body.new_url = true
    put.mutate(body, {
      onSuccess: (res) => {
        if (res.url) setUrl(res.url)
        else {
          toast({ title: t('Changes saved'), tone: 'success' })
          onClose()
        }
      },
    })
  }

  const steps = opened.mode === 'edit' ? undefined : 2
  return (
    <Dialog open onOpenChange={(o) => !o && !url && onClose()}>
      <DialogContent size="md" fullScreen hideClose={!!url}>
        {url ? (
          <ShowOnce
            secret={url}
            title={t('{store} URL created', { store: storeName(store) })}
            what={t('URL')}
            step={2}
            stepCount={2}
            warning={t(
              'This is the only time the URL is shown. Keep it secret: it accepts notifications for {name}.',
              {
                name: site.name,
              },
            )}
            usage={
              google
                ? t(
                    'In Google Cloud, create a Pub/Sub push subscription on the topic of your app’s real-time developer notifications with this URL as endpoint and authentication turned on (audience: the URL itself).',
                  )
                : t(
                    'In App Store Connect › App Information, enter it as the Production Server URL (Version 2 notifications). Send a test notification to check it.',
                  )
            }
            onDone={onClose}
          />
        ) : (
          <form onSubmit={submit} noValidate className="flex flex-col gap-5">
            <DialogHeader step={steps ? 1 : undefined} stepCount={steps}>
              <DialogTitle>
                {opened.mode === 'new-url'
                  ? t('New {store} URL', { store: storeName(store) })
                  : opened.mode === 'edit'
                    ? t('Service account')
                    : t('Turn on {store} notifications', { store: storeName(store) })}
              </DialogTitle>
              <DialogDescription>
                {opened.mode === 'new-url'
                  ? t('The current URL stops working at once. Enter the new one in the store.')
                  : google
                    ? t(
                        'Real-time developer notifications carry no amounts and no account id: subscriptions count, revenue needs your app or backend.',
                      )
                    : t(
                        'adnek checks Apple’s signature. Set appAccountToken in your app to the user ID you pass to setUserId (users who consented) to join purchases to users.',
                      )}
              </DialogDescription>
            </DialogHeader>
            {put.error && <Banner tone="danger">{errorText(put.error)}</Banner>}
            {askAccount && (
              <Field
                label={t('Service account')}
                helper={t(
                  'The e-mail of the push subscription’s service account; only its tokens are accepted.',
                )}
                error={badAccount ? t('Enter an e-mail address.') : undefined}
              >
                <Input
                  value={account}
                  autoComplete="off"
                  spellCheck={false}
                  autoCapitalize="off"
                  placeholder="push@project.iam.gserviceaccount.com"
                  className={account ? 'font-mono' : undefined}
                  onChange={(e) => setAccount(e.target.value)}
                />
              </Field>
            )}
            <DialogFooter>
              <Button type="button" onClick={onClose}>
                {t('Cancel')}
              </Button>
              <Button type="submit" variant="primary" loading={put.isPending}>
                {opened.mode === 'edit' ? t('Save changes') : t('Create URL')}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
