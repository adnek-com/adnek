import {
  type UseMutationResult,
  useMutation,
  useQuery,
  useQueryClient,
} from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { AlertCircle } from 'lucide-react'
import { useEffect, useId, useState } from 'react'
import {
  Aside,
  DangerButton,
  DangerZone,
  FactList,
  FormPage,
  Group,
  Row,
  Value,
} from '@/components/settings/page'
import { GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Field, Input } from '@/components/ui/input'
import { toast } from '@/components/ui/toast'
import { api, unwrap, useSites } from '@/lib/api/client'
import { kindLabel } from '@/lib/features'
import { t } from '@/lib/i18n'
import { cn } from '@/lib/utils'
import { errorText, holds, type MeOrg, roleLabel, setCurrentOrg, useCurrentOrg, useMe } from './api'
import { formatDate } from './common'
import { withReauth } from './reauth'
import { ReauthGate } from './reauth-dialog'

// Organization › General (settings.md §7, T2): the name as an edit-in-place group, the danger zone
// (owner: delete with typed confirmation and step-up), and the aside "About this organization".

const MAX_NAME = 200

async function noContent(call: Promise<{ error?: unknown; response: Response }>) {
  const { error, response } = await call
  if (!response.ok) await unwrap(Promise.resolve({ error, response }))
}

export const createOrg = (name: string) => unwrap(api.POST('/api/v1/orgs', { body: { name } }))

const renameOrg = (org: number, name: string) =>
  unwrap(api.PATCH('/api/v1/orgs/{org_id}', { params: { path: { org_id: org } }, body: { name } }))

const deleteOrg = (org: number, confirmName: string) =>
  withReauth(() =>
    noContent(
      api.DELETE('/api/v1/orgs/{org_id}', {
        params: { path: { org_id: org } },
        body: { confirm_name: confirmName },
      }),
    ),
  )

const useTrash = (org: number) =>
  useQuery({
    queryKey: ['org', org, 'trash'],
    queryFn: () =>
      unwrap(api.GET('/api/v1/orgs/{org_id}/trash', { params: { path: { org_id: org } } })),
    select: (d) => d.sites,
  })

const restoreSite = (org: number, id: number) =>
  noContent(
    api.POST('/api/v1/orgs/{org_id}/trash/{id}/restore', {
      params: { path: { org_id: org, id } },
    }),
  )

// Delete permanently (from the trash): Sensitive on the server, so a sign-in older than 10 minutes asks again.
const deleteSite = (id: number, confirmName: string) =>
  withReauth(() =>
    noContent(
      api.DELETE('/api/v1/sites/{id}', {
        params: { path: { id } },
        body: { confirm_name: confirmName },
      }),
    ),
  )

type TrashedSite = { id: number; name: string; domain: string }

const nameError = (name: string) =>
  name.trim() ? undefined : t('Enter a name for the organization.')

export function OrgGeneralPane() {
  const org = useCurrentOrg()
  const me = useMe()
  if (!org) {
    return (
      <FormPage title={t('General')}>
        {me.isError && <Banner tone="danger">{t('Couldn’t load your organizations.')}</Banner>}
      </FormPage>
    )
  }
  return <OrgEditor key={org.id} org={org} />
}

function OrgEditor({ org }: { org: MeOrg }) {
  const qc = useQueryClient()
  const canManage = holds(org.permissions, 'org:manage')
  const canDelete = holds(org.permissions, 'org:delete')
  const [name, setName] = useState(org.name)
  const save = useMutation({
    mutationFn: (n: string) => renameOrg(org.id, n),
    onSuccess: (o) => {
      setName(o.name)
      void qc.invalidateQueries({ queryKey: ['me'] })
      toast({ title: t('Changes saved'), tone: 'success' })
    },
  })
  const error = nameError(name)
  const edited = name !== org.name
  const group = useDirtyGroup(t('Organization details'), {
    dirty: canManage && edited,
    invalid: Boolean(error),
    saving: save.isPending,
    onSave: () => save.mutate(name.trim()),
    onDiscard: () => {
      save.reset()
      setName(org.name)
    },
  })
  const id = useId()

  return (
    <FormPage
      title={t('General')}
      readOnly={!canManage}
      banner={save.error && <Banner tone="danger">{errorText(save.error)}</Banner>}
      aside={<AboutOrg org={org} />}
    >
      <Group id="org-details" title={t('Organization details')}>
        <Row label={t('Name')} htmlFor={canManage ? id : undefined}>
          {canManage ? (
            <Input
              id={id}
              className={cn('w-64 max-w-full', edited && !error && 'border-fg')}
              value={name}
              maxLength={MAX_NAME}
              autoComplete="off"
              aria-invalid={error ? true : undefined}
              aria-describedby={error ? `${id}-error` : undefined}
              onChange={(e) => {
                save.reset()
                setName(e.target.value)
              }}
            />
          ) : (
            <Value>{org.name}</Value>
          )}
        </Row>
        {error && canManage && (
          <p
            id={`${id}-error`}
            role="alert"
            className="flex items-start gap-1.5 px-(--card-p) pb-2 text-callout text-danger"
          >
            <AlertCircle aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
            {error}
          </p>
        )}
        {canManage && <GroupSaveActions group={group} />}
      </Group>
      {holds(org.permissions, 'sites:delete') && <Trash org={org} />}
      {canDelete && <Danger org={org} />}
    </FormPage>
  )
}

