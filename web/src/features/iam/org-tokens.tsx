import { useQueryClient } from '@tanstack/react-query'
import { AlertTriangle } from 'lucide-react'
import { useRef, useState } from 'react'
import { CollectionPage, FormPage, NoAccess } from '@/components/settings/page'
import { Badge } from '@/components/ui/badge'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type DataTableColumn, type SortState } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { RelTime } from '@/components/ui/rel-time'
import { formatDate } from '@/lib/format'
import { t } from '@/lib/i18n'
import {
  errorText,
  holds,
  revokeOrgToken,
  type Token,
  useCurrentOrg,
  useMe,
  useMembers,
  useOrgTokens,
  useServiceAccounts,
} from './api'
import { scopeSummary } from './tokens'

// Settings › Organization › Tokens: every token of the organization (members' personal tokens and service
// tokens), revocable by owners and admins (tokens:manage). Secrets are never shown.

const DAY = 86_400_000
type Kind = 'all' | 'personal' | 'service'

function Expires({ t: item }: { t: Token }) {
  if (!item.expires_at) return <span className="text-fg-muted">{t('Never')}</span>
  const left = (Date.parse(item.expires_at) - Date.now()) / DAY
  if (left < 0) return <Badge variant="danger">{t('Expired')}</Badge>
  if (left <= 14) {
    const days = Math.max(1, Math.ceil(left))
    return (
      <Badge variant="warning">
        <AlertTriangle aria-hidden="true" className="size-3" />
        {t('{count} days', { count: days })}
      </Badge>
    )
  }
  return <>{formatDate(item.expires_at)}</>
}

