import { Link, useNavigate } from '@tanstack/react-router'
import { AlertCircle, Check, Copy, Plus } from 'lucide-react'
import { cloneElement, type ReactElement, useEffect, useId, useState } from 'react'
import {
  Aside,
  DangerButton,
  DangerZone,
  Fact,
  FactList,
  FormPage,
  Group,
  Row,
  Value,
} from '@/components/settings/page'
import { GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Banner } from '@/components/ui/banner'
import { Button, IconButton } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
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
import { Tooltip } from '@/components/ui/tooltip'
import { holds } from '@/features/iam/api'
import { SwitchRow } from '@/features/iam/common'
import { ReauthGate } from '@/features/iam/reauth-dialog'
import { trackingFact } from '@/features/settings/overview'
import { useCurrentSite, usePaneAccess } from '@/features/settings/panes'
import { GroupGeneralPane } from '@/features/sites/group'
import { ApiError, type Site, useSiteDetail, useSites, useStats } from '@/lib/api/client'
import { periods, ymd } from '@/lib/dates'
import { isAppSite, siteKind } from '@/lib/features'
import { formatCount, formatDayRange, formatRelativeTime, MISSING } from '@/lib/format'
import { t } from '@/lib/i18n'
import { currentLocale } from '@/lib/locale'
import { useNow } from '@/lib/realtime'
import { cn } from '@/lib/utils'
import {
  normalizeDomain,
  type SiteForm,
  siteErrors,
  timeZoneOptions,
  useDeleteSite,
  useUpdateSite,
} from './sites-api'

/** UI hint only (the API decides); optimistic while /me loads, so editors don't flash read-only. */
export function useMayManage(perm: string): boolean {
  const access = usePaneAccess()
  return !access || holds(access.perms, perm)
}

/**
 * Site › General (settings.md §7, T2): 'Details' is an edit-in-place form group (SaveBar,
 * Ctrl/⌘ S, leave guard), "Data collection", the danger zone, and the aside 'About this website'.
 */
export function GeneralPane() {
  const current = useCurrentSite()
  const sites = useSites()
  const detail = useSiteDetail(current?.id)
  const navigate = useNavigate()
  const [deleted, setDeleted] = useState(false)
  useEffect(() => {
    if (!deleted) return
    // A tick later: the editor's form group has unregistered, so the leave guard doesn't ask.
    const item = setTimeout(() => navigate({ to: '/' }))
    return () => clearTimeout(item)
  }, [deleted, navigate])
  const site = detail.data ?? current
  if (!site || deleted) {
    return <FormPage title={t('General')}>{!sites.isPending && !deleted && <NoSites />}</FormPage>
  }
  if (site.kind === 'group') {
    return <GroupEditor key={site.id} site={site} onDeleted={() => setDeleted(true)} />
  }
  return <GeneralEditor key={site.id} site={site} onDeleted={() => setDeleted(true)} />
}

/** A group's General pane: name, time zone, members; no domain. All websites and apps is read-only. */
function GroupEditor({ site, onDeleted }: { site: Site; onDeleted: () => void }) {
  // All websites and apps follows the organization: nothing to change or delete.
  const canManage = useMayManage('sites:manage') && !site.all
  const canDelete = useMayManage('sites:delete')
  return (
    <GroupGeneralPane
      site={site}
      canManage={canManage}
      danger={canManage && canDelete && <Danger site={site} onDeleted={onDeleted} />}
    />
  )
}

function NoSites() {
  const navigate = useNavigate()
  return (
    <EmptyState
      size="page"
      title={t('No websites or apps yet')}
      action={
        <Button onClick={() => navigate({ to: '/sites/new' })}>
          <Plus aria-hidden="true" />
          {t('Add website')}
        </Button>
      }
    >
      {t('Add a website or app to set its name and time zone.')}
    </EmptyState>
  )
}

const formOf = (s: Site): SiteForm => ({
  name: s.name,
  domain: s.domain,
  timezone: s.timezone || 'UTC',
  currency: s.currency,
})

