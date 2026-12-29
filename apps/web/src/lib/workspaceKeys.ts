// The agent keys of a hosted workspace (go-server GET/POST /api/workspace/keys and
// DELETE /api/workspace/keys/{id}). Only the signed-in owner of the workspace can
// call these. The service shows a new key one time.

import { request, type Settings } from './api'

export interface WorkspaceKey {
  id: string
  name: string
  prefix: string
  createdAt: string
  lastUsedAt?: string
  revokedAt?: string
}

export interface NewWorkspaceKey {
  id: string
  name: string
  prefix: string
  /** The full key. The service does not show it again. */
  key: string
}

const path = '/api/workspace/keys'

export async function listWorkspaceKeys(settings: Settings, signal?: AbortSignal): Promise<WorkspaceKey[]> {
  const body = (await (await request(settings, path, { signal })).json()) as { keys?: WorkspaceKey[] }
  return body.keys ?? []
}

export async function createWorkspaceKey(settings: Settings, name: string): Promise<NewWorkspaceKey> {
  return (await (await request(settings, path, { method: 'POST', body: JSON.stringify({ name }) })).json()) as NewWorkspaceKey
}

export async function revokeWorkspaceKey(settings: Settings, id: string): Promise<void> {
  await request(settings, `${path}/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

/** The keys that still work, newest first. */
export function activeKeys(keys: WorkspaceKey[]): WorkspaceKey[] {
  return keys.filter((k) => !k.revokedAt).sort((a, b) => b.createdAt.localeCompare(a.createdAt))
}
