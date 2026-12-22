import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { CollectionPage, FormPage, NoAccess, SkeletonRows } from '@/components/settings/page'
import { useRowFocus } from '@/components/settings/row-focus'
import { Badge } from '@/components/ui/badge'
import { ConfirmDialog } from '@/components/ui/confirm-dialog'
import { DataTable, type DataTableColumn } from '@/components/ui/data-table'
import { EmptyState } from '@/components/ui/empty-state'
import { RelTime } from '@/components/ui/rel-time'
import { keys } from '@/lib/api/keys'
import { t } from '@/lib/i18n'
import { errorText, type Me, type OAuthGrant, revokeMyOAuthGrant, useMyOAuthGrants } from './api'
import { scopeSummary } from './tokens'
import {
  Expiry,
  ScopeChips,
  SIGN_IN,
  textCol,
  useSessionUser,
  useSiteText,
  useSort,
} from './you-common'

// ── Connected apps (T3, OAuth grants) ────────────────────────────────────────────────────────

const APPS_LEDE = t('Apps you allowed to act as you, such as AI assistants.')

export function AppsPane() {
  const { me, ok, pending } = useSessionUser()
  if (pending)
    return (
      <CollectionPage title={t('Connected apps')} lede={APPS_LEDE}>
        <SkeletonRows rows={2} />
      </CollectionPage>
    )
  if (!ok || !me)
    return (
      <FormPage title={t('Connected apps')}>
        <NoAccess pane={t('Managing connected apps')} reason={SIGN_IN} signIn />
      </FormPage>
    )
  return <Apps me={me} />
}

const access = (g: OAuthGrant) => (/\/mcp\/?$/.test(g.resource) ? 'MCP' : 'REST API')

function Apps({ me }: { me: Me }) {
  const qc = useQueryClient()
  const grants = useMyOAuthGrants()
  const siteText = useSiteText()
  const rows = useRowFocus()
  const sort = useSort('app')
  const [target, setTarget] = useState<OAuthGrant>()
  const multiOrg = me.orgs.length > 1
  const host = (g: OAuthGrant) =>
    g.registration === 'dcr' ? (
      <Badge variant="warning">{t('Unverified app')}</Badge>
    ) : (
      g.client_host
    )
  const columns: DataTableColumn<OAuthGrant>[] = [
    {
      id: 'app',
      header: t('App'),
      kind: 'dimension',
      value: (g) => g.client_name,
      title: (g) => g.client_name,
      render: (g) => (
        <>
          <span className="flex items-center gap-2 font-medium">
            {g.logo_uri && (
              <img
                src={g.logo_uri}
                alt=""
                referrerPolicy="no-referrer"
                className="size-5 shrink-0 rounded-sm"
              />
            )}
            <span className="truncate">{g.client_name}</span>
          </span>
          <span className="text-callout text-fg-muted">
            {host(g)}
            {multiOrg && ` · ${g.org_name}`}
          </span>
        </>
      ),
    },
    {
      id: 'access',
      header: t('Access'),
      kind: 'metric',
      value: access,
      className: textCol('w-24'),
    },
    {
      id: 'scopes',
      header: t('Scopes'),
      kind: 'metric',
      sortable: false,
      value: (g) => g.scopes.join(' '),
      render: (g) => <ScopeChips scopes={g.scopes} />,
      className: textCol('w-56'),
    },
    {
      id: 'sites',
      header: t('Websites and apps'),
      kind: 'metric',
      value: (g) => siteText(g.site_ids, t('All your websites and apps')),
      className: textCol('w-32 truncate'),
    },
    {
      id: 'used',
      header: t('Last used'),
      kind: 'metric',
      value: (g) => g.last_used_at ?? '',
      render: (g) => <RelTime iso={g.last_used_at} />,
      className: textCol('w-28'),
    },
    {
      id: 'expires',
      header: t('Expires'),
      kind: 'metric',
      value: (g) => g.expires_at,
      render: (g) => <Expiry iso={g.expires_at} />,
      className: textCol('w-28'),
    },
  ]
  return (
    <CollectionPage title={t('Connected apps')} lede={APPS_LEDE}>
      <div ref={rows.root}>
        <DataTable
          caption={t('Connected apps')}
          columns={columns}
          rows={grants.data ?? []}
          rowId={(g) => String(g.id)}
          rowHeight="double"
          {...sort}
          loading={grants.isPending}
          loadingRows={2}
          error={grants.isError ? errorText(grants.error) : undefined}
          onRetry={() => void grants.refetch()}
          rowActions={[
            {
              label: t('Disconnect…'),
              destructive: true,
              onSelect: (g) => {
                rows.mark(g.id)
                setTarget(g)
              },
            },
          ]}
          listRow={{
            secondary: (g) => `${access(g)} · ${scopeSummary(g.scopes)}`,
            trailing: (g) => <RelTime iso={g.last_used_at} />,
          }}
          empty={
            <EmptyState title={t('No connected apps')}>
              {t('When an MCP client like Claude asks for access, it appears here.')}
            </EmptyState>
          }
        />
      </div>
      <ConfirmDialog
        open={!!target}
        onOpenChange={(o) => !o && setTarget(undefined)}
        onCloseAutoFocus={rows.restore}
        title={t('Disconnect {client_name}?', { client_name: target?.client_name })}
        description={t('It will need your approval again to use {org_name}.', {
          org_name: target?.org_name ?? t('your organization'),
        })}
        confirm={t('Disconnect')}
        onConfirm={async () => {
          if (!target) return
          await revokeMyOAuthGrant(target.id)
          rows.gone()
          await qc.invalidateQueries({ queryKey: keys.me('oauth-grants') })
        }}
      />
    </CollectionPage>
  )
}
