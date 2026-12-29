// @vitest-environment jsdom
import { fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { renderWithProviders } from '../test/render'
import TracesPage from './TracesPage'

// The demo person is an admin. The sign-in gate is not what this file checks.
vi.mock('../app/AuthGate', () => ({ useAuth: () => ({ isAdmin: true }) }))

describe('the agents tab in demo mode', () => {
  it('lists the agents and registers a discovered one', async () => {
    const { network } = renderWithProviders(<TracesPage />)
    fireEvent.click(screen.getByRole('button', { name: 'Agents' }))
    fireEvent.click(await screen.findByRole('button', { name: /researcher/ }))

    const form = within(await screen.findByRole('form', { name: 'Register researcher' }))
    fireEvent.change(form.getByRole('textbox', { name: 'Owner' }), { target: { value: 'Ana' } })
    fireEvent.click(form.getByRole('button', { name: 'Save' }))

    await screen.findByRole('form', { name: 'Edit researcher' })
    expect((await screen.findByRole('button', { name: /researcher/ })).textContent).toContain('Ana')
    expect(network).not.toHaveBeenCalled()
  })
})
