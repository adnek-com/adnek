import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'
import { ConfirmDialog } from './confirm-dialog'

it('runs a typed confirmation only once the text matches, and shows its error inline', async () => {
  const onConfirm = vi.fn().mockRejectedValue(new Error('nope'))
  render(
    <ConfirmDialog
      open
      onOpenChange={() => {}}
      title="Delete Shop?"
      confirm="Delete"
      typed="Shop"
      onConfirm={onConfirm}
    />,
  )
  const user = userEvent.setup()
  const input = screen.getByRole('textbox', { name: 'Type “Shop” to confirm' })
  await user.type(input, 'Sho{Enter}')
  expect(screen.getByRole('button', { name: 'Delete' })).toBeDisabled()
  expect(onConfirm).not.toHaveBeenCalled()
  await user.type(input, 'p{Enter}')
  expect(onConfirm).toHaveBeenCalledOnce()
  expect(await screen.findByRole('alert')).toBeInTheDocument()
})
