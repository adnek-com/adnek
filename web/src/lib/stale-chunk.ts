// After a deploy the previous build's hashed chunks answer 404 (embed.go), so an open tab cannot load a
// route it has not visited yet. Retrying fetches the same missing URL; reloading fetches the new
// index.html and its chunks.

const KEY = 'adnek_chunk_reload'

/** A failed dynamic import (the browsers word it differently). */
export const isChunkError = (e: unknown): boolean =>
  e instanceof Error &&
  /dynamically imported module|module script failed|Unable to preload|Loading chunk/i.test(
    e.message,
  )

/** Reloads the page unless it already did in the last 10 s (a chunk that is really broken). */
export function reloadForNewVersion(now = Date.now(), reload = () => location.reload()): boolean {
  try {
    if (now - Number(sessionStorage.getItem(KEY) ?? 0) < 10_000) return false
    sessionStorage.setItem(KEY, String(now))
  } catch {
    return false // storage blocked: no guard against a reload loop, so leave it to the user
  }
  reload()
  return true
}
