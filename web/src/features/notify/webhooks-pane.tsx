import { Link } from '@tanstack/react-router'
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
import { Label } from '@/components/ui/input'
import { Select } from '@/components/ui/select'
import { toast } from '@/components/ui/toast'
import { useGoals } from '@/features/goals/goals-api'
import { useCurrentOrg } from '@/features/iam/api'
import { CheckRow, SwitchRow } from '@/features/iam/common'
import { useCurrentSite } from '@/features/settings/panes'
import { useMayManage } from '@/features/sites/site-general-pane'
import { ApiError, type Site } from '@/lib/api/client'
import { t, tr } from '@/lib/i18n'
import { DeliveryLog } from './common'
import { type Channel, kindLabel, useChannels } from './notify-api'
import {
  type EventWebhook,
  eventsText,
  useDeleteEventWebhook,
  useEventWebhooks,
  useSaveEventWebhook,
  useTestEventWebhook,
  type WebhookEvent,
} from './webhooks-api'

type Opened = number | 'new' | null

const isMac = typeof navigator !== 'undefined' && /Mac|iPhone|iPad/.test(navigator.platform)

/**
 * Site › Webhooks (distribution.md §4, T3): event webhooks of the site (goal reached, orders) on the
 * org's notification channels, and the webhook sheet (channel, events, goals, test, deliveries).
 */
export function WebhooksPane() {
  const site = useCurrentSite()
  if (!site) {
    return (
      <CollectionPage title={t('Webhooks')}>
        <EmptyState title={t('No websites or apps yet')} />
      </CollectionPage>
    )
  }
  return <Webhooks key={site.id} site={site} />
}

