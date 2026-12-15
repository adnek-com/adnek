import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import { t } from '@/lib/i18n'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type Alert = Json<
  paths['/api/v1/sites/{id}/alerts']['get']['responses']['200']
>['alerts'][number]
export type AlertFields = Json<paths['/api/v1/sites/{id}/alerts']['post']['requestBody']>
export type AlertRule = Json<paths['/api/v1/sites/{id}/alerts/preview']['post']['requestBody']>
export type AlertPreview = Json<
  paths['/api/v1/sites/{id}/alerts/preview']['post']['responses']['200']
>
export type Report = Json<
  paths['/api/v1/orgs/{id}/reports']['get']['responses']['200']
>['reports'][number]
export type ReportFields = Json<paths['/api/v1/orgs/{id}/reports']['post']['requestBody']>
export type Section = ReportFields['sections'][number]
export type Channel = Json<
  paths['/api/v1/orgs/{id}/notification-channels']['get']['responses']['200']
>['channels'][number]
export type ChannelKind = Channel['kind']
export type Delivery = Json<
  paths['/api/v1/orgs/{id}/deliveries']['get']['responses']['200']
>['deliveries'][number]
export type Recipient = Json<
  paths['/api/v1/orgs/{id}/notification-recipients']['get']['responses']['200']
>['recipients'][number]
export type Period = AlertRule['period']
export type Condition = AlertRule['condition']

export const PERIODS: { value: Period; label: string }[] = [
  { value: 'hour', label: t('hour') },
  { value: 'day', label: t('day') },
  { value: 'week', label: t('week') },
]

export const CONDITIONS: { value: Condition; label: string }[] = [
  { value: 'below', label: t('is below') },
  { value: 'above', label: t('is above') },
  { value: 'change_pct_down', label: t('falls by') },
  { value: 'change_pct_up', label: t('rises by') },
]

export const KINDS: { value: ChannelKind; label: string }[] = [
  { value: 'slack', label: 'Slack' },
  { value: 'teams', label: t('Microsoft Teams') },
  { value: 'webhook', label: t('Webhook') },
]

export const kindLabel = (k: string) => KINDS.find((x) => x.value === k)?.label ?? k

export const isChange = (c: Condition) => c === 'change_pct_up' || c === 'change_pct_down'

/**
 * What an alert watches: a threshold or change, an unusual value, the site going silent, or new error groups
 * (new_error_group: no metric, threshold or filter).
 */
export type AlertKind = 'threshold' | 'unusual' | 'stopped' | 'errors'
export const kindOf = (c: Condition): AlertKind =>
  c === 'unusual'
    ? 'unusual'
    : c === 'tracking_stopped'
      ? 'stopped'
      : c === 'new_error_group'
        ? 'errors'
        : 'threshold'

export const KIND_OPTIONS: { value: AlertKind; label: string }[] = [
  { value: 'threshold', label: t('A number crosses a line') },
  { value: 'unusual', label: t('A number looks unusual') },
  { value: 'stopped', label: t('Tracking stops') },
  { value: 'errors', label: t('A new error group appears') },
]

/** Default minimum change of an unusual alert by metric unit (the server requires more than 0). */
export const defaultMinChange = (unit: string) =>
  unit === 'percent' ? '5' : unit === 'seconds' ? '30' : '10'

/**
 * The alert rule in words, as the server writes it in messages: "Visits below 100 per day",
 * "Bounce rate up 5 pp vs previous week" (percent metrics change in percentage points).
 */
