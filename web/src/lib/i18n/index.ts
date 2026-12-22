/**
 * UI strings in English and German. English text is the key: `en.ts` is the
 * source of truth, `de.ts` is typed against it, so a missing or stale German string fails the typecheck.
 *
 *   t('Save')                                  plain string
 *   t('Remove {name}', { name })               interpolation; numbers are formatted with lib/format
 *   t('{count} visits', { count })             plurals: an en/de entry may be { one, other } (Intl.PluralRules)
 *   tr('Read the {link}.', { link: <a…/> })    rich: placeholders become React nodes
 *
 * `t` is a plain function: the language is fixed per page load (changing it reloads), so module-level
 * constants may call it as long as they are imported after `initI18n()` (main.tsx). Without init (tests) it
 * returns English.
 */
import { createElement, Fragment, type ReactNode } from 'react'
import { formatCount } from '../format'
import { currentLocale, isUiLanguage, localeSettings, type UiLanguage } from '../locale'
import { en } from './en'

export type MessageKey = keyof typeof en
export type Message = string | { one: string; other: string }
export type Catalog = Record<MessageKey, Message>

let catalog: Catalog = en
let language: UiLanguage = 'en'
let plural: Intl.PluralRules | undefined

/** Loads the current UI language's catalog (German is a lazy chunk) and sets <html lang>. */
export async function initI18n(lang: string = localeSettings().uiLanguage): Promise<void> {
  language = isUiLanguage(lang) ? lang : 'en'
  catalog = language === 'de' ? (await import('./de')).de : en
  plural = undefined
  if (typeof document !== 'undefined') document.documentElement.lang = language
}

/** The UI language the strings are in. */
export const uiLanguage = (): UiLanguage => language

// House style: no serial comma in English ("a, b and c"), so en lists use en-GB rules.
const listLocale = () => (language === 'en' ? 'en-GB' : language)

/** "a, b and c" / "a, b oder c" in the UI language. */
export const joinAnd = (items: string[]): string =>
  new Intl.ListFormat(listLocale(), { type: 'conjunction' }).format(items)
export const joinOr = (items: string[]): string =>
  new Intl.ListFormat(listLocale(), { type: 'disjunction' }).format(items)

/** A label used inside a sentence ("12 visits"): lowercase in English, unchanged in German (nouns stay capitalised). */
export const lower = (s: string): string => (language === 'de' ? s : s.toLowerCase())

/** Placeholder values; null/undefined render as nothing. */
type Value = string | number | null | undefined
type Vars = Record<string, Value>

/** The `{name}` placeholders of a message key ("Remove {name}" → "name"). */
type Placeholders<S extends string> = S extends `${string}{${infer K}}${infer Rest}`
  ? (K extends `${string}${' ' | '"' | ':' | '{'}${string}` ? never : K) | Placeholders<Rest>
  : never
type IsUnion<T, U = T> = T extends unknown ? ([U] extends [T] ? false : true) : never
/**
 * The vars a key needs: required with every placeholder when the key has any (a missing one would
 * render "{name}" literally), optional otherwise. Keys only known at run time (a union) stay loose.
 */
type VarsFor<K extends string> =
  true extends IsUnion<K>
    ? [vars?: Vars]
    : [Placeholders<K>] extends [never]
      ? [vars?: Vars]
      : [vars: Record<Placeholders<K>, Value> & Vars]

function pick(key: MessageKey, count: unknown): string {
  const m = catalog[key] ?? en[key] ?? key
  if (typeof m === 'string') return m
  plural ??= new Intl.PluralRules(language)
  return typeof count === 'number' && plural.select(count) === 'one' ? m.one : m.other
}

/** The message for `key` in the UI language, `{name}` placeholders filled from `vars`. */
export function t<K extends MessageKey>(key: K, ...[vars]: VarsFor<K>): string {
  const s = pick(key, vars?.count)
  if (!vars) return s
  return s.replace(/\{(\w+)\}/g, (m, k: string) => {
    if (!(k in vars)) return m
    const v = vars[k]
    return typeof v === 'number' ? formatCount(v, 'table', currentLocale().locale) : (v ?? '')
  })
}

/** Like `t`, but placeholders may be React nodes (links, <strong>, <kbd>) placed by the translation. */
export function tr<K extends MessageKey>(
  key: K,
  vars: (true extends IsUnion<K> ? unknown : Record<Placeholders<K>, ReactNode>) &
    Record<string, ReactNode>,
): ReactNode {
  const parts = pick(key, vars.count).split(/\{(\w+)\}/)
  return parts.map((p, i) => {
    if (i % 2 === 0) return p
    const v = vars[p]
    const node = typeof v === 'number' ? formatCount(v, 'table', currentLocale().locale) : v
    return createElement(Fragment, { key: i }, node === undefined ? `{${p}}` : node)
  })
}
