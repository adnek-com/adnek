import { Check, X } from 'lucide-react'
import type * as React from 'react'
import { useState } from 'react'
import { EditRow } from '@/components/settings/edit-row'
import { Group, Row, Value } from '@/components/settings/page'
import { GroupSaveActions, useDirtyGroup } from '@/components/settings/save-bar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code-block'
import { Input } from '@/components/ui/input'
import { SwitchRow } from '@/components/ui/switch'
import { toast } from '@/components/ui/toast'
import {
  normalizeDomain,
  type TrackingHostCheck,
  type TrackingSetup,
  useCheckTrackingHost,
  useTrackingSetup,
  useUpdateSite,
  useVerifyTrackingHost,
} from '@/features/sites/sites-api'
import { ApiError, type Site } from '@/lib/api/client'
import { t, tr } from '@/lib/i18n'

/**
 * Where a site's browsers load adnek.js from and send events to (docs/tracking/multi-domain.md): the tracking host
 * once it is verified, else this instance.
 */
export const trackingOrigin = (
  site: Pick<Site, 'tracking_host' | 'tracking_host_verified'>,
  fallback = window.location.origin,
) =>
  site.tracking_host && site.tracking_host_verified ? `https://${site.tracking_host}` : fallback

/** A suggestion for the input: analytics.<site domain without www.>. */
const suggestion = (domain: string) => `analytics.${domain.replace(/^www\./, '')}`

/** The DNS records to create: A/AAAA per configured public IP, or a placeholder naming the admin host. */
export function dnsRecords(host: string, ips: string[], adminHost: string): string {
  if (ips.length === 0)
    return `${host}.  A     <IPv4 address of ${adminHost}>\n${host}.  AAAA  <IPv6 address of ${adminHost}, if it has one>`
  return ips.map((ip) => `${host}.  ${ip.includes(':') ? 'AAAA' : 'A   '}  ${ip}`).join('\n')
}

/**
 * Site › Tracking & snippets, tracking domain (settings.md §7): the host is an edit-in-place form group, DNS and
 * the check a read-only group with one action, strict mode a commit-per-control switch, then the data flow.
 */
export function TrackingDomain({ site, canManage }: { site: Site; canManage: boolean }) {
  const setup = useTrackingSetup(site.id).data
  const adminHost = setup?.admin_host || window.location.hostname
  const host = site.tracking_host
  return (
    <>
      <HostForm site={site} canManage={canManage} adminHost={adminHost}>
        <Strict site={site} canManage={canManage} adminHost={adminHost} />
      </HostForm>
      {host && setup && (
        <Ownership site={site} setup={setup} canManage={canManage} adminHost={adminHost} />
      )}
      {host && (
        <Group
          title={t('DNS and certificate')}
          footer={t(
            'Use A/AAAA records, not a CNAME to another company’s domain: with such a CNAME the data would pass through a third party. The certificate is issued automatically on the first HTTPS request.',
          )}
        >
          <Row label={t('Create at the DNS provider of {host}', { host })} stacked>
            <CodeBlock
              code={dnsRecords(host, setup?.public_ips ?? [], adminHost)}
              label={t('Copy DNS records')}
            />
          </Row>
          {canManage && <CheckRow site={site} host={host} verified={site.tracking_host_verified} />}
        </Group>
      )}
      <DataFlow site={site} adminHost={adminHost} csp={setup?.csp} />
    </>
  )
}

