import type { QueryClient } from '@tanstack/react-query'

/**
 * Query keys of the caches the shell and several features share. A shorter key is a prefix of the
 * longer ones, so `invalidateQueries({ queryKey: keys.me() })` also refreshes `keys.me('tokens')`.
 */
export const keys = {
  /** GET /me; sub-keys hold per-user lists (passkeys, sessions, tokens, …). */
  me: (...part: string[]) => ['me', ...part] as const,
  /** GET /sites (switcher, ledger, reports). */
  sites: () => ['sites'] as const,
  /** Per-organization lists (members, invitations, tokens, trash, …); keys.org() is every org's. */
  org: (...part: unknown[]) => ['org', ...part] as const,
  /** GET /sites/{id} (snippet, settings); without an id every site's detail. */
  site: (id?: number) => (id === undefined ? (['site'] as const) : (['site', id] as const)),
  /** POST /query; the query body (or a name plus its inputs) identifies the result. */
  query: (...part: unknown[]) => ['query', ...part] as const,
  /** GET /sites/{id}/goals (goals report, overview, funnels, settings). */
  goals: (siteId: number | undefined) => ['goals', siteId] as const,
  /** GET /sites/{id}/funnels. */
  funnels: (siteId: number | undefined) => ['funnels', siteId] as const,
  /** Funnel runs of a site: (funnel id, body) or ('batch', ids, body); keys.funnelRun(id) is every run. */
  funnelRun: (siteId: number, ...part: unknown[]) => ['funnel-run', siteId, ...part] as const,
  /** GET /sites/{id}/visits pages; the scope is site, period and filter. */
  visits: (scope: unknown) => ['visits', scope] as const,
}

/** A website or app changed: its fields live in the list and in the detail, so both refresh. */
export function invalidateSite(qc: QueryClient, id?: number): void {
  void qc.invalidateQueries({ queryKey: keys.sites() })
  void qc.invalidateQueries({ queryKey: keys.site(id) })
}
