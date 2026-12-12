import { createFileRoute } from '@tanstack/react-router'
import { FunnelsPage } from '@/features/funnels/funnels-page'

/** Conversions › Funnels; `?action=new` opens the builder (⌘K "New funnel"). */
export const Route = createFileRoute('/_app/sites/$siteId/funnels/')({
  validateSearch: (s: Record<string, unknown>): { action?: string } =>
    s.action === 'new' ? { action: 'new' } : {},
  component: FunnelsPage,
})
