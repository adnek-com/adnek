import { useQuery } from '@tanstack/react-query'
import { Navigate } from '@tanstack/react-router'
import { AlertTriangle, ShieldCheck } from 'lucide-react'
import { useId, useState } from 'react'
import { Badge } from '@/components/ui/badge'
import { Banner } from '@/components/ui/banner'
import { Button } from '@/components/ui/button'
import { CheckRow } from '@/components/ui/input'
import { SegmentedControl } from '@/components/ui/segmented-control'
import { ApiError, useSites } from '@/lib/api/client'
import { lower, t, tr } from '@/lib/i18n'
import { type ConsentDetails, errorText, getConsentDetails, PERMISSION_LABELS } from './api'
import { AuthLayout } from './auth-layout'
import { useDecideConsent } from './mutations'
import { toolsetLabels } from './tokens'

const SCOPE_TEXT: Record<string, { label: string; description: string }> = {
  'stats:read': {
    label: t('Read aggregated analytics'),
    description: t(
      'Reports and statistics of the chosen websites and apps. No data about single visitors.',
    ),
  },
  'sites:read': {
    label: t('See your websites and apps'),
    description: t('Names, domains and time zones.'),
  },
  'org:read': { label: t('See the organization'), description: t('Its name and your role.') },
  'visits:read': {
    label: t('Read visitor-level data'),
    description: t('Visits log and visitor profiles.'),
  },
  'config:write': {
    label: t('Edit configuration'),
    description: t('Create and change goals, funnels, segments, dashboards and annotations.'),
  },
}
export const scopeText = (s: string) =>
  SCOPE_TEXT[s] ?? { label: PERMISSION_LABELS[s] ?? s, description: '' }

const REASONS: Record<string, string> = {
  role: 'Your role here can’t connect apps.',
  mcp_disabled: t('An owner turned off connections for AI assistants.'),
  client_not_allowed: t('This app isn’t on the organization’s list of allowed apps.'),
  mfa_required: t(
    'This organization requires two-step verification. Turn it on in your account first.',
  ),
  sso_required: t('This organization requires single sign-on. Sign in with it first.'),
  no_scopes: t('None of the requested access is available to you here.'),
}

/**
 * OAuth consent at /oauth/consent?<authorize query>. Shows who asks and where the
 * code goes, binds the grant to one organization, sites and a duration; write and visitor-level
 * access start unticked. Framing is blocked by CSP frame-ancestors 'none'.
 */
export function ConsentPage({ query }: { query: string }) {
  const details = useQuery({
    queryKey: ['oauth-consent', query],
    queryFn: () => getConsentDetails(query),
    retry: false,
    staleTime: Number.POSITIVE_INFINITY,
  })
  const e = details.error
  if (e instanceof ApiError && e.status === 401) {
    return <Navigate to="/login" search={{ redirect: `/oauth/consent?${query}` }} replace />
  }
  if (e) {
    return (
      <AuthLayout title={t('This connection can’t continue')}>
        <Banner tone="danger">{errorText(e)}</Banner>
        <p className="mt-4 text-body text-fg-muted">
          {t('Start the connection again from the app. Nothing was shared.')}
        </p>
      </AuthLayout>
    )
  }
  if (!details.data) return <AuthLayout title={t('Connect an app')}>{null}</AuthLayout>
  return <ConsentForm query={query} d={details.data} />
}

