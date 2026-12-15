import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { Legend } from './locations-map'

describe('map legend', () => {
  it('count classes start one above the previous edge, so no value sits in two bins', () => {
    render(
      <Legend breaks={[27, 98, 130]} colors={['a', 'b', 'c']} land="d" format={String} integer />,
    )
    const items = screen.getAllByRole('listitem').map((li) => li.textContent)
    expect(items).toEqual(['up to 27', '28–98', '99–130', 'No data'])
  })
})
