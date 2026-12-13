import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'
import { formatPercent } from '@/lib/format'
import { t } from '@/lib/i18n'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type MediaReport = Json<paths['/api/v1/sites/{id}/media']['get']['responses']['200']>
export type MediaRow = MediaReport['media'][number]

/** The media report of a website in a period (`getMedia`); with `media`, only that one. */
export function useMedia(siteId: number, period: Period, timezone: string, media?: string) {
  return useQuery({
    queryKey: ['media', siteId, period, timezone, media ?? ''],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/media', {
          params: { path: { id: siteId }, query: { ...period, timezone, media } },
        }),
      ),
    placeholderData: keepPreviousData,
  })
}

/** The name a media goes by: its title, else the last part of its URL. */
export function mediaLabel(m: Pick<MediaRow, 'title' | 'media'>): string {
  if (m.title) return m.title
  const last = m.media.replace(/\/+$/, '').split('/').pop() || m.media
  try {
    return decodeURIComponent(last)
  } catch {
    return last
  }
}

/** Drop-off by progress: the plays that reached each step, the first being every play. */
export function progressSteps(m: MediaRow) {
  return [
    { id: 'plays', label: t('Started'), count: m.plays },
    { id: '25', label: t('Reached {share}', { share: formatPercent(0.25) }), count: m.reached_25 },
    { id: '50', label: t('Reached {share}', { share: formatPercent(0.5) }), count: m.reached_50 },
    { id: '75', label: t('Reached {share}', { share: formatPercent(0.75) }), count: m.reached_75 },
    { id: 'end', label: t('Completed'), count: m.completions },
  ]
}

/** ⌘K / ledger filter terms of the Media row. */
export const MEDIA_ALIASES = ['media', 'video', 'audio', 'youtube', 'vimeo', 'plays']