function GeneralEditor({ site, onDeleted }: { site: Site; onDeleted: () => void }) {
  const canManage = useMayManage('sites:manage')
  const canDelete = useMayManage('sites:delete')
  const save = useUpdateSite(site.id)
  const stored = formOf(site)
  const [form, setForm] = useState(stored)
  const edited = {
    name: form.name !== stored.name,
    domain: form.domain !== stored.domain,
    timezone: form.timezone !== stored.timezone,
  }
  const dirty = canManage && (edited.name || edited.domain || edited.timezone)
  const errors = siteErrors(form)
  const conflict = save.error instanceof ApiError && save.error.status === 409
  const server = save.error instanceof ApiError && !conflict ? save.error.message : undefined
  const host = normalizeDomain(form.domain)
  const domainError = conflict
    ? t('{host} is already in this organization.', { host: host ?? t('This domain') })
    : errors.domain
  const invalid = Boolean(errors.name || domainError || errors.timezone)
  const set = (patch: Partial<SiteForm>) => {
    save.reset()
    setForm((f) => ({ ...f, ...patch }))
  }

  function submit() {
    save.mutate(
      {
        ...(edited.name && { name: form.name.trim() }),
        ...(edited.domain && { domain: form.domain.trim() }),
        ...(edited.timezone && { timezone: form.timezone }),
      },
      {
        // The stored (normalised) values: the group is clean again, the SaveBar goes.
        onSuccess: (s) => {
          setForm(formOf(s))
          toast({ title: t('Changes saved'), tone: 'success' })
        },
        onError: () =>
          setTimeout(() =>
            document.querySelector<HTMLElement>('#site-details [aria-invalid="true"]')?.focus(),
          ),
      },
    )
  }
  const group = useDirtyGroup(t('Details'), {
    dirty,
    onSave: submit,
    onDiscard: () => {
      save.reset()
      setForm(stored)
    },
    saving: save.isPending,
    invalid,
  })

  return (
    <FormPage
      title={t('General')}
      readOnly={!canManage}
      banner={server && <Banner tone="danger">{server}</Banner>}
      aside={<AboutSite site={site} />}
    >
      <Group id="site-details" title={t('Details')}>
        {canManage ? (
          <>
            <EditRow label={t('Name')} error={errors.name} edited={edited.name}>
              <Input
                value={form.name}
                onChange={(e) => set({ name: e.target.value })}
                maxLength={100}
                autoComplete="off"
              />
            </EditRow>
            <EditRow
              label={t('Domain')}
              helper={
                host && host !== form.domain.trim() ? t('Saved as {host}', { host }) : undefined
              }
              error={domainError}
              edited={edited.domain}
            >
              <Input
                value={form.domain}
                onChange={(e) => set({ domain: e.target.value })}
                inputMode="url"
                autoComplete="off"
                autoCapitalize="off"
                spellCheck={false}
              />
            </EditRow>
            <EditRow
              label={t('Time zone')}
              helper={t('Applies to all reports, including past days.')}
              edited={edited.timezone}
            >
              <Combobox
                label={t('Time zone')}
                value={form.timezone}
                onValueChange={(timezone) => set({ timezone })}
                options={timeZoneOptions(stored.timezone)}
                searchPlaceholder={t('Find a time zone…')}
                emptyText={t('No time zone matches')}
              />
            </EditRow>
            <GroupSaveActions group={group} />
          </>
        ) : (
          <>
            <Row label={t('Name')}>
              <Value>{site.name}</Value>
            </Row>
            <Row label={t('Domain')}>
              <Value>{site.domain}</Value>
            </Row>
            <Row
              label={t('Time zone')}
              description={t('Applies to all reports, including past days.')}
            >
              <Value>{stored.timezone.replaceAll('_', ' ')}</Value>
            </Row>
          </>
        )}
      </Group>

      <DataCollection site={site} canManage={canManage} />

      {canManage && canDelete && <Danger site={site} onDeleted={onDeleted} />}
    </FormPage>
  )
}

const VISITOR_LOG_HELP = t(
  'Records individual visits for the Visits log. Off: only aggregated reports.',
)

/** The switches of "Data collection": field, row texts, and what the toasts say. */
const SWITCHES = [
  {
    key: 'visitor_log_enabled',
    id: 'site-visitor-log',
    label: t('Visitor log'),
    help: VISITOR_LOG_HELP,
    on: t('Visitor log on'),
    off: t('Visitor log off'),
    offNote: t('Visits log and visitor profiles are hidden.'),
    error: t('Couldn’t change the visitor log'),
  },
  // Ecommerce moved to Site › Features.
] as const

/** "Data collection" (commit-per-control): each switch applies at once, Undo in the toast. */
function DataCollection({ site, canManage }: { site: Site; canManage: boolean }) {
  const save = useUpdateSite(site.id)
  const [message, setMessage] = useState('')

  function commit(sw: (typeof SWITCHES)[number], v: boolean, undo = false) {
    save.mutate(
      { [sw.key]: v },
      {
        onSuccess: () => {
          const done = undo ? t('Change undone') : v ? sw.on : sw.off
          setMessage(done)
          toast({
            title: done,
            description: v || undo ? undefined : sw.offNote,
            tone: 'success',
            action: undo ? undefined : { label: t('Undo'), onClick: () => commit(sw, !v, true) },
          })
        },
        onError: (e) => {
          setMessage(t('Couldn’t save: {message}', { message: e.message }))
          toast({ title: sw.error, description: e.message, tone: 'error' })
        },
      },
    )
  }

  return (
    <Group title={t('Data collection')}>
      <p aria-live="polite" className="sr-only">
        {message}
      </p>
      {SWITCHES.map((sw) => {
        const on =
          save.isPending && save.variables?.[sw.key] !== undefined
            ? Boolean(save.variables[sw.key])
            : site[sw.key]
        return canManage ? (
          <SwitchRow
            key={sw.key}
            id={sw.id}
            label={sw.label}
            description={sw.help}
            checked={on}
            onChange={(v) => commit(sw, v)}
          />
        ) : (
          <Row key={sw.key} label={sw.label} description={sw.help}>
            <Value>{site[sw.key] ? t('On') : t('Off')}</Value>
          </Row>
        )
      })}
    </Group>
  )
}

