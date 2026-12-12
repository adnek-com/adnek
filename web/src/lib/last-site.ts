const KEY = 'adnek_last_site'

/** The last-visited site id (landing, §5.1); null when unknown or storage is blocked. */
export function getLastSite(): number | null {
  try {
    const v = Number(localStorage.getItem(KEY))
    return Number.isInteger(v) && v > 0 ? v : null
  } catch {
    return null
  }
}

/**
 * The site the shell (switcher, ledger) and the settings site panes act on: the URL's site, else
 * the last visited one. Settings always refer to a site when the org has any, so there the first
 * site stands in; elsewhere (All sites, Add site) only an org's only site does.
 */
export function resolveSite<S extends { id: number }>(
  sites: S[],
  id: number | null,
  settings: boolean,
): S | undefined {
  return sites.find((s) => s.id === id) ?? (settings || sites.length === 1 ? sites[0] : undefined)
}

const RECENT = 'adnek_recent_sites'

export function setLastSite(id: number): void {
  try {
    localStorage.setItem(KEY, String(id))
    localStorage.setItem(
      RECENT,
      JSON.stringify([id, ...recentSites().filter((x) => x !== id)].slice(0, 5)),
    )
  } catch {
    // Storage blocked: landing falls back to the site list.
  }
}

/** The last 5 visited site ids, newest first (⌘K shows them until you type). */
export function recentSites(): number[] {
  try {
    const v: unknown = JSON.parse(localStorage.getItem(RECENT) ?? '[]')
    return Array.isArray(v) ? v.filter((x): x is number => Number.isInteger(x)) : []
  } catch {
    return []
  }
}
