import { createFileRoute } from '@tanstack/react-router'
import { ConsentPage } from '@/features/iam/consent'

/** The raw authorize query string is forwarded verbatim to the consent API (no re-encoding). */
export const Route = createFileRoute('/oauth/consent')({
  component: () => <ConsentPage query={window.location.search.replace(/^\?/, '')} />,
})
