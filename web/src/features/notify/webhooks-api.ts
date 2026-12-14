import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'
import { t } from '@/lib/i18n'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type EventWebhook = Json<
  paths['/api/v1/sites/{id}/webhooks']['get']['responses']['200']
>['webhooks'][number]
export type EventWebhookFields = Json<paths['/api/v1/sites/{id}/webhooks']['post']['requestBody']>
export type WebhookEvent = EventWebhookFields['events'][number]

/** distribution.md §4: what a webhook posts, in words. */
export function eventsText(
  w: { events: string[]; goal_ids?: number[] | null },
  goalName: (id: number) => string,
) {
  const parts: string[] = []
  if (w.events.includes('goal')) {
    const ids = w.goal_ids ?? []
    parts.push(
      ids.length
        ? t('Goal reached: {map}', { map: ids.map(goalName).join(', ') })
        : t('Goal reached (all goals)'),
    )
  }
  if (w.events.includes('order')) parts.push(t('Orders'))
  if (w.events.includes('refund')) parts.push(t('Refunds'))
  if (w.events.includes('error_group')) parts.push(t('Error groups'))
  return parts.join(' · ')
}

const key = (siteId: number) => ['event-webhooks', siteId] as const

export function useEventWebhooks(siteId: number) {
  return useQuery({
    queryKey: key(siteId),
    queryFn: () =>
      unwrap(api.GET('/api/v1/sites/{id}/webhooks', { params: { path: { id: siteId } } })),
    select: (d) => d.webhooks ?? [],
  })
}

export function useSaveEventWebhook(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, ...fields }: EventWebhookFields & { id?: number }) => {
      const body = { ...fields, goal_ids: fields.goal_ids ?? [] }
      return id
        ? unwrap(
            api.PATCH('/api/v1/sites/{id}/webhooks/{webhookId}', {
              params: { path: { id: siteId, webhookId: id } },
              body,
            }),
          )
        : unwrap(
            api.POST('/api/v1/sites/{id}/webhooks', { params: { path: { id: siteId } }, body }),
          )
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: key(siteId) }),
  })
}

export function useDeleteEventWebhook(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async (id: number) => {
      const { response } = await api.DELETE('/api/v1/sites/{id}/webhooks/{webhookId}', {
        params: { path: { id: siteId, webhookId: id } },
      })
      if (!response.ok)
        throw new Error(
          t('Could not delete the webhook ({status}).', { status: String(response.status) }),
        )
    },
    onSuccess: () => qc.invalidateQueries({ queryKey: key(siteId) }),
  })
}

export function useTestEventWebhook(siteId: number) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: number) =>
      unwrap(
        api.POST('/api/v1/sites/{id}/webhooks/{webhookId}/test', {
          params: { path: { id: siteId, webhookId: id } },
        }),
      ),
    onSettled: () => qc.invalidateQueries({ queryKey: ['deliveries'] }),
  })
}
