import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Tabs, TabsList, TabsTrigger } from './tabs'

describe('Tabs', () => {
  it('on phones the list is one row that scrolls sideways, never a wrapped cloud', () => {
    render(
      <Tabs value="a">
        <TabsList aria-label="Devices breakdown">
          {['a', 'b', 'c', 'd', 'e', 'f', 'g'].map((v) => (
            <TabsTrigger key={v} value={v}>
              {`Operating systems ${v}`}
            </TabsTrigger>
          ))}
        </TabsList>
      </Tabs>,
    )
    const list = screen.getByRole('tablist')
    expect(list).toHaveClass('max-md:flex-nowrap', 'max-md:overflow-x-auto', 'md:flex-wrap')
    // Triggers never shrink or wrap inside the row.
    for (const tab of screen.getAllByRole('tab'))
      expect(tab).toHaveClass('shrink-0', 'whitespace-nowrap')
  })
})
