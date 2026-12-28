// @vitest-environment jsdom
import { fireEvent, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { renderWithProviders } from '../../test/render'
import { InboxHeader } from './InboxHeader'

describe('inbox header', () => {
  it('names the page, gives the unread and critical counts as text, and marks all as read', () => {
    const onMarkAllRead = vi.fn()
    renderWithProviders(<InboxHeader unread={5} critical={2} onMarkAllRead={onMarkAllRead} />)

    screen.getByRole('heading', { level: 1, name: 'Notifications' })
    expect(screen.getByRole('status').textContent).toBe('5 unread including 2 critical')

    fireEvent.click(screen.getByRole('button', { name: 'Mark all as read' }))
    expect(onMarkAllRead).toHaveBeenCalledOnce()
  })

  it('leaves out the critical count when there is none', () => {
    renderWithProviders(<InboxHeader unread={3} critical={0} onMarkAllRead={() => {}} />)
    expect(screen.getByRole('status').textContent).toBe('3 unread')
  })

  it('says so plainly when everything is read, and disables the action', () => {
    renderWithProviders(<InboxHeader unread={0} critical={0} onMarkAllRead={() => {}} />)
    expect(screen.getByRole('status').textContent).toBe('You’re up to date')
    expect((screen.getByRole('button', { name: 'Mark all as read' }) as HTMLButtonElement).disabled).toBe(true)
  })

  it('has no decorative hero, tagline or artwork', () => {
    const { container } = renderWithProviders(<InboxHeader unread={1} critical={0} onMarkAllRead={() => {}} />)
    expect(container.querySelector('.hero, .bell-art, svg')).toBeNull()
  })
})
