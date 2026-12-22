import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import { invalidateSite } from '@/lib/api/keys'
import type { components } from '@/lib/api/schema.gen'
import { t } from '@/lib/i18n'

export type Privacy = components['schemas']['Privacy']
export type PrivacyPatch = components['schemas']['PrivacyPatch']
export type RetentionMonths = Privacy['retention_months']

export const RETENTION: { value: RetentionMonths; label: string }[] = [
  { value: 6, label: t('6 months') },
  { value: 13, label: t('13 months') },
  { value: 25, label: t('25 months') },
  { value: 37, label: t('37 months') },
  { value: 0, label: t('Forever') },
]

/** Plain-language consequence of a retention choice. */
export const retentionConsequence = (m: number) =>
  m === 0
    ? t('Data is kept until you delete the website or app.')
    : t('Data older than {m} months is deleted daily. Deleted data cannot be restored.', { m })

export function usePrivacy(siteId: number | undefined) {
  return useQuery({
    queryKey: ['privacy', siteId],
    queryFn: () =>
      unwrap(api.GET('/api/v1/sites/{id}/privacy', { params: { path: { id: siteId as number } } })),
    enabled: siteId !== undefined,
  })
}

export function useSavePrivacy(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (body: PrivacyPatch) =>
      unwrap(api.PATCH('/api/v1/sites/{id}/privacy', { params: { path: { id: siteId } }, body })),
    onSuccess: (p) => {
      qc.setQueryData(['privacy', siteId], p)
      invalidateSite(qc, siteId) // the snippet follows the consent mode and hosts
    },
  })
}

const V4 = /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/

/** Client-side mirror of the API's IP range rule (the server validates again). */
export function validIPRange(s: string): boolean {
  const [addr, bits, extra] = s.split('/')
  if (extra !== undefined || addr === undefined) return false
  const m = V4.exec(addr)
  const max = m ? 32 : 128
  if (
    m
      ? m.slice(1).some((o) => Number(o) > 255)
      : !/^[0-9a-f:.]+$/i.test(addr) || !addr.includes(':')
  )
    return false
  return bits === undefined || (/^\d{1,3}$/.test(bits) && Number(bits) <= max)
}

export type ListField =
  | 'allowed_hosts'
  | 'referral_exclusions'
  | 'excluded_ips'
  | 'excluded_user_agents'
  | 'excluded_query_params'

/** One editable list of the privacy settings: limits and per-entry rules mirror the API. */
export interface PrivacyList {
  field: ListField
  label: string
  /** Accessible name of one entry ("IP address or range 2"). */
  entry: string
  placeholder: string
  max: number
  /** Error for one trimmed entry, else undefined. */
  validate: (v: string) => string | undefined
}

/** A list label inside a sentence ("Add allowed hosts…"); acronyms keep their case ("Add URL parameters…"). */
export const inSentence = (label: string) =>
  /^[A-Z]{2}/.test(label) ? label : label.charAt(0).toLowerCase() + label.slice(1)