export function ruleText(
  r: Pick<AlertRule, 'condition' | 'threshold' | 'period'>,
  metricName: string,
  percent: boolean,
  formatThreshold: (n: number) => string = String,
): string {
  const period = PERIODS.find((p) => p.value === r.period)?.label ?? r.period
  switch (r.condition) {
    case 'tracking_stopped':
      return t('No events for {count} hours', { count: r.threshold })
    case 'new_error_group':
      return t('New or regressed error groups per {period}', { period })
    case 'unusual':
      return r.period === 'hour'
        ? t('{metricName} unusual for this hour of the week', { metricName })
        : r.period === 'week'
          ? t('{metricName} unusual compared with recent weeks', { metricName })
          : t('{metricName} unusual for this weekday', { metricName })
    case 'above':
      return t('{metricName} above {threshold} per {period}', {
        metricName,
        threshold: formatThreshold(r.threshold),
        period,
      })
    case 'below':
      return t('{metricName} below {threshold} per {period}', {
        metricName,
        threshold: formatThreshold(r.threshold),
        period,
      })
  }
  const dir = r.condition === 'change_pct_up' ? t('up') : t('down')
  return percent
    ? t('{metricName} {dir} {threshold} pp vs previous {period}', {
        metricName,
        dir,
        threshold: r.threshold,
        period,
      })
    : t('{metricName} {dir} {threshold} % vs previous {period}', {
        metricName,
        dir,
        threshold: r.threshold,
        period,
      })
}

/** "Would have fired 3 times in the last 30 days" and the fire dates in words (N2). */
export function previewSummary(
  p: AlertPreview,
  period: Period,
): { headline: string; when: string } {
  const range =
    period === 'hour'
      ? t('last 7 days')
      : period === 'week'
        ? t('last 12 weeks')
        : t('last 30 days')
  const fired = (p.points ?? []).filter((x) => x.fired)
  const headline =
    p.fires === 0
      ? t('Would not have fired in the {range}.', { range })
      : p.fires === 1
        ? t('Would have fired once in the {range}.', { range })
        : t('Would have fired {count} times in the {range}.', { count: p.fires, range })
  const fmt = new Intl.DateTimeFormat('en-GB', {
    day: 'numeric',
    month: 'short',
    ...(period === 'hour' ? { hour: '2-digit', minute: '2-digit' } : {}),
  })
  const when = fired.length
    ? t('Fired on {map}.', { map: fired.map((x) => fmt.format(new Date(x.start))).join(', ') })
    : ''
  return { headline, when }
}

/** Client-side mirror of the API's alert rules (the server validates again). */
export function alertErrors(f: {
  name: string
  metric: string
  threshold: string
  condition: Condition
  minChange?: string
  members: number[]
  channels: number[]
}) {
  const e: Partial<Record<'name' | 'metric' | 'threshold' | 'minChange' | 'targets', string>> = {}
  if (!f.name.trim()) e.name = t('Enter a name.')
  else if ([...f.name.trim()].length > 100) e.name = t('Use at most 100 characters.')
  if (!f.metric) e.metric = t('Choose a metric.')
  const n = Number(f.threshold.replace(',', '.'))
  // New error groups have no threshold.
  if (f.condition !== 'new_error_group' && (!f.threshold.trim() || !Number.isFinite(n)))
    e.threshold = t('Enter a number.')
  else if (isChange(f.condition) && n <= 0) e.threshold = t('Enter a change of more than 0.')
  else if (f.condition === 'tracking_stopped' && !(Number.isInteger(n) && n >= 1 && n <= 72))
    e.threshold = t('Enter whole hours from 1 to 72.')
  else if (f.condition === 'unusual' && !(n > 0 && n <= 10))
    e.threshold = t('Enter a sensitivity above 0 and up to 10.')
  if (f.condition === 'unusual') {
    const m = Number((f.minChange ?? '').replace(',', '.'))
    if (!(f.minChange ?? '').trim() || !Number.isFinite(m) || m <= 0)
      e.minChange = t('Enter a minimum change of more than 0.')
  }
  if (f.members.length + f.channels.length === 0)
    e.targets = t('Choose at least one person or channel to notify.')
  return e
}