/** The host (edit-in-place form) and, as its second row, the strict switch (v3 §2.2: no one-row sections). */
function HostForm({
  site,
  canManage,
  adminHost,
  children,
}: {
  site: Site
  canManage: boolean
  adminHost: string
  children: React.ReactNode
}) {
  const save = useUpdateSite(site.id)
  const stored = site.tracking_host
  const [value, setValue] = useState(stored)
  const typed = value.trim()
  const normalized = typed ? normalizeDomain(typed) : ''
  const edited = canManage && typed !== stored
  const clientError =
    normalized === null
      ? t('“{typed}” is not a host name. Enter it like {suggestion}.', {
          typed,
          suggestion: suggestion(site.domain),
        })
      : normalized === adminHost
        ? t('{adminHost} is this adnek instance. Use a subdomain of {domain}’s domain.', {
            adminHost,
            domain: site.domain,
          })
        : undefined
  const serverError =
    save.error instanceof ApiError && (save.error.status === 409 || save.error.status === 422)
      ? save.error.message
      : undefined
  const error = clientError ?? serverError

  function submit() {
    save.mutate(
      { tracking_host: normalized ?? '' },
      {
        onSuccess: (s) => {
          setValue(s.tracking_host)
          toast({
            title: s.tracking_host
              ? t('Tracking domain {tracking_host} saved', { tracking_host: s.tracking_host })
              : t('Tracking domain removed'),
            description: !s.tracking_host
              ? undefined
              : s.tracking_host_verified
                ? t('Create the DNS records below, then check.')
                : t('Add the TXT record below and verify it, then create the DNS records.'),
            tone: 'success',
          })
        },
        onError: () =>
          setTimeout(() =>
            document.querySelector<HTMLElement>('#tracking-domain [aria-invalid="true"]')?.focus(),
          ),
      },
    )
  }
  const group = useDirtyGroup(t('Tracking domain'), {
    dirty: edited,
    onSave: submit,
    onDiscard: () => {
      save.reset()
      setValue(stored)
    },
    saving: save.isPending,
    invalid: Boolean(clientError),
  })

  return (
    <Group
      id="tracking-domain"
      title={t('Tracking domain')}
      footer={t(
        'A subdomain of {domain}’s own domain that points at this adnek instance. Browsers then load adnek.js from it and send events to it, so tracking stays first-party. Empty: {adminHost}.',
        { domain: site.domain, adminHost },
      )}
    >
      {canManage ? (
        <>
          <EditRow
            label={t('Tracking domain')}
            helper={
              normalized && normalized !== typed
                ? t('Saved as {normalized}', { normalized })
                : t('e.g. {example}', { example: suggestion(site.domain) })
            }
            error={error}
            edited={edited}
          >
            <Input
              value={value}
              onChange={(e) => {
                save.reset()
                setValue(e.target.value)
              }}
              placeholder={suggestion(site.domain)}
              inputMode="url"
              autoComplete="off"
              autoCapitalize="off"
              spellCheck={false}
            />
          </EditRow>
          <GroupSaveActions group={group} />
        </>
      ) : (
        <Row label={t('Tracking domain')}>
          <Value>{stored || t('None ({adminHost})', { adminHost })}</Value>
        </Row>
      )}
      {children}
    </Group>
  )
}

/**
 * Domain ownership (GAP-1): a new tracking domain is pending until its DNS TXT record proves the organization controls
 * it. Status badge, the record to copy and the Verify action; the server also re-checks in the background.
 */
function Ownership({
  site,
  setup,
  canManage,
  adminHost,
}: {
  site: Site
  setup: TrackingSetup
  canManage: boolean
  adminHost: string
}) {
  const verify = useVerifyTrackingHost(site.id)
  const host = site.tracking_host
  const verified = site.tracking_host_verified
  return (
    <Group
      title={t('Domain ownership')}
      footer={
        verified
          ? undefined
          : t(
              'Until {host} is verified, the snippet loads from {adminHost}. adnek also looks for the record in the background for 7 days.',
              { host, adminHost },
            )
      }
    >
      <Row label={host}>
        <Badge variant={verified ? 'success' : 'warning'}>
          {verified ? t('Verified') : t('Not verified yet')}
        </Badge>
      </Row>
      {!verified && setup.record_name && (
        <Row label={t('Add this TXT record at your DNS provider, then verify.')} stacked>
          <CodeBlock
            code={`${setup.record_name}  TXT  "${setup.record_value}"`}
            label={t('Copy record')}
          />
        </Row>
      )}
      {!verified && canManage && (
        <>
          <Row
            label={t('Verify ownership')}
            description={t('Looks up the TXT record from the server.')}
          >
            <Button
              onClick={() =>
                verify.mutate(undefined, {
                  onSuccess: () =>
                    toast({
                      title: t('Tracking domain {host} verified', { host }),
                      tone: 'success',
                    }),
                })
              }
              loading={verify.isPending}
            >
              {t('Verify')}
            </Button>
          </Row>
          <div role="status" aria-live="polite" className="contents">
            {verify.error && (
              <p className="border-t px-(--card-p) py-2 text-callout text-danger">
                {verify.error.message}
              </p>
            )}
          </div>
        </>
      )}
    </Group>
  )
}

const STEPS = [
  ['dns', 'DNS'],
  ['tls', t('HTTPS certificate')],
  ['instance', t('Reaches this instance')],
] as const

