import { fireEvent, render, screen } from '@testing-library/react'
import { expect, it } from 'vitest'
import type { PathStep } from './paths-model'
import { PathsSankey } from './sankey'

const steps: PathStep[] = [
  {
    step: 1,
    visits: 4,
    drop_off: 1,
    nodes: [{ page: '/', visits: 4, drop_off: 1 }],
    links: [{ from: '/', to: '/pricing', visits: 3 }],
  },
  {
    step: 2,
    visits: 3,
    drop_off: 3,
    nodes: [{ page: '/pricing', visits: 3, drop_off: 3 }],
    links: [],
  },
]

it('names every page with its figures and highlights it on focus', () => {
  const { container } = render(
    <PathsSankey
      steps={steps}
      backward={false}
      stepLabel={(n) => `Step ${n}`}
      pageLabel={(n) => (n.other ? 'Others' : n.page)}
    />,
  )
  const node = screen.getByRole('img', {
    name: 'Step 2 · /pricing: 3 visits, 3 left here (100%).',
  })
  expect(screen.getByText('Step 1')).toBeInTheDocument()
  fireEvent.focus(node)
  expect(
    screen.getByText('Step 2 · /pricing: 3 visits, 3 left here (100%).', { selector: 'p' }),
  ).toBeVisible()
  const ribbon = container.querySelector('svg > g:not([role]) > path') as SVGPathElement
  expect(ribbon.style.fill).toBe('var(--series-1)')
})

it('is one tab stop; arrows move across steps', () => {
  render(
    <PathsSankey
      steps={steps}
      backward={false}
      stepLabel={(n) => `Step ${n}`}
      pageLabel={(n) => n.page}
    />,
  )
  const [first, second] = screen.getAllByRole('img') as [HTMLElement, HTMLElement]
  expect([first, second].map((n) => n.getAttribute('tabindex'))).toEqual(['0', '-1'])
  first.focus()
  fireEvent.keyDown(first, { key: 'ArrowRight' })
  expect(second).toHaveFocus()
  expect(second).toHaveAttribute('tabindex', '0')
})
