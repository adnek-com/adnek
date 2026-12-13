import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import type { Period } from '@/lib/dates'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type FormsReport = Json<paths['/api/v1/sites/{id}/forms']['get']['responses']['200']>
export type FormRow = FormsReport['forms'][number]
export type FormField = NonNullable<FormsReport['fields']>[number]

/** The forms report of a website in a period (`getForms`); with `form`, that form and its fields. */
export function useForms(siteId: number, period: Period, timezone: string, form?: string) {
  return useQuery({
    queryKey: ['forms', siteId, period, timezone, form ?? ''],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/forms', {
          params: { path: { id: siteId }, query: { ...period, timezone, form } },
        }),
      ),
    placeholderData: keepPreviousData,
  })
}

/** ⌘K / ledger filter terms of the Forms row. */
export const FORM_ALIASES = ['forms', 'form analytics', 'form abandonment', 'fields', 'drop-off']
