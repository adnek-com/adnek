import { Link } from '@tanstack/react-router'
import { ChevronRight } from 'lucide-react'
import { Fact, type FactPart, FormPage, Group, Row } from '@/components/settings/page'
import { Skeleton } from '@/components/ui/skeleton'
import { useOrgDetail } from '@/features/privacy/cross-site-api'
import { modeLabel } from '@/features/privacy/gdpr-api'
import { type Privacy, usePrivacy } from '@/features/privacy/privacy-api'
import { dropRows, useSiteDrops } from '@/features/tracking/drops'
import { snippetAttr } from '@/features/tracking/tracking-api'
import { type Site, toRecords, useSiteDetail, useSites, useStats } from '@/lib/api/client'
import { periods, ymd } from '@/lib/dates'
import { isAppSite } from '@/lib/features'
import { formatCount } from '@/lib/format'
import { t } from '@/lib/i18n'
import { setLastSite } from '@/lib/last-site'
import { trackingFact } from './overview'
import { paneById, type SettingsPane, useCurrentSite } from './panes'

export interface ChecklistItem {
  id: 'domains' | 'internal' | 'tracking_host' | 'consent' | 'user_ids' | 'hosts' | 'drops'
  label: string
  /** undefined while its data loads. */
  fact?: FactPart[]
  detail?: string
  pane: SettingsPane['id']
}

export interface ChecklistInput {
  site: Pick<
    Site,
    | 'domain'
    | 'tracking_host'
    | 'tracking_host_strict'
    | 'tracking_host_verified'
    | 'last_event_at'
    | 'kind'
  >
  snippet?: string
  privacy?: Pick<Privacy, 'allowed_hosts' | 'consent_mode' | 'user_id_enabled'>
  drops?: {
    available: boolean
    dropped: number
    reasons: { reason: string; events: number }[]
    user_id_key: boolean
  }
  /** Pageviews per host in the last 30 days, most first. */
  hosts?: { host: string; pageviews: number }[]
}

const under = (host: string, parent: string) => host === parent || host.endsWith(`.${parent}`)
const bare = (h: string) => h.replace(/^www\./, '')

/**
 * U-04: the state of a website's or app's setup in one list, built only from data other panes
 * already show (site, snippet, privacy, drop counts, events per host). Pure, so the wording is
 * testable; apps skip the items that only exist on the web.
 */
