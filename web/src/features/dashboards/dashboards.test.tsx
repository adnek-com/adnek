import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useState } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DashboardGrid } from './dashboard-grid'
import type { Widget } from './dashboards-api'
import { Markdown } from './markdown'
import { overviewTemplate, widgetTitle } from './widget-types'

const wide = (matches: boolean) =>
  vi.stubGlobal(
    'matchMedia',
    (q: string) =>
      ({
        matches: q.includes('min-width: 768px') ? matches : false,
        addEventListener: () => {},
        removeEventListener: () => {},
      }) as unknown as MediaQueryList,
  )

function Harness({ initial, onRemove }: { initial: Widget[]; onRemove?: (w: Widget) => void }) {
  const [widgets, setWidgets] = useState(initial)
  return (
    <>
      <DashboardGrid
        widgets={widgets}
        editing
        title={(w) => w.title ?? w.id}
        body={() => null}
        onLayout={setWidgets}
        onRemove={onRemove}
      />
      <output data-testid="layout">
        {widgets.map((w) => `${w.id}:${w.x},${w.y},${w.w},${w.h}`).join(' ')}
      </output>
    </>
  )
}

const W = (id: string, x: number, y: number, w: number, h: number): Widget => ({
  id,
  type: 'realtime',
  title: id.toUpperCase(),
  x,
  y,
  w,
  h,
})

describe('dashboard grid (keyboard only)', () => {
  beforeEach(() => wide(true))
  afterEach(() => vi.unstubAllGlobals())

  it('moves with arrows, resizes with Shift+arrows, announces and keeps focus', async () => {
    const user = userEvent.setup()
    render(<Harness initial={[W('a', 0, 0, 6, 2), W('b', 6, 0, 6, 2)]} />)
    const handle = screen.getByRole('button', { name: 'Move B' })
    handle.focus()
    await user.keyboard('{ArrowLeft}')
    expect(screen.getByTestId('layout')).toHaveTextContent('a:0,2,6,2 b:5,0,6,2')
    expect(screen.getByText('B, column 6, row 1, 6 wide, 2 tall')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Move B' })).toHaveFocus()
    await user.keyboard('{Shift>}{ArrowDown}{/Shift}')
    expect(screen.getByTestId('layout')).toHaveTextContent('b:5,0,6,3')
    await user.keyboard('{Shift>}{ArrowLeft}{/Shift}')
    expect(screen.getByTestId('layout')).toHaveTextContent('b:5,0,5,3')
    // The resize corner resizes with plain arrows.
    screen.getByRole('button', { name: 'Resize B' }).focus()
    await user.keyboard('{ArrowRight}')
    expect(screen.getByTestId('layout')).toHaveTextContent('b:5,0,6,3')
    expect(screen.getByRole('button', { name: 'Resize B' })).toHaveFocus()
  })

  it('says when a widget cannot move, and Delete removes', async () => {
    const user = userEvent.setup()
    const removed = vi.fn()
    render(<Harness initial={[W('a', 0, 0, 12, 2)]} onRemove={removed} />)
    screen.getByRole('button', { name: 'Move A' }).focus()
    await user.keyboard('{ArrowLeft}')
    expect(screen.getByText("A can't move further that way")).toBeInTheDocument()
    await user.keyboard('{Delete}')
    expect(removed).toHaveBeenCalledOnce()
  })

  it('renders widgets in reading order with headings', () => {
    render(<Harness initial={[W('c', 0, 4, 12, 1), W('b', 6, 0, 6, 2), W('a', 0, 0, 6, 2)]} />)
    expect(screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)).toEqual([
      'A',
      'B',
      'C',
    ])
  })

  it('pointer drag snaps to cells and settles', () => {
    render(<Harness initial={[W('a', 0, 0, 6, 2), W('b', 6, 0, 6, 2)]} />)
    const handle = screen.getByRole('button', { name: 'Move B' })
    // jsdom has no layout: clientWidth 0 makes a column 16 px wide incl. the gap → −6 columns.
    // Move and up go to the window (the dragged card changes DOM position mid-drag).
    fireEvent.pointerDown(handle, { button: 0, clientX: 200, clientY: 0, pointerId: 1 })
    fireEvent.pointerMove(window, { clientX: 200 - 6 * 16 + 4, clientY: 0, pointerId: 1 })
    fireEvent.pointerUp(window, { pointerId: 1 })
    expect(screen.getByTestId('layout')).toHaveTextContent('a:0,2,6,2 b:0,0,6,2')
  })
})

describe('text widget', () => {
  it('renders the Markdown subset and never HTML', () => {
    const { container } = render(
      <Markdown
        text={
          '# Title\nSome **bold** and *it* `code`.\n\n- one\n- [two](https://example.com)\n\n<img src=x onerror=alert(1)> [bad](javascript:alert(1))'
        }
      />,
    )
    expect(screen.getByRole('heading', { name: 'Title' })).toBeInTheDocument()
    expect(container.querySelector('strong')?.textContent).toBe('bold')
    expect(container.querySelector('em')?.textContent).toBe('it')
    expect(container.querySelector('code')?.textContent).toBe('code')
    expect(screen.getAllByRole('listitem')).toHaveLength(2)
    const link = screen.getByRole('link', { name: 'two' })
    expect(link).toHaveAttribute('rel', 'noopener noreferrer')
    expect(container.querySelector('img')).toBeNull()
    expect(container.textContent).toContain('<img src=x onerror=alert(1)>')
    expect(screen.queryByRole('link', { name: 'bad' })).toBeNull()
  })
})

describe('widget types', () => {
  it('the Overview template fits the grid without overlaps', () => {
    const t = overviewTemplate()
    for (const a of t) {
      expect(a.x + a.w).toBeLessThanOrEqual(12)
      for (const b of t)
        if (a !== b)
          expect(a.x < b.x + b.w && b.x < a.x + a.w && a.y < b.y + b.h && b.y < a.y + a.h).toBe(
            false,
          )
    }
    expect(new Set(t.map((w) => w.id)).size).toBe(t.length)
  })

  it('derives titles from the spec', () => {
    const label = (id: string) => ({ visitors: 'Visitors' })[id] ?? id
    expect(
      widgetTitle(
        { ...W('x', 0, 0, 1, 1), type: 'breakdown', dimension: 'country', title: '' },
        label,
      ),
    ).toBe('Top countries')
    expect(
      widgetTitle(
        { ...W('x', 0, 0, 1, 1), type: 'map', metrics: ['visitors'], geo: 'DE', title: '' },
        label,
      ),
    ).toBe('Visitors by region')
    expect(widgetTitle({ ...W('x', 0, 0, 1, 1), title: 'Mine' }, label)).toBe('Mine')
  })
})
