import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ApiError, api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type HeatmapQuery = Json<paths['/api/v1/sites/{id}/heatmap']['post']['requestBody']>
export type Heatmap = Json<paths['/api/v1/sites/{id}/heatmap']['post']['responses']['200']>
export type Device = NonNullable<HeatmapQuery['device']>
export type HeatmapType = NonNullable<HeatmapQuery['type']>

/** The heatmap of one page and device class; 4xx answers are final. */
export function useHeatmap(siteId: number, q: HeatmapQuery, enabled = true) {
  return useQuery({
    queryKey: ['heatmap', siteId, q],
    queryFn: () =>
      unwrap(api.POST('/api/v1/sites/{id}/heatmap', { params: { path: { id: siteId } }, body: q })),
    enabled,
    retry: (n, e) => !(e instanceof ApiError && e.status < 500) && n < 2,
    staleTime: 60_000,
    placeholderData: keepPreviousData,
  })
}

/** Viewport width of the framed page per device class (a typical screen of each class). */
export const FRAME_WIDTH: Record<Device, number> = { desktop: 1280, tablet: 820, mobile: 390 }

/**
 * The overlay message for the tracker in the framed page (tracker/src/hm.ts): click points as
 * [selector, x %, y %, page x ‰, page y px, n], move cells as [page x ‰, page y px, n], scroll reach
 * as [depth %, share]. Aggregates only, for the page itself.
 */
export function overlayMessage(h: Heatmap) {
  return {
    adnek: 'heatmap',
    type: h.type,
    points: h.points.map((p) =>
      h.type === 'click'
        ? [p.selector ?? '', p.x ?? 0, p.y ?? 0, p.px, p.py, p.n]
        : [p.px, p.py, p.n],
    ),
    scroll: h.scroll.map((r) => [r.depth, r.share]),
  }
}

/**
 * The URL to frame: the page with the overlay marker, only when its origin is the one the API
 * checked against the website's hosts (frame_origin); else nothing is framed.
 */
export function frameSrc(
  page: string,
  frameOrigin: string | undefined,
  ui: string,
): string | undefined {
  try {
    if (!frameOrigin || new URL(page).origin !== frameOrigin) return undefined
  } catch {
    return undefined
  }
  return `${page}#adnek-heatmap=${encodeURIComponent(ui)}`
}
