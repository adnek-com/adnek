import { useQueryClient } from '@tanstack/react-query'
import { useNavigate } from '@tanstack/react-router'
import { Check, UserPlus, X } from 'lucide-react'
import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import { CollectionPage } from '@/components/settings/page'
import { ShowOnce } from '@/components/settings/show-once'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button, IconButton } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import {
  DataTable,
  type DataTableColumn,
  type RowAction,
  type SortState,
} from '@/components/ui/data-table'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { CheckRow, Field, Label } from '@/components/ui/input'
import { RelTime } from '@/components/ui/rel-time'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { SwitchRow } from '@/components/ui/switch'
import { toast } from '@/components/ui/toast'
import { Tooltip } from '@/components/ui/tooltip'
import { siteCaption } from '@/features/sites/group'
import { useSites } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import { t } from '@/lib/i18n'
import { useMediaQuery } from '@/lib/media'
import { cn } from '@/lib/utils'
import { canSupervise } from './agent-wizard'
import {
  canAssign,
  createInvitation,
  errorText,
  holds,
  type Invitation,
  type Member,
  type MeOrg,
  ORG_ROLES,
  type OrgRole,
  removeMember,
  removeSiteGrant,
  resendInvitation,
  revokeInvitation,
  roleLabel,
  SITE_ROLES,
  type SiteGrant,
  setSiteGrant,
  updateMember,
  updateServiceAccount,
  useInvitations,
  useMembers,
  useRoles,
  useServiceAccounts,
} from './api'
import {
  article,
  DAY,
  NoOrgAccess,
  neighbour,
  SITE_ROLE_LABEL,
  TwoStep,
  useOrg,
  useReturnFocus,
  useSettingsSearch,
  VISITOR_DATA_ROLES,
} from './org-common'
import { ReauthGate } from './reauth-dialog'
import { RoleSelect } from './role-picker'

// ── Members ──────────────────────────────────────────────────────────────────────────────────

type Person =
  | { kind: 'member'; id: string; name: string; m: Member }
  | { kind: 'invite'; id: string; name: string; inv: Invitation }
type Status = 'all' | 'active' | 'invited'
type MemberDialog =
  | { kind: 'invite' }
  | { kind: 'sites'; m: Member }
  | { kind: 'remove'; m: Member; next?: string }
  | { kind: 'revoke'; inv: Invitation; next?: string }
  | { kind: 'link'; inv: Invitation; url: string }
  | { kind: 'owner'; m: Member }

const isStatus = (s?: string): s is Status => s === 'all' || s === 'active' || s === 'invited'

