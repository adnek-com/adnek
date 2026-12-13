import { keepPreviousData, useInfiniteQuery, useQuery } from '@tanstack/react-query'
import { ApiError, api, unwrap } from '@/lib/api/client'
import type { paths } from '@/lib/api/schema.gen'

type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type RecordingList = Json<paths['/api/v1/sites/{id}/recordings']['get']['responses']['200']>
export type Recording = RecordingList['recordings'][number]

/** What every list request of the page shares: site, range (site time zone), visit filter, minimums. */
export interface RecordingsScope {
  siteId: number
  from: string
  to: string
  filter?: string
  minDuration?: number
  minPages?: number
}

export const PAGE_SIZE = 25

/** 4xx answers are final (no access, log off, bad filter): no retries. */
const retry = (n: number, e: unknown) => !(e instanceof ApiError && e.status < 500) && n < 2

/** Keyset pages of recordings, newest first ("Load more"). */
export function useRecordingPages(s: RecordingsScope, enabled: boolean) {
  return useInfiniteQuery({
    queryKey: ['recordings', s],
    queryFn: ({ pageParam }) =>
      unwrap(
        api.GET('/api/v1/sites/{id}/recordings', {
          params: {
            path: { id: s.siteId },
            query: {
              from: s.from,
              to: s.to,
              limit: PAGE_SIZE,
              ...(s.filter ? { filter: s.filter } : {}),
              ...(s.minDuration ? { min_duration: s.minDuration } : {}),
              ...(s.minPages ? { min_pages: s.minPages } : {}),
              ...(pageParam ? { cursor: pageParam } : {}),
            },
          },
        }),
      ),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (last) => last.next_cursor || undefined,
    enabled,
    retry,
    staleTime: 30_000,
    placeholderData: keepPreviousData,
  })
}

export const useRecording = (siteId: number, id: string) =>
  useQuery({
    queryKey: ['recording', siteId, id],
    queryFn: () =>
      unwrap(
        api.GET('/api/v1/sites/{id}/recordings/{recording_id}', {
          params: { path: { id: siteId, recording_id: id } },
        }),
      ),
    retry,
    staleTime: 5 * 60_000,
  })

/** One rrweb event; only the fields the player reads. */
export interface RecordedEvent {
  type: number
  timestamp: number
  data?: { href?: string; width?: number; height?: number; source?: number }
}

/** The recorded events (the web UI's session only; never through API tokens or MCP). */
export const useRecordingEvents = (siteId: number, id: string) =>
  useQuery({
    queryKey: ['recording-events', siteId, id],
    queryFn: async () =>
      (await unwrap(
        api.GET('/api/v1/sites/{id}/recordings/{recording_id}/events', {
          params: { path: { id: siteId, recording_id: id } },
        }),
      )) as unknown as RecordedEvent[],
    retry,
    staleTime: Number.POSITIVE_INFINITY,
    gcTime: 60_000,
  })

/** rrweb's Meta event (a page load, with its URL and viewport size). */
export const META = 4

export interface PageChange {
  /** ms from the start of the recording */
  at: number
  path: string
}

/** The page loads of a recording in order, as offsets from its first event. */
export function pageChanges(events: readonly RecordedEvent[]): PageChange[] {
  const start = events[0]?.timestamp ?? 0
  return events
    .filter((e) => e.type === META && e.data?.href)
    .map((e) => {
      let path = e.data?.href ?? ''
      try {
        path = new URL(path).pathname
      } catch {}
      return { at: e.timestamp - start, path }
    })
}

/** "visitor_data" 403s: no visits:read, or the site's visitor log is off. */
export const isNoAccess = (e: unknown) =>
  e instanceof ApiError && e.status === 403 && e.type === 'visitor_data'
