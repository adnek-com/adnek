import { useQueryClient } from '@tanstack/react-query'
import { Link, useNavigate, useRouterState } from '@tanstack/react-router'
import { AlertTriangle, Check, UserPlus, X } from 'lucide-react'
import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import {
  Aside,
  CollectionPage,
  DangerButton,
  FactList,
  FormPage,
  Group,
  NoAccess,
  Row,
  Value,
} from '@/components/settings/page'
import { type DirtyGroup, GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { ShowOnce } from '@/components/settings/show-once'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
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
  Sheet,
  SheetContent,
} from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Field, Input, Label } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { Select } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { toast } from '@/components/ui/toast'
import { Tooltip } from '@/components/ui/tooltip'
import { siteCaption } from '@/features/sites/group'
import { useSites } from '@/lib/api/client'
import { lower, t } from '@/lib/i18n'
import { useMediaQuery } from '@/lib/media'
import { cn } from '@/lib/utils'
import { canSupervise } from './agent-wizard'
import {
  type CreatedToken,
  canAssign,
  createInvitation,
  createServiceAccount,
  createServiceToken,
  deleteServiceAccount,
  errorText,
  holds,
  type Invitation,
  type Member,
  type MeOrg,
  ORG_ROLES,
  type OrgRole,
  type Policy,
  type RoleInfo,
  removeMember,
  removeSiteGrant,
  resendInvitation,
  revokeInvitation,
  revokeServiceToken,
  roleLabel,
  type SaKind,
  type SaRole,
  type ServiceAccount,
  SITE_ROLES,
  type SiteGrant,
  setSiteGrant,
  type Token,
  updateMember,
  updatePolicy,
  updateServiceAccount,
  useCurrentOrg,
  useInvitations,
  useMe,
  useMembers,
  useOrgTokens,
  usePolicy,
  useRoles,
  useServiceAccounts,
  useServiceAccountTokens,
} from './api'
import { CheckRow, ConfirmDialog, formatDate, RelTime, SwitchRow } from './common'
import { ReauthGate } from './reauth-dialog'
import { RoleSelect } from './role-picker'
import { ShowOnceSecret, scopeSummary, TokenForm, TokenList } from './tokens'

// settings.md §7 Organization: Members (T3, invitations as rows), Service accounts (T3 + inspector
// sheet), Security policies (T2 form groups + SaveBar).

/** Roles whose org-level visitor data add-on can be switched (§3.1). */
const VISITOR_DATA_ROLES = ['analyst', 'viewer']
const SITE_ROLE_LABEL: Record<string, string> = {
  site_admin: t('Admin'),
  analyst: t('Analyst'),
  viewer: t('Viewer'),
}
const DAY = 86_400_000

const article = (word: string) => (/^[aeiou]/i.test(word) ? 'an' : 'a')

function useOrg() {
  const org = useCurrentOrg()
  const me = useMe().data
  return {
    org,
    perms: org?.permissions ?? [],
    me,
    session: me?.credential_type === 'session',
  }
}

/** Focuses a row by id once it is rendered (after create: the new row; after delete: the next). */
function focusRow(id: string, tries = 30) {
  const el = document.querySelector<HTMLElement>(`[data-row-id="${id}"]`)
  const target = el?.tagName === 'LI' ? el.querySelector<HTMLElement>('button, [tabindex]') : el
  if (target) target.focus()
  else if (tries > 0) requestAnimationFrame(() => focusRow(id, tries - 1))
}

/**
 * Focus return for dialogs opened from a row menu (the menu trigger is gone by then): the row in
 * `ref`, else Radix's default.
 */
function useReturnFocus() {
  const ref = useRef<string>(undefined)
  const restore = (e: Event) => {
    const id = ref.current
    if (!id) return
    e.preventDefault()
    focusRow(id)
  }
  return { ref, restore }
}

/** The displayed row after `id` (or before it when it was last): focus after a delete. */
const neighbour = (id: string) => {
  const row = document.querySelector(`[data-row-id="${id}"]`)
  return (
    (row?.nextElementSibling ?? row?.previousElementSibling)?.getAttribute('data-row-id') ??
    undefined
  )
}

/** ?status= and ?action= of the settings route (settings.md §2.2, ⌘K actions). */
function useSettingsSearch() {
  return useRouterState({
    select: (s) => s.location.search as { status?: string; action?: string },
  })
}

function NoOrgAccess({ pane, session }: { pane: string; session: boolean }) {
  return (
    <FormPage title={pane}>
      <NoAccess
        pane={pane}
        reason={session ? t('the admin or owner role') : t('a browser sign-in')}
        signIn={!session}
      >
        {pane === 'Members' ? t('Members are visible to admins and owners.') : undefined}
      </NoAccess>
    </FormPage>
  )
}

