import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'
import { AttributionBar, fractional } from './attribution'

it('explains what the model credits and switches the lookback', async () => {
  const onChange = vi.fn()
  const { rerender } = render(
    <AttributionBar
      model="last_non_direct"
      lookback={30}
      onChange={onChange}
      filtered={false}
      identified={3}
      conversions={4}
    />,
  )
  expect(screen.getByRole('combobox', { name: 'Attribution model' })).toHaveTextContent(
    'Last non-direct',
  )
  expect(screen.getByText(/Cookieless visitor IDs change daily/)).toHaveTextContent(
    'up to 30 days before. Cookieless visitor IDs change daily, so those conversions count for the converting visit. 3 of 4 conversions were credited across visits.',
  )
  await userEvent.click(screen.getByRole('radio', { name: '90 days' }))
  expect(onChange).toHaveBeenCalledWith('last_non_direct', 90)

  // The converting visit needs no lookback; filters turn attribution off and say why.
  rerender(<AttributionBar model="visit" lookback={30} onChange={onChange} filtered={false} />)
  expect(screen.queryByRole('radiogroup', { name: 'Lookback window' })).not.toBeInTheDocument()
  expect(screen.getByText('Each conversion counts for the visit it happened in.')).toBeVisible()
  rerender(<AttributionBar model="linear" lookback={90} onChange={onChange} filtered />)
  expect(screen.getByRole('combobox', { name: 'Attribution model' })).toBeDisabled()
  expect(screen.getByText(/Filters select single visits/)).toBeVisible()
})

it('keeps decimals only for models that split a conversion', () => {
  expect(fractional('linear')).toBe(true)
  expect(fractional('position_based')).toBe(true)
  expect(fractional('first_touch')).toBe(false)
  expect(fractional('last_non_direct')).toBe(false)
})
