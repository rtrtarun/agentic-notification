import { afterEach, describe, expect, it, vi } from 'vitest'
import { demoAgentsClient, fieldsOf, httpAgents } from './agents'

const settings = { backendUrl: 'http://svc', apiKey: 'k' }
const realFetch = globalThis.fetch
afterEach(() => {
  globalThis.fetch = realFetch
})

const fields = { displayName: 'R', owner: 'sam', team: 'ops', description: 'd', status: 'active' as const }

describe('the demo registry', () => {
  it('lists registered and discovered agents in name order', async () => {
    const list = await demoAgentsClient().list()
    expect(list.map((a) => [a.name, a.registered])).toEqual([
      ['deployer', true],
      ['researcher', false],
      ['summariser', false],
      ['triager', true],
    ])
    expect(list.find((a) => a.name === 'triager')?.lastSeenAt).toBeUndefined()
    expect(list.find((a) => a.name === 'researcher')?.failures24h).toBe(1)
  })

  it('registers a discovered agent and removes only the registration', async () => {
    const client = demoAgentsClient()
    expect((await client.save('researcher', fields)).registered).toBe(true)
    await client.remove('researcher')
    const after = await client.get('researcher')
    expect(after.registered).toBe(false)
    expect(after.status).toBeUndefined()
    await expect(client.remove('researcher')).rejects.toThrow('agent not found')
    await expect(client.get('nobody')).rejects.toThrow('agent not found')
  })

  it('starts the form of an unregistered agent as active', async () => {
    expect(fieldsOf(await demoAgentsClient().get('summariser'))).toEqual({ displayName: '', owner: '', team: '', description: '', status: 'active' })
  })
})

describe('the service registry', () => {
  it('calls the routes with the name percent-encoded', async () => {
    const fetchMock = vi.fn(async (_url: string, init?: RequestInit) =>
      init?.method === 'DELETE' ? new Response(null, { status: 204 }) : new Response(JSON.stringify({ agents: [] }), { status: 200 }),
    )
    globalThis.fetch = fetchMock as unknown as typeof fetch
    const client = httpAgents(settings)
    expect(await client.list()).toEqual([])
    await client.get('team/bot')
    await client.save('team/bot', fields)
    await client.remove('team/bot')
    expect(fetchMock.mock.calls.map(([url, init]) => [init?.method ?? 'GET', url])).toEqual([
      ['GET', 'http://svc/api/agents'],
      ['GET', 'http://svc/api/agents/team%2Fbot'],
      ['PATCH', 'http://svc/api/agents/team%2Fbot'],
      ['DELETE', 'http://svc/api/agents/team%2Fbot'],
    ])
    expect(JSON.parse(fetchMock.mock.calls[2][1]?.body as string)).toEqual(fields)
  })
})