export function OrgTokensPane() {
  const org = useCurrentOrg()
  const me = useMe()
  const qc = useQueryClient()
  const perms = org?.permissions ?? []
  const can = holds(perms, 'tokens:manage')
  const tokens = useOrgTokens(org?.id, can)
  const members = useMembers(can && holds(perms, 'members:read') ? org?.id : undefined)
  const sas = useServiceAccounts(org?.id, can && holds(perms, 'service_accounts:manage'))
  const [kind, setKind] = useState<Kind>('all')
  const [search, setSearch] = useState('')
  const [revoking, setRevoking] = useState<Token>()
  const [sort, setSort] = useState<SortState>({ id: 'last_used', desc: true })
  const nextFocus = useRef<string>(undefined)

  if (!can)
    return (
      <FormPage title={t('All API tokens')}>
        <NoAccess
          pane={t('Token management')}
          reason={
            me.data?.credential_type === 'session'
              ? t('the owner or admin role')
              : t('a browser sign-in')
          }
          signIn={me.data?.credential_type !== 'session'}
        />
      </FormPage>
    )

  const owner = (item: Token): { name: string; meta: string } => {
    if (item.kind === 'personal') {
      const m = members.data?.find((x) => x.user_id === item.user_id)
      return m
        ? { name: m.name || m.email, meta: m.name ? m.email : t('Member') }
        : { name: `User #${item.user_id}`, meta: t('Member') }
    }
    if (item.legacy && !item.service_account_id)
      return { name: 'Organization', meta: t('Legacy token') }
    const sa = sas.data?.find((x) => x.id === item.service_account_id)
    return {
      name: sa?.name ?? t('Service account #{id}', { id: String(item.service_account_id) }),
      meta: t('Service account'),
    }
  }
  const all = tokens.data ?? []
  const needle = search.trim().toLowerCase()
  const rows = all.filter(
    (item) =>
      (kind === 'all' || item.kind === kind) &&
      (!needle ||
        `${item.name} ${item.display} ${owner(item).name} ${owner(item).meta}`
          .toLowerCase()
          .includes(needle)),
  )
  const count = (k: Kind) => all.filter((item) => k === 'all' || item.kind === k).length

  const columns: DataTableColumn<Token>[] = [
    {
      id: 'name',
      header: t('Token'),
      kind: 'dimension',
      value: (item) => item.name,
      title: (item) => `${item.name} (${item.display})`,
      render: (item) => (
        <span className="flex min-w-0 flex-col">
          <span className="flex items-center gap-2 truncate">
            {item.name}
            {item.legacy && <Badge>{t('Legacy')}</Badge>}
          </span>
          <span className="truncate font-mono text-callout text-fg-muted">{item.display}</span>
        </span>
      ),
    },
    {
      id: 'owner',
      header: t('Owner'),
      kind: 'metric',
      className: 'w-auto text-left',
      value: (item) => owner(item).name,
      render: (item) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate">{owner(item).name}</span>
          <span className="truncate text-callout font-normal text-fg-muted">
            {owner(item).meta}
          </span>
        </span>
      ),
    },
    {
      id: 'access',
      header: t('Access'),
      kind: 'metric',
      sortable: false,
      className: 'w-auto text-left max-lg:hidden',
      value: (item) => scopeSummary(item.scopes),
      render: (item) => (
        <span className="flex min-w-0 flex-col">
          <span className="truncate">{scopeSummary(item.scopes)}</span>
          <span className="truncate text-callout text-fg-muted">
            {item.site_ids?.length
              ? t('{count} websites and apps', { count: item.site_ids.length })
              : t('All websites and apps')}
          </span>
        </span>
      ),
    },
    {
      id: 'last_used',
      header: t('Last used'),
      kind: 'metric',
      className: 'w-32 text-left max-md:hidden',
      value: (item) => (item.last_used_at ? Date.parse(item.last_used_at) : 0),
      render: (item) => <RelTime iso={item.last_used_at} />,
    },
    {
      id: 'expires',
      header: t('Expires'),
      kind: 'metric',
      className: 'w-32 text-left',
      value: (item) => (item.expires_at ? Date.parse(item.expires_at) : Number.MAX_SAFE_INTEGER),
      render: (item) => <Expires t={item} />,
    },
  ]

  return (
    <CollectionPage<Kind>
      title={t('All API tokens')}
      lede={t(
        'Personal tokens of members and tokens of service accounts in {name}. Revoking one stops it immediately.',
        { name: org?.name ?? 'this organization' },
      )}
      search={{ value: search, onChange: setSearch, label: t('Find a token'), rows: all.length }}
      filter={{
        value: kind,
        onChange: setKind,
        label: t('Kind'),
        options: [
          { value: 'all', label: t('All'), count: count('all') },
          { value: 'personal', label: t('Personal'), count: count('personal') },
          { value: 'service', label: t('Service'), count: count('service') },
        ],
      }}
      footnote={t(
        'Members manage their own tokens under You › API tokens; service tokens live with their service account.',
      )}
    >
      <DataTable
        caption={t('API tokens of the organization')}
        columns={columns}
        rows={rows}
        rowId={(item) => String(item.id)}
        sort={sort}
        onSortChange={setSort}
        rowHeight="double"
        listRow={{
          secondary: (item) => owner(item).name,
          trailing: (item) => <Expires t={item} />,
        }}
        rowActions={[{ label: t('Revoke…'), destructive: true, onSelect: setRevoking }]}
        loading={tokens.isPending}
        loadingRows={4}
        error={tokens.isError ? errorText(tokens.error) : undefined}
        onRetry={() => void tokens.refetch()}
        empty={
          <EmptyState
            title={all.length ? t('No tokens match') : t('No API tokens in this organization')}
          >
            {all.length
              ? t('Clear the search or the filter.')
              : t('Members create personal tokens under You › API tokens.')}
          </EmptyState>
        }
      />
      <ConfirmDialog
        open={!!revoking}
        onOpenChange={(o) => !o && setRevoking(undefined)}
        onCloseAutoFocus={(e) => {
          // After a revoke the row is gone: focus the next one (or the previous when it was last).
          const id = nextFocus.current
          nextFocus.current = undefined
          const row = id && document.querySelector<HTMLElement>(`[data-row-id="${id}"]`)
          if (!row) return
          e.preventDefault()
          ;(row.tagName === 'LI' ? row.querySelector('button') : row)?.focus()
        }}
        title={t('Revoke “{name}”?', { name: revoking?.name })}
        description={t(
          '{name}’s scripts and apps using this token stop working immediately. This can’t be undone.',
          { name: revoking ? owner(revoking).name : '' },
        )}
        confirm={t('Revoke token')}
        onConfirm={async () => {
          if (!org || !revoking) return
          const row = document.querySelector(`[data-row-id="${revoking.id}"]`)
          await revokeOrgToken(org.id, revoking.id)
          const sibling = row?.nextElementSibling ?? row?.previousElementSibling
          nextFocus.current = sibling?.getAttribute('data-row-id') ?? undefined
          await qc.invalidateQueries({ queryKey: ['org', org.id, 'tokens'] })
        }}
      />
    </CollectionPage>
  )
}