/**
 * A 44 px form row: label (+ description) left, control right; the inline error under the control.
 * Dirty fields get a `--fg` border and "Edited" in their description (settings.md §6).
 */
export function EditRow({
  label,
  helper,
  error,
  edited,
  children,
}: {
  label: string
  helper?: string
  error?: string
  edited: boolean
  children: ReactElement<{ className?: string }>
}) {
  const id = useId()
  const describedBy = [helper && `${id}-help`, error && `${id}-error`, edited && `${id}-edited`]
    .filter(Boolean)
    .join(' ')
  return (
    <div className="grid grid-cols-[minmax(0,1fr)_min(var(--set-control),50%)] items-center gap-x-6 gap-y-1 border-t px-(--card-p) py-2 first:border-t-0 max-sm:grid-cols-1">
      <div className="flex min-w-0 flex-col">
        <label htmlFor={id} className={cn('text-body text-fg', helper && 'font-medium')}>
          {label}
        </label>
        {helper && (
          <span id={`${id}-help`} className="text-callout text-fg-muted">
            {helper}
          </span>
        )}
      </div>
      {cloneElement(children as ReactElement<Record<string, unknown>>, {
        id,
        'aria-invalid': error ? true : undefined,
        'aria-describedby': describedBy || undefined,
        className: cn(children.props.className, edited && !error && 'border-fg'),
      })}
      {edited && (
        <span id={`${id}-edited`} className="sr-only">
          {t('Edited')}
        </span>
      )}
      {error && (
        <p
          id={`${id}-error`}
          role="alert"
          className="col-start-2 flex items-start gap-1.5 text-callout text-danger max-sm:col-start-1"
        >
          <AlertCircle aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
          {error}
        </p>
      )}
    </div>
  )
}

/** Aside 'About this website': facts, one paragraph, the tracking status line. */
function AboutSite({ site }: { site: Site }) {
  const tz = site.timezone || 'UTC'
  const now = useNow(30_000)
  const last30 = periods(30, ymd(new Date(), tz)).current
  const visits = useStats(
    site.first_event_at
      ? {
          site_ids: [site.id],
          timezone: tz,
          ...last30,
          metrics: ['visits'],
        }
      : undefined,
  )
  const v = visits.data?.rows?.[0]?.[0]
  const first = site.first_event_at
    ? new Intl.DateTimeFormat(currentLocale().locale, { dateStyle: 'medium', timeZone: tz }).format(
        new Date(site.first_event_at),
      )
    : MISSING
  const last = site.last_event_at
    ? formatRelativeTime(Math.max(0, (now - Date.parse(site.last_event_at)) / 1000))
    : MISSING
  return (
    <Aside
      title={isAppSite(site) ? t('About this app') : t('About this website')}
      status={
        <p className="flex flex-col gap-0.5">
          <span className="text-fg-muted">
            <Fact parts={trackingFact(site.last_event_at, now)} />
          </span>
          <Link
            to="/settings/$pane"
            params={{ pane: 'tracking' }}
            className="w-fit text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
          >
            {t('Tracking & snippets')}
          </Link>
        </p>
      }
    >
      <FactList
        facts={[
          {
            label: t('ID'),
            value: (
              // The copy button leads, so every value ends at the same right edge (B30).
              <span className="-my-1.5 inline-flex items-center gap-1 font-mono">
                <CopyButton value={String(site.id)} label={t('Copy ID')} />
                {site.id}
              </span>
            ),
          },
          { label: t('Currency'), value: site.currency },
          { label: t('First event'), value: first },
          {
            label: t('Last event'),
            value: site.last_event_at ? (
              <time dateTime={site.last_event_at} title={site.last_event_at}>
                {last}
              </time>
            ) : (
              last
            ),
          },
          {
            // B17: name the window. 30 complete days ending yesterday, not the report range.
            label: t('Visits, 30 days'),
            value: (
              <Tooltip
                content={t('{from}, 30 complete days ending yesterday', {
                  from: formatDayRange(last30.from, last30.to),
                })}
              >
                {/* biome-ignore lint/a11y/noNoninteractiveTabindex: the tooltip trigger needs focus. */}
                <span tabIndex={0} className="rounded-sm">
                  {site.first_event_at ? (v === undefined ? MISSING : formatCount(Number(v))) : 0}
                </span>
              </Tooltip>
            ),
          },
        ]}
      />
      <p className="text-callout text-fg-muted">
        {t(
          'The currency is fixed once added. Comparisons never reach back before the first event.',
        )}
      </p>
    </Aside>
  )
}