/** Delivery status in words, never colour alone. */
export function deliveryStatus(d: Delivery): { icon: string; text: string; tone: string } {
  if (d.status === 'sent') return { icon: '✓', text: t('Sent'), tone: 'text-success' }
  if (d.status === 'pending')
    return {
      icon: '↻',
      text: d.attempts ? t('Retrying ({attempts} of 5)', { attempts: d.attempts }) : t('Queued'),
      tone: 'text-fg-muted',
    }
  return { icon: '✕', text: t('Failed: {error}', { error: d.error }), tone: 'text-danger' }
}

export const EVENT_LABEL: Record<string, string> = {
  fired: t('Fired'),
  resolved: t('Back to normal'),
  report: t('Report'),
  test: t('Test'),
  goal: t('Goal reached'),
  order: t('Order'),
}

// ── Queries and mutations ───────────────────────────────────────────────────────────────────

export function useAlerts(siteId: number | undefined) {
  return useQuery({
    queryKey: ['alerts', siteId],
    queryFn: () =>
      unwrap(api.GET('/api/v1/sites/{id}/alerts', { params: { path: { id: siteId as number } } })),
    enabled: siteId !== undefined,
    select: (d) => d.alerts ?? [],
    staleTime: 30_000,
  })
}

/** Creates (no id) or changes an alert. */
export function useSaveAlert(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: Partial<AlertFields> & { id?: number }): Promise<Alert> =>
      id === undefined
        ? unwrap(
            api.POST('/api/v1/sites/{id}/alerts', {
              params: { path: { id: siteId } },
              body: body as AlertFields,
            }),
          )
        : unwrap(
            api.PATCH('/api/v1/sites/{id}/alerts/{alertId}', {
              params: { path: { id: siteId, alertId: id } },
              body,
            }),
          ),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['alerts', siteId] }),
  })
}

export function useDeleteAlert(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { response } = await api.DELETE('/api/v1/sites/{id}/alerts/{alertId}', {
        params: { path: { id: siteId, alertId: id } },
      })
      if (!response.ok)
        throw new Error(
          t('Could not delete the alert ({status}).', { status: String(response.status) }),
        )
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['alerts', siteId] }),
  })
}

export function useTestAlert(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) =>
      unwrap(
        api.POST('/api/v1/sites/{id}/alerts/{alertId}/test', {
          params: { path: { id: siteId, alertId: id } },
        }),
      ).then((d) => d.deliveries ?? []),
    onSettled: () => qc.invalidateQueries({ queryKey: ['deliveries'] }),
  })
}

export function useAlertPreview(siteId: number, rule: AlertRule | undefined) {
  return useQuery({
    queryKey: ['alert-preview', siteId, rule],
    queryFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/alerts/preview', {
          params: { path: { id: siteId } },
          body: rule as AlertRule,
        }),
      ),
    enabled: rule !== undefined,
    staleTime: 60_000,
    retry: false,
  })
}

export function useReports(orgId: number | undefined) {
  return useQuery({
    queryKey: ['reports', orgId],
    queryFn: () =>
      unwrap(api.GET('/api/v1/orgs/{id}/reports', { params: { path: { id: orgId as number } } })),
    enabled: orgId !== undefined,
    select: (d) => d.reports ?? [],
    staleTime: 30_000,
  })
}

export function useSaveReport(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...body }: Partial<ReportFields> & { id?: number }): Promise<Report> =>
      id === undefined
        ? unwrap(
            api.POST('/api/v1/orgs/{id}/reports', {
              params: { path: { id: orgId } },
              body: body as ReportFields,
            }),
          )
        : unwrap(
            api.PATCH('/api/v1/orgs/{id}/reports/{reportId}', {
              params: { path: { id: orgId, reportId: id } },
              body,
            }),
          ),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['reports', orgId] }),
  })
}

