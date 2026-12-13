import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { components } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'
import { formatCount, formatDateTime } from '@/lib/format'
import { t } from '@/lib/i18n'

export type ErrorGroup = components['schemas']['ErrorGroup']
export type ExceptionGroup = components['schemas']['ExceptionGroup']
export type ErrorState = ErrorGroup['state']
export type StateChange = components['schemas']['ErrorGroupStateInputBody']

/** The list filters, URL state of the Errors and Crashes pages. */
export interface ErrorFilters {
  source?: string
  /** open, regressed, resolved, ignored or all; absent: every state but ignored. */
  state?: string
  release?: string
  env?: string
}

export const SOURCES = ['browser', 'server'] as const
export const STATES = ['open', 'regressed', 'resolved', 'ignored', 'all'] as const

/** URL search → filters: known values only. */
export function validateErrorFilters(s: Record<string, unknown>): ErrorFilters {
  const str = (v: unknown) => (typeof v === 'string' && v !== '' ? v : undefined)
  const out: ErrorFilters = {}
  if (SOURCES.includes(s.source as (typeof SOURCES)[number])) out.source = s.source as string
  if (STATES.includes(s.state as (typeof STATES)[number])) out.state = s.state as string
  if (str(s.release)) out.release = str(s.release)
  if (str(s.env)) out.env = str(s.env)
  return out
}

/**
 * The error groups of a period (listErrorGroups), most events first. `filter` is the page's report filters in
 * segment syntax (the `f` URL parameter; a segment is applied as its filters), so the list counts what the KPIs
 * and breakdowns count.
 */
export function useErrorGroups(
  siteId: number,
  period: Period,
  f: ErrorFilters,
  filter: string,
  enabled = true,
) {
  return useQuery({
    queryKey: ['error-groups', siteId, period, f, filter],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/error-groups', {
          params: {
            path: { id: siteId },
            query: { ...period, ...f, ...(filter ? { filter } : {}), limit: 500 },
          },
        }),
      ),
    enabled,
  })
}

/** Resolve, ignore or reopen a group; refreshes the list and the group. */
export function useSetErrorState(siteId: number, fingerprint: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: StateChange) =>
      unwrap(
        api.PUT('/api/v1/sites/{id}/error-groups/{fingerprint}/state', {
          params: { path: { id: siteId, fingerprint } },
          body,
        }),
      ),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['crash-group', siteId, fingerprint] })
      void qc.invalidateQueries({ queryKey: ['error-groups', siteId] })
    },
  })
}

const DAY = 86_400_000

/** "New" is derived: first seen within the last 7 days (errors.md §10). */
export const isNew = (firstSeen: string, now = Date.now()) => now - Date.parse(firstSeen) < 7 * DAY

/** A message on one line (list cells, code spans): line breaks become spaces. */
export const oneLine = (s: string) => s.replace(/\s*\n\s*/g, ' ')

/** Source in words; apps have no source filter (every exception is an app's). */
export const sourceLabel = (s: string) =>
  ({ browser: t('Browser'), server: t('Server'), app: t('App') })[s] ?? s

export const stateLabel = (s: string) =>
  ({
    open: t('Open|state'),
    regressed: t('Regressed'),
    resolved: t('Resolved'),
    ignored: t('Ignored'),
  })[s] ?? s

/** ignored_until for "for a time": now plus days, as the API's date-time. */
export const ignoreUntil = (days: number, now = Date.now()) =>
  new Date(now + days * DAY).toISOString()

/**
 * The group as Markdown for a ticket ("Copy as Markdown"): the type as heading, the message under it, facts
 * (dates in the site's time zone, numbers formatted), link and the stack sample. Type, message and stack were
 * sent by the website or app: they go into a code span or block, never raw Markdown.
 */
export function errorMarkdown(
  g: Pick<
    ExceptionGroup,
    | 'type'
    | 'message'
    | 'fingerprint'
    | 'source'
    | 'state'
    | 'events'
    | 'first_seen'
    | 'last_seen'
    | 'first_release'
    | 'last_release'
    | 'env'
    | 'route'
    | 'stack'
  >,
  link: string,
  timeZone: string,
  app = false,
): string {
  const code = (s: string) => `\`${oneLine(s).replace(/`/g, "'")}\``
  const release = (r: string) => (r ? ` (${code(r)})` : '')
  const lines = [
    `## ${code(g.type || 'Error')}`,
    '',
    ...(g.message ? [code(g.message), ''] : []),
    `- ${app ? t('Crash group') : t('Error group')}: ${code(g.fingerprint)} · ${sourceLabel(g.source)} · ${stateLabel(g.state)}`,
    `- ${t('Events in 90 days')}: ${formatCount(g.events)}`,
    `- ${t('First seen')}: ${formatDateTime(g.first_seen, timeZone)}${release(g.first_release)}`,
    `- ${t('Last seen')}: ${formatDateTime(g.last_seen, timeZone)}${release(g.last_release)}`,
    ...(g.env ? [`- ${t('Environment')}: ${code(g.env)}`] : []),
    ...(g.route ? [`- ${t('Route')}: ${code(g.route)}`] : []),
    `- ${link}`,
  ]
  if (g.stack) lines.push('', '```', g.stack.replace(/```/g, "'''"), '```')
  return `${lines.join('\n')}\n`
}
