import { keepPreviousData, queryOptions, useQuery } from '@tanstack/react-query'
import createClient from 'openapi-fetch'
import { DIMENSION_NAMES, METRICS } from '@/lib/areas'
import { getToken } from '@/lib/auth'
import { t, uiLanguage } from '@/lib/i18n'
import { keys } from './keys'
import type { paths } from './schema.gen'

// Types derive from paths (not schema names) so they survive regenerating schema.gen.ts.
export type Json<T> = T extends { content: { 'application/json': infer B } } ? B : never
export type Query = Json<paths['/api/v1/query']['post']['requestBody']>
export type QueryResult = Json<paths['/api/v1/query']['post']['responses']['200']>
export type Site = Json<paths['/api/v1/sites']['get']['responses']['200']>['sites'][number]

/**
 * Non-2xx API response; `message` carries the problem detail, `type` the problem type
 * (reauth_required, invalid_credentials, rate_limited, last_owner, …).
 */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly type?: string,
    /** Seconds from Retry-After (429). */
    readonly retryAfter?: number,
    /** pow_required (428): the proof-of-work challenge to solve before retrying. */
    readonly pow?: { challenge: string; bits: number },
  ) {
    super(message)
    this.name = 'ApiError'
  }
}

export const api = createClient<paths>()

api.use({
  onRequest({ request }) {
    const token = getToken()
    // An explicit header (login form validating a candidate token) wins.
    if (token && !request.headers.has('Authorization')) {
      request.headers.set('Authorization', `Bearer ${token}`)
    }
    // Server texts (error details, report previews, PDFs) in the UI language (design-system §4.10).
    request.headers.set('Accept-Language', uiLanguage())
    return request
  },
})

export const OFFLINE = t("Couldn't reach adnek. Check your connection and try again.")

let onApiError: (e: ApiError) => void = () => {}

/**
 * app.tsx registers the app-wide handler (expired session → /login, sso_required → identity
 * provider, reauth_required → "Confirm it's you") once the router exists. Every API error passes
 * through it, from queries, mutations and imperative calls alike: they all end in unwrap or apiError.
 */
export const setApiErrorHandler = (fn: (e: ApiError) => void) => {
  onApiError = fn
}

/** The ApiError of a non-2xx response (from its problem body), reported to the app-wide handler. */
export function apiError(response: Response, body: unknown): ApiError {
  const problem = (body ?? {}) as {
    detail?: string
    title?: string
    type?: string
    challenge?: string
    bits?: number
  }
  const retry = Number(response.headers?.get('Retry-After'))
  const e = new ApiError(
    response.status,
    problem.detail || problem.title || response.statusText,
    problem.type,
    retry > 0 ? retry : undefined,
    problem.challenge ? { challenge: problem.challenge, bits: problem.bits ?? 0 } : undefined,
  )
  onApiError(e)
  return e
}

/** Resolves an openapi-fetch call to its data or throws ApiError. */
export async function unwrap<T>(
  call: Promise<{ data?: T; error?: unknown; response: Response }>,
): Promise<T> {
  let res: Awaited<typeof call>
  try {
    res = await call
  } catch (e) {
    // A network failure rejects with browser text ("Failed to fetch"); people see a sentence.
    console.error(e)
    throw new ApiError(0, OFFLINE)
  }
  const { data, error, response } = res
  if (response.ok && data !== undefined) return data
  throw apiError(response, error)
}

/** Resolves a call without a response body (204/202) or throws ApiError. */
export async function unwrapEmpty(
  call: Promise<{ error?: unknown; response: Response }>,
): Promise<void> {
  await unwrap(call.then((r) => ({ ...r, data: r.response.ok ? true : undefined })))
}

/** Result rows as objects keyed by column id. */
export function toRecords(r: QueryResult): Record<string, unknown>[] {
  const ids = (r.columns ?? []).map((c) => c.id)
  return (r.rows ?? []).map((row) =>
    Object.fromEntries(ids.map((id, i) => [id, (row ?? [])[i]] as const)),
  )
}

/** Runs a semantic query; the query object itself is the cache key. */
export function useStats(q: Query | undefined, opts?: { keepPrevious?: boolean }) {
  return useQuery({
    ...statsQuery(q),
    ...(opts?.keepPrevious ? { placeholderData: keepPreviousData } : {}),
  })
}

/** The one query options of /api/v1/query (also for useQueries); disabled without a query. */
export const statsQuery = (q: Query | undefined) =>
  queryOptions({
    queryKey: keys.query(q),
    queryFn: () => unwrap(api.POST('/api/v1/query', { body: q as Query })),
    enabled: q !== undefined,
  })

/** All websites and apps (the automatic group, `all`) is named by the UI, in its language. */
const localizeSite = <S extends { all?: boolean; name: string }>(s: S): S =>
  s.all ? { ...s, name: t('All websites and apps') } : s

/** GET /sites, shared by useSites and the route loaders that warm it. */
export const sitesQuery = queryOptions({
  queryKey: keys.sites(),
  queryFn: () => unwrap(api.GET('/api/v1/sites')),
})

export function useSites() {
  return useQuery({
    ...sitesQuery,
    select: (d) => (d.sites ?? []).map(localizeSite),
  })
}

export type Catalog = Json<paths['/api/v1/catalog']['get']['responses']['200']>
export type CatalogMetric = Catalog['metrics'][number]

/**
 * Names in the UI language: the API's catalog is English (it also serves MCP), so known metrics and
 * dimensions take the translated names; descriptions stay English.
 */
function localizeCatalog(c: Catalog): Catalog {
  if (uiLanguage() === 'en') return c
  return {
    ...c,
    metrics: c.metrics.map((m) => ({ ...m, name: METRICS[m.id]?.label ?? m.name })),
    dimensions: c.dimensions.map((d) => ({ ...d, name: DIMENSION_NAMES[d.id] ?? d.name })),
  }
}

/** The semantic catalog (names, descriptions, details, good_direction); changes only on deploy. */
export function useCatalog() {
  return useQuery({
    queryKey: ['catalog'],
    queryFn: () => unwrap(api.GET('/api/v1/catalog')),
    staleTime: Number.POSITIVE_INFINITY,
    select: localizeCatalog,
  })
}

/** The query of one site (GET /api/v1/sites/{id}), shared by useSiteDetail and fetchQuery callers. */
export const siteDetailQuery = (id: number | undefined) => ({
  queryKey: keys.site(id),
  queryFn: () =>
    unwrap(api.GET('/api/v1/sites/{id}', { params: { path: { id: id as number } } })).then(
      localizeSite,
    ),
})

/** One site (first/last event, currency, snippet); `untilFirstEvent` polls every 5 s until an event exists. */
export function useSiteDetail(id: number | undefined, untilFirstEvent = false) {
  return useQuery({
    ...siteDetailQuery(id),
    enabled: id !== undefined,
    refetchInterval: (q) => (untilFirstEvent && !q.state.data?.last_event_at ? 5000 : false),
  })
}
