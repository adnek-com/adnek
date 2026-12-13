import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'
import { AttributionBar, fractional } from './attribution'

// Radix Select scrolls and captures pointers, which jsdom lacks.
Element.prototype.scrollIntoView ??= () => {}
Element.prototype.hasPointerCapture ??= () => false
Element.prototype.releasePointerCapture ??= () => {}

it('explains what the model credits and switches the lookback', async () => {
  const onChange = vi.fn()
  const { rerender } = render(
    <AttributionBar
      settings={{ model: 'last_non_direct', lookback: 30, halfLife: 7 }}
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
  expect(onChange).toHaveBeenCalledWith({ model: 'last_non_direct', lookback: 90, halfLife: 7 })

  // The converting visit needs no lookback; filters turn attribution off and say why.
  rerender(
    <AttributionBar
      settings={{ model: 'visit', lookback: 30, halfLife: 7 }}
      onChange={onChange}
      filtered={false}
    />,
  )
  expect(screen.queryByRole('radiogroup', { name: 'Lookback window' })).not.toBeInTheDocument()
  expect(screen.getByText('Each conversion counts for the visit it happened in.')).toBeVisible()
  rerender(
    <AttributionBar
      settings={{ model: 'linear', lookback: 90, halfLife: 7 }}
      onChange={onChange}
      filtered
    />,
  )
  expect(screen.getByRole('combobox', { name: 'Attribution model' })).toBeDisabled()
  expect(screen.getByText(/Filters select single visits/)).toBeVisible()
})

it('offers a half-life only under time decay', async () => {
  const onChange = vi.fn()
  const { rerender } = render(
    <AttributionBar
      settings={{ model: 'time_decay', lookback: 30, halfLife: 7 }}
      onChange={onChange}
      filtered={false}
    />,
  )
  expect(screen.getByText(/share halves with every 7 days/)).toBeVisible()
  await userEvent.click(screen.getByRole('combobox', { name: 'Half-life' }))
  await userEvent.click(await screen.findByRole('option', { name: 'Half-life 14 days' }))
  expect(onChange).toHaveBeenCalledWith({ model: 'time_decay', lookback: 30, halfLife: 14 })
  rerender(
    <AttributionBar
      settings={{ model: 'last_touch', lookback: 30, halfLife: 7 }}
      onChange={onChange}
      filtered={false}
    />,
  )
  expect(screen.queryByRole('combobox', { name: 'Half-life' })).not.toBeInTheDocument()
  expect(screen.queryByRole('radiogroup', { name: 'Lookback window' })).not.toBeInTheDocument()
})

it('keeps decimals only for models that split a conversion', () => {
  expect(fractional('linear')).toBe(true)
  expect(fractional('time_decay')).toBe(true)
  expect(fractional('last_touch')).toBe(false)
  expect(fractional('position_based')).toBe(true)
  expect(fractional('first_touch')).toBe(false)
  expect(fractional('last_non_direct')).toBe(false)
})
