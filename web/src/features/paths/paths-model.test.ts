import { expect, it } from 'vitest'
import { HEAD_H, layoutPaths, NODE_W, nodeKey, type PathStep, pathRows } from './paths-model'

// 10 paths: / (7: 4 → /a, 2 → other, 1 leaves), other (3 → /a); step 2: /a (7, 3 → /b), other (2).
const steps: PathStep[] = [
  {
    step: 1,
    visits: 10,
    drop_off: 1,
    nodes: [
      { page: '/', visits: 7, drop_off: 1 },
      { page: '', other: true, visits: 3, drop_off: 0 },
    ],
    links: [
      { from: '/', to: '/a', visits: 4 },
      { from: '', to: '/a', visits: 3 },
      { from: '/', to: '', visits: 2 },
    ],
  },
  {
    step: 2,
    visits: 9,
    drop_off: 6,
    nodes: [
      { page: '/a', visits: 7, drop_off: 4 },
      { page: '', other: true, visits: 2, drop_off: 2 },
    ],
    links: [{ from: '/a', to: '/b', visits: 3 }],
  },
  {
    step: 3,
    visits: 3,
    drop_off: 3,
    nodes: [{ page: '/b', visits: 3, drop_off: 3 }],
    links: [],
  },
]

it('scales nodes and ribbons on one scale and stacks ribbons at each node', () => {
  const l = layoutPaths(steps, false, 900)
  expect(l.cols[0]).toBe(0)
  expect(l.cols[1]).toBeGreaterThan(0)
  expect(l.cols[2]).toBeGreaterThan(l.cols[1] as number)
  const node = (step: number, page: string, other = false) =>
    l.nodes.find((n) => n.key === nodeKey(step, page, other))
  // Step 1 fills 280 px: 28 px per visit.
  expect(node(1, '/')?.h).toBe(196)
  expect(node(1, '/')?.y).toBe(HEAD_H)
  expect(node(1, '', true)?.y).toBe(HEAD_H + 196 + 12)
  // From "/": first the ribbon to /a (top), then the one to other (below it).
  const toA = l.links.find((x) => x.key === `${nodeKey(1, '/')}>${nodeKey(2, '/a')}`)
  const toOther = l.links.find((x) => x.key === `${nodeKey(1, '/')}>${nodeKey(2, '', true)}`)
  expect(toA?.d.startsWith(`M${NODE_W},${HEAD_H} `)).toBe(true)
  expect(toOther?.d.startsWith(`M${NODE_W},${HEAD_H + 4 * 28} `)).toBe(true)
  expect(l.links).toHaveLength(4)
})

it('puts the end page on the right for backward paths and widens for many steps', () => {
  const l = layoutPaths(steps, true, 300)
  expect(l.cols[0]).toBeGreaterThan(l.cols[2] as number)
  expect(l.cols[2]).toBe(0)
  expect(l.width).toBeGreaterThan(300)
})

it('lists one table row per node with its drop-off rate', () => {
  const rows = pathRows(steps)
  expect(rows).toHaveLength(5)
  expect(rows[2]).toMatchObject({ step: 2, page: '/a', visits: 7, dropOff: 4, rate: 4 / 7 })
  expect(rows[1]).toMatchObject({ other: true, rate: 0 })
})
