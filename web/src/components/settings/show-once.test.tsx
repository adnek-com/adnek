import { fireEvent, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'
import { Dialog, DialogContent } from '@/components/ui/dialog'
import { ShowOnce } from './show-once'

function setup() {
  const onDone = vi.fn()
  const user = userEvent.setup()
  render(
    <Dialog open onOpenChange={() => {}}>
      <DialogContent hideClose aria-describedby={undefined}>
        <ShowOnce secret="adk_secret123" step={2} stepCount={2} onDone={onDone} />
      </DialogContent>
    </Dialog>,
  )
  return { onDone, user }
}

describe('ShowOnce (settings.md §5.5)', () => {
  it('asks inline before closing without a copy (Esc and Done)', async () => {
    const { onDone, user } = setup()
    expect(screen.getByText('Step 2 of 2')).toBeInTheDocument()
    fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
    expect(screen.getByText(/Close without copying\?/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Keep open' })).toHaveFocus()
    await user.click(screen.getByRole('button', { name: 'Keep open' }))
    expect(screen.queryByText(/Close without copying\?/)).toBeNull()
    expect(screen.getByRole('button', { name: 'Done' })).toHaveFocus()
    await user.click(screen.getByRole('button', { name: 'Done' }))
    expect(screen.getByText(/Close without copying\?/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Close' }))
    expect(onDone).toHaveBeenCalledTimes(1)
  })

  it('copies (announced), then Done closes directly', async () => {
    const { onDone, user } = setup()
    await user.click(screen.getByRole('button', { name: 'Copy' }))
    expect(screen.getByRole('button', { name: 'Copied' })).toBeInTheDocument()
    expect(screen.getByText('Token copied to the clipboard')).toBeInTheDocument()
    expect(await navigator.clipboard.readText()).toBe('adk_secret123')
    await user.click(screen.getByRole('button', { name: 'Done' }))
    expect(onDone).toHaveBeenCalledTimes(1)
  })
})
