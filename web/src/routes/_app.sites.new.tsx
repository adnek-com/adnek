import { createFileRoute } from '@tanstack/react-router'
import { AddSite } from '@/features/sites/add-site'

/** Add website; `?kind=app` adds an app (app IDs instead of a domain). */
export const Route = createFileRoute('/_app/sites/new')({
  validateSearch: (s: Record<string, unknown>): { kind?: 'app' } =>
    s.kind === 'app' ? { kind: 'app' } : {},
  component: AddSite,
})