function CopyButton({ value, label }: { value: string; label: string }) {
  const [copied, setCopied] = useState(false)
  useEffect(() => {
    if (!copied) return
    const item = setTimeout(() => setCopied(false), 2000)
    return () => clearTimeout(item)
  }, [copied])
  return (
    <>
      <IconButton
        label={copied ? t('Copied') : label}
        size="icon-sm"
        onClick={async () => {
          try {
            await navigator.clipboard.writeText(value)
            setCopied(true)
          } catch {
            setCopied(false)
          }
        }}
      >
        {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
      </IconButton>
      <span aria-live="polite" className="sr-only">
        {copied ? t('Copied to clipboard') : ''}
      </span>
    </>
  )
}

/** "Delete website" / "Delete app" / "Delete group": the kind names what goes; `more` adds the dialog ellipsis. */
const deleteLabel = (site: Site, more = false) =>
  (more
    ? { website: t('Delete website…'), app: t('Delete app…'), group: t('Delete group…') }
    : { website: t('Delete website'), app: t('Delete app'), group: t('Delete group') })[
    siteKind(site)
  ]

function Danger({ site, onDeleted }: { site: Site; onDeleted: () => void }) {
  const [open, setOpen] = useState(false)
  return (
    <DangerZone>
      <Row
        label={deleteLabel(site)}
        description={
          site.kind === 'group'
            ? t('Deletes the group {name}. Its websites, apps and their data stay.', {
                name: site.name,
              })
            : t('Deletes {name} with its goals, settings and all collected data.', {
                name: site.name,
              })
        }
      >
        <DangerButton onClick={() => setOpen(true)}>{deleteLabel(site, true)}</DangerButton>
      </Row>
      {open && <DeleteDialog site={site} onClose={() => setOpen(false)} onDeleted={onDeleted} />}
    </DangerZone>
  )
}

function DeleteDialog({
  site,
  onClose,
  onDeleted,
}: {
  site: Site
  onClose: () => void
  onDeleted: () => void
}) {
  const remove = useDeleteSite(site.id)
  const [typed, setTyped] = useState('')
  const hint = useId()
  const matches = typed.trim() === site.name
  const failed =
    remove.error instanceof Error && (remove.error as ApiError).type !== 'reauth_cancelled'
      ? remove.error.message
      : undefined

  function confirm(e: React.FormEvent) {
    e.preventDefault()
    if (!matches || remove.isPending) return
    remove.mutate(typed.trim(), {
      onSuccess: () => {
        toast({
          title: `${site.name} deleted`,
          description: t('Its data is being removed; reports no longer include it.'),
          tone: 'success',
        })
        onDeleted()
      },
    })
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !remove.isPending && onClose()}>
      <DialogContent role="alertdialog" aria-describedby={hint}>
        <ReauthGate>
          <form onSubmit={confirm} className="flex flex-col gap-4">
            <DialogHeader>
              <DialogTitle>{t('Delete {name}?', { name: site.name })}</DialogTitle>
              <DialogDescription id={hint}>
                {t(
                  'All data of {name} ({domain}) is deleted: every pageview and event, its goals and its privacy settings. This can’t be undone. Export anything you need first.',
                  { name: site.name, domain: site.domain },
                )}
              </DialogDescription>
            </DialogHeader>
            {failed && (
              <p role="alert" className="flex items-start gap-1.5 text-callout text-danger">
                <AlertCircle aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
                {failed}
              </p>
            )}
            <Field label={t('Type “{name}” to confirm', { name: site.name })}>
              <Input
                value={typed}
                onChange={(e) => setTyped(e.target.value)}
                autoComplete="off"
                autoCapitalize="off"
                spellCheck={false}
                autoFocus
              />
            </Field>
            <DialogFooter>
              <Button onClick={onClose} disabled={remove.isPending}>
                {t('Cancel')}
              </Button>
              <Button
                type="submit"
                variant="danger"
                disabled={!matches}
                loading={remove.isPending}
                className={cn(!matches && 'cursor-not-allowed')}
              >
                {deleteLabel(site)}
              </Button>
            </DialogFooter>
          </form>
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}
