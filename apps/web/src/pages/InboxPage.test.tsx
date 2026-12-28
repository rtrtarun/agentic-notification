// @vitest-environment jsdom
import { screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { DEMO_SETTINGS, renderWithProviders } from '../test/render'
import InboxPage from './InboxPage'

const BANNER = /You are looking at sample data\. Nothing is sent or saved\./

describe('demo banner', () => {
  it('says the data is a sample and offers to connect, without any network', async () => {
    const { network } = renderWithProviders(<InboxPage />)

    const banner = screen.getByRole('note')
    expect(banner.textContent).toMatch(BANNER)
    expect(banner.querySelector('button')?.textContent).toBe('Connect your service')
    await screen.findByRole('list', { name: /^Notifications, page 1/ })
    expect(network).not.toHaveBeenCalled()
  })

  it('is not shown on a connected console', async () => {
    renderWithProviders(<InboxPage />, { settings: { ...DEMO_SETTINGS, demo: false } })

    await screen.findByRole('alert')
    expect(screen.queryByText(BANNER)).toBeNull()
  })
})

describe('inbox layout', () => {
  it('opens on the list, with no hero, metric cards, donut or side rail repeating its counts', async () => {
    const { container } = renderWithProviders(<InboxPage />)

    screen.getByRole('heading', { level: 1, name: 'Notifications' })
    await screen.findByRole('list', { name: /^Notifications, page 1/ })
    expect(container.querySelector('.hero, .stat-cards, .donut, .inbox-rail')).toBeNull()
    expect(screen.queryByRole('heading', { name: /Quick stats|Recent activity/ })).toBeNull()
    // The priority tabs carry the per-level counts and filters the metric cards used to repeat.
    screen.getByRole('group', { name: /./ })
  })
})
