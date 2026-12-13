import { createFileRoute } from '@tanstack/react-router'
import { HeatmapsPage, type HeatmapsSearch } from '@/features/heatmaps/heatmaps-page'

/** Behavior › Heatmaps; `url`, `device` and `type` pick the heatmap. */
export const Route = createFileRoute('/_app/sites/$siteId/heatmaps')({
  validateSearch: (s: Record<string, unknown>): HeatmapsSearch => ({
    ...(typeof s.url === 'string' && /^https?:\/\//.test(s.url) ? { url: s.url } : {}),
    ...(s.device === 'tablet' || s.device === 'mobile' ? { device: s.device } : {}),
    ...(s.type === 'move' || s.type === 'scroll' ? { type: s.type } : {}),
  }),
  component: HeatmapsPage,
})
