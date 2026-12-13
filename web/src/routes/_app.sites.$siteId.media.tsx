import { createFileRoute } from '@tanstack/react-router'
import { MediaPage, type MediaSearch } from '@/features/media/media-page'

/** Behavior › Media; `media` opens one video or audio with its drop-off. */
export const Route = createFileRoute('/_app/sites/$siteId/media')({
  validateSearch: (s: Record<string, unknown>): MediaSearch =>
    typeof s.media === 'string' && s.media ? { media: s.media.slice(0, 200) } : {},
  component: function MediaRoute() {
    return <MediaPage media={Route.useSearch().media} />
  },
})
