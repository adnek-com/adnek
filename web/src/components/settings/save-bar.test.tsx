import {
  createMemoryHistory,
  createRootRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type * as React from 'react'
import { useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { GroupSaveActions, SaveBar, useDirtyGroup } from './save-bar'

function Form({ onSave }: { onSave: (v: string) => void }) {
  const [v, setV] = useState('Shop')
  const g = useDirtyGroup('Site details', {
    dirty: v !== 'Shop',
    onSave: () => onSave(v),
    onDiscard: () => setV('Shop'),
  })
  return (
    <section aria-labelledby="h">
      <h2 id="h">Site details</h2>
      <input aria-label="Name" value={v} onChange={(e) => setV(e.target.value)} />
      <GroupSaveActions group={g} />
    </section>
  )
}

function renderInRouter(ui: React.ReactNode) {
  const root = createRootRoute({ component: () => <TooltipProvider>{ui}</TooltipProvider> })
  const router = createRouter({
    routeTree: root,
    history: createMemoryHistory({ initialEntries: ['/'] }),
  })
  return render(<RouterProvider router={router} />)
}

describe('useDirtyGroup + SaveBar (settings.md §6)', () => {
  it('shows the bar (the one save location) while dirty, announces once, saves on Ctrl S', async () => {
    const onSave = vi.fn()
    renderInRouter(
      <>
        <SaveBar />
        <Form onSave={onSave} />
      </>,
    )
    const user = userEvent.setup()
    const name = await screen.findByRole('textbox', { name: 'Name' })
    expect(screen.queryByText('Unsaved changes')).toBeNull()

    await user.type(name, 's')
    expect(screen.getByText('Unsaved changes')).toBeInTheDocument()
    expect(document.querySelector('[data-savebar]')).toHaveTextContent(
      'Unsaved changes in Site details',
    )
    // One save location (v3 §2.10): only the bar has Save/Discard; nothing is inserted inline.
    expect(screen.getAllByRole('button', { name: /Save changes/ })).toHaveLength(1)
    const live = screen.getByText('Unsaved changes in Site details. Save with Control S.')
    expect(live).toHaveAttribute('aria-live', 'polite')

    // Further edits don't re-announce.
    await user.type(name, '!')
    expect(live).toHaveTextContent('Unsaved changes in Site details. Save with Control S.')

    // Focus never jumps.
    expect(name).toHaveFocus()

    await user.keyboard('{Control>}s{/Control}')
    expect(onSave).toHaveBeenCalledWith('Shops!')

    // Discard (bar): clean again, the bar goes, focus moves to the group heading.
    await user.click(screen.getByRole('button', { name: 'Discard' }))
    expect(screen.queryByText('Unsaved changes')).toBeNull()
    expect(name).toHaveValue('Shop')
    expect(screen.getByRole('heading', { name: 'Site details' })).toHaveFocus()
  })
})