export function checklistItems(i: ChecklistInput): ChecklistItem[] {
  const { site, privacy: p, drops } = i
  const app = site.kind === 'app'
  const hosts = p?.allowed_hosts ?? []
  const reason = (r: string) => drops?.reasons.find((x) => x.reason === r)?.events ?? 0
  const items: ChecklistItem[] = []

  items.push({
    id: 'domains',
    label: app ? t('App IDs') : t('Domains covered'),
    fact:
      p &&
      (app
        ? [[site.domain, ...hosts].join(', ')]
        : [
            hosts.length
              ? t('{domain} and its subdomains, plus {hosts}', {
                  domain: site.domain,
                  hosts: hosts.join(', '),
                })
              : t('{domain} and its subdomains', { domain: site.domain }),
          ]),
    detail: app
      ? t('Events from other app IDs are dropped.')
      : t(
          'Events from other hosts are dropped. Add a second domain or a staging host as an allowed host.',
        ),
    pane: 'privacy',
  })

  if (!app) {
    const own = i.snippet === undefined ? undefined : snippetAttr(i.snippet, 'data-domains')
    items.push({
      id: 'internal',
      label: t('Internal hosts'),
      fact: own === undefined ? undefined : [own ? own.split(' ').join(', ') : site.domain],
      detail: t(
        'Links and referrers between these hosts and their subdomains continue the visit; every other host is an outlink or a referral.',
      ),
      pane: 'privacy',
    })
    items.push({
      id: 'tracking_host',
      label: t('Tracking host'),
      fact: !site.tracking_host
        ? [t('Not set')]
        : site.tracking_host_verified
          ? [
              { tone: 'good', text: site.tracking_host },
              ...(site.tracking_host_strict ? [t('strict')] : []),
            ]
          : [site.tracking_host, { tone: 'attention', text: t('Not verified yet') }],
      detail: !site.tracking_host
        ? t(
            'Optional: a subdomain of your own serves adnek.js first-party, is blocked less often and lets subdomains share the consent id.',
          )
        : site.tracking_host_verified
          ? t('adnek.js and the events go through your own subdomain.')
          : t(
              'Add its DNS TXT record and verify it; until then adnek.js loads from this adnek instance.',
            ),
      pane: 'tracking',
    })
  }

  const noConsent = reason('consent')
  const cookieDomain = i.snippet ? snippetAttr(i.snippet, 'data-cookie-domain') : ''
  items.push({
    id: 'consent',
    label: t('Consent'),
    fact: p && [
      modeLabel(p.consent_mode),
      ...(cookieDomain ? [t('shared across {domain}', { domain: cookieDomain })] : []),
      ...(noConsent
        ? [
            {
              tone: 'attention' as const,
              text: t('{count} events without consent dropped in the last hour', {
                count: noConsent,
              }),
            },
          ]
        : []),
    ],
    detail:
      p?.consent_mode === 'cookieless' || app
        ? undefined
        : t(
            'Your consent banner calls {code} on every page load while consent stands. Use the current snippet from Tracking & snippets.',
            { code: "adnek('consent', true)" },
          ),
    pane: 'privacy',
  })

  const uidNoConsent = reason('uid_no_consent')
  const uidOff = reason('uid_disabled')
  let uid: FactPart[] | undefined
  let uidDetail: string | undefined
  if (p && drops) {
    if (!p.user_id_enabled) {
      uid = [
        t('Off'),
        ...(uidOff
          ? [
              {
                tone: 'attention' as const,
                text: t('{count} user IDs sent in the last hour', { count: uidOff }),
              },
            ]
          : []),
      ]
      uidDetail = t('Turn on “Keep user IDs” to follow signed-in users across devices.')
    } else if (!drops.user_id_key) {
      uid = [{ tone: 'broken', text: t('No ADNEK_SECRET_KEY on the server') }]
      uidDetail = t('User IDs are dropped until the key is set and adnek restarts.')
    } else if (p.consent_mode === 'cookieless') {
      uid = [{ tone: 'attention', text: t('Cookieless only ignores consent') }]
      uidDetail = t('User IDs are kept only with consent, so none are kept in this mode.')
    } else if (uidNoConsent) {
      uid = [
        {
          tone: 'attention',
          text: t('{count} user IDs in the last hour came without consent and were dropped.', {
            count: uidNoConsent,
          }),
        },
      ]
    } else {
      uid = [{ tone: 'good', text: t('Ready') }]
      uidDetail = t('Call {code} while signed in; user IDs are kept only with consent.', {
        code: "adnek('setUserId', id)",
      })
    }
  }
  items.push({
    id: 'user_ids',
    label: t('User IDs'),
    fact: uid,
    detail: uidDetail,
    pane: 'privacy',
  })

  let hostFact: FactPart[] | undefined
  let hostDetail: string | undefined
  if (!site.last_event_at) {
    hostFact = [{ tone: 'attention', text: t('Waiting for the first event') }]
  } else if (i.hosts) {
    const seen = i.hosts.map((h) => h.host)
    const missing = [site.domain, ...hosts]
      .map(bare)
      .filter((h) => !seen.some((s) => under(bare(s), h)))
    hostFact = [
      t('{count} hosts in 30 days', { count: seen.length }),
      ...(missing.length
        ? [
            {
              tone: 'attention' as const,
              text: t('No events from {hosts}', { hosts: missing.join(', ') }),
            },
          ]
        : []),
    ]
    hostDetail = i.hosts
      .slice(0, 5)
      .map((h) => `${h.host} ${formatCount(h.pageviews)}`)
      .join(' · ')
  }
  items.push({
    id: 'hosts',
    label: app ? t('Events per app ID') : t('Events per host'),
    fact: hostFact,
    detail: hostDetail,
    pane: 'tracking',
  })

  let dropFact: FactPart[] | undefined
  let dropDetail: string | undefined
  if (drops && !drops.available) {
    dropFact = [t('Not visible on this server')]
    dropDetail = t(
      'The counts live in the collector; share them through Valkey (ADNEK_VALKEY_URL).',
    )
  } else if (drops?.dropped === 0) {
    dropFact = [{ tone: 'good', text: t('None in the last hour') }]
  } else if (drops) {
    dropFact = [
      {
        tone: 'attention',
        text: t('{count} events dropped in the last hour', { count: drops.dropped }),
      },
    ]
    dropDetail = dropRows(drops.reasons)
      .slice(0, 3)
      .map((r) => t('{count} × {reason}', { count: r.events, reason: r.label }))
      .join(' · ')
  }
  items.push({
    id: 'drops',
    label: t('Dropped events'),
    fact: dropFact,
    detail: dropDetail,
    pane: 'tracking',
  })
  return items
}

