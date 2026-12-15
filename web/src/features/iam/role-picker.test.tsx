import { render, screen } from '@testing-library/react'
import { afterEach, expect, it } from 'vitest'
import { initI18n } from '@/lib/i18n'
import type { RoleInfo } from './api'
import { RoleSelect } from './role-picker'

afterEach(() => initI18n('en'))

it('shows the role label and description in German, not the API English text', async () => {
  await initI18n('de')
  const roles = [
    { id: 'viewer', description: 'Sees all reports of all sites.', permissions: [] },
  ] as unknown as RoleInfo[]
  render(
    <RoleSelect
      roles={roles}
      options={['viewer']}
      value="viewer"
      onChange={() => {}}
      actorPerms={[]}
    />,
  )
  expect(screen.getByText('Rolle')).toBeInTheDocument()
  expect(screen.getByText(/Websites und Apps/)).toBeInTheDocument()
  expect(screen.queryByText(/sites\./)).toBeNull()
})
