/**
 * Locale resolution (design-system §4.8). Words follow the UI language, digits and date order
 * follow the user's region: formatting locale = `${uiLanguage}-${region}` (e.g. en-DE).
 * Country and language names use the UI language only.
 * UI language: the user's choice (stored here, synced with the account) > browser languages > en.
 */

export const UI_LANGUAGES = ['en', 'de'] as const
export type UiLanguage = (typeof UI_LANGUAGES)[number]

const LANGUAGE_KEY = 'adnek_language'
const REGION_KEY = 'adnek_region'

export interface LocaleSettings {
  uiLanguage: string
  /** ISO 3166 region code or '' for none. */
  region: string
}

/** Region subtag of a BCP 47 tag ("de-DE" → "DE", "zh-Hant-TW" → "TW", "en" → ""). */
export function regionOf(tag: string | undefined): string {
  if (!tag) return ''
  try {
    return new Intl.Locale(tag).region ?? ''
  } catch {
    return ''
  }
}

/** The locale passed to Intl.NumberFormat / DateTimeFormat / RelativeTimeFormat. */
export function formattingLocale({ uiLanguage, region }: LocaleSettings): string {
  const tag = region ? `${uiLanguage}-${region}` : uiLanguage
  try {
    return Intl.getCanonicalLocales(tag)[0] ?? uiLanguage
  } catch {
    return uiLanguage
  }
}

function stored(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

/** A language in its own words (Deutsch, English). */
export const ownLanguageName = (l: string): string =>
  new Intl.DisplayNames([l], { type: 'language' }).of(l) ?? l

export const isUiLanguage = (l: string | null | undefined): l is UiLanguage =>
  !!l && (UI_LANGUAGES as readonly string[]).includes(l)

/** The first browser language with a UI ("de-AT" → de), else en. */
export function browserUiLanguage(languages: readonly string[]): UiLanguage {
  for (const l of languages) {
    const base = l.split('-')[0]?.toLowerCase()
    if (isUiLanguage(base)) return base
  }
  return 'en'
}

const browserLanguages = (): readonly string[] =>
  typeof navigator === 'undefined'
    ? []
    : navigator.languages?.length
      ? navigator.languages
      : [navigator.language]

/** The UI language chosen in this browser, if any. */
export const storedUiLanguage = (): UiLanguage | undefined => {
  const l = stored(LANGUAGE_KEY)
  return isUiLanguage(l) ? l : undefined
}

/** Stores this browser's UI language only (the region stays automatic unless chosen). */
export function setStoredUiLanguage(l: UiLanguage): void {
  try {
    localStorage.setItem(LANGUAGE_KEY, l)
  } catch {
    // Storage blocked: the choice applies to this page only.
  }
  document.documentElement.lang = l
}

/** Current settings: stored choices, else the browser's UI language and region. */
export function localeSettings(
  browserLanguage: string | undefined = browserLanguages()[0],
): LocaleSettings {
  const lang = stored(LANGUAGE_KEY)
  const uiLanguage = isUiLanguage(lang)
    ? lang
    : browserUiLanguage(browserLanguage ? [browserLanguage, ...browserLanguages()] : [])
  const region = stored(REGION_KEY) ?? regionOf(browserLanguage)
  return { uiLanguage, region: /^[A-Z]{2}$|^\d{3}$/.test(region) ? region : '' }
}

/** Persists the choice and updates <html lang>. Pass region '' for "no region". */
export function setLocaleSettings(s: LocaleSettings): void {
  try {
    localStorage.setItem(LANGUAGE_KEY, s.uiLanguage)
    localStorage.setItem(REGION_KEY, s.region)
  } catch {
    // Storage blocked: settings apply to this page only.
  }
  document.documentElement.lang = s.uiLanguage
}

let cached: { key: string; locale: string; uiLanguage: string } | undefined

/** Resolved locales, cached until settings change. */
export function currentLocale(): { locale: string; uiLanguage: string } {
  const s = localeSettings()
  const key = `${s.uiLanguage}|${s.region}`
  if (cached?.key !== key) cached = { key, locale: formattingLocale(s), uiLanguage: s.uiLanguage }
  return cached
}
