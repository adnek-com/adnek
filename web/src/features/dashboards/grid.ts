/**
 * The dashboard grid model: 12 columns, rows of 72 px, widgets as
 * x/y/w/h boxes. Pure functions; the grid component and the tests share them.
 */
export interface Box {
  id: string
  x: number
  y: number
  w: number
  h: number
}

export const COLS = 12
export const MAX_H = 12

const overlaps = (a: Box, b: Box) =>
  a.id !== b.id && a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h

/** Keeps a box inside the grid: 1–12 wide, 1–12 tall, x + w ≤ 12, y ≥ 0. */
export function clampBox<T extends Box>(b: T): T {
  const w = Math.min(Math.max(1, Math.round(b.w)), COLS)
  const h = Math.min(Math.max(1, Math.round(b.h)), MAX_H)
  return {
    ...b,
    w,
    h,
    x: Math.min(Math.max(0, Math.round(b.x)), COLS - w),
    y: Math.max(0, Math.round(b.y)),
  }
}

/**
 * Resolves collisions after `moved` changed (or just compacts when undefined): widgets are placed
 * in reading order, each as high as it fits (vertical compaction). The moved widget goes before
 * the widgets it now overlaps when it moved up (or sideways), after them when it moved down, so a
 * move always lands and its neighbours make room.
 */
export function settle<T extends Box>(items: T[], moved?: { id: string; dir: 'up' | 'down' }): T[] {
  const byPos = (a: Box, b: Box) => a.y - b.y || a.x - b.x
  const m = moved && items.find((i) => i.id === moved.id)
  const others = items.filter((i) => i !== m).sort(byPos)
  const order: T[] = others
  if (m && moved) {
    const before = others.filter((o) => o.y < m.y || (o.y === m.y && o.x < m.x)).length
    const hits = others.flatMap((o, i) => (overlaps(o, m) ? [i] : []))
    const at = !hits.length
      ? before
      : moved.dir === 'down'
        ? Math.max(before, (hits.at(-1) as number) + 1)
        : Math.min(before, hits[0] as number)
    order.splice(at, 0, m)
  }
  const placed: T[] = []
  for (const it of order) {
    const b = clampBox(it)
    let y = 0
    while (placed.some((p) => overlaps(p, { ...b, y }))) y++
    placed.push({ ...b, y })
  }
  // Keep the caller's order (it is the edit order; reading order is derived when rendering).
  return items.map((i) => placed.find((p) => p.id === i.id) as T)
}

/** The first row below every widget (where new widgets go). */
export const bottom = (items: Box[]) => items.reduce((y, i) => Math.max(y, i.y + i.h), 0)

/** Reading order: rows top to bottom, then left to right (phone stack, screen readers). */
export const readingOrder = <T extends Box>(items: T[]) =>
  [...items].sort((a, b) => a.y - b.y || a.x - b.x)

/** One keyboard step: arrows move by a cell, Shift + arrows resize (dashboards.md §6). */
export function keyStep<T extends Box>(
  items: T[],
  id: string,
  key: string,
  resize: boolean,
): T[] | undefined {
  const it = items.find((i) => i.id === id)
  const d = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] }[key]
  if (!it || !d) return undefined
  const [dx = 0, dy = 0] = d
  let next: T
  if (resize) {
    next = clampBox({ ...it, w: it.w + dx, h: it.h + dy })
  } else if (dy < 0) {
    // Up: swap with the nearest widget above in the same columns.
    const above = items
      .filter((o) => o.id !== id && o.x < it.x + it.w && it.x < o.x + o.w && o.y + o.h <= it.y)
      .sort((a, b) => b.y + b.h - (a.y + a.h))[0]
    next = clampBox({ ...it, y: above ? above.y : it.y - 1 })
  } else if (dy > 0) {
    // Down: swap with the nearest widget below (it floats up into the freed rows).
    const below = items
      .filter((o) => o.id !== id && o.x < it.x + it.w && it.x < o.x + o.w && o.y >= it.y + it.h)
      .sort((a, b) => a.y - b.y)[0]
    next = clampBox({ ...it, y: below ? below.y : it.y + 1 })
  } else {
    next = clampBox({ ...it, x: it.x + dx })
  }
  if (next.x === it.x && next.y === it.y && next.w === it.w && next.h === it.h) return undefined
  return settle(
    items.map((i) => (i.id === id ? next : i)),
    { id, dir: !resize && dy > 0 ? 'down' : 'up' },
  )
}
