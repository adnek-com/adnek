import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import type { ComboboxOption } from '@/components/ui/combobox'
import { api, type Site, unwrap, unwrapEmpty } from '@/lib/api/client'
import { invalidateSite, keys } from '@/lib/api/keys'
import type { components } from '@/lib/api/schema.gen'
import type { PresetId } from '@/lib/features'
import { t } from '@/lib/i18n'
import { currentLocale, regionOf } from '@/lib/locale'

export type SiteCreate = components['schemas']['SiteCreate']
export type SitePatch = components['schemas']['SitePatch']
type SitesCache = { sites: Site[] }

/** POST /sites; the new site goes into the cached list at once, so its pages resolve without a refetch. */
export function useCreateSite() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: SiteCreate) => unwrap(api.POST('/api/v1/sites', { body })),
    onSuccess: (created) => {
      const { snippet: _, ...site } = created
      qc.setQueryData<SitesCache>(keys.sites(), (d) => d && { sites: [...d.sites, site] })
      void qc.invalidateQueries({ queryKey: keys.sites() })
    },
  })
}

export function useUpdateSite(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: SitePatch) =>
      unwrap(api.PATCH('/api/v1/sites/{id}', { params: { path: { id: siteId } }, body })),
    onSuccess: (site) => {
      qc.setQueryData(keys.site(siteId), site)
      qc.setQueryData<SitesCache>(
        keys.sites(),
        (d) => d && { sites: d.sites.map((s) => (s.id === siteId ? site : s)) },
      )
      void qc.invalidateQueries({ queryKey: ['tracking-setup', siteId] })
      void qc.invalidateQueries({ queryKey: keys.site(siteId) }) // the snippet (getSite only) follows modules and host
    },
  })
}

/** A group: name, members and (optionally) time zone and currency. */
export type GroupFields = Pick<SiteCreate, 'org_id' | 'name' | 'site_ids' | 'timezone' | 'currency'>

/** Creates (no id) or changes a group; the list and the group refetch. */
export function useSaveGroup() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, org_id, ...body }: GroupFields & { id?: number }) =>
      id
        ? unwrap(
            api.PATCH('/api/v1/sites/{id}', { params: { path: { id } }, body: body as SitePatch }),
          )
        : unwrap(api.POST('/api/v1/sites', { body: { ...body, org_id, kind: 'group' } })),
    onSuccess: () => {
      invalidateSite(qc)
    },
  })
}

/** Delete in the UI moves the site to the trash (restorable for 30 days in Organization › General). */
export function useTrashSite(site: Pick<Site, 'id' | 'org_id' | 'name'>) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () =>
      unwrapEmpty(
        api.POST('/api/v1/sites/{id}/trash', {
          params: { path: { id: site.id } },
          body: { confirm_name: site.name },
        }),
      ),
    onSuccess: () => {
      qc.setQueryData<SitesCache>(
        keys.sites(),
        (d) => d && { sites: d.sites.filter((s) => s.id !== site.id) },
      )
      qc.removeQueries({ queryKey: keys.site(site.id) })
      void qc.invalidateQueries({ queryKey: keys.sites() })
      void qc.invalidateQueries({ queryKey: keys.org(site.org_id, 'trash') })
    },
  })
}

/**
 * The host the server will store for a typed domain or pasted URL: no scheme, port or path, lower
 * case, IDN in punycode (the browser's URL parser does the same as the API). Null if it is not one.
 */
export function normalizeDomain(input: string): string | null {
  const s = input.trim()
  if (!s || /\s/.test(s)) return null
  try {
    const u = new URL(s.includes('://') ? s : `http://${s}`)
    if (u.username || u.password) return null
    const host = u.hostname.replace(/\.$/, '').replace(/^\[(.*)\]$/, '$1')
    return host && host.length <= 253 ? host : null
  } catch {
    return null
  }
}

/** The browser's IANA time zone (the default for a new site). */
export const browserTimeZone = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'

/** All IANA zones the browser knows, plus UTC and `extra` (a stored zone the browser lacks). */
export function timeZoneOptions(extra?: string): ComboboxOption[] {
  const zones = new Set(Intl.supportedValuesOf('timeZone'))
  zones.add('UTC')
  if (extra) zones.add(extra)
  return [...zones].sort().map((z) => ({ value: z, label: z.replaceAll('_', ' ') }))
}

/** ISO 4217 codes the API accepts (mirror of internal/sites/sites.go). */
export const CURRENCIES = (
  'AED AFN ALL AMD ANG AOA ARS AUD AWG AZN BAM BBD BDT BGN BHD BIF BMD BND BOB BRL BSD BTN BWP ' +
  'BYN BZD CAD CDF CHF CLP CNY COP CRC CUP CVE CZK DJF DKK DOP DZD EGP ERN ETB EUR FJD FKP GBP GEL GHS GIP ' +
  'GMD GNF GTQ GYD HKD HNL HRK HTG HUF IDR ILS INR IQD IRR ISK JMD JOD JPY KES KGS KHR KMF KPW KRW KWD KYD ' +
  'KZT LAK LBP LKR LRD LSL LYD MAD MDL MGA MKD MMK MNT MOP MRU MUR MVR MWK MXN MYR MZN NAD NGN NIO NOK NPR ' +
  'NZD OMR PAB PEN PGK PHP PKR PLN PYG QAR RON RSD RUB RWF SAR SBD SCR SDG SEK SGD SHP SLE SLL SOS SRD SSP ' +
  'STN SVC SYP SZL THB TJS TMT TND TOP TRY TTD TWD TZS UAH UGX USD UYU UZS VES VND VUV WST XAF XCD XCG XOF ' +
  'XPF YER ZAR ZMW ZWG ZWL'
).split(' ')