export const PRIVACY_LISTS = {
  hosts: {
    field: 'allowed_hosts',
    label: t('Allowed hosts'),
    entry: t('Host'),
    placeholder: 'staging.example.com',
    max: 50,
    validate: (v) =>
      /[\s@,]/.test(v) || v.length > 253
        ? t('Not a host name. Enter it like staging.example.com.')
        : undefined,
  },
  refs: {
    field: 'referral_exclusions',
    label: t('Referral exclusions'),
    entry: t('Host'),
    placeholder: 'checkout.stripe.com',
    max: 50,
    validate: (v) =>
      /[\s@,/]/.test(v) || v.length > 253
        ? t('Not a host name. Enter it like checkout.stripe.com.')
        : undefined,
  },
  ips: {
    field: 'excluded_ips',
    label: t('IP addresses'),
    entry: t('IP address or range'),
    placeholder: t('203.0.113.7 or 10.0.0.0/8'),
    max: 100,
    validate: (v) =>
      validIPRange(v)
        ? undefined
        : t('Not an IP address or range, e.g. 203.0.113.7 or 10.0.0.0/8.'),
  },
  uas: {
    field: 'excluded_user_agents',
    label: t('User agents'),
    entry: t('User agent text'),
    placeholder: t('UptimeRobot'),
    max: 50,
    validate: (v) => ([...v].length > 200 ? t('Keep each entry to 200 characters.') : undefined),
  },
  params: {
    field: 'excluded_query_params',
    label: t('URL parameters'),
    entry: t('Parameter name'),
    placeholder: 'gclid',
    max: 50,
    validate: (v) =>
      /^(utm|mtm)_/i.test(v)
        ? t('A campaign parameter: reports need it for attribution.')
        : /[\s&=#?]/.test(v) || v.length > 100
          ? t('Not a parameter name. Enter only the name, e.g. gclid.')
          : undefined,
  },
} as const satisfies Record<string, PrivacyList>

/** The copy-paste opt-out widget for a site's privacy policy page. Uses the tracker's command queue,
 *  so it works before and after adnek.js has loaded. The opt-out is a cookie of the tracking host
 *  (docs/tracking/README.md, opt-out): the widget reads its state from GET …/api/optout next to the
 *  tracker's event endpoint, never from the page's storage. */
export const OPT_OUT_SNIPPET = `<div id="adnek-optout">
  <input type="checkbox" id="adnek-optout-box" checked>
  <label for="adnek-optout-box">Include my visits in this website's anonymous statistics</label>
  <p id="adnek-optout-status" aria-live="polite"></p>
</div>
<script>
(function () {
  var box = document.getElementById('adnek-optout-box');
  var status = document.getElementById('adnek-optout-status');
  window.adnek = window.adnek || function () { (window.adnek.q = window.adnek.q || []).push(arguments) };
  function show() {
    status.textContent = box.checked
      ? 'Your visits are counted anonymously, without cookies.'
      : 'You are opted out. Your visits in this browser are not counted.';
  }
  var s = document.querySelector('script[data-site]');
  if (s) fetch(new URL('optout', new URL(s.dataset.api || 'api/event', s.src)), { credentials: 'include' })
    .then(function (r) { return r.json() })
    .then(function (j) { box.checked = !j.opted_out; show() })
    .catch(function () {});
  box.addEventListener('change', function () { window.adnek(box.checked ? 'optin' : 'optout'); show() });
  show();
})();
</script>`

export type URLRule = components['schemas']['URLRule']

/** One RE2 rule as a browser RegExp and replacement (named groups (?P<n>…) and ${n}, a leading (?i)), else undefined. */
function jsRule(r: URLRule): [RegExp, string] | undefined {
  try {
    const i = r.pattern.startsWith('(?i)')
    const re = new RegExp(r.pattern.slice(i ? 4 : 0).replaceAll('(?P<', '(?<'), i ? 'gi' : 'g')
    const rep = r.replacement.replace(
      /\$(?:\{(\w+)\}|(\w+))/g,
      (_, braced?: string, bare?: string) => {
        const g = (braced ?? bare) as string
        return /^\d+$/.test(g) ? `$${g}` : `$<${g}>`
      },
    )
    return [re, rep]
  } catch {
    return undefined
  }
}

/**
 * Live preview of the server's URL rewrite (sites.Privacy.RewriteURL): the rules in order on the part after the host.
 * The browser's regex engine stands in for RE2; a pattern it cannot read is skipped and counted in `skipped` (the
 * server checks every pattern when you save).
 */
export function rewriteURL(url: string, rules: URLRule[]): { url: string; skipped: number } {
  const scheme = url.indexOf('://')
  const after = scheme < 0 ? 0 : url.slice(scheme + 3).search(/[/?#]/)
  if (after < 0) return { url, skipped: 0 }
  const cut = scheme < 0 ? 0 : scheme + 3 + after
  let rest = url.slice(cut)
  let skipped = 0
  for (const r of rules) {
    const js = jsRule(r)
    if (js) rest = rest.replace(js[0], js[1])
    else skipped++
  }
  return { url: url.slice(0, cut) + rest, skipped }
}
