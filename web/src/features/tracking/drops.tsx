import { useQuery } from '@tanstack/react-query'
import { EmptyState } from '@/components/ui/empty-state'
import { usePrivacy } from '@/features/privacy/privacy-api'
import { api, unwrap } from '@/lib/api/client'
import { t, tr } from '@/lib/i18n'

/**
 * Why events of a site were dropped in the last hour (GET /api/v1/sites/{id}/drops, collector/drops.go). Polls
 * every 10 s while shown; `available` is false where this process cannot see the collector's counts.
 */
export function useSiteDrops(siteId: number | undefined) {
  return useQuery({
    queryKey: ['site-drops', siteId],
    queryFn: () =>
      unwrap(api.GET('/api/v1/sites/{id}/drops', { params: { path: { id: siteId as number } } })),
    enabled: siteId !== undefined,
    refetchInterval: 10_000,
  })
}

/**
 * Label and remedy of a drop reason; undefined for the uid_* reasons (kept events, see UserIdHints). With
 * `acceptWithoutKey` on again, no_key drops are past: no remedy.
 */
function reasonText(
  reason: string,
  acceptWithoutKey = false,
): { label: string; fix: string } | undefined {
  switch (reason) {
    case 'dnt':
      return {
        label: t('Do Not Track or Global Privacy Control'),
        fix: t(
          'The browser asks not to be tracked (Brave does by default). Test in another browser, or turn off “Honor Do Not Track and Global Privacy Control” in Privacy.',
        ),
      }
    case 'host':
      return {
        label: t('Page on a host that isn’t allowed'),
        fix: t(
          'Pages on other hosts, such as localhost or a staging host, are dropped. Add the host to the allowed hosts in Privacy.',
        ),
      }
    case 'tracking_host':
      return {
        label: t('Not sent through the tracking domain'),
        fix: t(
          'Strict mode drops events that arrive through another host. Put the current snippet on every page.',
        ),
      }
    case 'ip':
      return {
        label: t('Excluded IP address'),
        fix: t(
          'Often your own office network. Test from another network, or edit the excluded IP addresses in Privacy.',
        ),
      }
    case 'user_agent':
      return {
        label: t('Excluded user agent'),
        fix: t('Edit the excluded user agents in Privacy.'),
      }
    case 'bot':
      return {
        label: t('Bot or headless browser'),
        fix: t(
          'Headless browsers and tools such as curl are dropped. Test in a normal browser, or give automated tests a normal user agent.',
        ),
      }
    case 'optout':
      return {
        label: t('Opted out in this browser'),
        fix: t('Run {code} in the browser console of that website to count this browser again.', {
          code: "adnek('optin')",
        }),
      }
    case 'consent':
      return {
        label: t('No consent'),
        fix: t(
          'The website requires consent: nothing is counted until your consent banner calls {code}.',
          { code: "adnek('setConsent', true)" },
        ),
      }
    case 'rate':
      return {
        label: t('Too many events from one address'),
        fix: t('Raise ADNEK_COLLECTOR_RATE if many visitors share one network address.'),
      }
    case 'no_key':
      return {
        label: t('No publishable key'),
        fix: acceptWithoutKey
          ? ''
          : t(
              '“Accept events without a key” is off in Privacy. Add a key from Tracking › Keys to the snippet or app, or turn the switch on again.',
            ),
      }
    case 'key_origin':
      return {
        label: t('Key used on an origin that isn’t allowed'),
        fix: t(
          'The page’s origin isn’t among the key’s allowed origins. Add it to the key in Tracking › Keys.',
        ),
      }
    case 'exception_rate':
      return {
        label: t('Too many errors'),
        fix: t(
          'More errors per second than ADNEK_EXCEPTION_RATE allows for one website, usually one error in a loop. Fix it, or raise the limit.',
        ),
      }
  }
  if (reason.startsWith('bot_')) return botText(reason)
  return reason.startsWith('uid_') ? undefined : { label: reason, fix: '' }
}

/** Label and remedy of a bot kind (collector/bots.go: bot_<kind>); only scripts and missing user agents have one. */
function botText(reason: string): { label: string; fix: string } {
  switch (reason) {
    case 'bot_search':
      return { label: t('Search engines'), fix: '' }
    case 'bot_ai':
      return { label: t('AI crawlers and agents'), fix: '' }
    case 'bot_preview':
      return { label: t('Link previews'), fix: '' }
    case 'bot_monitor':
      return { label: t('Uptime and speed monitors'), fix: '' }
    case 'bot_automation':
      return {
        label: t('Scripts and headless browsers'),
        fix: t(
          'Headless browsers and tools such as curl are dropped. Test in a normal browser, or give automated tests a normal user agent.',
        ),
      }
    case 'bot_no_ua':
      return {
        label: t('No user agent'),
        fix: t('Server-side tracking must forward the visitor’s user agent.'),
      }
    case 'bot_crawler':
      return { label: t('Other crawlers'), fix: '' }
  }
  return { label: reason, fix: '' }
}