function CheckRow({ site, host, verified }: { site: Site; host: string; verified: boolean }) {
  const check = useCheckTrackingHost(site.id)
  const res: TrackingHostCheck | undefined = check.data?.host === host ? check.data : undefined
  return (
    <>
      <Row
        label={t('Check the setup')}
        description={
          verified
            ? t('Looks up {host} and requests {url} from the server.', {
                host,
                url: `https://${host}/healthz`,
              })
            : t('Verify the ownership of {host} first: until then it is not served.', { host })
        }
      >
        <Button onClick={() => check.mutate()} loading={check.isPending} disabled={!verified}>
          {t('Check')}
        </Button>
      </Row>
      <div role="status" aria-live="polite" className="contents">
        {check.error && (
          <p className="border-t px-(--card-p) py-2 text-callout text-danger">
            {check.error.message}
          </p>
        )}
        {res && (
          <ul
            className="flex flex-col gap-1.5 border-t px-(--card-p) py-3"
            aria-label={t('Check results')}
          >
            {STEPS.map(([key, label]) => {
              const step = res[key]
              return (
                <li key={key} className="flex items-start gap-2 text-callout">
                  {step.ok ? (
                    <Check aria-hidden="true" className="mt-0.5 size-3.5 shrink-0 text-success" />
                  ) : (
                    <X aria-hidden="true" className="mt-0.5 size-3.5 shrink-0 text-danger" />
                  )}
                  <span>
                    <span className="font-medium text-fg">
                      {label}: {step.ok ? 'OK' : t('Not OK')}.
                    </span>{' '}
                    <span className="text-fg-muted">{step.message}</span>
                  </span>
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </>
  )
}

/** Strict mode (commit-per-control, settings.md §6): applies at once, Undo in the toast. */
function Strict({
  site,
  canManage,
  adminHost,
}: {
  site: Site
  canManage: boolean
  adminHost: string
}) {
  const save = useUpdateSite(site.id)
  const [message, setMessage] = useState('')
  const host = site.tracking_host
  const on = save.isPending
    ? (save.variables?.tracking_host_strict ?? site.tracking_host_strict)
    : site.tracking_host_strict
  const help = !host
    ? t('Needs a tracking domain.')
    : site.tracking_host_verified
      ? t(
          'Drops events for {name} that arrive through another host, such as {adminHost}. Turn it on once every page loads the snippet from {host}.',
          { name: site.name, adminHost, host },
        )
      : t('Applies once {host} is verified; until then events arrive through {adminHost}.', {
          host,
          adminHost,
        })

  function commit(v: boolean, undo = false) {
    save.mutate(
      { tracking_host_strict: v },
      {
        onSuccess: () => {
          const done = undo
            ? t('Change undone')
            : v
              ? t('Strict host check on')
              : t('Strict host check off')
          setMessage(done)
          toast({
            title: done,
            tone: 'success',
            action: undo ? undefined : { label: t('Undo'), onClick: () => commit(!v, true) },
          })
        },
        onError: (e) => {
          setMessage(t('Couldn’t save: {message}', { message: e.message }))
          toast({ title: t('Couldn’t change strict mode'), description: e.message, tone: 'error' })
        },
      },
    )
  }

  return (
    <>
      <p aria-live="polite" className="sr-only">
        {message}
      </p>
      {canManage ? (
        <SwitchRow
          id="tracking-strict"
          label={
            host
              ? t('Accept events only via {host}', { host })
              : t('Accept events only via the tracking domain')
          }
          description={help}
          checked={on}
          disabled={!host}
          onChange={(v) => commit(v)}
        />
      ) : (
        <Row label={t('Accept events only via the tracking domain')} description={help}>
          <Value>{site.tracking_host_strict ? t('On') : t('Off')}</Value>
        </Row>
      )}
    </>
  )
}

/** "Data flow": the plain statement site owners can rely on, and the CSP line for their site. */
function DataFlow({ site, adminHost, csp }: { site: Site; adminHost: string; csp?: string }) {
  const origin = trackingOrigin(site)
  const host = site.tracking_host_verified ? site.tracking_host : ''
  return (
    <Group title={t('Data flow')}>
      <Row label={t('Where visitor data goes')} stacked>
        <p className="text-callout text-fg-muted">
          {host
            ? tr(
                'Visitors’ browsers send data only to {span} (same domain as {domain}). No third-party services are involved.',
                { span: <span className="font-mono text-fg">{host}</span>, domain: site.domain },
              )
            : tr(
                'Visitors’ browsers send data to {span}, this adnek instance. Set a tracking domain to keep it within {domain}’s own domain.',
                {
                  span: <span className="font-mono text-fg">{adminHost}</span>,
                  domain: site.domain,
                },
              )}
        </p>
      </Row>
      <Row label={t('Content-Security-Policy on {domain}', { domain: site.domain })} stacked>
        <CodeBlock
          code={csp ?? t('script-src {origin}; connect-src {origin}', { origin })}
          label={t('Copy CSP sources')}
        />
      </Row>
    </Group>
  )
}