function AboutOrg({ org }: { org: MeOrg }) {
  const sites = useSites().data?.filter((s) => s.org_id === org.id)
  return (
    <Aside title={t('About this organization')}>
      <FactList
        facts={[
          { label: t('Organization ID'), value: <span className="font-mono">{org.id}</span> },
          { label: t('Your role'), value: roleLabel(org.role) },
          { label: t('Websites and apps'), value: sites ? sites.length : '–' },
        ]}
      />
      <p className="text-callout text-fg-muted">
        {t(
          'Websites, apps, members, service accounts and tokens belong to one organization. Owners and admins can rename it; only owners can delete it.',
        )}
      </p>
    </Aside>
  )
}

/** Deleted websites and apps (owners and admins, sites:delete); only shown when there are any. */
function Trash({ org }: { org: MeOrg }) {
  const qc = useQueryClient()
  const trash = useTrash(org.id)
  const [purging, setPurging] = useState<TrashedSite>()
  const restore = useMutation({
    mutationFn: (s: { id: number; name: string }) => restoreSite(org.id, s.id),
    onSuccess: (_, s) => {
      toast({ title: t('{name} restored', { name: s.name }), tone: 'success' })
      void qc.invalidateQueries({ queryKey: ['org', org.id, 'trash'] })
      void qc.invalidateQueries({ queryKey: ['sites'] })
      void qc.invalidateQueries({ queryKey: ['site'] })
    },
    onError: (e) => toast({ title: errorText(e), tone: 'error' }),
  })
  if (!trash.data?.length) return null
  return (
    <Group
      id="trash"
      title={t('Trash')}
      footer={t(
        'Deleted websites and apps stay here for 30 days, then they and their data are deleted for good. Their events are dropped meanwhile.',
      )}
    >
      {trash.data.map((s) => (
        <Row
          key={s.id}
          label={s.name}
          description={
            <>
              <span className="block truncate">
                {[kindLabel(s), s.domain].filter(Boolean).join(' · ')}
              </span>
              <span className="block">
                {t('Deleted on {deleted}, deleted for good on {purge}', {
                  deleted: formatDate(s.deleted_at),
                  purge: formatDate(s.purge_at),
                })}
              </span>
            </>
          }
        >
          <Button
            onClick={() => restore.mutate(s)}
            loading={restore.isPending && restore.variables?.id === s.id}
            disabled={restore.isPending}
          >
            {t('Restore')}
          </Button>
          <DangerButton onClick={() => setPurging(s)}>{t('Delete permanently…')}</DangerButton>
        </Row>
      ))}
      {purging && (
        <DeleteForGoodDialog org={org} site={purging} onClose={() => setPurging(undefined)} />
      )}
    </Group>
  )
}

function DeleteForGoodDialog({
  org,
  site,
  onClose,
}: {
  org: MeOrg
  site: TrashedSite
  onClose: () => void
}) {
  const qc = useQueryClient()
  const remove = useMutation({
    mutationFn: (typed: string) => deleteSite(site.id, typed),
    onSuccess: () => {
      toast({
        title: t('{name} deleted permanently', { name: site.name }),
        description: t('Its data is being removed.'),
        tone: 'success',
      })
      void qc.invalidateQueries({ queryKey: ['org', org.id, 'trash'] })
      onClose()
    },
  })
  return (
    <TypedDeleteDialog
      name={site.name}
      title={t('Delete {name} permanently?', { name: site.name })}
      description={t(
        '{name} ({domain}) and all its data are deleted now instead of after 30 days: every pageview and event, its goals and its privacy settings. This can’t be undone.',
        { name: site.name, domain: site.domain },
      )}
      confirm={t('Delete permanently')}
      mutation={remove}
      onClose={onClose}
    />
  )
}

function Danger({ org }: { org: MeOrg }) {
  const [open, setOpen] = useState(false)
  return (
    <DangerZone>
      <Row
        label={t('Delete organization')}
        description={t(
          'Deletes {name} with all its websites, apps, collected data, members’ access and tokens.',
          { name: org.name },
        )}
      >
        <DangerButton onClick={() => setOpen(true)}>{t('Delete organization…')}</DangerButton>
      </Row>
      {open && <DeleteOrgDialog org={org} onClose={() => setOpen(false)} />}
    </DangerZone>
  )
}