/** Commit-per-control text ("✓ On" / "⚠ Off"): never colour alone. */
function TwoStep({ on }: { on: boolean }) {
  return on ? (
    <span className="inline-flex items-center gap-1 text-success">
      <Check aria-hidden="true" className="size-3.5" />
      {t('On')}
    </span>
  ) : (
    <span className="inline-flex items-center gap-1 text-warning-subtle-fg dark:text-warning">
      <AlertTriangle aria-hidden="true" className="size-3.5" />
      {t('Off')}
    </span>
  )
}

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
  const siteName = (id: number) => orgSites.find((s) => s.id === id)?.name ?? `Site ${id}`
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
        <span tabIndex={0} className="underline decoration-border-input decoration-dotted">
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
      lede={t(
        'People in {name} and what they can see. Roles apply to every website and app unless access is limited to single ones.',
        { name: org?.name ?? 'this organization' },
      )}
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
      footnote={t(
        'Role changes apply immediately and can be undone for 10 seconds. Disabling or removing a person signs them out everywhere.',
      )}
    >
      <p aria-live="polite" className="sr-only">
        {live}
      </p>
      <DataTable
        caption={t('Members of {name}', { name: org?.name ?? 'the organization' })}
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
            <EmptyState title={t('No open invitations.')} />
          ) : (
            <EmptyState title={t('No one matches.')}>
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
        if (self) await qc.invalidateQueries({ queryKey: ['me'] })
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
                          <button
                            type="button"
                            aria-label={t('Remove {name}', { name: e })}
                            onClick={() => remove(e)}
                            className="hit-area inline-flex size-5 items-center justify-center rounded-sm hover:bg-selected"
                          >
                            <X aria-hidden="true" className="size-3" />
                          </button>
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

// ── Service accounts ─────────────────────────────────────────────────────────────────────────

const SA_ROLES: SaRole[] = ['admin', 'analyst', 'viewer', 'member']
const SA_KINDS: { value: SaKind; label: string }[] = [
  { value: 'integration', label: t('Integration') },
  { value: 'agent', label: t('Agent') },
  { value: 'ci', label: 'CI' },
]
const kindLabel = (k: string) =>
  SA_KINDS.find((x) => x.value === k)?.label ?? (k === 'legacy' ? t('Legacy') : k)

/** The permissions a service account holds (its role + visitor data), for its token form. */
function saPerms(sa: Pick<ServiceAccount, 'role' | 'visitor_data'>, roles?: RoleInfo[]): string[] {
  const r = roles?.find((x) => x.id === sa.role)
  return r ? [...r.permissions, ...(sa.visitor_data ? r.visitor_data_adds : [])] : []
}

type SaStatus = 'active' | 'disabled'

export function ServiceAccountsPane() {
  const { org, perms, me, session } = useOrg()
  const can = holds(perms, 'service_accounts:manage')
  const canTokens = holds(perms, 'tokens:manage')
  const list = useServiceAccounts(org?.id, can)
  // Token counts and last use come from the org token list (tokens:manage); else the columns go.
  const tokens = useOrgTokens(org?.id, can && canTokens)
  const [status, setStatus] = useState<SaStatus>('active')
  const [query, setQuery] = useState('')
  const [creating, setCreating] = useState(false)
  const [openId, setOpenId] = useState<number>()
  const focus = useReturnFocus()
  const [sort, setSort] = useState<SortState>({ id: 'account', desc: false })

  if (me && (!org || !can)) return <NoOrgAccess pane={t('Service accounts')} session={session} />

  const all = list.data ?? []
  const anyDisabled = all.some((s) => s.disabled)
  const needle = query.trim().toLowerCase()
  const rows = all.filter(
    (s) =>
      (!anyDisabled || (status === 'disabled') === s.disabled) &&
      (!needle || `${s.name} ${s.description}`.toLowerCase().includes(needle)),
  )
  const tokensOf = (sa: ServiceAccount) =>
    (tokens.data ?? []).filter((item) => item.service_account_id === sa.id)
  const lastUsed = (sa: ServiceAccount) =>
    tokensOf(sa).reduce<string | null>(
      (max, item) =>
        item.last_used_at && (!max || item.last_used_at > max) ? item.last_used_at : max,
      null,
    )
  const current = all.find((s) => s.id === openId)

  const columns: DataTableColumn<ServiceAccount>[] = [
    {
      id: 'account',
      header: t('Account'),
      kind: 'dimension',
      value: (s) => s.name.toLowerCase(),
      title: (s) => s.name,
      render: (s) => (
        <>
          <span className="flex min-w-0 items-center gap-2 font-medium text-fg">
            <span className="truncate">{s.name}</span>
            {s.kind === 'legacy' && <Badge>{t('Legacy')}</Badge>}
            {s.disabled && <Badge>{t('Disabled')}</Badge>}
          </span>
          <span className="text-callout text-fg-muted max-md:hidden">{s.description}</span>
        </>
      ),
    },
    {
      id: 'kind',
      header: t('Kind'),
      kind: 'metric',
      className: 'w-32 text-left',
      value: (s) => kindLabel(s.kind),
      render: (s) => <span className="font-normal text-fg">{kindLabel(s.kind)}</span>,
    },
    {
      id: 'role',
      header: t('Role'),
      kind: 'metric',
      className: 'w-28 text-left',
      value: (s) => roleLabel(s.role),
      render: (s) => <span className="text-fg">{roleLabel(s.role)}</span>,
    },
    ...(canTokens
      ? ([
          {
            id: 'tokens',
            header: t('Tokens'),
            kind: 'metric',
            className: 'w-20',
            value: (s) => tokensOf(s).length,
          },
          {
            id: 'last',
            header: t('Last used'),
            kind: 'metric',
            className: 'w-32 text-left',
            value: (s) => Date.parse(lastUsed(s) ?? '') || 0,
            render: (s) => <RelTime iso={lastUsed(s)} never={t('Never')} />,
          },
        ] satisfies DataTableColumn<ServiceAccount>[])
      : []),
  ]

  return (
    <CollectionPage<SaStatus>
      title={t('Service accounts')}
      lede={t(
        'Non-human members for CI, integrations and AI agents. They never sign in; they use service tokens.',
      )}
      action={
        <Button
          variant="primary"
          onClick={() => {
            focus.ref.current = undefined
            setCreating(true)
          }}
        >
          {t('Create service account')}
        </Button>
      }
      search={{
        value: query,
        onChange: setQuery,
        label: t('Find a service account'),
        rows: all.length,
      }}
      filter={
        anyDisabled
          ? {
              value: status,
              onChange: setStatus,
              options: [
                {
                  value: 'active',
                  label: t('Active'),
                  count: all.filter((s) => !s.disabled).length,
                },
                {
                  value: 'disabled',
                  label: t('Disabled'),
                  count: all.filter((s) => s.disabled).length,
                },
              ],
            }
          : undefined
      }
      footnote={t(
        'A service account’s tokens never get more than its role. Disable it to pause every token at once.',
      )}
      sheet={
        org &&
        current && (
          <ServiceAccountSheet
            key={current.id}
            org={org}
            sa={current}
            onClose={() => {
              focus.ref.current = `sa-${current.id}`
              setOpenId(undefined)
            }}
            onDeleted={() => {
              focus.ref.current = neighbour(`sa-${current.id}`)
              setOpenId(undefined)
            }}
            onCloseAutoFocus={focus.restore}
          />
        )
      }
    >
      <DataTable
        caption={t('Service accounts of {name}', { name: org?.name ?? 'the organization' })}
        columns={columns}
        rows={rows}
        rowId={(s) => `sa-${s.id}`}
        sort={sort}
        onSortChange={setSort}
        rowHeight="double"
        chevron
        selectedId={current ? `sa-${current.id}` : undefined}
        onRowActivate={(s) => setOpenId(s.id)}
        listRow={{ secondary: (s) => `${kindLabel(s.kind)} · ${roleLabel(s.role)}` }}
        loading={list.isPending}
        loadingRows={3}
        error={
          list.isError
            ? t('Couldn’t load service accounts. {errorText}', { errorText: errorText(list.error) })
            : undefined
        }
        onRetry={() => void list.refetch()}
        empty={
          all.length ? (
            <EmptyState title={t('No service accounts match.')}>
              {t('Clear the search or the filter.')}
            </EmptyState>
          ) : (
            <EmptyState title={t('No service accounts yet')}>
              {t('Create one per integration, so you can revoke them one by one.')}
            </EmptyState>
          )
        }
      />
      {org && creating && (
        <CreateServiceAccountDialog
          org={org}
          onClose={(id) => {
            if (id !== undefined) {
              focus.ref.current = `sa-${id}`
              setStatus('active')
              setQuery('')
            }
            setCreating(false)
          }}
          onCloseAutoFocus={focus.restore}
        />
      )}
    </CollectionPage>
  )
}

/**
 * Create service account (settings.md §7): 1 the account → 2 "Create a token" (optional) → 3 the
 * token, shown once. One dialog throughout; step-up happens inside it.
 */
function CreateServiceAccountDialog({
  org,
  onClose,
  onCloseAutoFocus,
}: {
  org: MeOrg
  /** `id`: the created account (its row gets focus). */
  onClose: (id?: number) => void
  onCloseAutoFocus: (e: Event) => void
}) {
  const qc = useQueryClient()
  const roles = useRoles()
  const policy = usePolicy(org.id)
  const id = useId()
  const [name, setName] = useState('')
  const [description, setDescription] = useState('')
  const [kind, setKind] = useState<SaKind>('integration')
  const [role, setRole] = useState<string>('viewer')
  const [visitorData, setVisitorData] = useState(false)
  const [tried, setTried] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const [sa, setSa] = useState<ServiceAccount>()
  const [token, setToken] = useState<CreatedToken>()

  async function submit(e: FormEvent) {
    e.preventDefault()
    setTried(true)
    if (!name.trim()) return
    setBusy(true)
    setError(undefined)
    try {
      const made = await createServiceAccount(org.id, {
        name: name.trim(),
        description: description.trim() || undefined,
        kind,
        role: role as SaRole,
        visitor_data: VISITOR_DATA_ROLES.includes(role) ? visitorData : undefined,
      })
      await qc.invalidateQueries({ queryKey: ['org', org.id, 'service-accounts'] })
      setSa(made)
    } catch (err) {
      setError(errorText(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(o) => !o && !token && onClose(sa?.id)}>
      <DialogContent size="md" fullScreen hideClose={!!token} onCloseAutoFocus={onCloseAutoFocus}>
        <ReauthGate>
          {sa && token ? (
            <ShowOnce
              secret={token.token}
              step={3}
              stepCount={3}
              description={t('“{name}” can {scopeSummary} as {name2}, {value}.', {
                name: token.name,
                scopeSummary: lower(scopeSummary(token.scopes)),
                name2: sa.name,
                value: token.expires_at
                  ? `until ${formatDate(token.expires_at)}`
                  : 'with no expiry',
              })}
              usage={
                <>
                  {t('Use it as')}{' '}
                  <code className="font-mono">
                    Authorization: Bearer {token.token.slice(0, 5)}…
                  </code>
                </>
              }
              onDone={() => onClose(sa.id)}
            />
          ) : sa ? (
            <TokenForm
              service
              step={2}
              stepCount={3}
              title={t('Create a token for {name}', { name: sa.name })}
              description={t('Optional. You can also create tokens later in the service account.')}
              orgs={[
                {
                  id: org.id,
                  name: org.name,
                  perms: saPerms(sa, roles.data),
                  maxDays: policy.data?.token_max_days,
                  allowNever: policy.data?.allow_non_expiring_tokens,
                },
              ]}
              onCancel={() => onClose(sa.id)}
              create={async (_, item) => {
                setToken(await createServiceToken(org.id, sa.id, item))
                await qc.invalidateQueries({ queryKey: ['org', org.id] })
              }}
            />
          ) : (
            <form onSubmit={submit} noValidate className="flex flex-col gap-5">
              <DialogHeader step={1} stepCount={3}>
                <DialogTitle>{t('Create a service account')}</DialogTitle>
                <DialogDescription>
                  {t(
                    'A non-human member of {name} for CI, integrations or AI agents. Its tokens never get more than its role.',
                    { name: org.name },
                  )}
                </DialogDescription>
              </DialogHeader>
              {error && <Banner tone="danger">{error}</Banner>}
              <Field
                label={t('Name')}
                error={
                  tried && !name.trim()
                    ? t('Name it after its job, e.g. “GitHub deploys”.')
                    : undefined
                }
              >
                <Input
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  maxLength={100}
                  autoFocus
                />
              </Field>
              <Field label={t('Description')} helper={t('Optional. Who owns it, where it runs.')}>
                <Input
                  value={description}
                  onChange={(e) => setDescription(e.target.value)}
                  maxLength={500}
                />
              </Field>
              <Field label={t('Kind')}>
                <Select
                  value={kind}
                  onValueChange={(v) => setKind(v as SaKind)}
                  // Agents are connected under AI access (supervisor, group, networks).
                  options={SA_KINDS.filter((k) => k.value !== 'agent')}
                />
              </Field>
              <RoleSelect
                roles={roles.data}
                options={SA_ROLES}
                value={role}
                onChange={setRole}
                actorPerms={org.permissions}
              />
              {VISITOR_DATA_ROLES.includes(role) && (
                <CheckRow
                  id={`${id}-vd`}
                  label={t('Visitor-level data')}
                  description={t('Its tokens may read the visits log and visitor profiles.')}
                  checked={visitorData}
                  onChange={setVisitorData}
                />
              )}
              <DialogFooter>
                <Button onClick={() => onClose()}>{t('Cancel')}</Button>
                <Button type="submit" variant="primary" loading={busy}>
                  {t('Create service account')}
                </Button>
              </DialogFooter>
            </form>
          )}
        </ReauthGate>
      </DialogContent>
    </Dialog>
  )
}

/**
 * The inspector sheet (docks from 96rem): details, tokens (create and revoke as in-sheet steps),
 * Disable/Enable with Undo, and Delete confirmed in the footer (never a stacked modal).
 */
function ServiceAccountSheet({
  org,
  sa,
  onClose,
  onDeleted,
  onCloseAutoFocus,
}: {
  org: MeOrg
  sa: ServiceAccount
  onClose: () => void
  onDeleted: () => void
  onCloseAutoFocus: (e: Event) => void
}) {
  const qc = useQueryClient()
  const roles = useRoles()
  const tokens = useServiceAccountTokens(org.id, sa.id)
  const policy = usePolicy(org.id)
  const [mode, setMode] = useState<'view' | 'token' | CreatedToken>('view')
  const [revoking, setRevoking] = useState<Token>()
  const [confirming, setConfirming] = useState(false)
  const [busy, setBusy] = useState<'status' | 'delete' | 'revoke'>()
  const [error, setError] = useState<string>()
  const deleteButton = useRef<HTMLButtonElement>(null)
  const createButton = useRef<HTMLButtonElement>(null)
  const promptId = useId()
  const secret = typeof mode === 'object'
  const refresh = () => qc.invalidateQueries({ queryKey: ['org', org.id, 'service-accounts'] })

  async function setDisabled(disabled: boolean, undo = false) {
    setBusy('status')
    setError(undefined)
    try {
      await updateServiceAccount(org.id, sa.id, { disabled })
      await refresh()
      toast({
        title: `${sa.name} ${disabled ? 'disabled' : 'enabled'}`,
        description: disabled ? t('Its tokens stop working until you enable it.') : undefined,
        tone: 'success',
        action: undo
          ? undefined
          : { label: t('Undo'), onClick: () => void setDisabled(!disabled, true) },
      })
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(undefined)
    }
  }

  /** Back from the revoke step: focus a token's Revoke button, else Create token (§5.2). */
  function focusToken(id?: number, tries = 30) {
    const el =
      id !== undefined
        ? document.querySelector<HTMLElement>(`[data-token-id="${id}"]`)
        : sa.disabled
          ? deleteButton.current
          : createButton.current
    if (el) el.focus()
    else if (tries > 0) requestAnimationFrame(() => focusToken(id, tries - 1))
  }

  function cancelRevoke() {
    const id = revoking?.id
    setRevoking(undefined)
    setError(undefined)
    focusToken(id)
  }

  async function revokeToken(item: Token) {
    const list = tokens.data ?? []
    const i = list.findIndex((x) => x.id === item.id)
    const next = list[i + 1] ?? list[i - 1]
    setBusy('revoke')
    setError(undefined)
    try {
      await revokeServiceToken(org.id, sa.id, item.id)
      await qc.invalidateQueries({ queryKey: ['org', org.id] })
      setRevoking(undefined)
      toast({ title: t('“{name}” revoked', { name: item.name }), tone: 'success' })
      focusToken(next?.id)
    } catch (e) {
      setError(errorText(e))
    } finally {
      setBusy(undefined)
    }
  }

  async function remove() {
    setBusy('delete')
    setError(undefined)
    try {
      await deleteServiceAccount(org.id, sa.id)
      toast({ title: `${sa.name} deleted`, tone: 'success' })
      onDeleted()
      await refresh()
    } catch (e) {
      setError(errorText(e))
      setBusy(undefined)
    }
  }

  return (
    // While the secret shows, only its Done closes (ShowOnce handles Esc); in the revoke step Esc
    // and ✕ go back to the details.
    <Sheet
      open
      onOpenChange={(o) => {
        if (o || secret || busy === 'revoke') return
        if (revoking) cancelRevoke()
        else onClose()
      }}
    >
      <SheetContent aria-describedby={undefined} onCloseAutoFocus={onCloseAutoFocus}>
        <ReauthGate>
          {secret ? (
            <ShowOnceSecret token={mode} onDone={() => setMode('view')} />
          ) : revoking ? (
            <>
              <DialogHeader id={`${promptId}-revoke`}>
                <DialogTitle>{t('Revoke “{name}”?', { name: revoking.name })}</DialogTitle>
                <p className="text-callout text-fg-muted">
                  {t(
                    'Scripts and apps using this token stop working immediately. This can’t be undone.',
                  )}
                </p>
              </DialogHeader>
              <p className="text-callout text-fg-muted">
                <span className="font-mono">{revoking.display}</span> ·{' '}
                {scopeSummary(revoking.scopes)}
              </p>
              {error && <Banner tone="danger">{error}</Banner>}
              <DialogFooter>
                <Button autoFocus aria-describedby={`${promptId}-revoke`} onClick={cancelRevoke}>
                  {t('Cancel')}
                </Button>
                <Button
                  variant="danger"
                  loading={busy === 'revoke'}
                  onClick={() => void revokeToken(revoking)}
                >
                  {t('Revoke token')}
                </Button>
              </DialogFooter>
            </>
          ) : mode === 'token' ? (
            <TokenForm
              service
              title={t('New token for {name}', { name: sa.name })}
              description={t('A service token (adks_) acts as this service account.')}
              orgs={[
                {
                  id: org.id,
                  name: org.name,
                  perms: saPerms(sa, roles.data),
                  // Agents' tokens live at most 90 days (MCP concept §5), or never if an owner or
                  // admin says so, whatever the org policy (§12.8); other tokens follow the policy.
                  maxDays:
                    sa.kind === 'agent'
                      ? Math.min(90, policy.data?.token_max_days ?? 90)
                      : policy.data?.token_max_days,
                  allowNever:
                    sa.kind === 'agent'
                      ? ['owner', 'admin'].includes(org.role)
                      : policy.data?.allow_non_expiring_tokens,
                },
              ]}
              onCancel={() => setMode('view')}
              create={async (_, item) => {
                setMode(await createServiceToken(org.id, sa.id, item))
                await qc.invalidateQueries({ queryKey: ['org', org.id] })
              }}
            />
          ) : (
            <>
              <DialogHeader>
                <DialogTitle>{sa.name}</DialogTitle>
                <DialogDescription>
                  {kindLabel(sa.kind)} · {roleLabel(sa.role)}
                  {sa.visitor_data ? t(' with visitor data') : ''}{' '}
                  {t('· created {created_at}', { created_at: formatDate(sa.created_at) })}
                </DialogDescription>
              </DialogHeader>
              {sa.description && <p className="text-body text-fg">{sa.description}</p>}
              {sa.disabled && (
                <Banner tone="warning">{t('Disabled: its tokens don’t work.')}</Banner>
              )}
              {error && <Banner tone="danger">{error}</Banner>}
              <section aria-labelledby={`${promptId}-tokens`} className="flex flex-col gap-2">
                <div className="flex items-center justify-between gap-3">
                  <h3 id={`${promptId}-tokens`} className="text-headline text-fg">
                    {t('Tokens')}
                  </h3>
                  <Button
                    ref={createButton}
                    size="sm"
                    disabled={sa.disabled}
                    onClick={() => setMode('token')}
                  >
                    {t('Create token')}
                  </Button>
                </div>
                <div className="rounded-lg border bg-card">
                  {tokens.isPending ? (
                    <Skeleton className="m-4 h-4 w-40" />
                  ) : (
                    <TokenList
                      tokens={tokens.data ?? []}
                      empty={t('No tokens yet.')}
                      onRevoke={(item) => {
                        setError(undefined)
                        setRevoking(item)
                      }}
                    />
                  )}
                </div>
              </section>
              <DialogFooter>
                {confirming ? (
                  <>
                    <p id={promptId} className="mr-auto text-callout text-fg">
                      {t(
                        'Delete {name}? Its tokens stop working immediately. This can’t be undone.',
                        { name: sa.name },
                      )}
                    </p>
                    <Button
                      autoFocus
                      aria-describedby={promptId}
                      onClick={() => {
                        setConfirming(false)
                        requestAnimationFrame(() => deleteButton.current?.focus())
                      }}
                    >
                      {t('Cancel')}
                    </Button>
                    <Button
                      variant="danger"
                      loading={busy === 'delete'}
                      onClick={() => void remove()}
                    >
                      {t('Delete service account')}
                    </Button>
                  </>
                ) : (
                  <>
                    <DangerButton
                      ref={deleteButton}
                      className="mr-auto"
                      onClick={() => setConfirming(true)}
                    >
                      {t('Delete…')}
                    </DangerButton>
                    <Button
                      loading={busy === 'status'}
                      onClick={() => void setDisabled(!sa.disabled)}
                    >
                      {sa.disabled ? t('Enable') : t('Disable')}
                    </Button>
                  </>
                )}
              </DialogFooter>
            </>
          )}
        </ReauthGate>
      </SheetContent>
    </Sheet>
  )
}

// ── Security policies (T2, settings.md §7) ───────────────────────────────────────────────────

const LIMITS = {
  session_idle_minutes: [15, 43200],
  session_max_hours: [1, 720],
  token_max_days: [1, 3650],
} as const
type NumberKey = keyof typeof LIMITS
const outOfRange = (k: NumberKey, v: number) =>
  !Number.isInteger(v) || v < LIMITS[k][0] || v > LIMITS[k][1]

export function PoliciesPane() {
  const { org, perms, me, session } = useOrg()
  const policy = usePolicy(org?.id)
  if (me && (!org || !holds(perms, 'members:manage')))
    return <NoOrgAccess pane={t('Security policies')} session={session} />
  if (!org || !policy.data) {
    return (
      <FormPage
        title={t('Security policies')}
        banner={
          policy.isError && (
            <Banner tone="danger">
              {t('Couldn’t load the security policies. {errorText}', {
                errorText: errorText(policy.error),
              })}
              <button type="button" className="underline" onClick={() => void policy.refetch()}>
                {t('Try again')}
              </button>
            </Banner>
          )
        }
      >
        {!policy.isError &&
          [t('Sign-in'), t('Tokens'), t('AI and MCP')].map((item) => (
            <Group key={item} title={item}>
              <Row label="">
                <Skeleton className="h-4 w-full" />
              </Row>
            </Group>
          ))}
      </FormPage>
    )
  }
  return <PolicyForm org={org} saved={policy.data} />
}

/** One form group of the policies; its save PUTs the whole policy with this group's fields. */
function usePolicyGroup<K extends keyof Policy>(
  name: string,
  keys: K[],
  saved: Policy,
  persist: (fields: Partial<Policy>) => Promise<boolean>,
) {
  const pick = (p: Policy) => Object.fromEntries(keys.map((k) => [k, p[k]])) as Pick<Policy, K>
  const [form, setForm] = useState(() => pick(saved))
  const [saving, setSaving] = useState(false)
  const set = (p: Partial<Pick<Policy, K>>) => setForm((f) => ({ ...f, ...p }))
  const group = useDirtyGroup(name, {
    dirty: keys.some((k) => JSON.stringify(form[k]) !== JSON.stringify(saved[k])), // arrays by value
    invalid: keys.some(
      (k) => k in LIMITS && outOfRange(k as NumberKey, form[k] as unknown as number),
    ),
    saving,
    onSave: async () => {
      setSaving(true)
      await persist(form)
      setSaving(false)
    },
    onDiscard: () => setForm(pick(saved)),
  })
  return { form, set, group }
}

function NumberRow({
  id,
  label,
  description,
  unit,
  field,
  value,
  onChange,
  readOnly,
}: {
  id: string
  label: string
  description: string
  unit: string
  field: NumberKey
  value: number
  onChange: (v: number) => void
  readOnly: boolean
}) {
  const [min, max] = LIMITS[field]
  const bad = outOfRange(field, value)
  return (
    <Row
      label={label}
      htmlFor={readOnly ? undefined : id}
      description={
        bad && !readOnly ? (
          <span id={`${id}-err`} className="text-danger">
            {t('Enter a whole number from {min} to {max}.', { min, max })}
          </span>
        ) : (
          description
        )
      }
    >
      {readOnly ? (
        <Value>
          {value} {unit}
        </Value>
      ) : (
        <span className="flex shrink-0 items-center gap-2">
          <Input
            id={id}
            type="number"
            inputMode="numeric"
            min={min}
            max={max}
            step={1}
            value={Number.isNaN(value) ? '' : value}
            onChange={(e) => onChange(e.target.value === '' ? Number.NaN : Number(e.target.value))}
            aria-invalid={bad || undefined}
            aria-describedby={bad ? `${id}-err` : undefined}
            className="w-24 text-right tabular-nums"
          />
          <span className="w-16 text-callout text-fg-muted">{unit}</span>
        </span>
      )}
    </Row>
  )
}

function PolicySwitch({
  id,
  label,
  description,
  checked,
  onChange,
  readOnly,
}: {
  id: string
  label: string
  description: string
  checked: boolean
  onChange: (v: boolean) => void
  readOnly: boolean
}) {
  return readOnly ? (
    <Row label={label} description={description}>
      <Value>{checked ? t('On') : t('Off')}</Value>
    </Row>
  ) : (
    <SwitchRow
      id={id}
      label={label}
      description={description}
      checked={checked}
      onChange={onChange}
    />
  )
}

function PolicyForm({ org, saved }: { org: MeOrg; saved: Policy }) {
  const qc = useQueryClient()
  const me = useMe().data
  const canEdit = holds(org.permissions, 'security:manage')
  const readOnly = !canEdit
  const members = useMembers(holds(org.permissions, 'members:read') ? org.id : undefined)
  const [error, setError] = useState<string>()
  const key = ['org', org.id, 'policies']
  // Saves run one after another, each on the latest stored policy (Save all → no lost fields).
  const queue = useRef<Promise<unknown>>(Promise.resolve())
  const persist = (fields: Partial<Policy>) => {
    const run = queue.current.then(async () => {
      setError(undefined)
      try {
        const cur = qc.getQueryData<Policy>(key) ?? saved
        qc.setQueryData(key, await updatePolicy(org.id, { ...cur, ...fields }))
        toast({ title: t('Changes saved'), tone: 'success' })
        return true
      } catch (e) {
        setError(errorText(e))
        return false
      }
    })
    queue.current = run
    return run
  }
  const signIn = usePolicyGroup(
    t('Sign-in'),
    ['mfa_required', 'session_idle_minutes', 'session_max_hours'],
    saved,
    persist,
  )
  const tokens = usePolicyGroup(
    t('Tokens'),
    ['token_max_days', 'allow_non_expiring_tokens'],
    saved,
    persist,
  )
  const ai = usePolicyGroup(
    t('AI and MCP'),
    ['mcp_enabled', 'mcp_scope_ceiling', 'mcp_deny_classes'],
    saved,
    persist,
  )
  const active = (members.data ?? []).filter((m) => !m.disabled)
  const without = active.filter((m) => !m.mfa)
  const selfWithout = me?.user && !me.user.totp && !me.user.passkeys

  const actions = (g: DirtyGroup) => canEdit && <GroupSaveActions group={g} />

  return (
    <FormPage
      title={t('Security policies')}
      lede={t('Rules for everyone in {name}. Changes apply to each member’s next request.', {
        name: org.name,
      })}
      readOnly={readOnly}
      banner={error && <Banner tone="danger">{error}</Banner>}
      aside={
        members.data && (
          <Aside title={t('Who is affected')}>
            <FactList
              facts={[
                { label: t('Members'), value: active.length },
                { label: t('With 2-step verification'), value: active.length - without.length },
                { label: t('Without 2-step verification'), value: without.length },
              ]}
            />
            <p className="text-callout text-fg-muted">
              {without.length
                ? t(
                    '{count} members without 2-step verification would have to set it up at next sign-in when it is required.',
                    { count: without.length },
                  )
                : t('Every member has 2-step verification.')}{' '}
              <Link to="/settings/$pane" params={{ pane: 'members' }} className="underline">
                {t('See members')}
              </Link>
            </p>
          </Aside>
        )
      }
    >
      <Group title={t('Sign-in')}>
        <PolicySwitch
          id="policy-mfa"
          label={t('Require 2-step verification')}
          description={t(
            'Members need a passkey or an authenticator app. Their API tokens stop working until they set one up.',
          )}
          checked={signIn.form.mfa_required}
          onChange={(v) => signIn.set({ mfa_required: v })}
          readOnly={readOnly}
        />
        {signIn.form.mfa_required && !saved.mfa_required && selfWithout && (
          <div className="border-t px-(--card-p) py-3">
            <Banner tone="warning">
              {t(
                'You have no second factor yourself. Set one up under Sign-in & security first, or you lose access when you save.',
              )}
            </Banner>
          </div>
        )}
        <NumberRow
          id="policy-idle"
          field="session_idle_minutes"
          label={t('Sign out after inactivity')}
          description={t('For this organization only.')}
          unit={t('minutes')}
          value={signIn.form.session_idle_minutes}
          onChange={(v) => signIn.set({ session_idle_minutes: v })}
          readOnly={readOnly}
        />
        <NumberRow
          id="policy-max"
          field="session_max_hours"
          label={t('Sign in again after')}
          description={t('Even when active.')}
          unit={t('hours')}
          value={signIn.form.session_max_hours}
          onChange={(v) => signIn.set({ session_max_hours: v })}
          readOnly={readOnly}
        />
        {actions(signIn.group)}
      </Group>
      <Group title={t('Tokens')}>
        <NumberRow
          id="policy-token-days"
          field="token_max_days"
          label={t('Longest token lifetime')}
          description={t('New tokens can’t be valid for longer.')}
          unit={t('days')}
          value={tokens.form.token_max_days}
          onChange={(v) => tokens.set({ token_max_days: v })}
          readOnly={readOnly}
        />
        <PolicySwitch
          id="policy-never"
          label={t('Allow tokens that never expire')}
          description={t('Off is safer: expiring tokens limit the damage of a leak.')}
          checked={tokens.form.allow_non_expiring_tokens}
          onChange={(v) => tokens.set({ allow_non_expiring_tokens: v })}
          readOnly={readOnly}
        />
        {actions(tokens.group)}
      </Group>
      <Group title={t('AI and MCP')}>
        <PolicySwitch
          id="policy-mcp"
          label={t('Allow MCP connections')}
          description={t(
            'AI assistants like Claude can connect, with a member’s consent or an API token. Off: no MCP access at all.',
          )}
          checked={ai.form.mcp_enabled}
          onChange={(v) => ai.set({ mcp_enabled: v })}
          readOnly={readOnly}
        />
        <McpCeiling
          value={ai.form.mcp_scope_ceiling ?? []}
          onChange={(mcp_scope_ceiling) => ai.set({ mcp_scope_ceiling })}
          readOnly={readOnly}
        />
        <McpDenyClasses
          value={ai.form.mcp_deny_classes ?? []}
          onChange={(mcp_deny_classes) => ai.set({ mcp_deny_classes })}
          readOnly={readOnly}
        />
        {actions(ai.group)}
      </Group>
    </FormPage>
  )
}

/** Areas of the MCP scope ceiling in the order shown; a tick adds the area's permissions, untick removes them. */
const MCP_AREAS = [
  { id: 'reports', perms: ['stats:read'] },
  { id: 'visitors', perms: ['visits:read'] },
  { id: 'config', perms: ['config:write'] },
  { id: 'sites', perms: ['sites:create', 'sites:manage'] },
  { id: 'delete', perms: ['sites:delete'] },
  { id: 'alerts', perms: ['alerts:write'] },
  { id: 'org', perms: ['members:read', 'audit:read'] },
  { id: 'invite', perms: ['members:invite'] },
] as const
const MCP_ORDER: string[] = MCP_AREAS.flatMap((a) => a.perms)

/** The org's MCP scope ceiling as one tick per area. Visitor data includes reports (visits:read covers stats:read). */
function McpCeiling({
  value,
  onChange,
  readOnly,
}: {
  value: string[]
  onChange: (v: string[]) => void
  readOnly: boolean
}) {
  const text: Record<(typeof MCP_AREAS)[number]['id'], [string, string]> = {
    reports: [t('Reports'), t('Aggregated reports, goals, funnels and insights.')],
    visitors: [
      t('Visitor data'),
      t('Visits log, visitor profiles and recordings. They reach the AI provider of the client.'),
    ],
    config: [t('Configuration'), t('Goals, funnels, segments, dashboards and annotations.')],
    sites: [t('Set up websites and apps'), t('Add websites and apps and change their settings.')],
    delete: [
      t('Delete websites and apps'),
      t(
        'Move websites and apps to the trash (restorable for 30 days), always after an approval in adnek.',
      ),
    ],
    alerts: [t('Alerts & webhooks'), t('Alerts, scheduled reports and webhooks send data out.')],
    org: [t('Organization state'), t('Members and the audit log.')],
    invite: [
      t('Invite members'),
      t(
        'Ask for people to be invited, always after an approval in adnek, which then sends the email.',
      ),
    ],
  }
  const has = (p: string) =>
    value.includes(p) || (p === 'stats:read' && value.includes('visits:read'))
  const set = (perms: readonly string[], on: boolean) => {
    const next = on ? [...value, ...perms] : value.filter((p) => !perms.includes(p))
    const rank = (p: string) => (MCP_ORDER.includes(p) ? MCP_ORDER.indexOf(p) : MCP_ORDER.length)
    onChange([...new Set(next)].sort((a, b) => rank(a) - rank(b)))
  }
  const label = t('What AI clients may do')
  const description = t(
    'The most any MCP connection may do, through a member’s consent or an API token. Consents and tokens can only narrow it.',
  )
  if (readOnly) {
    const on = MCP_AREAS.filter((a) => a.perms.every(has)).map((a) => text[a.id][0])
    return (
      <Row label={label} description={description}>
        <Value>{on.length ? on.join(', ') : t('Nothing')}</Value>
      </Row>
    )
  }
  return (
    <Row label={label} description={description} stacked>
      <div className="flex flex-col">
        {MCP_AREAS.map((a) => (
          <CheckRow
            key={a.id}
            id={`policy-mcp-${a.id}`}
            label={text[a.id][0]}
            description={text[a.id][1]}
            checked={a.perms.every(has)}
            disabled={a.id === 'reports' && value.includes('visits:read')}
            onChange={(on) =>
              set(a.id === 'visitors' && on ? ['stats:read', ...a.perms] : a.perms, on)
            }
          />
        ))}
      </div>
    </Row>
  )
}

/** Data classes the org can keep from every MCP client (mcp_deny_classes); visitor data is the ceiling's tick. */
const MCP_DENY = ['commerce', 'error_text'] as const

/** The org's denied data classes as one tick per class: ticked = no AI client reads it. */
function McpDenyClasses({
  value,
  onChange,
  readOnly,
}: {
  value: string[]
  onChange: (v: string[]) => void
  readOnly: boolean
}) {
  const text: Record<(typeof MCP_DENY)[number], [string, string]> = {
    commerce: [t('Commerce data'), t('Orders, revenue, refunds, products and subscriptions.')],
    error_text: [t('Error texts'), t('Error messages, stack traces, error types and routes.')],
  }
  const label = t('Keep from AI clients')
  const description = t(
    'These data stay out of every MCP connection, even reports that include them. API tokens can keep more out.',
  )
  if (readOnly) {
    const on = MCP_DENY.filter((c) => value.includes(c)).map((c) => text[c][0])
    return (
      <Row label={label} description={description}>
        <Value>{on.length ? on.join(', ') : t('Nothing')}</Value>
      </Row>
    )
  }
  return (
    <Row label={label} description={description} stacked>
      <div className="flex flex-col">
        {MCP_DENY.map((c) => (
          <CheckRow
            key={c}
            id={`policy-mcp-deny-${c}`}
            label={text[c][0]}
            description={text[c][1]}
            checked={value.includes(c)}
            onChange={(on) =>
              onChange(on ? [...new Set([...value, c])].sort() : value.filter((v) => v !== c))
            }
          />
        ))}
      </div>
    </Row>
  )
}
