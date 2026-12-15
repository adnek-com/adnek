import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { NavGroupHeader, NavItem } from './nav-item'

describe('ledger rows', () => {
  it('one group header style: the chevron shows open and closed, it only turns', () => {
    const { rerender } = render(
      <NavGroupHeader label="Traffic" expanded onToggle={() => {}} controls="x" />,
    )
    const chevron = () => screen.getByRole('button').querySelector('svg') as SVGElement
    expect(chevron().getAttribute('class')).not.toMatch(/opacity-0/)
    expect(chevron().getAttribute('class')).not.toMatch(/-rotate-90/)
    rerender(<NavGroupHeader label="Traffic" expanded={false} onToggle={() => {}} controls="x" />)
    expect(chevron().getAttribute('class')).toMatch(/-rotate-90/)
  })

  it('the current row is the one with aria-current; its qualifier turns from subtle to muted', () => {
    render(
      <>
        <NavItem
          label="Devices"
          value="59%"
          qualifier="Desktop"
          current
          render={(p) => <a href="/d" {...p} />}
        />
        <NavItem label="Sources" value="37%" render={(p) => <a href="/s" {...p} />} />
      </>,
    )
    const current = screen.getAllByRole('link').filter((a) => a.getAttribute('aria-current'))
    expect(current).toHaveLength(1)
    expect(current[0]?.className).toContain('[&_[data-qualifier]]:text-fg-muted')
    expect(screen.getByText('Desktop')).toHaveAttribute('data-qualifier')
  })

  it('a row without a figure shows nothing in the value column (no "–", no "None yet")', () => {
    render(<NavItem label="Content" render={(p) => <a href="/c" {...p} />} />)
    expect(screen.getByRole('link')).toHaveTextContent(/^Content$/)
  })
})
