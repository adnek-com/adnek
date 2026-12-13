import { useQueries } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useId, useState } from 'react'
import { CollectionPage, NoAccess } from '@/components/settings/page'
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
import { holds, useCurrentOrg } from '@/features/iam/api'
import { RelTime } from '@/features/iam/common'
import { ApiError, api, type Site, unwrap, useSites } from '@/lib/api/client'
import { t } from '@/lib/i18n'
import {
  CONFLICT_PRESETS,
  type GroupSharing,
  type SiteGroup,
  sharingText,
  useDeleteSiteGroup,
  useSaveSiteGroup,
  useSiteGroups,
} from './groups-api'

/** Organization › Site groups. */
export function SiteGroupsPane() {
  const org = useCurrentOrg()
  if (!org) return <NoAccess pane={t('Site groups')} reason={t('an organization')} />
  return <Groups key={org.id} orgId={org.id} canEdit={holds(org.permissions, 'org:manage')} />
}

function Groups({ orgId, canEdit }: { orgId: number; canEdit: boolean }) {
  const groups = useSiteGroups(orgId)
  const sites = (useSites().data ?? []).filter((s) => s.org_id === orgId && s.kind !== 'group')
  const del = useDeleteSiteGroup(orgId)
  const [sort, setSort] = useState<SortState>({ id: 'name', desc: false })
  const [editing, setEditing] = useState<SiteGroup | 'new'>()
  const [deleting, setDeleting] = useState<SiteGroup>()
  const [message, setMessage] = useState('')
  const rows = groups.data ?? []
  const nameOf = (id: number) => sites.find((s) => s.id === id)?.name ?? `Site ${id}`
  function announce(title: string, tone: 'success' | 'error' = 'success') {
    setMessage(title)
    toast({ title, tone })
  }
  const status = (g: SiteGroup) =>
    g.conflicts.length === 0
      ? t('Active')
      : t('Paused for {map}', {
          map: g.conflicts
            .map((c) => `${nameOf(c.site_id)} (${CONFLICT_PRESETS[c.preset] ?? c.preset})`)
            .join(', '),
        })
  const columns: DataTableColumn<SiteGroup>[] = [
    {
      id: 'name',
      header: t('Group'),
      kind: 'dimension',
      value: (g) => g.name,
      render: (g) => (
        <span className="flex min-w-0 flex-col *:truncate">
          <span className="font-medium">{g.name}</span>
          <span className="text-callout text-fg-muted">{g.site_ids.map(nameOf).join(', ')}</span>
        </span>
      ),
    },
    {
      id: 'sharing',
      header: t('Sharing'),
      kind: 'dimension',
      value: (g) => sharingText(g.sharing),
    },
    {
      id: 'status',
      header: t('Status'),
      kind: 'dimension',
      className: 'max-md:hidden',
      value: status,
    },
    {
      id: 'created',
      header: t('Created'),
      kind: 'metric',
      className: 'w-32',
      value: (g) => Date.parse(g.created_at),
      render: (g) => <RelTime iso={g.created_at} />,
    },
  ]
  return (
    <CollectionPage
      title={t('Site groups')}
      empty={
        groups.isSuccess &&
        rows.length === 0 && (
          <EmptyState size="page" title={t('No site groups')}>
            {t(
              'Group sites of the same controller to see people move between them, e.g. from a blog to a shop.',
            )}
          </EmptyState>
        )
      }
      lede={t(
        'Sites of one controller that share visitor identity, so journeys across them become visible. Off unless you create a group.',
      )}
      readOnly={!canEdit}
      action={
        canEdit &&
        sites.length >= 2 && (
          <Button variant="primary" aria-haspopup="dialog" onClick={() => setEditing('new')}>
            <Plus aria-hidden="true" />
            {t('New group')}
          </Button>
        )
      }
      footnote={t(
        'Not available for sites with the CNIL exemption or Strict EU preset. Data stored before a site joined keeps its own visitor ids.',
      )}
    >
      <p aria-live="polite" className="sr-only">
        {message}
      </p>
      <DataTable
        caption={t('Site groups')}
        columns={columns}
        rows={rows}
        rowId={(g) => String(g.id)}
        rowHeight="double"
        sort={sort}
        onSortChange={setSort}
        loading={groups.isPending}
        loadingRows={2}
        error={groups.isError ? groups.error.message : undefined}
        onRetry={() => void groups.refetch()}
        listRow={{ secondary: (g) => `${sharingText(g.sharing)} · ${status(g)}` }}
        rowActions={
          canEdit
            ? (g) => [
                { label: t('Edit…'), onSelect: () => setEditing(g) },
                {
                  label: t('Delete…'),
                  destructive: true,
                  separatorBefore: true,
                  onSelect: () => setDeleting(g),
                },
              ]
            : undefined
        }
        empty={
          <EmptyState title={t('No site groups')}>
            {t(
              'Group sites of the same controller to see people move between them, e.g. from a blog to a shop.',
            )}
          </EmptyState>
        }
      />
      {editing && (
        <GroupDialog
          orgId={orgId}
          sites={sites}
          groups={rows}
          group={editing === 'new' ? undefined : editing}
          onClose={(saved) => {
            setEditing(undefined)
            if (saved) announce(`${saved} saved`)
          }}
        />
      )}
      {deleting && (
        <Dialog open onOpenChange={(o) => !o && setDeleting(undefined)}>
          <DialogContent role="alertdialog">
            <DialogHeader>
              <DialogTitle>{t('Delete {name}?', { name: deleting.name })}</DialogTitle>
              <DialogDescription>
                {t(
                  'Its sites stop sharing visitor identity within a minute. Data already stored keeps its ids.',
                )}{' '}
                {t('Its cross-site funnels are deleted too.')}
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
                      announce(`${deleting.name} deleted`)
                      setDeleting(undefined)
                    },
                    onError: (e) => announce(e.message, 'error'),
                  })
                }
              >
                {t('Delete group')}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </CollectionPage>
  )
}

