import { render, screen, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { TooltipProvider } from '@/components/ui/tooltip'
import { AppSetup } from './app-setup'

describe('AppSetup', () => {
  it('links every SDK to its GitHub repository in a new tab', () => {
    render(
      <TooltipProvider>
        <AppSetup site={{ id: 7, tracking_host: '', tracking_host_verified: false }} />
      </TooltipProvider>,
    )
    const list = screen.getByRole('list', { name: 'SDKs on GitHub' })
    const links = within(list).getAllByRole('link', { name: /on GitHub \(opens in new tab\)/ })
    expect(links.map((a) => [a.getAttribute('href'), a.getAttribute('target')])).toEqual([
      ['https://github.com/adnek-com/adnek-flutter', '_blank'],
      ['https://github.com/adnek-com/adnek-android', '_blank'],
      ['https://github.com/adnek-com/adnek-ios', '_blank'],
      ['https://github.com/adnek-com/adnek-react-native', '_blank'],
    ])
    for (const a of links) expect(a).toHaveAttribute('rel', 'noopener noreferrer')
    expect(links.map((a) => a.getAttribute('aria-label'))).toContain(
      'React Native on GitHub (opens in new tab)',
    )
    expect(within(list).getByText('React Native')).toBeInTheDocument()
  })
})