export function useDeleteReport(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { response } = await api.DELETE('/api/v1/orgs/{id}/reports/{reportId}', {
        params: { path: { id: orgId, reportId: id } },
      })
      if (!response.ok)
        throw new Error(
          t('Could not delete the report ({status}).', { status: String(response.status) }),
        )
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['reports', orgId] }),
  })
}

export function useTestReport(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) =>
      unwrap(
        api.POST('/api/v1/orgs/{id}/reports/{reportId}/test', {
          params: { path: { id: orgId, reportId: id } },
        }),
      ),
    onSettled: () => qc.invalidateQueries({ queryKey: ['deliveries'] }),
  })
}

export function useReportPreview(orgId: number) {
  return useMutation({
    mutationFn: (body: ReportFields) =>
      unwrap(
        api.POST('/api/v1/orgs/{id}/reports/preview', { params: { path: { id: orgId } }, body }),
      ),
  })
}

export function useChannels(orgId: number | undefined) {
  return useQuery({
    queryKey: ['channels', orgId],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/orgs/{id}/notification-channels', {
          params: { path: { id: orgId as number } },
        }),
      ),
    enabled: orgId !== undefined,
    staleTime: 30_000,
  })
}

export function useCreateChannel(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: { name: string; kind: ChannelKind; url: string; language: 'en' | 'de' }) =>
      unwrap(
        api.POST('/api/v1/orgs/{id}/notification-channels', {
          params: { path: { id: orgId } },
          body,
        }),
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['channels', orgId] }),
  })
}

export function useUpdateChannel(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({
      id,
      ...body
    }: {
      id: number
      name?: string
      url?: string
      language?: 'en' | 'de'
      rotate_secret?: boolean
    }) =>
      unwrap(
        api.PATCH('/api/v1/orgs/{id}/notification-channels/{channelId}', {
          params: { path: { id: orgId, channelId: id } },
          body,
        }),
      ),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['channels', orgId] }),
  })
}

export function useDeleteChannel(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { response } = await api.DELETE('/api/v1/orgs/{id}/notification-channels/{channelId}', {
        params: { path: { id: orgId, channelId: id } },
      })
      if (!response.ok)
        throw new Error(
          t('Could not delete the channel ({status}).', { status: String(response.status) }),
        )
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: ['channels', orgId] }),
  })
}

export function useTestChannel(orgId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) =>
      unwrap(
        api.POST('/api/v1/orgs/{id}/notification-channels/{channelId}/test', {
          params: { path: { id: orgId, channelId: id } },
        }),
      ),
    // A successful test verifies the channel (verified_at).
    onSuccess: () => qc.invalidateQueries({ queryKey: ['channels', orgId] }),
  })
}

/** Members who can receive notifications: of a site (alerts) or of the org (reports). */
export function useRecipients(orgId: number | undefined, siteId?: number) {
  return useQuery({
    queryKey: ['recipients', orgId, siteId],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/orgs/{id}/notification-recipients', {
          params: { path: { id: orgId as number }, query: siteId ? { site_id: siteId } : {} },
        }),
      ),
    enabled: orgId !== undefined,
    select: (d) => d.recipients ?? [],
    staleTime: 60_000,
  })
}

export function useDeliveries(
  orgId: number | undefined,
  filter: { alert_id?: number; report_id?: number; webhook_id?: number },
) {
  return useQuery({
    queryKey: ['deliveries', orgId, filter],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/orgs/{id}/deliveries', {
          params: { path: { id: orgId as number }, query: { ...filter, limit: 10 } },
        }),
      ),
    enabled:
      orgId !== undefined && (!!filter.alert_id || !!filter.report_id || !!filter.webhook_id),
    select: (d) => d.deliveries ?? [],
    refetchInterval: 15_000,
  })
}

/**
 * The alert name after the sheet suggests one (a preset, the alert type): it replaces an empty name or the last
 * suggestion, never a name the person typed.
 */
export const suggestedName = (current: string, lastSuggested: string, next: string) =>
  !current.trim() || current === lastSuggested ? next : current
