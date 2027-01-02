// @vitest-environment jsdom
import { fireEvent, screen, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it } from 'vitest'
import { resetDemoDigest } from '../../lib/personalDigest'
import { renderWithProviders } from '../../test/render'
import { PersonalDigestPanel } from './PersonalDigestPanel'

beforeEach(resetDemoDigest)

const every = () => screen.findByLabelText('How often')

describe('PersonalDigestPanel in demo mode', () => {
  it('starts with no digest planned and hides the time until a schedule is chosen', async () => {
    const { network } = renderWithProviders(<PersonalDigestPanel />)
    expect(await every()).toHaveProperty('value', 'off')
    expect(screen.getByText('No digest is planned.')).toBeTruthy()
    expect(screen.queryByLabelText('Time')).toBeNull()
    expect(screen.getByText(/never holds a critical notification/)).toBeTruthy()
    expect(network).not.toHaveBeenCalled()
  })

  it('saves a daily schedule and shows the next digest', async () => {
    renderWithProviders(<PersonalDigestPanel />)
    fireEvent.change(await every(), { target: { value: 'daily' } })
    fireEvent.change(screen.getByLabelText('Time'), { target: { value: '08:30' } })
    fireEvent.click(screen.getByRole('button', { name: 'Save digest schedule' }))
    await waitFor(() => expect(screen.getByText(/^Next digest:/)).toBeTruthy())
    expect(screen.getByRole('button', { name: 'Save digest schedule' })).toHaveProperty('disabled', true)
  })

  it('asks for a day when weekly, and for a channel when none is left', async () => {
    renderWithProviders(<PersonalDigestPanel />)
    fireEvent.change(await every(), { target: { value: 'weekly' } })
    expect(screen.getByText('Choose the day of the week.')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Save digest schedule' })).toHaveProperty('disabled', true)
    fireEvent.change(screen.getByLabelText('Day'), { target: { value: 'mon' } })
    fireEvent.click(screen.getByLabelText('Email'))
    expect(screen.getByText('Choose at least one way to receive it.')).toBeTruthy()
    fireEvent.click(screen.getByLabelText('Slack message'))
    expect(screen.queryByText('Choose at least one way to receive it.')).toBeNull()
    expect(screen.getByRole('button', { name: 'Save digest schedule' })).toHaveProperty('disabled', false)
  })

  it('sends a digest now', async () => {
    renderWithProviders(<PersonalDigestPanel />)
    await every()
    fireEvent.click(screen.getByRole('button', { name: 'Send my digest now' }))
    expect(await screen.findByText(/Your digest was made and sent by Email/)).toBeTruthy()
  })
})
