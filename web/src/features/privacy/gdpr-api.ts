import { useQuery } from '@tanstack/react-query'
import { withReauth } from '@/features/iam/reauth'
import { api, toRecords, unwrap } from '@/lib/api/client'
import { keys } from '@/lib/api/keys'
import type { components } from '@/lib/api/schema.gen'
import { addDays } from '@/lib/dates'
import { t } from '@/lib/i18n'
import type { Privacy } from './privacy-api'

export type SubjectQuery = components['schemas']['SubjectQuery']
export type Subject = components['schemas']['Subject']
export type CompliancePreset = components['schemas']['CompliancePreset']
export type PresetSettings = CompliancePreset['settings']
export type ConsentMode = Privacy['consent_mode']
export type LocationDetail = Privacy['location_detail']

export const SUBJECT_KINDS: { value: SubjectQuery['by']; label: string; help: string }[] = [
  {
    value: 'visitor_id',
    label: t('Visitor ID'),
    help: t(
      'The 16-character ID in the visitor’s browser (localStorage “adnek_vid”, only after consent), or a visitor key copied from the visits log.',
    ),
  },
  {
    value: 'user_id',
    label: t('User ID'),
    help: t(
      'The ID your website passes to adnek(‘setUserId’). It is hashed the same way before the search.',
    ),
  },
  {
    value: 'dimension',
    label: t('Custom property'),
    help: t(
      'Visits with an action whose property or dimension equals the value exactly, e.g. props.customer_id.',
    ),
  },
]

export const findSubject = (siteId: number, body: SubjectQuery) =>
  unwrap(api.POST('/api/v1/sites/{id}/gdpr/search', { params: { path: { id: siteId } }, body }))

export const deleteSubject = (siteId: number, body: SubjectQuery, expected: number) =>
  withReauth(() =>
    unwrap(
      api.POST('/api/v1/sites/{id}/gdpr/delete', {
        params: { path: { id: siteId } },
        body: { ...body, expected_visits: expected },
      }),
    ),
  )

/** Downloads the export file (the server names it). */
export async function exportSubject(siteId: number, body: SubjectQuery, format: 'json' | 'csv') {
  let name = `data-subject.${format}`
  const blob = await unwrap(
    api
      .POST('/api/v1/sites/{id}/gdpr/export', {
        params: { path: { id: siteId } },
        body: { ...body, format },
        parseAs: 'blob',
      })
      .then((r) => {
        name =
          /filename="([^"]+)"/.exec(r.response.headers.get('Content-Disposition') ?? '')?.[1] ??
          name
        return r
      }),
  )
  const a = document.createElement('a')
  a.href = URL.createObjectURL(blob as Blob)
  a.download = name
  a.click()
  URL.revokeObjectURL(a.href)
}

export function usePresets() {
  return useQuery({
    queryKey: ['privacy-presets'],
    queryFn: () => unwrap(api.GET('/api/v1/privacy/presets')),
    staleTime: Number.POSITIVE_INFINITY,
  })
}

export const CONSENT_MODES: { value: ConsentMode; label: string; description: string }[] = [
  {
    value: 'optional',
    label: t('Optional'),
    description: t(
      'Everyone is counted without cookies. Call adnek(‘setConsent’, true) from your consent banner on every page load to recognise returning visitors.',
    ),
  },
  {
    value: 'cookieless',
    label: t('Cookieless only'),
    description: t(
      'Every visit is counted without cookies; consent is ignored. Use the snippet from Tracking: it adds data-cookieless="true", so the tracker reads and stores nothing on the device. Check with your data protection officer whether your setup needs consent.',
    ),
  },
  {
    value: 'required',
    label: t('Required'),
    description: t(
      'Nothing is counted without consent. Add data-require-consent="true" to the snippet; visitors who decline aren’t counted.',
    ),
  },
]

export const LOCATION_DETAIL: { value: LocationDetail; label: string }[] = [
  { value: 'city', label: t('City') },
  { value: 'region', label: t('Region') },
  { value: 'country', label: t('Country only') },
]

const retentionLabel = (m: number) => (m === 0 ? t('Forever') : t('{count} months', { count: m }))
const onOff = (v: boolean) => (v ? t('On') : t('Off'))

/** The settings a preset changes on a site: label, current and new value (as text). */
export function presetChanges(p: Privacy, preset: CompliancePreset) {
  const s = preset.settings
  const rows: { label: string; from: string; to: string }[] = []
  const add = (label: string, from: string, to: string) => {
    if (from !== to) rows.push({ label, from, to })
  }
  add(t('Keep data for'), retentionLabel(p.retention_months), retentionLabel(s.retention_months))
  add(t('Consent'), modeLabel(p.consent_mode), modeLabel(s.consent_mode))
  add(t('Location detail'), locationLabel(p.location_detail), locationLabel(s.location_detail))
  add(t('Honor DNT and GPC'), onOff(p.respect_dnt), onOff(s.respect_dnt))
  add(t('Don’t process IP addresses'), onOff(p.store_ip_none), onOff(s.store_ip_none))
  if (s.user_id_enabled !== undefined)
    add(t('User IDs'), onOff(p.user_id_enabled ?? false), onOff(s.user_id_enabled))
  if (s.cross_domain_linking !== undefined)
    add(
      t('Cross-domain linking'),
      onOff(p.cross_domain_linking ?? false),
      onOff(s.cross_domain_linking),
    )
  return rows
}

export const modeLabel = (m: string) => CONSENT_MODES.find((c) => c.value === m)?.label ?? m
export const locationLabel = (l: string) => LOCATION_DETAIL.find((c) => c.value === l)?.label ?? l

/** Share of visits with consent over the last 30 days (undefined while loading or without visits). */
export function useConsentRate(siteId: number, timeZone: string, today: string, enabled: boolean) {
  const body = {
    site_ids: [siteId],
    timezone: timeZone,
    from: addDays(today, -29),
    to: today,
    metrics: ['visits'],
    dimensions: ['consent'],
  }
  const q = useQuery({
    queryKey: keys.query(body),
    queryFn: () => unwrap(api.POST('/api/v1/query', { body })),
    enabled,
    staleTime: 60_000,
  })
  if (!q.data) return undefined
  let all = 0
  let yes = 0
  for (const r of toRecords(q.data)) {
    const n = Number(r.visits ?? 0)
    all += n
    if (r.consent === 'consented') yes += n
  }
  return all ? yes / all : undefined
}