function Webhooks({ site }: { site: Site }) {
  const hooks = useEventWebhooks(site.id)
  const canEdit = useMayManage('alerts:write')
  const org = useCurrentOrg()
  const channels = useChannels(org?.id)
  const goals = useGoals(site.id)
  const [sort, setSort] = useState<SortState>({ id: 'channel', desc: false })
  const [open, setOpen] = useState<Opened>(null)
  const [pending, setPending] = useState<Opened | undefined>()
  const [message, setMessage] = useState('')
  const dirty = useRef(false)
  const submitRef = useRef<() => void>(() => {})
  const restore = useRef<HTMLElement | null>(null)
  const newButton = useRef<HTMLButtonElement>(null)

  const all = hooks.data ?? []
  const chans = channels.data?.channels ?? []
  const editing = typeof open === 'number' ? all.find((w) => w.id === open) : undefined
  const channelOf = (w: EventWebhook) => chans.find((c) => c.id === w.channel_id)
  const goalName = (id: number) => goals.data?.find((g) => g.id === id)?.name ?? `Goal ${id}`
  const noChannels = channels.isSuccess && chans.length === 0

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
    if (open !== null) return
    const el = restore.current
    restore.current = null
    if (el) (el.isConnected ? el : newButton.current)?.focus()
  }, [open])

  const columns: DataTableColumn<EventWebhook>[] = [
    {
      id: 'channel',
      header: t('Channel'),
      kind: 'dimension',
      value: (w) => channelOf(w)?.name ?? '',
      render: (w) => {
        const c = channelOf(w)
        return (
          <span className="flex min-w-0 flex-col">
            <span className="font-medium">{c?.name ?? `Channel ${w.channel_id}`}</span>
            <span className="truncate text-callout text-fg-muted">
              {c ? `${kindLabel(c.kind)} · ${c.host}` : t('Deleted channel')}
            </span>
          </span>
        )
      },
    },
    {
      id: 'events',
      header: t('Posts on'),
      kind: 'dimension',
      value: (w) => eventsText(w, goalName),
      render: (w) => <span className="text-callout">{eventsText(w, goalName)}</span>,
    },
    {
      id: 'status',
      header: t('Status'),
      kind: 'dimension',
      className: 'w-32',
      value: (w) => (w.enabled ? 'active' : 'paused'),
      render: (w) => <WebhookStatus w={w} />,
    },
  ]

  return (
    <CollectionPage
      title={t('Webhooks')}
      lede={t(
        'Post to a webhook, Slack or Teams channel when a goal of {name} is reached or an order comes in. Each event posts once, with a stable id and a signature.',
        { name: site.name },
      )}
      readOnly={!canEdit}
      action={
        canEdit &&
        !noChannels && (
          <Button
            ref={newButton}
            variant="primary"
            aria-haspopup="dialog"
            onClick={() => request('new')}
          >
            <Plus aria-hidden="true" />
            {t('New webhook')}
          </Button>
        )
      }
      footnote={t(
        'Posts leave within a minute and are retried for about 3 hours. Payloads carry no visitor ids.',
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
              <WebhookEditor
                key={open}
                site={site}
                webhook={editing}
                channels={chans}
                taken={all.filter((w) => w.id !== editing?.id).map((w) => w.channel_id)}
                goals={(goals.data ?? []).filter((g) => !g.archived)}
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
        caption={t('Webhooks of {name}', { name: site.name })}
        columns={columns}
        rows={all}
        rowId={(w) => String(w.id)}
        rowHeight="double"
        sort={sort}
        onSortChange={setSort}
        chevron={canEdit}
        onRowActivate={canEdit ? (w) => request(w.id) : undefined}
        selectedId={typeof open === 'number' ? String(open) : undefined}
        loading={hooks.isPending}
        loadingRows={2}
        error={hooks.isError ? hooks.error.message : undefined}
        onRetry={() => void hooks.refetch()}
        listRow={{
          secondary: (w) => eventsText(w, goalName),
          trailing: (w) => <WebhookStatus w={w} />,
        }}
        empty={
          noChannels ? (
            <EmptyState title={t('Add a notification channel first')}>
              {tr(
                'Webhooks post to the organization’s channels, which hold the URL and signing secret. {link}',
                {
                  link: (
                    <Link
                      to="/settings/$pane"
                      params={{ pane: 'channels' }}
                      className="text-fg underline"
                    >
                      {t('Notification channels')}
                    </Link>
                  ),
                },
              )}
            </EmptyState>
          ) : (
            <EmptyState title={t('No webhooks yet')}>
              {t('A webhook posts when a goal is reached or an order comes in.')}
            </EmptyState>
          )
        }
      />
    </CollectionPage>
  )
}

function WebhookStatus({ w }: { w: EventWebhook }) {
  return w.enabled ? (
    <span className="text-callout text-fg-muted">{t('Active')}</span>
  ) : (
    <span>
      <Badge>{t('Paused')}</Badge>
    </span>
  )
}

interface Form {
  channel: string
  goal: boolean
  order: boolean
  refund: boolean
  errorGroup: boolean
  allGoals: boolean
  goalIds: number[]
  enabled: boolean
}

const formOf = (w: EventWebhook | undefined, channels: Channel[], taken: number[]): Form => ({
  channel: String(w?.channel_id ?? channels.find((c) => !taken.includes(c.id))?.id ?? ''),
  goal: w ? w.events.includes('goal') : true,
  order: w ? w.events.includes('order') : false,
  refund: w ? w.events.includes('refund') : false,
  errorGroup: w ? w.events.includes('error_group') : false,
  allGoals: !(w?.goal_ids ?? []).length,
  goalIds: w?.goal_ids ?? [],
  enabled: w?.enabled ?? true,
})

/** The sheet body (distribution.md §4). */
function WebhookEditor({
  site,
  webhook,
  channels,
  taken,
  goals,
  confirm,
  onKeep,
  onDiscard,
  dirtyRef,
  submitRef,
  onCancel,
  onDone,
}: {
  site: Site
  webhook?: EventWebhook
  channels: Channel[]
  taken: number[]
  goals: { id: number; name: string }[]
  confirm: boolean
  onKeep: () => void
  onDiscard: () => void
  dirtyRef: RefObject<boolean>
  submitRef: RefObject<() => void>
  onCancel: () => void
  onDone: (title: string) => void
}) {
  const id = useId()
  const save = useSaveEventWebhook(site.id)
  const del = useDeleteEventWebhook(site.id)
  const test = useTestEventWebhook(site.id)
  const [initial] = useState(() => formOf(webhook, channels, taken))
  const [form, setForm] = useState(initial)
  const [submitted, setSubmitted] = useState(false)
  const [deleting, setDeleting] = useState(false)
  const [testResult, setTestResult] = useState('')
  const dirty = JSON.stringify(form) !== JSON.stringify(initial)
  dirtyRef.current = dirty
  const set = (patch: Partial<Form>) => {
    save.reset()
    setForm((f) => ({ ...f, ...patch }))
  }
  const errors: { channel?: string; events?: string } = {}
  if (!form.channel) errors.channel = t('Choose a channel.')
  if (!form.goal && !form.order && !form.refund && !form.errorGroup)
    errors.events = t('Choose at least one event.')
  else if (form.goal && !form.allGoals && form.goalIds.length === 0)
    errors.events = t('Choose at least one goal, or all goals.')
  const shown = submitted ? errors : {}
  const server = save.error instanceof ApiError ? save.error : undefined
  const channelName = channels.find((c) => String(c.id) === form.channel)?.name

  function submit() {
    setSubmitted(true)
    if (save.isPending || (!dirty && webhook) || Object.keys(errors).length > 0) return
    const events: WebhookEvent[] = []
    if (form.goal) events.push('goal')
    if (form.order) events.push('order')
    if (form.refund) events.push('refund')
    if (form.errorGroup) events.push('error_group')
    save.mutate(
      {
        id: webhook?.id,
        channel_id: Number(form.channel),
        events,
        goal_ids: form.goal && !form.allGoals ? form.goalIds : [],
        enabled: form.enabled,
      },
      {
        onSuccess: () =>
          onDone(
            webhook ? t('Changes saved') : t('Webhook to {channelName} created', { channelName }),
          ),
      },
    )
  }
  submitRef.current = submit

  return (
    <div className="contents">
      <DialogHeader>
        <DialogTitle>
          {webhook
            ? t('Webhook to {channelName}', { channelName: channelName ?? t('a channel') })
            : t('New webhook')}
        </DialogTitle>
        <DialogDescription>
          {t('Posts once per goal and visit, and once per order id.')}
        </DialogDescription>
      </DialogHeader>
      {server && <Banner tone="danger">{server.message}</Banner>}
      <div className="flex flex-col gap-1.5">
        <Label htmlFor={`${id}-ch`}>{t('Channel')}</Label>
        <Select
          id={`${id}-ch`}
          value={form.channel}
          aria-invalid={shown.channel ? true : undefined}
          onValueChange={(channel) => set({ channel })}
          options={channels
            .filter((c) => !taken.includes(c.id))
            .map((c) => ({ value: String(c.id), label: `${c.name} · ${kindLabel(c.kind)}` }))}
        />
        <p className={shown.channel ? 'text-callout text-danger' : 'text-callout text-fg-muted'}>
          {shown.channel ??
            tr('Signed webhooks, Slack and Teams. {link}', {
              link: (
                <Link
                  to="/settings/$pane"
                  params={{ pane: 'channels' }}
                  className="text-fg underline"
                >
                  {t('Manage channels')}
                </Link>
              ),
            })}
        </p>
      </div>
      <fieldset
        className="flex min-w-0 flex-col"
        aria-describedby={shown.events ? `${id}-ev-error` : undefined}
        aria-invalid={shown.events ? true : undefined}
      >
        <legend className="mb-1 text-headline text-fg">{t('Posts on')}</legend>
        <CheckRow
          id={`${id}-goal`}
          label={t('Goal reached')}
          description={t('Once per visit and goal, with the page and the visit’s source.')}
          checked={form.goal}
          onChange={(goal) => set({ goal })}
        />
        {form.goal && goals.length > 0 && (
          <div className="ml-7 flex flex-col">
            <CheckRow
              id={`${id}-all`}
              label={t('All goals')}
              checked={form.allGoals}
              onChange={(allGoals) => set({ allGoals })}
            />
            {!form.allGoals &&
              goals.map((g) => (
                <CheckRow
                  key={g.id}
                  id={`${id}-g${g.id}`}
                  label={g.name}
                  checked={form.goalIds.includes(g.id)}
                  onChange={(on) =>
                    set({
                      goalIds: on
                        ? [...form.goalIds, g.id]
                        : form.goalIds.filter((x) => x !== g.id),
                    })
                  }
                />
              ))}
          </div>
        )}
        <CheckRow
          id={`${id}-order`}
          label={t('Order')}
          description={t('Once per order id, with revenue and items.')}
          checked={form.order}
          onChange={(order) => set({ order })}
        />
        <CheckRow
          id={`${id}-refund`}
          label={t('Refund')}
          description={t('Once per refund booked against an order, with the refunded amount.')}
          checked={form.refund}
          onChange={(refund) => set({ refund })}
        />
        <CheckRow
          id={`${id}-error`}
          label={t('Error groups')}
          description={t(
            'A new error group, or one back after being resolved; never ignored groups.',
          )}
          checked={form.errorGroup}
          onChange={(errorGroup) => set({ errorGroup })}
        />
        {shown.events && (
          <p id={`${id}-ev-error`} role="alert" className="text-callout text-danger">
            {shown.events}
          </p>
        )}
      </fieldset>
      <div className="rounded-md border">
        <SwitchRow
          id={`${id}-enabled`}
          label={t('Active')}
          description={t('Paused webhooks keep their settings and log.')}
          checked={form.enabled}
          onChange={(enabled) => set({ enabled })}
        />
      </div>
      {webhook && <DeliveryLog orgId={site.org_id} webhookId={webhook.id} />}
      {testResult && (
        <p role="status" className="text-callout text-fg">
          {testResult}
        </p>
      )}
      {webhook && (
        <div className="flex flex-wrap items-center justify-between gap-3 border-t pt-4">
          {deleting ? (
            <>
              <p role="status" className="text-callout text-fg">
                {t('Delete this webhook? Its delivery log goes too.')}
              </p>
              <span className="flex gap-3">
                <Button autoFocus onClick={() => setDeleting(false)}>
                  {t('Cancel')}
                </Button>
                <Button
                  variant="danger"
                  loading={del.isPending}
                  onClick={() =>
                    del.mutate(webhook.id, { onSuccess: () => onDone(t('Webhook deleted')) })
                  }
                >
                  {t('Delete webhook')}
                </Button>
              </span>
            </>
          ) : (
            <>
              <p className="text-callout text-fg-muted">
                {t('Send test posts a sample event now.')}
              </p>
              <span className="flex gap-3">
                <Button
                  loading={test.isPending}
                  aria-disabled={dirty || undefined}
                  onClick={() => {
                    if (dirty) {
                      setTestResult(t('Save your changes first; the test uses the saved webhook.'))
                      return
                    }
                    test.mutate(webhook.id, {
                      onSuccess: (d) =>
                        setTestResult(
                          d.status === 'sent'
                            ? t('Test sent to {target}.', { target: d.target })
                            : t('The test failed: {error}', { error: d.error }),
                        ),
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
                  {t('Delete webhook…')}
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
                disabled={Boolean(webhook) && !dirty}
                loading={save.isPending}
                aria-keyshortcuts="Control+S Meta+S"
                onClick={submit}
              >
                {webhook ? t('Save changes') : t('Create webhook')}
              </Button>
            </span>
          </>
        )}
      </DialogFooter>
    </div>
  )
}
