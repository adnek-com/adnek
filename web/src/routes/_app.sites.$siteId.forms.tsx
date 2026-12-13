import { createFileRoute } from '@tanstack/react-router'
import { FormsPage, type FormsSearch } from '@/features/forms/forms-page'

/** Behavior › Forms; `form` opens one form with its fields. */
export const Route = createFileRoute('/_app/sites/$siteId/forms')({
  validateSearch: (s: Record<string, unknown>): FormsSearch =>
    typeof s.form === 'string' && s.form ? { form: s.form.slice(0, 200) } : {},
  component: function FormsRoute() {
    return <FormsPage form={Route.useSearch().form} />
  },
})