function DeleteOrgDialog({ org, onClose }: { org: MeOrg; onClose: () => void }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const me = useMe()
  const remove = useMutation({
    mutationFn: (typed: string) => deleteOrg(org.id, typed),
    onSuccess: () => {
      const next = me.data?.orgs.find((o) => o.id !== org.id)
      if (next) setCurrentOrg(next.id)
      toast({
        title: `${org.name} deleted`,
        description: t('The data of its websites and apps is being removed.'),
        tone: 'success',
      })
      void qc.invalidateQueries({ queryKey: ['me'] })
      void qc.invalidateQueries({ queryKey: ['sites'] })
      navigate({ to: '/' })
    },
  })
  return (
    <TypedDeleteDialog
      name={org.name}
      title={t('Delete {name}?', { name: org.name })}
      description={t(
        'Every website and app of {name} and all their data are deleted, and its members, invitations, service accounts and tokens lose access. The audit log is kept. This can’t be undone.',
        { name: org.name },
      )}
      confirm={t('Delete organization')}
      mutation={remove}
      onClose={onClose}
    />
  )
}

/** A delete that can't be undone: type the name to enable it; step-up (ReauthGate) replaces the body if needed. */
function TypedDeleteDialog({
  name,
  title,
  description,
  confirm,
  mutation,
  onClose,
}: {
  name: string
  title: string
  description: string
  confirm: string
  mutation: UseMutationResult<unknown, unknown, string>
  onClose: () => void
}) {
  const [typed, setTyped] = useState('')
  const hint = useId()
  const matches = typed.trim() === name
  const failed =
    mutation.error && (mutation.error as { type?: string }).type !== 'reauth_cancelled'
      ? errorText(mutation.error)
      : undefined

  return (
    <Dialog open onOpenChange={(o) => !o && !mutation.isPending && onClose()}>
      <DialogContent role="alertdialog" aria-describedby={hint}>
        <ReauthGate>
          <form
            onSubmit={(e) => {
              e.preventDefault()
              if (matches && !mutation.isPending) mutation.mutate(typed.trim())
            }}
            className="flex flex-col gap-4"
          >
            <DialogHeader>
              <DialogTitle>{title}</DialogTitle>
              <DialogDescription id={hint}>{description}</DialogDescription>
            </DialogHeader>
            {failed && (
              <p role="alert" className="flex items-start gap-1.5 text-callout text-danger">
                <AlertCircle aria-hidden="true" className="mt-0.5 size-3.5 shrink-0" />
                {failed}
              </p>
            )}
            <Field label={t('Type “{name}” to confirm', { name })}>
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
              <Button onClick={onClose} disabled={mutation.isPending}>
                {t('Cancel')}
              </Button>
              <Button
                type="submit"
                variant="danger"
                disabled={!matches}
                loading={mutation.isPending}
                className={cn(!matches && 'cursor-not-allowed')}
              >
                {confirm}
              </Button>
            </DialogFooter>
          </form>
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

/** "Create organization…" (account menu): name it, become its owner, switch to it. */
export function CreateOrgDialog({ onClose }: { onClose: () => void }) {
  const qc = useQueryClient()
  const navigate = useNavigate()
  const [name, setName] = useState('')
  const [touched, setTouched] = useState(false)
  const create = useMutation({
    mutationFn: () => createOrg(name.trim()),
    onSuccess: async (o) => {
      await qc.invalidateQueries({ queryKey: ['me'] })
      setCurrentOrg(o.id)
      toast({ title: `${o.name} created`, tone: 'success' })
      onClose()
      navigate({ to: '/settings/$pane', params: { pane: 'org-general' } })
    },
  })
  const error = touched ? nameError(name) : undefined
  useEffect(() => create.reset, [create.reset])

  return (
    <Dialog open onOpenChange={(o) => !o && !create.isPending && onClose()}>
      <DialogContent size="md">
        <form
          onSubmit={(e) => {
            e.preventDefault()
            setTouched(true)
            if (!nameError(name) && !create.isPending) create.mutate()
          }}
          className="flex flex-col gap-4"
        >
          <DialogHeader>
            <DialogTitle>{t('Create organization')}</DialogTitle>
            <DialogDescription>
              {t(
                'One per company, with its own websites, apps, members and settings. Agencies create one per client. You become its owner.',
              )}
            </DialogDescription>
          </DialogHeader>
          {create.error && <Banner tone="danger">{errorText(create.error)}</Banner>}
          <Field label={t('Name')} error={error}>
            <Input
              value={name}
              maxLength={MAX_NAME}
              autoComplete="organization"
              autoFocus
              onChange={(e) => {
                create.reset()
                setName(e.target.value)
              }}
            />
          </Field>
          <DialogFooter>
            <Button onClick={onClose} disabled={create.isPending}>
              {t('Cancel')}
            </Button>
            <Button type="submit" variant="primary" loading={create.isPending}>
              {t('Create organization')}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  )
}
