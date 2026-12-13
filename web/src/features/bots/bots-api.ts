import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'
import { t } from '@/lib/i18n'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type BotsReport = Json<paths['/api/v1/sites/{id}/bots']['get']['responses']['200']>
export type AITrafficReport = Json<
  paths['/api/v1/sites/{id}/ai-traffic']['get']['responses']['200']
>
export type BotFigures = BotsReport['top_bots'][number]
export type BotPage = BotsReport['top_pages'][number]
export type AIKind = 'referrals' | 'agents' | 'fetches' | 'crawlers'

/** The Bots report of a website in a period (`getBots`); off without a period. */
export function useBots(siteId: number, period: Period | undefined, timezone: string) {
  return useQuery({
    queryKey: ['bots', siteId, period, timezone],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/bots', {
          params: { path: { id: siteId }, query: { ...(period as Period), timezone } },
        }),
      ),
    enabled: period !== undefined,
    placeholderData: keepPreviousData,
  })
}

/** The AI traffic report of a website in a period (`getAITraffic`); off without a period. */
export function useAITraffic(siteId: number, period: Period | undefined, timezone: string) {
  return useQuery({
    queryKey: ['ai-traffic', siteId, period, timezone],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/ai-traffic', {
          params: { path: { id: siteId }, query: { ...(period as Period), timezone } },
        }),
      ),
    enabled: period !== undefined,
    placeholderData: keepPreviousData,
  })
}

/** Bot categories in the order of the report's legend; colours follow this order. */
export const BOT_CATEGORIES = [
  'search',
  'ai',
  'ai_user',
  'preview',
  'monitor',
  'automation',
  'crawler',
  'no_ua',
] as const

/** The display name of a bot category. */
export function categoryLabel(c: string): string {
  switch (c) {
    case 'search':
      return t('Search engines')
    case 'ai':
      return t('AI crawlers')
    case 'ai_user':
      return t('AI assistants')
    case 'preview':
      return t('Link previews')
    case 'monitor':
      return t('Monitors')
    case 'automation':
      return t('Scripts and headless browsers')
    case 'crawler':
      return t('Other crawlers')
    case 'no_ua':
      return t('No user agent')
  }
  return c
}

/** Sources that see every request, not only bots that run JavaScript. */
export const SERVER_SOURCES = ['log', 'cloudfront', 'cloudflare']

/** The display name of a bot hit source. */
export function sourceLabel(s: string): string {
  switch (s) {
    case 'tracker':
      return t('Tracker')
    case 'log':
      return t('Server logs')
    case 'cloudfront':
      return 'CloudFront'
    case 'cloudflare':
      return 'Cloudflare'
  }
  return s
}

/** Day × category matrix of the trend: one array of counts per category, aligned with days. */
export function trendSeries(
  trend: BotsReport['trend'],
  days: string[],
): { category: string; values: number[] }[] {
  const index = new Map(days.map((d, i) => [d, i]))
  const out = new Map<string, number[]>()
  for (const p of trend) {
    const i = index.get(p.day)
    if (i === undefined) continue
    let row = out.get(p.category)
    if (!row) {
      row = days.map(() => 0)
      out.set(p.category, row)
    }
    row[i] = (row[i] ?? 0) + p.hits
  }
  const order = (c: string) => {
    const i = BOT_CATEGORIES.indexOf(c as (typeof BOT_CATEGORIES)[number])
    return i < 0 ? BOT_CATEGORIES.length : i
  }
  return [...out.entries()]
    .sort((a, b) => order(a[0]) - order(b[0]))
    .map(([category, values]) => ({ category, values }))
}

/** One kind's counts per day of the AI traffic trend. */
export function aiSeries(trend: AITrafficReport['trend'], days: string[], kind: AIKind): number[] {
  const byDay = new Map(trend.filter((p) => p.kind === kind).map((p) => [p.day, p.count]))
  return days.map((d) => byDay.get(d) ?? 0)
}

/** ⌘K / ledger filter terms of the two rows. */
export const BOTS_ALIASES = ['bots', 'crawlers', 'spiders', 'googlebot', 'seo', 'robots']
export const AI_ALIASES = [
  'ai',
  'chatgpt',
  'gptbot',
  'llm',
  'ai crawlers',
  'ai assistants',
  'agents',
]
