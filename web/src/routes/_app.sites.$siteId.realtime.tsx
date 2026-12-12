import { createFileRoute } from '@tanstack/react-router'
import { RealtimePage } from '@/features/realtime/realtime-page'

export const Route = createFileRoute('/_app/sites/$siteId/realtime')({ component: RealtimePage })
