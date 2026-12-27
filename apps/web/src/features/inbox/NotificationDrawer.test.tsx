// @vitest-environment jsdom
// The UI's part of the sacred invariant: a critical event can never be silenced
// from its detail sheet.

import { fireEvent, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { demoEvents } from '../../lib/demo'
import { renderWithProviders } from '../../test/render'
import { NotificationDrawer } from './NotificationDrawer'

const NEVER = { name: 'Never notify me' }
const CRITICAL_IDS = demoEvents()
  .filter((e) => e.attentionClass === 'critical')
  .map((e) => e.id)

/** Waits until the sheet has loaded the event and its actions are on screen. */
async function openSheet(id: string) {
  const rendered = renderWithProviders(<NotificationDrawer id={id} />)
  await screen.findByRole('button', { name: 'Always notify me' })
  return rendered
}

describe('the detail sheet of a critical event', () => {
  it('has demo events to check', () => {
    expect(CRITICAL_IDS.length).toBeGreaterThan(0)
  })

  it.each(CRITICAL_IDS)('never offers "Never notify me" and says why (%s)', async (id) => {
    const { network } = await openSheet(id)

    expect(screen.queryByRole('button', NEVER)).toBeNull()
    screen.getByText('Critical events can’t be silenced, so there is no option to never be notified.')
    expect(network).not.toHaveBeenCalled()
  })

  it('offers no way to lower its priority', async () => {
    await openSheet('demo-advisory')

    expect(screen.queryByRole('combobox', { name: /^Change priority/ })).toBeNull()
    screen.getByText('Critical events keep their priority.')
  })

  it('still does not offer it after other feedback', async () => {
    await openSheet('demo-advisory')

    fireEvent.click(screen.getByRole('button', { name: 'Always notify me' }))

    await screen.findByRole('button', { name: 'Undo' })
    expect(screen.queryByRole('button', NEVER)).toBeNull()
  })
})

describe('the detail sheet of any other event', () => {
  // The control: without it, a renamed button would make the checks above pass for nothing.
  it('offers "Never notify me" and a priority choice', async () => {
    await openSheet('demo-pr')

    screen.getByRole('button', NEVER)
    screen.getByRole('combobox', { name: /^Change priority/ })
  })
})