const linkClass = 'link hit-area inline-flex items-center gap-1 text-callout text-fg'

/** "Privacy ›": the pane that sets an item. */
function PaneLink({ pane, onClick }: { pane: SettingsPane['id']; onClick?: () => void }) {
  return (
    <Link to="/settings/$pane" params={{ pane }} className={linkClass} onClick={onClick}>
      {paneById(pane)?.label}
      <ChevronRight aria-hidden="true" className="size-3.5" />
    </Link>
  )
}

function ItemRow({
  label,
  fact,
  detail,
  link,
}: {
  label: string
  fact?: FactPart[]
  detail?: string
  link: React.ReactNode
}) {
  return (
    <Row
      label={label}
      description={
        <>
          <span className="block">
            {fact ? <Fact parts={fact} /> : <Skeleton className="my-0.5 h-3 w-40" />}
          </span>
          {detail && <span className="block">{detail}</span>}
        </>
      }
    >
      {link}
    </Row>
  )
}

/** Site › Tracking › Setup checklist (U-04). A group lists its members and the organization setting. */
export function SetupChecklistPane() {
  const site = useCurrentSite()
  // No website or app: the settings shell shows the shared state instead.
  if (!site) return null
  return site.kind === 'group' ? <GroupChecklist group={site} /> : <SiteChecklist site={site} />
}

function SiteChecklist({ site }: { site: Site }) {
  const detail = useSiteDetail(site.id).data
  const privacy = usePrivacy(site.id).data
  const drops = useSiteDrops(site.id).data
  const tz = site.timezone || 'UTC'
  const hosts = useStats(
    site.last_event_at
      ? {
          site_ids: [site.id],
          timezone: tz,
          ...periods(30, ymd(new Date(), tz)).current,
          metrics: ['pageviews'],
          dimensions: ['host'],
          limit: 20,
        }
      : undefined,
  )
  const items = checklistItems({
    site: detail ?? site,
    snippet: detail?.snippet,
    privacy,
    drops,
    hosts: hosts.data
      ? toRecords(hosts.data).map((r) => ({ host: String(r.host), pageviews: Number(r.pageviews) }))
      : undefined,
  })
  return (
    <FormPage
      title={t('Setup checklist')}
      lede={
        isAppSite(site)
          ? t('How {name} is set up, in one place. Each item links to where it is set.', {
              name: site.name,
            })
          : t(
              'How {name} is set up across its hosts, in one place. Each item links to where it is set.',
              { name: site.name },
            )
      }
    >
      <Group>
        {items.map((it) => (
          <ItemRow
            key={it.id}
            label={it.label}
            fact={it.fact}
            detail={it.detail}
            link={<PaneLink pane={it.pane} />}
          />
        ))}
      </Group>
    </FormPage>
  )
}

function GroupChecklist({ group }: { group: Site }) {
  const sites = useSites().data ?? []
  const org = useOrgDetail(group.org_id).data
  const ids = group.all
    ? sites.filter((s) => s.kind !== 'group').map((s) => s.id)
    : (group.site_ids ?? [])
  const members = sites.filter((s) => ids.includes(s.id))
  const v = org?.cross_site_visitors
  const on = v && (v.cookieless || v.consented || v.user_ids)
  return (
    <FormPage
      title={t('Setup checklist')}
      lede={t('The websites and apps in {name} and whether they send events.', {
        name: group.name,
      })}
    >
      <Group title={t('Organization')}>
        <ItemRow
          label={t('Recognize visitors across websites and apps')}
          fact={v && [on ? { tone: 'good', text: t('On') } : t('Off')]}
          detail={
            on
              ? t('The group counts people once, and its funnels join steps across its members.')
              : t('Visitors are summed across the members.')
          }
          link={<PaneLink pane="org-privacy" />}
        />
      </Group>
      <Group title={t('Websites and apps')}>
        {members.map((m) => (
          <ItemRow
            key={m.id}
            label={m.name}
            fact={trackingFact(m.last_event_at)}
            detail={m.domain}
            // The settings site follows the last site, so the member's pane opens for the member.
            link={<PaneLink pane="tracking" onClick={() => setLastSite(m.id)} />}
          />
        ))}
      </Group>
    </FormPage>
  )
}
