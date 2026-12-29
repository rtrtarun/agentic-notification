import { afterEach, describe, expect, it, vi } from 'vitest'
import type { Settings } from './api'
import { activeKeys, createWorkspaceKey, listWorkspaceKeys, revokeWorkspaceKey } from './workspaceKeys'

const settings: Settings = { backendUrl: 'http://svc.test/', apiKey: '' }

afterEach(() => vi.unstubAllGlobals())

describe('workspace keys', () => {
  it('lists, makes and revokes keys on the workspace path', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response(JSON.stringify({ keys: [{ id: 'k1', name: 'laptop', prefix: 'ak_1', createdAt: '2026-12-01T00:00:00Z' }] })))
      .mockResolvedValueOnce(new Response(JSON.stringify({ id: 'k2', name: 'ci', prefix: 'ak_2', key: 'ak_2.secret' }), { status: 201 }))
      .mockResolvedValueOnce(new Response(null, { status: 204 }))
    vi.stubGlobal('fetch', fetchMock)

    expect((await listWorkspaceKeys(settings)).map((k) => k.id)).toEqual(['k1'])
    expect((await createWorkspaceKey(settings, 'ci')).key).toBe('ak_2.secret')
    await revokeWorkspaceKey(settings, 'k 1')

    const calls = fetchMock.mock.calls.map(([url, init]) => `${(init as RequestInit).method ?? 'GET'} ${url}`)
    expect(calls).toEqual(['GET http://svc.test/api/workspace/keys', 'POST http://svc.test/api/workspace/keys', 'DELETE http://svc.test/api/workspace/keys/k%201'])
    expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toEqual({ name: 'ci' })
  })

  it('keeps the keys that still work, newest first', () => {
    const keys = activeKeys([
      { id: 'old', name: 'a', prefix: 'p', createdAt: '2026-01-01T00:00:00Z' },
      { id: 'gone', name: 'b', prefix: 'p', createdAt: '2026-06-01T00:00:00Z', revokedAt: '2026-07-01T00:00:00Z' },
      { id: 'new', name: 'c', prefix: 'p', createdAt: '2026-12-01T00:00:00Z' },
    ])
    expect(keys.map((k) => k.id)).toEqual(['new', 'old'])
  })
})
