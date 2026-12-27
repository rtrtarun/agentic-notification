// @vitest-environment jsdom
import { fireEvent, screen, within } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'
import type { Channel } from '../../lib/channels'
import { EMPTY_DRAFT, type RuleDraft } from '../../lib/rules'
import { renderWithProviders } from '../../test/render'
import { RuleForm } from './RuleForm'

const CHANNELS: Channel[] = [
  { id: 'slack', name: 'Slack', configured: true, receives: [], setup: '' },
  { id: 'teams', name: 'Microsoft Teams', configured: false, receives: [], setup: '' },
]

function open(initial: RuleDraft = EMPTY_DRAFT) {
  const onSubmit = vi.fn()
  renderWithProviders(<RuleForm initial={initial} others={[]} busy={false} channels={CHANNELS} serverError="" onSubmit={onSubmit} onCancel={() => {}} />)
  return onSubmit
}

const type = (element: HTMLElement, value: string) => fireEvent.change(element, { target: { value } })
const condition = (n: number) => within(screen.getByRole('group', { name: `Condition ${n}` }))
const save = () => fireEvent.click(screen.getByRole('button', { name: 'Save rule' }))
const addCondition = () => fireEvent.click(screen.getByRole('button', { name: 'Add condition' }))
const pickClass = (value: string) => type(screen.getByRole('combobox', { name: 'Attention class' }), value)

function fill(n: number, field: string, op: string, value: string) {
  addCondition()
  type(condition(n).getByLabelText('Field'), field)
  type(condition(n).getByLabelText('Test'), op)
  type(condition(n).getByLabelText('Value'), value)
}

describe('the rule form', () => {
  it('saves two conditions and a channel as the API takes them', () => {
    const onSubmit = open()
    type(screen.getByLabelText('Name'), 'severe on main')
    fill(1, 'severity', 'gte', '7')
    fill(2, 'branch', 'eq', 'main')
    fireEvent.click(screen.getByRole('checkbox', { name: 'Slack' }))
    save()

    expect(onSubmit).toHaveBeenCalledOnce()
    expect(onSubmit).toHaveBeenCalledWith({
      name: 'severe on main',
      description: '',
      when: { payloadMatch: [{ field: 'severity', op: 'gte', value: 7 }, { field: 'branch', op: 'eq', value: 'main' }] },
      then: { attentionClass: 'standard', reason: '', channels: ['slack'] },
    })
  })

  it('edits and removes a condition of an existing rule', () => {
    const onSubmit = open({
      name: 'n',
      when: { payloadMatch: [{ field: 'severity', op: 'gte', value: 7 }, { field: 'branch', op: 'eq', value: 'main' }] },
      then: { attentionClass: 'standard', reason: 'r' },
    })
    type(condition(2).getByLabelText('Value'), 'release')
    fireEvent.click(screen.getByRole('button', { name: 'Remove condition 1' }))
    save()

    expect(onSubmit.mock.calls[0][0].when.payloadMatch).toEqual([{ field: 'branch', op: 'eq', value: 'release' }])
  })

  it('does not save a condition with a problem, and says what to do', () => {
    const onSubmit = open()
    type(screen.getByLabelText('Name'), 'n')
    fill(1, 'severity', 'gt', 'many')
    save()

    screen.getByText('Enter a number, such as 7.')
    expect(condition(1).getByLabelText('Value').getAttribute('aria-invalid')).toBe('true')
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('stops at five conditions', () => {
    open()
    for (let i = 0; i < 5; i++) addCondition()
    expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Add condition' }).disabled).toBe(true)
  })

  it('says which channels are not set up', () => {
    open()
    screen.getByRole('checkbox', { name: 'Microsoft Teams (not set up)' })
  })

  it('disables the channel picker for a critical rule and saves no channels', () => {
    const onSubmit = open({ name: 'n', when: {}, then: { attentionClass: 'standard', reason: 'r', channels: ['slack'] } })
    const picker = () => screen.getByRole<HTMLFieldSetElement>('group', { name: 'Channels' })
    // The control: the same picker works before the class changes.
    expect(picker().disabled).toBe(false)
    expect(screen.getByRole<HTMLInputElement>('checkbox', { name: 'Slack' }).checked).toBe(true)

    pickClass('critical')

    expect(picker().disabled).toBe(true)
    screen.getByText('Critical events go to every channel')
    expect(screen.getByRole<HTMLInputElement>('checkbox', { name: 'Slack' }).checked).toBe(false)
    save()
    expect(onSubmit.mock.calls[0][0].then).toEqual({ attentionClass: 'critical', reason: 'r' })
  })
})