export function MembersPane() {
  const { org, perms, me, session } = useOrg()
  const qc = useQueryClient()
  const canRead = holds(perms, 'members:read')
  const canManage = holds(perms, 'members:manage')
  const members = useMembers(canRead ? org?.id : undefined)
  const invitations = useInvitations(org?.id, canManage)
  const roles = useRoles()
  const sites = useSites()
  const wide = useMediaQuery('(min-width: 768px)')
  const search = useSettingsSearch()
  const navigate = useNavigate()
  const [status, setStatus] = useState<Status>(isStatus(search.status) ? search.status : 'all')
  const [query, setQuery] = useState('')
  const [sort, setSort] = useState<SortState>({ id: 'person', desc: false })
  const [dialog, setDialog] = useState<MemberDialog>()
  const [live, setLive] = useState('')
  const focus = useReturnFocus()
  const hasOrg = !!org

  useEffect(() => {
    if (isStatus(search.status)) setStatus(search.status)
  }, [search.status])
  // ⌘K "Invite people" arrives as ?action=invite: start the flow once, then drop the parameter.
  useEffect(() => {
    if (search.action !== 'invite' || !canManage || !hasOrg) return
    focus.ref.current = undefined
    setDialog({ kind: 'invite' })
    void navigate({ to: '.', search: (s) => ({ ...s, action: undefined }), replace: true })
  }, [search.action, canManage, hasOrg, navigate, focus.ref])

  if (me && (!org || !canRead)) return <NoOrgAccess pane={t('Members')} session={session} />

  const selfId = me?.user?.id
  const all: Person[] = [
    ...(members.data ?? []).map((m) => ({
      kind: 'member' as const,
      id: `m-${m.user_id}`,
      name: m.name || m.email,
      m,
    })),
    ...(invitations.data ?? []).map((inv) => ({
      kind: 'invite' as const,
      id: `i-${inv.id}`,
      name: inv.email,
      inv,
    })),
  ]
  const inStatus = (p: Person, s: Status) =>
    s === 'all' || (s === 'invited' ? p.kind === 'invite' : p.kind === 'member' && !p.m.disabled)
  const needle = query.trim().toLowerCase()
  const rows = all.filter(
    (p) =>
      inStatus(p, status) &&
      (!needle ||
        `${p.name} ${p.kind === 'member' ? p.m.email : ''}`.toLowerCase().includes(needle)),
  )
  const owners = (members.data ?? []).filter((m) => m.role === 'owner').length
  const orgSites = (sites.data ?? []).filter((s) => s.org_id === org?.id)
  const siteName = (id: number) =>
    orgSites.find((s) => s.id === id)?.name ?? t('Website {id}', { id })
  const memberName = (id?: number) => {
    const m = members.data?.find((x) => x.user_id === id)
    return m ? m.name || m.email : undefined
  }
  const roleById = (id: string) => roles.data?.find((r) => r.id === id)
  const assignable = (role: string) => !roles.data || canAssign(roleById(role), perms)

  const open = (d: MemberDialog, rowId?: string) => {
    focus.ref.current = rowId
    setDialog(d)
  }
  const close = () => setDialog(undefined)

  async function setRole(m: Member, role: string, undo = false) {
    if (!org) return
    const who = m.name || m.email
    const prev = m.role
    const key = ['org', org.id, 'members']
    const patch = (r: string) =>
      qc.setQueryData<{ members: Member[] }>(
        key,
        (d) =>
          d && {
            ...d,
            members: d.members.map((x) => (x.user_id === m.user_id ? { ...x, role: r } : x)),
          },
      )
    patch(role)
    try {
      await updateMember(org.id, m.user_id, { role: role as OrgRole })
    } catch (e) {
      patch(prev)
      setLive(t('Couldn’t change the role of {who}.', { who }))
      toast({
        title: t('Couldn’t change the role of {who}', { who }),
        description: errorText(e),
        tone: 'error',
      })
      return
    }
    void qc.invalidateQueries({ queryKey: key })
    const label = roleLabel(role)
    const msg = undo
      ? t('{who} is {article} {label} again', { who, article: article(label), label })
      : t('{who} is now {article} {label}', { who, article: article(label), label })
    setLive(msg)
    toast({
      title: msg,
      tone: 'success',
      duration: 10_000,
      action: undo
        ? undefined
        : { label: t('Undo'), onClick: () => void setRole({ ...m, role }, prev, true) },
    })
  }

  /** Disable / Enable (§5.4): commits at once, Undo in the toast (settings.md §5.2). */
  async function setDisabled(m: Member, disabled: boolean, undo = false) {
    if (!org) return
    const who = m.name || m.email
    try {
      await updateMember(org.id, m.user_id, { disabled })
    } catch (e) {
      setLive(
        disabled ? t('Couldn’t disable {who}.', { who }) : t('Couldn’t enable {who}.', { who }),
      )
      toast({
        title: disabled
          ? t('Couldn’t disable {who}', { who })
          : t('Couldn’t enable {who}', { who }),
        description: errorText(e),
        tone: 'error',
      })
      return
    }
    void qc.invalidateQueries({ queryKey: ['org', org.id, 'members'] })
    const msg = disabled
      ? t('{who} is disabled', { who })
      : undo
        ? t('{who} is enabled again', { who })
        : t('{who} is enabled', { who })
    setLive(msg)
    toast({
      title: msg,
      description: disabled
        ? t(
            'Signed out everywhere. Their sign-in, tokens and connected apps stop working until you enable them.',
          )
        : t('They can sign in again; their tokens and connected apps work again.'),
      tone: 'success',
      duration: 10_000,
      action: undo
        ? undefined
        : { label: t('Undo'), onClick: () => void setDisabled(m, !disabled, true) },
    })
  }

  function onRoleChange(m: Member, role: string) {
    if (m.role === 'owner' && role !== 'owner' && owners <= 1)
      open({ kind: 'owner', m }, `m-${m.user_id}`)
    else void setRole(m, role)
  }

  async function resend(inv: Invitation, delivery?: 'link') {
    if (!org) return
    focus.ref.current = `i-${inv.id}`
    try {
      const res = await resendInvitation(org.id, inv, delivery)
      await qc.invalidateQueries({ queryKey: ['org', org.id, 'invitations'] })
      if (res.invite_url) setDialog({ kind: 'link', inv, url: res.invite_url })
      else {
        const msg = t('Invitation sent again to {email}', { email: inv.email })
        setLive(msg)
        toast({ title: msg, description: t('The previous link no longer works.'), tone: 'success' })
      }
    } catch (e) {
      toast({ title: t('Couldn’t send the invitation'), description: errorText(e), tone: 'error' })
    }
  }

  const roleCell = (p: Person) => {
    if (p.kind === 'invite') return roleLabel(p.inv.role)
    const m = p.m
    if (canManage && m.user_id === selfId)
      return (
        <Tooltip content={t('You can’t change your own role')}>
          {/* biome-ignore lint/a11y/noNoninteractiveTabindex: the tooltip trigger needs focus. */}
          <span tabIndex={0} className="rounded-sm font-medium text-fg">
            {roleLabel(m.role)}
          </span>
        </Tooltip>
      )
    if (!canManage || !assignable(m.role)) return roleLabel(m.role)
    return (
      <Select
        aria-label={t('Role of {name}', { name: p.name })}
        value={m.role}
        onValueChange={(r) => r !== m.role && onRoleChange(m, r)}
        className="-ml-1.5 h-auto min-h-8 w-auto gap-1 border-transparent bg-transparent px-1.5 font-medium shadow-none hover:bg-muted pointer-coarse:min-h-11"
        options={ORG_ROLES.map((r) => ({
          value: r,
          label: roleLabel(r),
          disabled: !assignable(r),
        }))}
      />
    )
  }

  const sitesOf = (role: string, grants: SiteGrant[]): { text: string; list?: string } => {
    const each = (g: SiteGrant) =>
      t('{role} for {site}', {
        role: SITE_ROLE_LABEL[g.role] ?? roleLabel(g.role),
        site: siteName(g.site_id),
      })
    if (role === 'billing') return { text: t('No websites or apps') }
    if (role !== 'member')
      return {
        text: t('All websites and apps'),
        list: grants.length ? grants.map(each).join(', ') : undefined,
      }
    if (grants.length === 0) return { text: t('No websites or apps yet') }
    const [first] = grants
    if (grants.length === 1 && first) return { text: siteName(first.site_id), list: each(first) }
    return {
      text: t('{count} websites and apps', { count: grants.length }),
      list: grants.map(each).join(', '),
    }
  }
  const sitesCell = (p: Person) => {
    const s =
      p.kind === 'invite'
        ? sitesOf(p.inv.role, p.inv.site_grants)
        : sitesOf(p.m.role, p.m.site_grants ?? [])
    return s.list ? (
      <Tooltip content={s.list}>
        {/* biome-ignore lint/a11y/noNoninteractiveTabindex: keyboard access to the site list. */}
        <span tabIndex={0} className="underline decoration-dotted">
          {s.text}
        </span>
      </Tooltip>
    ) : (
      s.text
    )
  }

  const inviteMeta = (inv: Invitation) => {
    const days = Math.ceil((Date.parse(inv.expires_at) - Date.now()) / DAY)
    const by = memberName(inv.invited_by)
    return [
      by && t('by {name}', { name: by }),
      days <= 0 ? t('expired') : t('expires in {count} days', { count: days }),
    ]
      .filter(Boolean)
      .join(' · ')
  }
  const secondLine = (p: Person) =>
    p.kind === 'invite' ? inviteMeta(p.inv) : p.m.name ? p.m.email : ''
  const person = (p: Person) => {
    const line = (
      <span className="flex min-w-0 items-center gap-2 font-medium text-fg">
        <span className="truncate">{p.name}</span>
        {p.kind === 'invite' ? (
          <Badge>{t('Invited')}</Badge>
        ) : (
          <>
            {p.m.user_id === selfId && <Badge>{t('You|badge')}</Badge>}
            {p.m.disabled && <Badge>{t('Disabled')}</Badge>}
            {!p.m.email_verified && <Badge variant="warning">{t('Email unverified')}</Badge>}
          </>
        )}
      </span>
    )
    if (!wide) return line
    return (
      <>
        {line}
        <span className="text-callout text-fg-muted">{secondLine(p)}</span>
      </>
    )
  }

  const columns: DataTableColumn<Person>[] = [
    {
      id: 'person',
      header: t('Person'),
      kind: 'dimension',
      // Invitations after people when sorted by name.
      value: (p) => `${p.kind === 'invite' ? '~' : ''}${p.name.toLowerCase()}`,
      title: (p) => p.name,
      render: person,
    },
    {
      id: 'role',
      header: t('Role'),
      kind: 'metric',
      className: 'w-36 text-left',
      value: (p) => ORG_ROLES.indexOf((p.kind === 'invite' ? p.inv.role : p.m.role) as OrgRole),
      render: roleCell,
    },
    {
      id: 'sites',
      header: t('Websites and apps'),
      kind: 'metric',
      className: 'w-36 text-left',
      value: (p) =>
        p.kind === 'invite'
          ? sitesOf(p.inv.role, p.inv.site_grants).text
          : sitesOf(p.m.role, p.m.site_grants ?? []).text,
      render: sitesCell,
    },
    {
      id: 'mfa',
      header: t('2-step'),
      kind: 'metric',
      className: 'w-24 text-left',
      value: (p) => (p.kind === 'invite' ? -1 : p.m.mfa ? 1 : 0),
      render: (p) => (p.kind === 'invite' ? '–' : <TwoStep on={p.m.mfa} />),
    },
    {
      id: 'last',
      header: t('Last active'),
      kind: 'metric',
      className: 'w-32 text-left',
      value: (p) => (p.kind === 'member' && p.m.last_login_at ? Date.parse(p.m.last_login_at) : 0),
      render: (p) =>
        p.kind === 'invite' ? '–' : <RelTime iso={p.m.last_login_at} never={t('Never')} />,
    },
  ]

  const actions = (p: Person): RowAction<Person>[] => {
    if (!canManage) return []
    if (p.kind === 'invite')
      return [
        // A copied link never verifies the address, so the server offers it only without SMTP (SEC-01).
        ...(p.inv.delivery === 'link'
          ? [{ label: t('Copy invite link'), onSelect: () => void resend(p.inv, 'link') }]
          : []),
        { label: t('Resend'), onSelect: () => void resend(p.inv) },
        {
          label: t('Revoke…'),
          destructive: true,
          separatorBefore: true,
          onSelect: () => open({ kind: 'revoke', inv: p.inv, next: neighbour(p.id) }, p.id),
        },
      ]
    const self = p.m.user_id === selfId
    const m = p.m
    return [
      {
        label: t('Access to single websites and apps…'),
        onSelect: () => open({ kind: 'sites', m }, p.id),
      },
      ...(self || !assignable(m.role)
        ? []
        : [
            {
              label: m.disabled ? t('Enable') : t('Disable'),
              onSelect: () => void setDisabled(m, !m.disabled),
            },
          ]),
      {
        label: self ? t('Leave organization…') : t('Remove…'),
        destructive: true,
        separatorBefore: true,
        onSelect: () => open({ kind: 'remove', m: p.m, next: neighbour(p.id) }, p.id),
      },
    ]
  }

  const inviteButton = (variant: 'primary' | 'secondary') =>
    canManage && (
      <Button
        variant={variant}
        onClick={() => {
          focus.ref.current = undefined
          setDialog({ kind: 'invite' })
        }}
      >
        <UserPlus aria-hidden="true" />
        {t('Invite people')}
      </Button>
    )

  return (
    <CollectionPage<Status>
      title={t('Members')}
      lede={t('Roles apply to every website and app unless access is limited to single ones.')}
      action={inviteButton('primary')}
      search={{ value: query, onChange: setQuery, label: t('Find a person'), rows: all.length }}
      filter={
        canManage
          ? {
              value: status,
              onChange: setStatus,
              options: [
                { value: 'all', label: t('All'), count: all.length },
                {
                  value: 'active',
                  label: t('Active'),
                  count: all.filter((p) => inStatus(p, 'active')).length,
                },
                {
                  value: 'invited',
                  label: t('Invited'),
                  count: all.filter((p) => inStatus(p, 'invited')).length,
                },
              ],
            }
          : undefined
      }
      footnote={t('Disabling or removing a person signs them out everywhere.')}
    >
      <p aria-live="polite" className="sr-only">
        {live}
      </p>
      <DataTable
        caption={t('People')}
        columns={columns}
        rows={rows}
        rowId={(p) => p.id}
        sort={sort}
        onSortChange={setSort}
        rowHeight="double"
        rowActions={canManage ? actions : undefined}
        listRow={{ secondary: secondLine, trailing: roleCell }}
        loading={members.isPending}
        loadingRows={4}
        error={
          members.isError
            ? t('Couldn’t load members. {errorText}', { errorText: errorText(members.error) })
            : undefined
        }
        onRetry={() => void members.refetch()}
        empty={
          status === 'invited' && !needle ? (
            <EmptyState title={t('No open invitations')} />
          ) : (
            <EmptyState title={t('No one matches')}>
              {t('Clear the search or the filter.')}
            </EmptyState>
          )
        }
      />
      {org && dialog?.kind === 'invite' && (
        <InviteDialog
          org={org}
          onClose={(sent, firstId) => {
            if (firstId !== undefined) {
              focus.ref.current = `i-${firstId}`
              if (status === 'active') setStatus('all')
            }
            if (sent) setLive(t('{count} invitations created', { count: sent }))
            close()
          }}
          onCloseAutoFocus={focus.restore}
        />
      )}
      {org && dialog?.kind === 'sites' && (
        <SiteAccessDialog
          org={org}
          member={dialog.m}
          onClose={close}
          onCloseAutoFocus={focus.restore}
        />
      )}
      {org && dialog?.kind === 'remove' && (
        <RemoveMemberDialog
          org={org}
          member={dialog.m}
          members={members.data ?? []}
          self={dialog.m.user_id === selfId}
          onRemoved={(msg) => {
            focus.ref.current = dialog.next
            setLive(msg)
          }}
          onClose={close}
          onCloseAutoFocus={focus.restore}
        />
      )}
      {org && dialog?.kind === 'revoke' && (
        <ConfirmDialog
          open
          onOpenChange={(o) => !o && close()}
          onCloseAutoFocus={focus.restore}
          title={t('Revoke the invitation for {email}?', { email: dialog.inv.email })}
          description={t('The link stops working immediately.')}
          confirm={t('Revoke invitation')}
          onConfirm={async () => {
            await revokeInvitation(org.id, dialog.inv.id)
            focus.ref.current = dialog.next
            setLive(t('Invitation for {email} revoked', { email: dialog.inv.email }))
            await qc.invalidateQueries({ queryKey: ['org', org.id, 'invitations'] })
          }}
        />
      )}
      {dialog?.kind === 'link' && (
        // The link exists only in this dialog: ShowOnce closes it (asking first if never copied).
        <Dialog open onOpenChange={() => {}}>
          <DialogContent size="md" hideClose onCloseAutoFocus={focus.restore}>
            <ShowOnce
              secret={dialog.url}
              title={t('New invite link for {email}', { email: dialog.inv.email })}
              what={t('invite link')}
              description={t('The previous link no longer works. This one expires in 7 days.')}
              usage={t('Send it to them yourself, for example in a chat.')}
              onDone={close}
            />
          </DialogContent>
        </Dialog>
      )}
      {org && dialog?.kind === 'owner' && (
        <Dialog open onOpenChange={(o) => !o && close()}>
          <DialogContent role="alertdialog" hideClose onCloseAutoFocus={focus.restore}>
            <DialogHeader>
              <DialogTitle>{t('Make someone else an owner first')}</DialogTitle>
              <DialogDescription>
                {dialog.m.name || dialog.m.email}{' '}
                {t('is the only owner of {name}. An organization needs at least one owner.', {
                  name: org.name,
                })}
              </DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button variant="primary" autoFocus onClick={close}>
                {t('OK')}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </CollectionPage>
  )
}

/** Per-site roles on top of the org role (effective = max of both, §2.3) + org visitor data. */
function SiteAccessDialog({
  org,
  member,
  onClose,
  onCloseAutoFocus,
}: {
  org: MeOrg
  member: Member
  onClose: () => void
  onCloseAutoFocus: (e: Event) => void
}) {
  const qc = useQueryClient()
  const sites = useSites()
  // All websites and apps is no grant target: it is readable exactly when every member is.
  const orgSites = (sites.data ?? []).filter((s) => s.org_id === org.id && !s.all)
  const initial = new Map((member.site_grants ?? []).map((g) => [g.site_id, g]))
  const [grants, setGrants] = useState(initial)
  const [visitorData, setVisitorData] = useState(member.visitor_data)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const who = member.name || member.email
  const id = useId()
  const orgVisitorData = VISITOR_DATA_ROLES.includes(member.role)

  const set = (siteId: number, g: SiteGrant | undefined) =>
    setGrants((m) => {
      const n = new Map(m)
      if (g) n.set(siteId, g)
      else n.delete(siteId)
      return n
    })

  async function save() {
    setBusy(true)
    setError(undefined)
    try {
      if (orgVisitorData && visitorData !== member.visitor_data)
        await updateMember(org.id, member.user_id, { visitor_data: visitorData })
      for (const s of orgSites) {
        const before = initial.get(s.id)
        const after = grants.get(s.id)
        if (!after && before) await removeSiteGrant(org.id, member.user_id, s.id)
        else if (
          after &&
          (after.role !== before?.role || !!after.visitor_data !== !!before?.visitor_data)
        )
          await setSiteGrant(org.id, member.user_id, s.id, after.role, !!after.visitor_data)
      }
      await qc.invalidateQueries({ queryKey: ['org', org.id, 'members'] })
      toast({ title: t('Access of {who} saved', { who }), tone: 'success' })
      onClose()
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(o) => !o && onClose()}>
      <DialogContent size="md" onCloseAutoFocus={onCloseAutoFocus}>
        <ReauthGate>
          <DialogHeader>
            <DialogTitle>{t('{who}: access to single websites and apps', { who })}</DialogTitle>
            <DialogDescription>
              {t(
                'Roles for single websites and apps add to the organization role ({roleLabel}); they never take access away. To limit someone to some of them, give them the Member role.',
                { roleLabel: roleLabel(member.role) },
              )}
            </DialogDescription>
          </DialogHeader>
          {orgVisitorData && (
            <CheckRow
              id={`${id}-vd`}
              label={t('Visitor-level data on all websites and apps')}
              description={t('Also see the visits log and visitor profiles.')}
              checked={visitorData}
              onChange={setVisitorData}
            />
          )}
          {orgSites.length === 0 ? (
            <p className="text-body text-fg-muted">
              {t('This organization has no websites or apps yet.')}
            </p>
          ) : (
            <ul className="flex flex-col">
              {orgSites.map((s) => {
                const g = grants.get(s.id)
                return (
                  <li key={s.id} className="flex flex-col gap-1 border-t py-2 first:border-t-0">
                    <div className="flex flex-wrap items-center justify-between gap-3">
                      <label htmlFor={`${id}-${s.id}`} className="flex min-w-0 flex-col">
                        <span className="text-body text-fg">{s.name}</span>
                        <span className="text-callout text-fg-muted">{siteCaption(s)}</span>
                      </label>
                      <Select
                        id={`${id}-${s.id}`}
                        className="w-44"
                        value={g?.role ?? 'none'}
                        onValueChange={(v) =>
                          set(
                            s.id,
                            v === 'none'
                              ? undefined
                              : { site_id: s.id, role: v, visitor_data: g?.visitor_data ?? false },
                          )
                        }
                        options={[
                          { value: 'none', label: t('No role') },
                          ...SITE_ROLES.map((r) => ({
                            value: r.value,
                            label: SITE_ROLE_LABEL[r.value] ?? r.value,
                          })),
                        ]}
                      />
                    </div>
                    {g && g.role !== 'site_admin' && (
                      <CheckRow
                        id={`${id}-${s.id}-vd`}
                        label={t('Visitor-level data')}
                        checked={!!g.visitor_data}
                        onChange={(v) => set(s.id, { ...g, visitor_data: v })}
                      />
                    )}
                  </li>
                )
              })}
            </ul>
          )}
          {error && <Banner tone="danger">{error}</Banner>}
          <DialogFooter>
            <Button onClick={onClose}>{t('Cancel')}</Button>
            <Button variant="primary" loading={busy} onClick={() => void save()}>
              {t('Save')}
            </Button>
          </DialogFooter>
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

/**
 * Removal (§2.2): tokens, OAuth grants, invitations and site grants go; service accounts they
 * created are disabled (default) or handed to another admin. The last owner cannot be removed.
 */
function RemoveMemberDialog({
  org,
  member,
  members,
  self,
  onRemoved,
  onClose,
  onCloseAutoFocus,
}: {
  org: MeOrg
  member: Member
  members: Member[]
  self: boolean
  onRemoved: (announcement: string) => void
  onClose: () => void
  onCloseAutoFocus: (e: Event) => void
}) {
  const qc = useQueryClient()
  const canSa = holds(org.permissions, 'service_accounts:manage')
  const sas = useServiceAccounts(org.id, canSa)
  const theirs = (sas.data ?? []).filter((s) => s.created_by === member.user_id && !s.disabled)
  const heirs = members.filter(
    (m) => m.user_id !== member.user_id && (m.role === 'owner' || m.role === 'admin'),
  )
  const [heir, setHeir] = useState('disable')
  // Agents they supervise are suspended once they leave, unless another member takes over first.
  const roles = useRoles()
  const supervised = (sas.data ?? []).filter(
    (s) => s.kind === 'agent' && s.supervisor_user_id === member.user_id && !s.disabled,
  )
  const successors = members.filter(
    (m) =>
      m.user_id !== member.user_id &&
      supervised.every((a) => canSupervise(roles.data, m, a.role, a.visitor_data)),
  )
  const [successor, setSuccessor] = useState('suspend')
  const who = member.name || member.email
  const owners = members.filter((m) => m.role === 'owner').length
  const lastOwner = member.role === 'owner' && owners <= 1
  return (
    <ConfirmDialog
      open
      onOpenChange={(o) => !o && onClose()}
      onCloseAutoFocus={onCloseAutoFocus}
      title={self ? t('Leave {name}?', { name: org.name }) : t('Remove {who}?', { who })}
      description={
        self
          ? t('You lose access to its websites and apps right away. An admin can invite you again.')
          : t(
              '{who} loses access to {name} right away and is signed out everywhere. Their account stays.',
              { who, name: org.name },
            )
      }
      confirm={self ? t('Leave organization') : t('Remove member')}
      disabled={
        lastOwner
          ? t('{who} is the only owner. Make someone else an owner first.', { who })
          : undefined
      }
      onConfirm={async () => {
        const to = members.find((m) => String(m.user_id) === successor)
        if (to)
          for (const a of supervised)
            await updateServiceAccount(org.id, a.id, { supervisor_user_id: to.user_id })
        const res = await removeMember(
          org.id,
          member.user_id,
          heir === 'disable' ? undefined : Number(heir),
        )
        const parts = [
          res.tokens_revoked && t('{count} tokens revoked', { count: res.tokens_revoked }),
          res.invitations_revoked &&
            t('{count} invitations revoked', { count: res.invitations_revoked }),
          res.service_accounts.length &&
            (res.service_accounts_action === 'reassigned'
              ? t('{count} service accounts reassigned', { count: res.service_accounts.length })
              : t('{count} service accounts disabled', { count: res.service_accounts.length })),
          to &&
            supervised.length &&
            t('{count} agents handed to {name}', {
              count: supervised.length,
              name: to.name || to.email,
            }),
          res.unsupervised_agents.length &&
            t('{count} agents suspended – no supervisor', {
              count: res.unsupervised_agents.length,
            }),
        ].filter(Boolean)
        const title = self
          ? t('You left {name}', { name: org.name })
          : t('{who} was removed', { who })
        onRemoved(title)
        toast({ title, description: parts.join(', ') || undefined, tone: 'success' })
        await qc.invalidateQueries({ queryKey: ['org', org.id] })
        if (self) await qc.invalidateQueries({ queryKey: keys.me() })
      }}
    >
      {theirs.length > 0 && (
        <Field
          label={t('{count} service accounts created by {who}', { count: theirs.length, who })}
          helper={theirs.map((s) => s.name).join(', ')}
        >
          <Select
            value={heir}
            onValueChange={setHeir}
            options={[
              { value: 'disable', label: t('Disable them') },
              ...heirs.map((m) => ({
                value: String(m.user_id),
                label: t('Give them to {name}', { name: m.name || m.email }),
              })),
            ]}
          />
        </Field>
      )}
      {supervised.length > 0 && (
        <Field
          label={t('{count} agents supervised by {who}', { count: supervised.length, who })}
          helper={supervised.map((s) => s.name).join(', ')}
        >
          <Select
            value={successor}
            onValueChange={setSuccessor}
            options={[
              { value: 'suspend', label: t('Suspend them until someone takes over') },
              ...successors.map((m) => ({
                value: String(m.user_id),
                label: t('Hand them to {name}', { name: m.name || m.email }),
              })),
            ]}
          />
        </Field>
      )}
    </ConfirmDialog>
  )
}

// ── Invite people (settings.md §5.4) ─────────────────────────────────────────────────────────

const EMAIL = /^[^\s@]+@[^\s@]+\.[^\s@]+$/
const MAX_INVITES = 20
/** Org roles offered when inviting; "Member" is 'Choose websites and apps' with a per-site role. */
const INVITE_ROLES = ['owner', 'admin', 'analyst', 'viewer', 'billing'] as const
/** The site role a chosen-sites invitation grants for each org role. */
const SITE_GRANT_ROLE: Record<string, string> = {
  admin: 'site_admin',
  analyst: 'analyst',
  viewer: 'viewer',
}

/** Paste and typing split on whitespace, commas and semicolons. */
export const splitEmails = (text: string) =>
  text
    .split(/[\s,;]+/)
    .map((s) => s.trim())
    .filter(Boolean)

export function emailsError(list: string[]): string | undefined {
  const invalid = list.filter((e) => !EMAIL.test(e))
  if (list.length === 0) return t('Enter at least one email address.')
  if (invalid.length) return t('Check {invalid}.', { invalid: invalid.join(', ') })
  if (list.length > MAX_INVITES)
    return t('Invite at most {MAX_INVITES} people at once.', { MAX_INVITES })
  return undefined
}

interface InviteResult {
  email: string
  id?: number
  url?: string
  error?: string
}

export function InviteDialog({
  org,
  onClose,
  onCloseAutoFocus,
}: {
  org: MeOrg
  /** `sent`: invitations created; `firstId`: the first new invitation (its row gets focus). */
  onClose: (sent: number, firstId?: number) => void
  onCloseAutoFocus?: (e: Event) => void
}) {
  const qc = useQueryClient()
  const roles = useRoles()
  const sites = useSites()
  const orgSites = (sites.data ?? []).filter((s) => s.org_id === org.id && !s.all)
  const id = useId()
  const input = useRef<HTMLInputElement>(null)
  const [emails, setEmails] = useState<string[]>([])
  const [draft, setDraft] = useState('')
  const [role, setRole] = useState('viewer')
  const [scope, setScope] = useState<'all' | 'some'>('all')
  const [siteIds, setSiteIds] = useState<number[]>([])
  const [visitorData, setVisitorData] = useState(false)
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [results, setResults] = useState<InviteResult[]>()

  const perSite = role in SITE_GRANT_ROLE
  const limit = perSite && scope === 'some'
  const emailError = emailsError(emails)
  const sitesError =
    limit && siteIds.length === 0 ? t('Choose at least one website or app.') : undefined
  const add = (text: string) => {
    const parts = splitEmails(text)
    if (parts.length) setEmails((l) => [...new Set([...l, ...parts])])
  }
  const remove = (e: string) => {
    setEmails((l) => l.filter((x) => x !== e))
    input.current?.focus()
  }
  const created = (results ?? []).filter((r) => r.id !== undefined)
  const done = () => onClose(created.length, created[0]?.id)
  const [only] = results ?? []
  const singleLink = results?.length === 1 && only?.url ? only : undefined

  async function submit(e: FormEvent) {
    e.preventDefault()
    const list = [...new Set([...emails, ...splitEmails(draft)])]
    setEmails(list)
    setDraft('')
    setTried(true)
    if (emailsError(list)) {
      input.current?.focus()
      return
    }
    if (sitesError) return
    setBusy(true)
    const out: InviteResult[] = []
    for (const email of list) {
      try {
        const res = await createInvitation(org.id, {
          email,
          role: (limit ? 'member' : role) as OrgRole,
          visitor_data: !limit && VISITOR_DATA_ROLES.includes(role) ? visitorData : undefined,
          site_grants: limit
            ? siteIds.map((s) => ({
                site_id: s,
                role: SITE_GRANT_ROLE[role] ?? 'viewer',
                visitor_data: role !== 'admin' && visitorData,
              }))
            : undefined,
        })
        out.push({ email, id: res.invitation.id, url: res.invite_url })
      } catch (err) {
        out.push({ email, error: errorText(err) })
      }
    }
    setBusy(false)
    await qc.invalidateQueries({ queryKey: ['org', org.id, 'invitations'] })
    setResults(out)
  }

  const errorId = `${id}-emails-err`
  return (
    // A single copied link is a show-once secret: only its Done closes the dialog.
    <Dialog open onOpenChange={(o) => !o && !singleLink && done()}>
      <DialogContent
        size="md"
        fullScreen
        hideClose={!!singleLink}
        onCloseAutoFocus={onCloseAutoFocus}
      >
        {singleLink ? (
          <ShowOnce
            secret={singleLink.url ?? ''}
            title={t('Invitation ready')}
            what={t('invite link')}
            step={2}
            stepCount={2}
            description={t(
              'This server doesn’t send email. Send this link to {email} yourself; it expires in 7 days.',
              { email: singleLink.email },
            )}
            warning={t(
              'This is the only time the invite link is shown. Accepting a copied link doesn’t confirm the person’s email address.',
            )}
            onDone={done}
          />
        ) : results ? (
          <>
            <DialogHeader step={2} stepCount={2} stepName={t('Send the invitations')}>
              <DialogTitle>{t('Invitations ready')}</DialogTitle>
              <DialogDescription>
                {results.some((r) => r.url)
                  ? t(
                      'This server doesn’t send email: pass each link on yourself. Links expire in 7 days.',
                    )
                  : t('They get an email and have 7 days to accept.')}
              </DialogDescription>
            </DialogHeader>
            <ul className="flex flex-col">
              {results.map((r) => (
                <li key={r.email} className="flex flex-col gap-1 border-t py-2 first:border-t-0">
                  <span className="flex flex-wrap items-center justify-between gap-2">
                    <span className="min-w-0 truncate text-body font-medium text-fg">
                      {r.email}
                    </span>
                    {r.error ? (
                      <span className="inline-flex items-center gap-1 text-callout text-danger">
                        <X aria-hidden="true" className="size-3.5" />
                        {t('Not invited')}
                      </span>
                    ) : r.url ? null : (
                      <span className="inline-flex items-center gap-1 text-callout text-success">
                        <Check aria-hidden="true" className="size-3.5" />
                        {t('Sent')}
                      </span>
                    )}
                  </span>
                  {r.error && <span className="text-callout text-fg-muted">{r.error}</span>}
                  {r.url && (
                    <CodeBlock
                      code={r.url}
                      label={t('Copy link for {email}', { email: r.email })}
                    />
                  )}
                </li>
              ))}
            </ul>
            {results.some((r) => r.url) && (
              <Banner tone="warning">
                {t(
                  'These links are shown only now. Accepting a copied link doesn’t confirm the person’s email address.',
                )}
              </Banner>
            )}
            <DialogFooter>
              <Button variant="primary" autoFocus onClick={done}>
                {t('Done')}
              </Button>
            </DialogFooter>
          </>
        ) : (
          <form onSubmit={submit} noValidate className="flex flex-col gap-5">
            <DialogHeader step={1} stepCount={2} stepName={t('Who and what role')}>
              <DialogTitle>{t('Invite people to {name}', { name: org.name })}</DialogTitle>
              <DialogDescription>{t('They get access once they accept.')}</DialogDescription>
            </DialogHeader>
            <div className="flex flex-col gap-1.5">
              <Label htmlFor={`${id}-emails`}>{t('Email addresses')}</Label>
              <div
                className={cn(
                  'flex min-h-(--control-h) flex-wrap items-center gap-1.5 rounded-md border border-border-input bg-card px-2 py-1 focus-within:border-ring',
                  tried && emailError && 'border-danger',
                )}
              >
                {emails.length > 0 && (
                  <ul aria-label={t('Addresses to invite')} className="contents">
                    {emails.map((e) => {
                      const bad = !EMAIL.test(e)
                      return (
                        <li
                          key={e}
                          className={cn(
                            'inline-flex max-w-full items-center gap-1 rounded-sm bg-muted py-0.5 pr-0.5 pl-2 text-callout text-fg',
                            bad && 'bg-danger-subtle text-danger',
                          )}
                        >
                          <span className="truncate">{e}</span>
                          {bad && <span className="sr-only"> {t('(not an email address)')}</span>}
                          <IconButton
                            label={t('Remove {name}', { name: e })}
                            tooltip={false}
                            size="icon-xs"
                            onClick={() => remove(e)}
                          >
                            <X aria-hidden="true" className="size-3" />
                          </IconButton>
                        </li>
                      )
                    })}
                  </ul>
                )}
                <input
                  ref={input}
                  id={`${id}-emails`}
                  type="email"
                  multiple
                  value={draft}
                  autoComplete="off"
                  spellCheck={false}
                  autoFocus
                  aria-invalid={tried && emailError ? true : undefined}
                  aria-describedby={tried && emailError ? errorId : `${id}-emails-help`}
                  onChange={(e) => {
                    const v = e.target.value
                    if (/[\s,;]/.test(v)) {
                      add(v)
                      setDraft('')
                    } else setDraft(v)
                  }}
                  onPaste={(e) => {
                    e.preventDefault()
                    add(`${draft} ${e.clipboardData.getData('text')}`)
                    setDraft('')
                  }}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && draft.trim()) {
                      e.preventDefault()
                      add(draft)
                      setDraft('')
                    } else if (e.key === 'Backspace' && !draft && emails.length) {
                      setEmails((l) => l.slice(0, -1))
                    }
                  }}
                  onBlur={() => {
                    add(draft)
                    setDraft('')
                  }}
                  className="min-h-8 min-w-40 flex-1 bg-transparent text-body text-fg outline-none"
                />
              </div>
              {tried && emailError ? (
                <p id={errorId} role="alert" className="text-callout text-danger">
                  {emailError}
                </p>
              ) : (
                <p id={`${id}-emails-help`} className="text-callout text-fg-muted">
                  {t('Paste a list or separate with commas. Up to {MAX_INVITES} at once.', {
                    MAX_INVITES,
                  })}
                </p>
              )}
            </div>
            <RoleSelect
              roles={roles.data}
              options={INVITE_ROLES}
              value={role}
              onChange={(r) => {
                setRole(r)
                if (!(r in SITE_GRANT_ROLE)) setScope('all')
              }}
              actorPerms={org.permissions}
            />
            {perSite && (
              <fieldset
                className="flex flex-col gap-2"
                aria-describedby={tried && sitesError ? `${id}-sites-err` : undefined}
              >
                <legend className="mb-2 text-headline text-fg">{t('Websites and apps')}</legend>
                <SegmentedControl
                  label={t('Websites and apps')}
                  className="self-start"
                  value={scope}
                  onValueChange={setScope}
                  options={[
                    { value: 'all', label: t('All websites and apps') },
                    { value: 'some', label: t('Choose websites and apps') },
                  ]}
                />
                {scope === 'some' && (
                  <div>
                    {orgSites.length === 0 && (
                      <p className="text-callout text-fg-muted">
                        {t('This organization has no websites or apps yet.')}
                      </p>
                    )}
                    {orgSites.map((s) => (
                      <CheckRow
                        key={s.id}
                        id={`${id}-site-${s.id}`}
                        label={s.name}
                        description={siteCaption(s)}
                        checked={siteIds.includes(s.id)}
                        onChange={(on) =>
                          setSiteIds((l) => (on ? [...l, s.id] : l.filter((x) => x !== s.id)))
                        }
                      />
                    ))}
                    {tried && sitesError && (
                      <p id={`${id}-sites-err`} role="alert" className="text-callout text-danger">
                        {sitesError}
                      </p>
                    )}
                  </div>
                )}
              </fieldset>
            )}
            {VISITOR_DATA_ROLES.includes(role) && (
              <SwitchRow
                bare
                id={`${id}-vd`}
                label={t('Visitor-level data')}
                description={t('Also see the visits log and visitor profiles. Off by default.')}
                checked={visitorData}
                onChange={setVisitorData}
              />
            )}
            <DialogFooter>
              <Button onClick={() => onClose(0)}>{t('Cancel')}</Button>
              <Button type="submit" variant="primary" loading={busy}>
                {emails.length > 1
                  ? t('Invite {length} people', { length: emails.length })
                  : t('Invite')}
              </Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  )
}
