import { createFileRoute, notFound } from '@tanstack/react-router'
import { RecordingPage } from '@/features/recordings/recording-page'

/** One session recording: the player beside its pages and visit. */
export const Route = createFileRoute('/_app/sites/$siteId/recordings/$recordingId')({
  beforeLoad: ({ params }) => {
    if (!/^[0-9a-f-]{36}$/.test(params.recordingId)) throw notFound()
  },
  component: function RecordingRoute() {
    const { recordingId } = Route.useParams()
    return <RecordingPage key={recordingId} recordingId={recordingId} />
  },
})
