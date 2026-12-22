import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { CollectionPage, FormPage, NoAccess, SkeletonRows } from '@/components/settings/page'
import { usePaneAction } from '@/components/settings/pane-action'
import { rowEl, useRowFocus } from '@/components/settings/row-focus'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { RelTime } from '@/components/ui/rel-time'
import { keys } from '@/lib/api/keys'
import { t } from '@/lib/i18n'
import {
  createMyToken,
  errorText,
  type Me,
  revokeMyToken,
  type Token,
  useCurrentOrg,
  useMyTokens,
  usePolicy,
} from './api'
import { CreateTokenDialog, scopeSummary } from './tokens'
import {
  Expiry,
  ScopeChips,
  SIGN_IN,
  textCol,
  useSessionUser,
  useSiteText,
  useSort,
} from './you-common'

// ── API tokens (T3) ──────────────────────────────────────────────────────────────────────────

const TOKENS_LEDE = t('Tokens act as you. For CI and agents, use a service account.')

export function TokensPane() {
  const { me, ok, pending } = useSessionUser()
  if (pending)
    return (
      <CollectionPage title={t('API tokens')} lede={TOKENS_LEDE}>
        <SkeletonRows rows={2} />
      </CollectionPage>
    )
  if (!ok || !me)
    return (
      <FormPage title={t('API tokens')}>
        <NoAccess pane={t('Managing API tokens')} reason={SIGN_IN} signIn />
      </FormPage>
    )
  return <Tokens me={me} />
}

function Tokens({ me }: { me: Me }) {
  const qc = useQueryClient()
  const tokens = useMyTokens()
  const org = useCurrentOrg()
  const policy = usePolicy(org?.id)
  const siteText = useSiteText()
  const rows = useRowFocus()
  const sort = useSort('token')
  const [creating, setCreating] = useState(false)
  const [revoking, setRevoking] = useState<Token>()
  const canCreate = me.orgs.length > 0
  const multiOrg = me.orgs.length > 1
  const orgName = (id: number) =>
    me.orgs.find((o) => o.id === id)?.name ?? t('Organization {id}', { id })

  usePaneAction(canCreate, (a) => a === 'new' && setCreating(true))

  const create = canCreate && (
    <Button variant="primary" onClick={() => setCreating(true)}>
      {t('Create token')}
    </Button>
  )
  const columns: DataTableColumn<Token>[] = [
    {
      id: 'token',
      header: t('Token'),
      kind: 'dimension',
      value: (item) => item.name,
      title: (item) => item.name,
      render: (item) => (
        <>
          <span className="flex items-center gap-2 font-medium">
            <span className="truncate">{item.name}</span>
            {item.legacy && <Badge variant="warning">{t('Legacy')}</Badge>}
          </span>
          <span className="text-callout text-fg-muted">
            <span className="font-mono">{item.display}</span>
            {multiOrg && ` · ${orgName(item.org_id)}`}
          </span>
        </>
      ),
    },
    {
      id: 'scopes',
      header: t('Scopes'),
      kind: 'metric',
      sortable: false,
      value: (item) => item.scopes.join(' '),
      render: (item) => <ScopeChips scopes={item.scopes} />,
      className: textCol('w-56'),
    },
    {
      id: 'sites',
      header: t('Websites and apps'),
      kind: 'metric',
      value: (item) => siteText(item.site_ids),
      className: textCol('w-32 truncate'),
    },
    {
      id: 'used',
      header: t('Last used'),
      kind: 'metric',
      value: (item) => item.last_used_at ?? '',
      render: (item) => <RelTime iso={item.last_used_at} />,
      className: textCol('w-28'),
    },
    {
      id: 'expires',
      header: t('Expires'),
      kind: 'metric',
      value: (item) => item.expires_at ?? '9999',
      render: (item) => <Expiry iso={item.expires_at} />,
      className: textCol('w-28'),
    },
  ]

  return (
    <CollectionPage
      title={t('API tokens')}
      lede={TOKENS_LEDE}
      footnote={t(
        'A token never has more access than your role. Removing you from an organization revokes your tokens there.',
      )}
      empty={
        tokens.isSuccess &&
        tokens.data.length === 0 && <EmptyState size="page" title={t('No tokens yet')} />
      }
      action={create}
    >
      <div ref={rows.root}>
        <DataTable
          caption={t('Personal API tokens')}
          columns={columns}
          rows={tokens.data ?? []}
          rowId={(item) => String(item.id)}
          rowHeight="double"
          {...sort}
          loading={tokens.isPending}
          loadingRows={2}
          error={tokens.isError ? errorText(tokens.error) : undefined}
          onRetry={() => void tokens.refetch()}
          rowActions={[
            {
              label: t('Revoke…'),
              destructive: true,
              onSelect: (item) => {
                rows.mark(item.id)
                setRevoking(item)
              },
            },
          ]}
          listRow={{
            secondary: (item) => `${item.display} · ${scopeSummary(item.scopes)}`,
            trailing: (item) => <Expiry iso={item.expires_at} />,
          }}
          empty={<EmptyState title={t('No tokens yet')} />}
        />
      </div>
      <ConfirmDialog
        open={!!revoking}
        onOpenChange={(o) => !o && setRevoking(undefined)}
        onCloseAutoFocus={rows.restore}
        title={t('Revoke “{name}”?', { name: revoking?.name })}
        description={t(
          'Scripts and apps using this token stop working immediately. This can’t be undone.',
        )}
        confirm={t('Revoke token')}
        onConfirm={async () => {
          if (!revoking) return
          await revokeMyToken(revoking.id)
          rows.gone()
          await qc.invalidateQueries({ queryKey: keys.me('tokens') })
        }}
      />
      <CreateTokenDialog
        open={creating}
        onOpenChange={setCreating}
        title={t('Create a personal token')}
        orgs={me.orgs.map((o) => ({
          id: o.id,
          name: o.name,
          perms: o.permissions,
          // ponytail: the token limit of the current org only; the API enforces each org's own.
          maxDays: o.id === org?.id ? policy.data?.token_max_days : undefined,
        }))}
        create={async (orgId, item) => {
          const res = await createMyToken(orgId, item)
          await qc.invalidateQueries({ queryKey: keys.me('tokens') })
          return res
        }}
        focusAfter={(item) => rowEl(item.id)}
      />
    </CollectionPage>
  )
}
