import { createFileRoute } from '@tanstack/react-router'
import { Overview } from '@/features/overview/overview'

export const Route = createFileRoute('/_app/sites/$siteId/')({ component: Overview })
