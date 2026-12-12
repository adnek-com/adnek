import { describe, expect, it } from 'vitest'
import { type Box, bottom, clampBox, keyStep, readingOrder, settle } from './grid'

const b = (id: string, x: number, y: number, w: number, h: number): Box => ({ id, x, y, w, h })
const at = (items: Box[], id: string) => {
  const i = items.find((x) => x.id === id) as Box
  return [i.x, i.y, i.w, i.h]
}
const noOverlap = (items: Box[]) => {
  for (const a of items)
    for (const c of items)
      if (a !== c && a.x < c.x + c.w && c.x < a.x + a.w && a.y < c.y + c.h && c.y < a.y + a.h)
        return false
  return true
}

describe('grid', () => {
  it('clamps boxes into the 12-column grid', () => {
    expect(clampBox(b('a', 10, -2, 5, 20))).toEqual(b('a', 7, 0, 5, 12))
    expect(clampBox(b('a', -1, 1.4, 0, 0))).toEqual(b('a', 0, 1, 1, 1))
  })

  it('compacts upward and never overlaps', () => {
    const out = settle([b('a', 0, 3, 6, 2), b('b', 6, 7, 6, 2), b('c', 0, 9, 12, 1)])
    expect(at(out, 'a')).toEqual([0, 0, 6, 2])
    expect(at(out, 'b')).toEqual([6, 0, 6, 2])
    expect(at(out, 'c')).toEqual([0, 2, 12, 1])
    expect(noOverlap(out)).toBe(true)
  })

  it('a widget moved onto another takes its place; the other makes room', () => {
    const items = [b('kpi', 0, 0, 12, 2), b('a', 0, 2, 6, 4), b('b', 6, 2, 6, 4)]
    // b dragged sideways onto a.
    const out = settle(
      items.map((i) => (i.id === 'b' ? { ...i, x: 0 } : i)),
      { id: 'b', dir: 'up' },
    )
    expect(at(out, 'b')).toEqual([0, 2, 6, 4])
    expect(at(out, 'a')).toEqual([0, 6, 6, 4])
    expect(noOverlap(out)).toBe(true)
  })

  it('keyboard moves swap with the neighbour above and below', () => {
    const items = [b('a', 0, 0, 12, 2), b('b', 0, 2, 12, 4)]
    const up = keyStep(items, 'b', 'ArrowUp', false) as Box[]
    expect(at(up, 'b')).toEqual([0, 0, 12, 4])
    expect(at(up, 'a')).toEqual([0, 4, 12, 2])
    const down = keyStep(up, 'b', 'ArrowDown', false) as Box[]
    expect(at(down, 'a')).toEqual([0, 0, 12, 2])
    expect(at(down, 'b')).toEqual([0, 2, 12, 4])
  })

  it('keyboard moves and resizes stay in the grid', () => {
    const items = [b('a', 0, 0, 6, 2)]
    expect(keyStep(items, 'a', 'ArrowLeft', false)).toBeUndefined() // already at x 0
    expect(at(keyStep(items, 'a', 'ArrowRight', false) as Box[], 'a')).toEqual([1, 0, 6, 2])
    expect(at(keyStep(items, 'a', 'ArrowRight', true) as Box[], 'a')).toEqual([0, 0, 7, 2])
    expect(at(keyStep(items, 'a', 'ArrowDown', true) as Box[], 'a')).toEqual([0, 0, 6, 3])
    expect(keyStep([b('a', 0, 0, 12, 2)], 'a', 'ArrowRight', true)).toBeUndefined()
    expect(keyStep(items, 'a', 'Enter', false)).toBeUndefined()
  })

  it('growing a widget pushes the one below it down', () => {
    const items = [b('a', 0, 0, 6, 2), b('b', 0, 2, 6, 2)]
    const out = keyStep(items, 'a', 'ArrowDown', true) as Box[]
    expect(at(out, 'a')).toEqual([0, 0, 6, 3])
    expect(at(out, 'b')).toEqual([0, 3, 6, 2])
  })

  it('reading order and bottom', () => {
    const items = [b('c', 0, 4, 12, 1), b('b', 6, 0, 6, 2), b('a', 0, 0, 6, 4)]
    expect(readingOrder(items).map((i) => i.id)).toEqual(['a', 'b', 'c'])
    expect(bottom(items)).toBe(5)
    expect(bottom([])).toBe(0)
  })
})