export interface DropRow {
  reason: string
  events: number
  label: string
  fix: string
  /** The bot kinds of the "Bots" row, most first. */
  kinds?: DropRow[]
}

/**
 * The rows of DropSummary: one per reason, except that every bot kind goes into one "Bots" row (with the kinds as
 * its breakdown) at the place of the largest kind; the uid_* reasons (kept events) are left out.
 */
export function dropRows(
  reasons: { reason: string; events: number }[],
  acceptWithoutKey = false,
): DropRow[] {
  const rows: DropRow[] = []
  let bots: DropRow | undefined
  for (const r of reasons) {
    const text = reasonText(r.reason, acceptWithoutKey)
    if (!text) continue
    if (!r.reason.startsWith('bot_')) {
      rows.push({ ...r, ...text })
      continue
    }
    if (!bots) {
      bots = { reason: 'bots', events: 0, label: t('Bots'), fix: '', kinds: [] }
      rows.push(bots)
    }
    bots.events += r.events
    bots.kinds?.push({ ...r, ...text })
  }
  return rows
}

/**
 * "12 events dropped in the last hour: 9 × Do Not Track …" with what to do per reason, and the bots by kind.
 * Renders nothing without drops, so a healthy setup stays quiet.
 */
export function DropSummary({ siteId }: { siteId: number }) {
  const drops = useSiteDrops(siteId).data
  const acceptWithoutKey = usePrivacy(siteId).data?.accept_without_key ?? false
  if (!drops?.available || drops.dropped === 0) return null
  const rows = dropRows(drops.reasons, acceptWithoutKey)
  return (
    <div className="flex flex-col gap-2 text-callout">
      <p className="text-fg">
        {t('{count} events dropped in the last hour', { count: drops.dropped })}
      </p>
      <ul className="flex flex-col gap-2">
        {rows.map((r) => (
          <li key={r.reason} className="flex flex-col gap-0.5">
            <span className="text-fg">
              {t('{count} × {reason}', { count: r.events, reason: r.label })}
            </span>
            {r.fix && <span className="text-fg-muted">{r.fix}</span>}
            {r.kinds && (
              <ul className="flex flex-col gap-0.5 pl-4 text-fg-muted">
                {r.kinds.map((k) => (
                  <li key={k.reason} className="flex flex-col">
                    <span>{t('{count} × {reason}', { count: k.events, reason: k.label })}</span>
                    {k.fix && <span>{k.fix}</span>}
                  </li>
                ))}
              </ul>
            )}
          </li>
        ))}
      </ul>
    </div>
  )
}

/**
 * Debug mode (docs/tracking/README.md#troubleshooting): ?adnek_debug=1 on a page makes the tracker log each event's
 * fate to the browser console, including why the server dropped it.
 */
export function DebugHint({ domain }: { domain: string }) {
  const url = `https://${domain}/?adnek_debug=1`
  return (
    <p className="text-callout text-fg-muted">
      {tr(
        'Still nothing? Open {link} and check the browser console: it shows what happens to each event.',
        {
          link: (
            <a
              href={url}
              target="_blank"
              rel="noreferrer"
              className="text-fg underline decoration-border-input underline-offset-[3px] hover:decoration-fg"
            >
              {`${domain}/?adnek_debug=1`}
            </a>
          ),
        },
      )}
    </p>
  )
}

/**
 * Empty User IDs report (U-05): which precondition is missing, in order: the site switch "Keep user IDs", the
 * server key, consent (user ids sent without consent are counted by the collector, uid_no_consent).
 */
export function UserIdsEmpty({ siteId }: { siteId: number }) {
  const privacy = usePrivacy(siteId).data
  const drops = useSiteDrops(siteId).data
  const noConsent = drops?.reasons.find((r) => r.reason === 'uid_no_consent')?.events ?? 0
  const why =
    privacy && !privacy.user_id_enabled
      ? t('“Keep user IDs” is off for this website. Turn it on in Privacy.')
      : drops && !drops.user_id_key
        ? t(
            'The server has no ADNEK_SECRET_KEY, so user IDs are dropped. Set it and restart adnek.',
          )
        : noConsent > 0
          ? t('{count} user IDs in the last hour came without consent and were dropped.', {
              count: noConsent,
            })
          : t(
              'Call {code} on every page load while signed in, before the first pageview. User IDs are kept only with consent.',
              { code: "adnek('setUserId', id)" },
            )
  return <EmptyState title={t('No user IDs in this period')}>{why}</EmptyState>
}
