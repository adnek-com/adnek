import { dayKey } from '@/lib/dates'
import { t } from '@/lib/i18n'
import { type SiteForm, siteErrors } from '../sites/sites-api'

/**
 * An iOS bundle id or Android package name: two or more dot-separated segments of letters, digits,
 * "_" or "-", starting with a letter (Android is stricter; the store rejects what this lets through).
 */
const APP_ID = /^[a-z][a-z0-9_-]*(\.[a-z0-9_-]+)+$/i

/** Inline error for one app id field ('' = empty, checked by the caller). */
export function appIdError(id: string): string | undefined {
  const s = id.trim()
  if (!s || APP_ID.test(s)) return undefined
  return t('“{id}” is not an app ID. Enter it like com.example.shop.', { id: s })
}

/**
 * The site's hosts from the two app id fields: the first id is the domain, a different second one
 * an allowed host (the API lower-cases both). Undefined while neither is filled in.
 */
export function appHosts(
  ios: string,
  android: string,
): { domain: string; extra?: string } | undefined {
  const [a, b] = [ios.trim(), android.trim()]
  const domain = a || b
  if (!domain) return undefined
  return a && b && a.toLowerCase() !== b.toLowerCase() ? { domain, extra: b } : { domain }
}

/** Add site errors for an app: the site fields plus both app ids (at least one, each well formed). */
export function appSiteErrors(
  f: SiteForm,
  ios: string,
  android: string,
): Partial<Record<keyof SiteForm | 'ios' | 'android', string>> {
  const { domain: _, ...e } = siteErrors({ ...f, domain: appHosts(ios, android)?.domain ?? '' })
  const out: Partial<Record<keyof SiteForm | 'ios' | 'android', string>> = { ...e }
  const none = !ios.trim() && !android.trim()
  const iosError = none
    ? t('Enter the iOS bundle ID, the Android package name or both.')
    : appIdError(ios)
  if (iosError) out.ios = iosError
  const androidError = appIdError(android)
  if (androidError) out.android = androidError
  return out
}

/** The adnek_flutter setup: pubspec and main.dart (endpoint = the instance base URL; the SDK adds /api/event). */
export function flutterSetup(siteId: number, origin: string) {
  return {
    // Not on pub.dev yet: a git dependency until the first release.
    pubspec: `dependencies:
  adnek_flutter:
    git:
      url: https://github.com/adnek-com/adnek-flutter.git
      ref: v0.1.1`,
    main: `import 'package:adnek_flutter/adnek_flutter.dart';

Future<void> main() async {
  await Adnek.init(const AdnekConfig(endpoint: '${origin}', siteId: ${siteId}));
  Adnek.captureErrors();
  runApp(const MyApp());
}

// In your MaterialApp:
// navigatorObservers: [AdnekNavigatorObserver()],`,
  }
}

export interface AdoptionSeries {
  version: string
  /** Share of the day's visitors (0–1); null on days without visitors. */
  shares: (number | null)[]
}

/**
 * Version adoption: each of the `top` versions with the most visitors in the period, as its share of
 * every day's visitors. A visitor who updated during a day counts in both versions that day, so a
 * day's shares can sum to slightly more than 100 %.
 */
export function adoption(
  rows: Record<string, unknown>[],
  days: string[],
  timeZone: string,
  top = 5,
): AdoptionSeries[] {
  const perDay = new Map<string, number>()
  const perVersion = new Map<string, Map<string, number>>()
  for (const r of rows) {
    const day = dayKey(r.date, timeZone)
    const version = String(r.app_version ?? '')
    const n = Number(r.visitors ?? 0)
    perDay.set(day, (perDay.get(day) ?? 0) + n)
    const m = perVersion.get(version) ?? new Map<string, number>()
    m.set(day, (m.get(day) ?? 0) + n)
    perVersion.set(version, m)
  }
  const total = (m: Map<string, number>) => [...m.values()].reduce((a, b) => a + b, 0)
  return [...perVersion.entries()]
    .sort((a, b) => total(b[1]) - total(a[1]) || b[0].localeCompare(a[0], 'en', { numeric: true }))
    .slice(0, top)
    .map(([version, m]) => ({
      version,
      shares: days.map((d) => {
        const all = perDay.get(d)
        return all ? (m.get(d) ?? 0) / all : null
      }),
    }))
}

/** Crashes and handled exceptions of an error group from its `crashes` and `exceptions` metrics. */
export function crashCounts(row: Record<string, unknown> | undefined): {
  crashes: number
  handled: number
} {
  const crashes = Number(row?.crashes ?? 0)
  return { crashes, handled: Math.max(0, Number(row?.exceptions ?? 0) - crashes) }
}
