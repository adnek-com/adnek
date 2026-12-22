import { Plus } from 'lucide-react'
import { useId, useRef, useState } from 'react'
import { CollectionPage, NoAccess } from '@/components/settings/page'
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
import { RelTime } from '@/components/ui/rel-time'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { toast } from '@/components/ui/toast'
import { holds, useCurrentOrg } from '@/features/iam/api'
import { ApiError } from '@/lib/api/client'
import { formatDate } from '@/lib/format'
import { t, uiLanguage } from '@/lib/i18n'
import { ownLanguageName, UI_LANGUAGES, type UiLanguage } from '@/lib/locale'
import {
  type Channel,
  type ChannelKind,
  KINDS,
  kindLabel,
  useChannels,
  useCreateChannel,
  useDeleteChannel,
  useTestChannel,
  useUpdateChannel,
} from './notify-api'

const HELP: Record<ChannelKind, string> = {
  slack: t('In Slack: Apps › Incoming Webhooks › Add to a channel, then copy the webhook URL.'),
  teams: t(
    'In Teams: the channel’s Workflows › “Post to a channel when a webhook request is received”, then copy the URL.',
  ),
  webhook: t(
    'adnek POSTs JSON signed with HMAC-SHA256 (adnek-Signature header). See the integration docs for the payload.',
  ),
}

/** Organization › Notification channels (notifications.md §5, T3). */
export function ChannelsPane() {
  const org = useCurrentOrg()
  if (!org) return <NoAccess pane={t('Notification channels')} reason={t('an organization')} />
  return <Channels key={org.id} orgId={org.id} canEdit={holds(org.permissions, 'alerts:write')} />
}