const MECHANISMS: { key: keyof GroupSharing; label: string; help: string }[] = [
  {
    key: 'cookieless',
    label: t('Cookieless visitors (estimated)'),
    help: t('Same network and browser on the same day count as one person across the sites.'),
  },
  {
    key: 'consented',
    label: t('Consented visitors'),
    help: t(
      'Links between the sites carry the consented visitor id. Update the snippet on every site.',
    ),
  },
  {
    key: 'user_ids',
    label: t('User IDs'),
    help: t('The same user id is one person on every site. Only on sites that keep user IDs.'),
  },
]

/** New or edit: name, members, mechanisms, and the controller confirmation (required). */
function GroupDialog({
  orgId,
  sites,
  groups,
  group,
  onClose,
}: {
  orgId: number
  sites: Site[]
  groups: SiteGroup[]
  group?: SiteGroup
  onClose: (saved?: string) => void
}) {
  const id = useId()
  const save = useSaveSiteGroup(orgId)
  const [name, setName] = useState(group?.name ?? '')
  const [members, setMembers] = useState<number[]>(group?.site_ids ?? [])
  const [sharing, setSharing] = useState<GroupSharing>(
    group?.sharing ?? { cookieless: true, consented: true, user_ids: true },
  )
  const [confirmed, setConfirmed] = useState(false)
  const [submitted, setSubmitted] = useState(false)
  // The preset of every site: CNIL exemption and Strict EU keep a site out (docs/privacy-and-compliance.md §5).
  const presets = useQueries({
    queries: sites.map((s) => ({
      queryKey: ['privacy', s.id],
      queryFn: () =>
        unwrap(api.GET('/api/v1/sites/{id}/privacy', { params: { path: { id: s.id } } })),
    })),
  })
  const blocked = (s: Site, i: number): string | undefined => {
    const other = groups.find((g) => g.id !== group?.id && g.site_ids.includes(s.id))
    if (other) return t('In “{name}”', { name: other.name })
    const preset = presets[i]?.data?.preset
    if (preset && CONFLICT_PRESETS[preset] && !members.includes(s.id))
      return `${CONFLICT_PRESETS[preset]} preset`
    return undefined
  }
  const errName = !name.trim() ? t('Enter a name, e.g. Acme network.') : undefined
  const errSites = members.length < 2 ? t('Choose at least 2 sites.') : undefined
  const errSharing = !Object.values(sharing).some(Boolean) ? t('Turn on at least one.') : undefined
  const errConfirm = !confirmed ? t('Confirm this to share visitor identity.') : undefined
  const server = save.error instanceof ApiError ? save.error : undefined
  function submit() {
    setSubmitted(true)
    if (errName || errSites || errSharing || errConfirm || save.isPending) return
    save.mutate(
      {
        id: group?.id,
        name: name.trim(),
        site_ids: members,
        sharing,
        controller_confirmed: true,
      },
      { onSuccess: (g) => onClose(g.name) },
    )
  }
  const err = (e?: string) =>
    submitted && e ? (
      <p role="alert" className="text-callout text-danger">
        {e}
      </p>
    ) : null
  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent size="md" fullScreen>
        <form
          className="contents"
          onSubmit={(e) => {
            e.preventDefault()
            submit()
          }}
        >
          <DialogHeader>
            <DialogTitle>{group ? `Edit ${group.name}` : t('New site group')}</DialogTitle>
            <DialogDescription>
              {t('The sites share visitor identity, so reports show people moving between them.')}
            </DialogDescription>
          </DialogHeader>
          {server && <Banner tone="danger">{server.message}</Banner>}
          <Field label={t('Name')} error={submitted ? errName : undefined}>
            <Input
              value={name}
              maxLength={100}
              autoComplete="off"
              placeholder={t('e.g. Acme network')}
              onChange={(e) => setName(e.target.value)}
            />
          </Field>
          <fieldset className="flex flex-col gap-1.5">
            <legend className="mb-1.5 text-headline text-fg">{t('Websites and apps')}</legend>
            <ul className="flex max-h-56 flex-col overflow-y-auto rounded-md border">
              {sites.map((s, i) => {
                const why = blocked(s, i)
                return (
                  <li key={s.id} className="border-b last:border-b-0">
                    <label className="flex min-h-11 items-center gap-3 px-3 text-body">
                      <input
                        type="checkbox"
                        disabled={why !== undefined}
                        checked={members.includes(s.id)}
                        onChange={(e) =>
                          setMembers(
                            e.target.checked
                              ? [...members, s.id]
                              : members.filter((m) => m !== s.id),
                          )
                        }
                      />
                      <span className="flex min-w-0 flex-col">
                        <span className={why ? 'truncate text-fg-muted' : 'truncate text-fg'}>
                          {s.name}
                        </span>
                        <span className="truncate text-callout text-fg-muted">
                          {why ?? s.domain}
                        </span>
                      </span>
                    </label>
                  </li>
                )
              })}
            </ul>
            {err(errSites)}
          </fieldset>
          <fieldset className="flex flex-col gap-2">
            <legend className="mb-1.5 text-headline text-fg">{t('Share')}</legend>
            {MECHANISMS.map((m) => (
              <label key={m.key} className="flex items-start gap-3 text-body">
                <input
                  type="checkbox"
                  className="mt-1"
                  checked={sharing[m.key]}
                  onChange={(e) => setSharing({ ...sharing, [m.key]: e.target.checked })}
                />
                <span className="flex flex-col">
                  <span className="text-fg">{m.label}</span>
                  <span className="text-callout text-fg-muted">{m.help}</span>
                </span>
              </label>
            ))}
            {err(errSharing)}
          </fieldset>
          <div className="flex flex-col gap-1.5 border-t pt-4">
            <label htmlFor={`${id}-confirm`} className="flex items-start gap-3 text-body">
              <input
                id={`${id}-confirm`}
                type="checkbox"
                className="mt-1"
                checked={confirmed}
                onChange={(e) => setConfirmed(e.target.checked)}
              />
              <span className="flex flex-col">
                <span className="text-fg">{t('These sites belong to the same controller')}</span>
                <span className="text-callout text-fg-muted">
                  {t(
                    'One data controller under GDPR, whose privacy notice covers combining visits across these sites. Recorded in the audit log.',
                  )}
                </span>
              </span>
            </label>
            {err(errConfirm)}
          </div>
          <DialogFooter>
            <Button type="button" onClick={() => onClose()}>
              {t('Cancel')}
            </Button>
            <Button type="submit" variant="primary" loading={save.isPending}>
              {group ? t('Save group') : t('Create group')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
