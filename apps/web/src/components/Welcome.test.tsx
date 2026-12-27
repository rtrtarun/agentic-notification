// @vitest-environment jsdom
import { fireEvent, screen } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { renderWithProviders } from '../test/render'
import { Welcome } from './Welcome'

describe('welcome screen', () => {
  it('explains the three classes and offers two ways forward', () => {
    const onTryDemo = vi.fn()
    const onConnect = vi.fn()
    renderWithProviders(<Welcome onTryDemo={onTryDemo} onConnect={onConnect} />)

    screen.getByRole('heading', { level: 1, name: 'Decide what deserves to interrupt you.' })
    expect(screen.getByRole('list', { name: /./ }).children).toHaveLength(3)
    screen.getByText('Always reaches you right away.')
    screen.getByText('The demo uses sample data. Nothing is sent or saved.')

    fireEvent.click(screen.getByRole('button', { name: 'Try the demo' }))
    expect(onTryDemo).toHaveBeenCalledOnce()
    fireEvent.click(screen.getByRole('button', { name: 'Connect your service' }))
    expect(onConnect).toHaveBeenCalledOnce()
  })
})