function Channels({ orgId, canEdit }: { orgId: number; canEdit: boolean }) {
  const channels = useChannels(orgId)
  const test = useTestChannel(orgId)
  const del = useDeleteChannel(orgId)
  const rotate = useUpdateChannel(orgId)
  const [sort, setSort] = useState<SortState>({ id: 'name', desc: false })
  const [adding, setAdding] = useState(false)
  const [deleting, setDeleting] = useState<Channel>()
  const [secret, setSecret] = useState<{ name: string; secret: string }>()
  const [message, setMessage] = useState('')
  const addButton = useRef<HTMLButtonElement>(null)
  const rows = channels.data?.channels ?? []
  const available = channels.data?.available ?? true

  function announce(title: string, tone: 'success' | 'error' = 'success') {
    setMessage(title)
    toast({ title, tone })
  }
  const columns: DataTableColumn<Channel>[] = [
    {
      id: 'name',
      header: t('Channel'),
      kind: 'dimension',
      value: (c) => c.name,
      render: (c) => (
        <span className="flex min-w-0 flex-col">
          <span className="font-medium">{c.name}</span>
          <span className="truncate font-mono text-callout text-fg-muted">{c.host}</span>
        </span>
      ),
    },
    { id: 'kind', header: t('Kind'), kind: 'dimension', value: (c) => kindLabel(c.kind) },
    {
      id: 'language',
      header: t('Language'),
      kind: 'dimension',
      className: 'w-28',
      value: (c) => ownLanguageName(c.language),
    },
    {
      id: 'used',
      header: t('Used by'),
      kind: 'metric',
      className: 'w-28',
      value: (c) => c.used_by,
      render: (c) => t('{count} alerts', { count: c.used_by }),
    },
    {
      id: 'verified',
      header: t('Verification'),
      kind: 'metric',
      className: 'w-44 text-left font-normal',
      value: (c) => (c.verified_at ? Date.parse(c.verified_at) : 0),
      render: (c) => <VerifiedAt iso={c.verified_at} />,
    },
    {
      id: 'created',
      header: t('Created'),
      kind: 'metric',
      className: 'w-32',
      value: (c) => Date.parse(c.created_at),
      render: (c) => <RelTime iso={c.created_at} />,
    },
  ]
  return (
    <CollectionPage
      title={t('Notification channels')}
      empty={
        channels.isSuccess &&
        rows.length === 0 && (
          <EmptyState size="page" title={t('No channels yet')}>
            {t('Post alerts to Slack, Microsoft Teams or your own endpoint.')}
          </EmptyState>
        )
      }
      lede={t(
        'Slack, Microsoft Teams and webhooks that alerts can post to. URLs and secrets are stored encrypted and never shown again.',
      )}
      readOnly={!canEdit}
      action={
        canEdit &&
        available && (
          <Button
            ref={addButton}
            variant="primary"
            aria-haspopup="dialog"
            onClick={() => setAdding(true)}
          >
            <Plus aria-hidden="true" />
            {t('Add channel')}
          </Button>
        )
      }
      footnote={
        <>
          {t(
            'A successful “Send test” from here verifies a channel; AI clients (MCP) can only post to verified channels.',
          )}{' '}
          {t('adnek posts only to public internet hosts over https and never follows redirects.')}
        </>
      }
    >
      <p aria-live="polite" className="sr-only">
        {message}
      </p>
      {!available && (
        <Banner tone="warning">
          {t(
            'Channels need a secret key on the server (ADNEK_SECRET_KEY). Email alerts work without it.',
          )}
        </Banner>
      )}
      <DataTable
        caption={t('Notification channels')}
        columns={columns}
        rows={rows}
        rowId={(c) => String(c.id)}
        rowHeight="double"
        sort={sort}
        onSortChange={setSort}
        loading={channels.isPending}
        loadingRows={2}
        error={channels.isError ? channels.error.message : undefined}
        onRetry={() => void channels.refetch()}
        listRow={{
          secondary: (c) => `${kindLabel(c.kind)} · ${ownLanguageName(c.language)}`,
          trailing: (c) => <VerifiedAt iso={c.verified_at} />,
        }}
        rowActions={
          canEdit
            ? (c) => [
                {
                  label: t('Send test'),
                  onSelect: () =>
                    test.mutate(c.id, {
                      onSuccess: (d) =>
                        d.status === 'sent'
                          ? announce(t('Test sent to {name}', { name: c.name }))
                          : announce(
                              t('Test to {name} failed: {error}', { name: c.name, error: d.error }),
                              'error',
                            ),
                      onError: (e) =>
                        announce(
                          t('Test to {name} failed: {message}', {
                            name: c.name,
                            message: e.message,
                          }),
                          'error',
                        ),
                    }),
                },
                {
                  // The language of the channel's messages (members get emails in their own).
                  label: t('Post in {language}', {
                    language: ownLanguageName(c.language === 'de' ? 'en' : 'de'),
                  }),
                  onSelect: () => {
                    const language = c.language === 'de' ? 'en' : 'de'
                    rotate.mutate(
                      { id: c.id, language },
                      {
                        onSuccess: () =>
                          announce(
                            t('{name} posts in {language}', {
                              name: c.name,
                              language: ownLanguageName(language),
                            }),
                          ),
                        onError: (e) => announce(e.message, 'error'),
                      },
                    )
                  },
                },
                {
                  label: t('Rotate secret…'),
                  hidden: () => c.kind !== 'webhook',
                  onSelect: () =>
                    rotate.mutate(
                      { id: c.id, rotate_secret: true },
                      {
                        onSuccess: (r) => r.secret && setSecret({ name: c.name, secret: r.secret }),
                        onError: (e) => announce(e.message, 'error'),
                      },
                    ),
                },
                {
                  label: t('Delete…'),
                  destructive: true,
                  separatorBefore: true,
                  onSelect: () => setDeleting(c),
                },
              ]
            : undefined
        }
        empty={
          <EmptyState title={t('No channels yet')}>
            {t('Post alerts to Slack, Microsoft Teams or your own endpoint.')}
          </EmptyState>
        }
      />
      {adding && (
        <AddChannelDialog
          orgId={orgId}
          onClose={(created) => {
            setAdding(false)
            if (created) announce(t('{name} added', { name: created }))
          }}
        />
      )}
      {secret && (
        <Dialog open onOpenChange={() => undefined}>
          <DialogContent size="md" hideClose>
            <ShowOnce
              secret={secret.secret}
              title={t('New signing secret')}
              what={t('signing secret')}
              description={t('Webhooks to “{name}” are signed with this secret from now on.', {
                name: secret.name,
              })}
              usage={t('Verify the adnek-Signature header with it (docs/api-and-mcp.md).')}
              onDone={() => setSecret(undefined)}
            />
          </DialogContent>
        </Dialog>
      )}
      {deleting && (
        <Dialog open onOpenChange={(o) => !o && setDeleting(undefined)}>
          <DialogContent role="alertdialog">
            <DialogHeader>
              <DialogTitle>{t('Delete {name}?', { name: deleting.name })}</DialogTitle>
              <DialogDescription>
                {deleting.used_by
                  ? deleting.used_by === 1
                    ? t('{used_by} alert stops posting to it.', { used_by: deleting.used_by })
                    : t('{used_by} alerts stop posting to it.', { used_by: deleting.used_by })
                  : t('No alert uses it.')}
              </DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button autoFocus onClick={() => setDeleting(undefined)}>
                {t('Cancel')}
              </Button>
              <Button
                variant="danger"
                loading={del.isPending}
                onClick={() =>
                  del.mutate(deleting.id, {
                    onSuccess: () => {
                      announce(t('{name} deleted', { name: deleting.name }))
                      setDeleting(undefined)
                    },
                    onError: (e) => announce(e.message, 'error'),
                  })
                }
              >
                {t('Delete channel')}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </CollectionPage>
  )
}

/** "Verified 14 Dec 2026", or "Not verified" (never tested from here, or its URL changed since). */
function VerifiedAt({ iso }: { iso: string | null }) {
  return iso ? (
    <time dateTime={iso}>{t('Verified {date}', { date: formatDate(iso) })}</time>
  ) : (
    <span className="text-fg-muted">{t('Not verified')}</span>
  )
}

/** Add channel: kind, name, URL → (webhooks) the signing secret once (settings.md §5.5). */
function AddChannelDialog({
  orgId,
  onClose,
}: {
  orgId: number
  onClose: (created?: string) => void
}) {
  const id = useId()
  const create = useCreateChannel(orgId)
  const [kind, setKind] = useState<ChannelKind>('slack')
  const [language, setLanguage] = useState<UiLanguage>(uiLanguage())
  const [name, setName] = useState('')
  const [url, setUrl] = useState('')
  const [submitted, setSubmitted] = useState(false)
  const [secret, setSecret] = useState<string>()
  const errName = !name.trim() ? t('Enter a name, e.g. #ops.') : undefined
  const errUrl = !/^https:\/\/[^\s/]+/.test(url.trim()) ? t('Use an https:// URL.') : undefined
  const server = create.error instanceof ApiError ? create.error : undefined
  function submit() {
    setSubmitted(true)
    if (errName || errUrl || create.isPending) return
    create.mutate(
      { kind, name: name.trim(), url: url.trim(), language },
      {
        onSuccess: (r) => {
          if (r.secret) setSecret(r.secret)
          else onClose(r.channel.name)
        },
      },
    )
  }
  return (
    <Dialog open onOpenChange={(o) => !o && !secret && onClose()}>
      <DialogContent size="md" fullScreen hideClose={!!secret}>
        {secret ? (
          <ShowOnce
            secret={secret}
            step={2}
            stepCount={2}
            title={t('Channel added')}
            what={t('signing secret')}
            description={t('Webhooks to “{name}” are signed with this secret.', {
              name: name.trim(),
            })}
            usage={t(
              'Verify the adnek-Signature header: HMAC-SHA256 of “timestamp.body” (docs/api-and-mcp.md).',
            )}
            onDone={() => onClose(name.trim())}
          />
        ) : (
          <form
            className="contents"
            onSubmit={(e) => {
              e.preventDefault()
              submit()
            }}
          >
            <DialogHeader
              step={kind === 'webhook' ? 1 : undefined}
              stepCount={kind === 'webhook' ? 2 : undefined}
            >
              <DialogTitle>{t('Add a notification channel')}</DialogTitle>
              <DialogDescription>
                {t('Alerts of any website or app in this organization can post to it.')}
              </DialogDescription>
            </DialogHeader>
            {server && (
              <Banner tone="danger">
                {server.status === 409
                  ? t('A channel with this name already exists.')
                  : server.message}
              </Banner>
            )}
            <div className="flex flex-col gap-1.5">
              <span id={`${id}-kind`} className="text-headline text-fg">
                {t('Kind')}
              </span>
              <SegmentedControl
                label={t('Kind')}
                value={kind}
                onValueChange={setKind}
                options={KINDS}
              />
            </div>
            <div className="flex flex-col gap-1.5">
              <span className="text-headline text-fg">{t('Message language')}</span>
              <SegmentedControl
                label={t('Message language')}
                value={language}
                onValueChange={setLanguage}
                options={UI_LANGUAGES.map((l) => ({ value: l, label: ownLanguageName(l) }))}
              />
            </div>
            <Field label={t('Name')} error={submitted ? errName : undefined}>
              <Input
                value={name}
                maxLength={100}
                autoComplete="off"
                placeholder={t('e.g. #ops')}
                onChange={(e) => setName(e.target.value)}
              />
            </Field>
            <Field
              label={t('Webhook URL')}
              helper={HELP[kind]}
              error={submitted ? errUrl : undefined}
            >
              <Input
                type="url"
                inputMode="url"
                value={url}
                autoComplete="off"
                spellCheck={false}
                className="font-mono"
                placeholder={t('e.g. https://hooks.example.com/…')}
                onChange={(e) => setUrl(e.target.value)}
              />
            </Field>
            <DialogFooter>
              <Button type="button" onClick={() => onClose()}>
                {t('Cancel')}
              </Button>
              <Button type="submit" variant="primary" loading={create.isPending}>
                {t('Add channel')}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