export function ConsentForm({ query, d }: { query: string; d: ConsentDetails }) {
  const id = useId()
  const sites = useSites()
  const firstAvailable = d.orgs.find((o) => o.available)
  const [orgId, setOrgId] = useState(firstAvailable?.id)
  const org = d.orgs.find((o) => o.id === orgId)
  const requested = d.scopes.map((s) => s.scope)
  const defaults = d.scopes.filter((s) => s.default).map((s) => s.scope)
  const [scopes, setScopes] = useState<string[]>(defaults)
  const offered = requested.filter((s) => org?.scopes.includes(s))
  const chosen = scopes.filter((s) => offered.includes(s))
  const [siteMode, setSiteMode] = useState<'all' | 'selected'>('all')
  const [siteIds, setSiteIds] = useState<number[]>([])
  const [days, setDays] = useState(d.default_duration_days)
  const [toolsets, setToolsets] = useState<string[]>([])
  const mcp = d.resource.endsWith('/mcp') // toolsets narrow MCP connections only
  const [busy, setBusy] = useState<'allow' | 'deny'>()
  const [error, setError] = useState<string>()
  const orgSites = (sites.data ?? []).filter((s) => s.org_id === orgId)
  const c = d.client

  const decideConsent = useDecideConsent()

  async function decide(approve: boolean) {
    if (approve && chosen.length === 0) {
      setError(t('Choose at least one kind of access, or deny.'))
      return
    }
    if (approve && siteMode === 'selected' && siteIds.length === 0) {
      setError(t('Choose at least one website or app, or allow all.'))
      return
    }
    setBusy(approve ? 'allow' : 'deny')
    setError(undefined)
    try {
      const { redirect_to } = await decideConsent({
        request: query,
        approve,
        org_id: orgId ?? 0,
        scopes: approve ? chosen : [],
        site_ids: siteMode === 'selected' ? siteIds : null,
        duration_days: days,
        toolsets: mcp && toolsets.length ? toolsets : undefined,
      })
      window.location.assign(redirect_to)
    } catch (err) {
      setError(errorText(err))
      setBusy(undefined)
    }
  }

  const toggle = <T,>(l: T[], v: T, on: boolean) => (on ? [...l, v] : l.filter((x) => x !== v))
  return (
    <AuthLayout
      title={t('Connect {name}', { name: c.name })}
      wide
      subtitle={t('{name} asks for access to your adnek data.', { name: c.name })}
    >
      <div className="flex flex-col gap-5">
        <section aria-label={t('App')} className="flex items-start gap-3">
          <span
            aria-hidden="true"
            className="flex size-10 shrink-0 items-center justify-center rounded-lg bg-selected text-title2 text-fg"
          >
            {c.name.charAt(0).toUpperCase()}
          </span>
          <div className="flex min-w-0 flex-col gap-1">
            <p className="flex flex-wrap items-center gap-2 text-body font-medium text-fg">
              {c.name}
              {c.verified_host ? (
                <Badge variant="success">
                  <ShieldCheck aria-hidden="true" />
                  {c.verified_host}
                </Badge>
              ) : (
                <Badge variant="warning">{t('Unverified (dynamically registered)')}</Badge>
              )}
            </p>
            <p className="text-callout text-fg-muted">
              {tr('After you decide, you go back to {strong}', {
                strong: (
                  <strong className="font-mono font-medium text-fg">{c.redirect_host}</strong>
                ),
              })}
            </p>
          </div>
        </section>
        {c.localhost_only && (
          <Banner tone="warning">
            {t(
              'This app runs on your computer ({redirect_host}). Only approve if you started this connection yourself, on this computer.',
              { redirect_host: c.redirect_host },
            )}
          </Banner>
        )}

        {d.orgs.length > 1 ? (
          <fieldset className="flex flex-col gap-1">
            <legend className="mb-1 text-headline text-fg">{t('Organization')}</legend>
            {d.orgs.map((o) => (
              <label
                key={o.id}
                className="flex min-h-11 cursor-pointer items-start gap-3 py-2 has-disabled:cursor-not-allowed has-disabled:opacity-50"
              >
                <input
                  type="radio"
                  name={`${id}-org`}
                  checked={orgId === o.id}
                  disabled={!o.available}
                  onChange={() => {
                    setOrgId(o.id)
                    setSiteIds([])
                  }}
                  aria-describedby={o.reason ? `${id}-org-${o.id}` : undefined}
                  className="mt-1 size-4 accent-(--primary)"
                />
                <span className="flex flex-col">
                  <span className="text-body text-fg">{o.name}</span>
                  {o.reason && (
                    <span id={`${id}-org-${o.id}`} className="text-callout text-fg-muted">
                      {REASONS[o.reason] ?? o.reason}
                    </span>
                  )}
                </span>
              </label>
            ))}
          </fieldset>
        ) : (
          d.orgs[0] && (
            <p className="text-body text-fg">
              {tr('Organization: {strong}', {
                strong: <strong className="font-medium">{d.orgs[0].name}</strong>,
              })}
            </p>
          )
        )}

        {!firstAvailable ? (
          <Banner tone="warning">
            {d.orgs.length === 1 && d.orgs[0]?.reason
              ? REASONS[d.orgs[0].reason]
              : t('None of your organizations can connect this app.')}{' '}
            {t('Ask an owner, or deny the request.')}
          </Banner>
        ) : (
          <>
            <fieldset>
              <legend className="text-headline text-fg">{t('Access')}</legend>
              {offered.map((s) => {
                const item = scopeText(s)
                const visitor = s === 'visits:read'
                return (
                  <CheckRow
                    key={s}
                    id={`${id}-${s}`}
                    label={
                      <>
                        {item.label}
                        {visitor && (
                          <AlertTriangle
                            aria-hidden="true"
                            className="ml-1.5 inline size-3.5 text-warning-subtle-fg"
                          />
                        )}
                      </>
                    }
                    description={
                      visitor
                        ? t('{description} This data goes to {name} and its AI provider.', {
                            description: item.description,
                            name: c.name,
                          })
                        : item.description
                    }
                    checked={scopes.includes(s)}
                    onChange={(on) => setScopes((l) => toggle(l, s, on))}
                  />
                )
              })}
              {requested.length > offered.length && (
                <p className="text-callout text-fg-muted">
                  {t('Not available to you here: {map}.', {
                    map: requested
                      .filter((s) => !offered.includes(s))
                      .map((s) => lower(scopeText(s).label))
                      .join(', '),
                  })}
                </p>
              )}
            </fieldset>

            <fieldset className="flex flex-col gap-2">
              <legend className="mb-2 text-headline text-fg">{t('Websites and apps')}</legend>
              <SegmentedControl
                label={t('Websites and apps')}
                value={siteMode}
                onValueChange={setSiteMode}
                options={[
                  { value: 'all', label: t('All websites and apps I can access') },
                  { value: 'selected', label: t('Selected websites and apps') },
                ]}
              />
              {siteMode === 'selected' &&
                orgSites.map((s) => (
                  <CheckRow
                    key={s.id}
                    id={`${id}-site-${s.id}`}
                    label={s.name}
                    description={s.domain}
                    checked={siteIds.includes(s.id)}
                    onChange={(on) => setSiteIds((l) => toggle(l, s.id, on))}
                  />
                ))}
            </fieldset>

            {mcp && (
              <fieldset>
                <legend className="text-headline text-fg">{t('Tools')}</legend>
                <p className="text-callout text-fg-muted">
                  {t('None ticked: {name} can use all tools the access above allows.', {
                    name: c.name,
                  })}
                </p>
                {toolsetLabels().map(([ts, label]) => (
                  <CheckRow
                    key={ts}
                    id={`${id}-ts-${ts}`}
                    label={label}
                    checked={toolsets.includes(ts)}
                    onChange={(on) => setToolsets((l) => toggle(l, ts, on))}
                  />
                ))}
              </fieldset>
            )}

            <fieldset className="flex flex-col gap-2">
              <legend className="mb-2 text-headline text-fg">{t('Stay connected for')}</legend>
              <SegmentedControl
                label={t('Stay connected for')}
                value={String(days)}
                onValueChange={(v) => setDays(Number(v))}
                options={d.durations_days.map((n) => ({
                  value: String(n),
                  label: t('{count} days', { count: n }),
                }))}
              />
            </fieldset>
          </>
        )}

        {error && <Banner tone="danger">{error}</Banner>}
        <div className="flex flex-wrap justify-end gap-3 border-t pt-4">
          <Button loading={busy === 'deny'} disabled={!!busy} onClick={() => void decide(false)}>
            {t('Deny')}
          </Button>
          {firstAvailable && (
            <Button
              variant="primary"
              loading={busy === 'allow'}
              disabled={!!busy}
              onClick={() => void decide(true)}
            >
              {t('Allow access')}
            </Button>
          )}
        </div>
        <p className="text-callout text-fg-muted">
          {t('You can disconnect {name} at any time under Settings › Connected apps.', {
            name: c.name,
          })}
        </p>
      </div>
    </AuthLayout>
  )
}