export function currencyOptions(): ComboboxOption[] {
  let names: Intl.DisplayNames | undefined
  try {
    names = new Intl.DisplayNames([currentLocale().locale, 'en'], { type: 'currency' })
  } catch {
    names = undefined
  }
  return CURRENCIES.map((c) => ({ value: c, label: c, hint: names?.of(c) }))
}

const EURO = 'AT BE CY DE EE ES FI FR GR HR IE IT LT LU LV MT NL PT SI SK'.split(' ')
const REGION_CURRENCY: Record<string, string> = {
  US: 'USD',
  GB: 'GBP',
  CH: 'CHF',
  LI: 'CHF',
  JP: 'JPY',
  CA: 'CAD',
  AU: 'AUD',
  NZ: 'NZD',
  IN: 'INR',
  SE: 'SEK',
  NO: 'NOK',
  DK: 'DKK',
  PL: 'PLN',
  CZ: 'CZK',
  HU: 'HUF',
  RO: 'RON',
  BG: 'BGN',
  IS: 'ISK',
  BR: 'BRL',
  MX: 'MXN',
  CN: 'CNY',
  HK: 'HKD',
  KR: 'KRW',
  SG: 'SGD',
  ZA: 'ZAR',
  TR: 'TRY',
  IL: 'ILS',
  AE: 'AED',
  SA: 'SAR',
  UA: 'UAH',
  TW: 'TWD',
  TH: 'THB',
  ID: 'IDR',
  MY: 'MYR',
  PH: 'PHP',
  AR: 'ARS',
  CL: 'CLP',
  CO: 'COP',
}

/** Default currency for a region (e.g. "DE" → EUR, "US" → USD); EUR when unknown. */
export function currencyForRegion(region: string): string {
  if (EURO.includes(region)) return 'EUR'
  return REGION_CURRENCY[region] ?? 'EUR'
}

export const defaultCurrency = () => currencyForRegion(regionOf(currentLocale().locale))

export interface SiteForm {
  name: string
  domain: string
  timezone: string
  currency: string
  /** Purpose of a website ("Kind of website"); seeds its features, not stored. Default blog. */
  preset?: PresetId
}

/** Inline errors, mirroring the API rules (the server validates again). */
export function siteErrors(f: SiteForm): Partial<Record<keyof SiteForm, string>> {
  const e: Partial<Record<keyof SiteForm, string>> = {}
  const name = f.name.trim()
  if (!name) e.name = t('Enter a name, e.g. the name of the website.')
  else if ([...name].length > 100) e.name = t('Keep the name to 100 characters.')
  if (!f.domain.trim()) e.domain = t('Enter the domain, e.g. shop.example.com.')
  else if (!normalizeDomain(f.domain))
    e.domain = t('“{domain}” is not a domain. Enter it like shop.example.com.', {
      domain: f.domain.trim(),
    })
  if (!f.timezone) e.timezone = t('Choose a time zone.')
  if (!CURRENCIES.includes(f.currency)) e.currency = t('Choose a currency.')
  return e
}

export type TrackingSetup = components['schemas']['TrackingSetup']
export type TrackingHostCheck = components['schemas']['TrackingHostCheck']

/** GET /sites/{id}/tracking-host: DNS target (ADNEK_PUBLIC_IPS), admin host, snippet and CSP of a site. */
export function useTrackingSetup(siteId: number) {
  return useQuery({
    queryKey: ['tracking-setup', siteId],
    queryFn: () =>
      unwrap(api.GET('/api/v1/sites/{id}/tracking-host', { params: { path: { id: siteId } } })),
  })
}

/** POST /sites/{id}/tracking-host/check: DNS, TLS and "reaches this instance", run by the server. */
export function useCheckTrackingHost(siteId: number) {
  return useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/tracking-host/check', { params: { path: { id: siteId } } }),
      ),
  })
}

/** POST /sites/{id}/tracking-host/verify: looks up the DNS TXT record; the site and its setup refetch. */
export function useVerifyTrackingHost(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: () =>
      unwrap(
        api.POST('/api/v1/sites/{id}/tracking-host/verify', { params: { path: { id: siteId } } }),
      ),
    onSuccess: (setup) => {
      qc.setQueryData(['tracking-setup', siteId], setup)
      void qc.invalidateQueries({ queryKey: keys.site(siteId) })
      void qc.invalidateQueries({ queryKey: keys.sites() })
    },
  })
}
