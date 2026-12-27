// @vitest-environment jsdom
import { fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import { renderWithProviders } from '../test/render'
import RulesPage from './RulesPage'

// The suggestions panel needs a signed-in session and is not what this file checks.
vi.mock('../features/manage/LearningPanel', () => ({ LearningPanel: () => null }))

const type = (element: HTMLElement, value: string) => fireEvent.change(element, { target: { value } })
const row = async (name: string) => within((await screen.findByText(name, { selector: 'strong' })).closest('tr')!)

describe('the rules screen in demo mode', () => {
  it('keeps a locked rule read-only', async () => {
    renderWithProviders(<RulesPage />)
    const locked = await row('github-security-advisory')

    expect(locked.getByRole<HTMLInputElement>('checkbox').disabled).toBe(true)
    expect(locked.queryByRole('button', { name: 'Edit' })).toBeNull()
    expect(locked.queryByRole('button', { name: 'Delete' })).toBeNull()
    // The control: an open rule has both.
    const open = await row('severe-on-main')
    open.getByRole('button', { name: 'Edit' })
    open.getByRole('button', { name: 'Delete' })
    open.getByText('ci · severity ≥ 7 · branch = main')
    open.getByText('Channels: Slack')
  })

  it('dry-runs a sample payload and shows the deciding rule and its channels', async () => {
    const { network } = renderWithProviders(<RulesPage />)
    await row('severe-on-main')
    type(screen.getByRole('textbox', { name: 'Source' }), 'ci')
    const payload = screen.getByRole('textbox', { name: 'Sample payload (optional, JSON)' })

    type(payload, '{oops')
    fireEvent.click(screen.getByRole('button', { name: 'Run test' }))
    await screen.findByText(/^Enter a JSON object/)

    type(payload, '{"severity": 8, "branch": "main"}')
    fireEvent.click(screen.getByRole('button', { name: 'Run test' }))
    await screen.findByText('Sends to: Slack')
    screen.getByText(/decided by severe-on-main/)
    expect(network).not.toHaveBeenCalled()
  })

  it('creates a rule with a condition and a channel', async () => {
    renderWithProviders(<RulesPage />)
    await row('severe-on-main')
    fireEvent.click(screen.getByRole('button', { name: 'New rule' }))
    const form = within(screen.getByRole('form', { name: 'New rule' }))
    type(form.getByRole('textbox', { name: 'Name' }), 'urgent email')
    fireEvent.click(form.getByRole('button', { name: 'Add condition' }))
    type(form.getByRole('combobox', { name: 'Field' }), 'author')
    type(form.getByRole('textbox', { name: 'Value' }), 'sam')
    fireEvent.click(form.getByRole('checkbox', { name: 'Email' }))
    fireEvent.click(form.getByRole('button', { name: 'Save rule' }))

    const created = await row('urgent email')
    created.getByText('author = sam')
    created.getByText('Channels: Email')
  })
})
