// The agent registry: the agents that report to the workspace, registered or only
// seen in events (go-server pkg/agents). It is only descriptive: a registration
// does not change what happens to an agent's events.

import { ApiError, request, type AttentionClass, type Settings } from './api'
import { demoTraces } from './traces'

export type AgentStatus = 'active' | 'retired'

export interface Agent {
  name: string
  registered: boolean
  displayName: string
  owner: string
  team: string
  /** Absent for an agent that is not registered. */
  status?: AgentStatus
  lastSeenAt?: string
  steps24h: number
  failures24h: number
  worstClass24h?: AttentionClass
}

export interface AgentDetail extends Agent {
  description: string
}

export interface AgentFields {
  displayName: string
  owner: string
  team: string
  description: string
  status: AgentStatus
}

export interface AgentsClient {
  list(signal?: AbortSignal): Promise<Agent[]>
  get(name: string, signal?: AbortSignal): Promise<AgentDetail>
  save(name: string, fields: AgentFields): Promise<AgentDetail>
  remove(name: string): Promise<void>
}

/** The values the edit form starts with. */
export function fieldsOf(agent: AgentDetail): AgentFields {
  const { displayName, owner, team, description, status } = agent
  return { displayName, owner, team, description, status: status ?? 'active' }
}

const failed = /(\.|_)(failed|failure|error)$/i
const rank: Record<AttentionClass, number> = { background: 1, standard: 2, critical: 3 }

export function demoAgentsClient(now: Date = new Date()): AgentsClient {
  const registry = new Map<string, AgentFields>([
    ['deployer', { displayName: 'Release agent', owner: 'Sam', team: 'Platform', description: 'Plans and runs database migrations.', status: 'active' }],
    ['triager', { displayName: 'Issue triage', owner: 'Priya', team: 'Support', description: '', status: 'retired' }],
  ])
  const seen = new Map<string, Omit<Agent, 'name' | 'registered' | 'displayName' | 'owner' | 'team' | 'status'>>()
  for (const run of demoTraces(now)) {
    seen.set(run.agentName ?? run.traceId, {
      lastSeenAt: run.endedAt,
      steps24h: run.stepList.length,
      failures24h: run.stepList.filter((s) => failed.test(s.eventType)).length,
      worstClass24h: run.stepList.reduce<AttentionClass>((w, s) => (rank[s.attentionClass] > rank[w] ? s.attentionClass : w), 'background'),
    })
  }

  const find = (name: string): AgentDetail => {
    const fields = registry.get(name)
    const activity = seen.get(name)
    if (!fields && !activity) throw new ApiError('rejected', 'agent not found')
    return {
      name,
      registered: fields !== undefined,
      displayName: fields?.displayName ?? '',
      owner: fields?.owner ?? '',
      team: fields?.team ?? '',
      description: fields?.description ?? '',
      status: fields?.status,
      steps24h: 0,
      failures24h: 0,
      ...activity,
    }
  }

  return {
    async list() {
      return [...new Set([...registry.keys(), ...seen.keys()])].sort().map((name) => {
        const { description, ...agent } = find(name)
        void description
        return agent
      })
    },
    async get(name) {
      return find(name)
    },
    async save(name, fields) {
      registry.set(name, { ...fields })
      return find(name)
    },
    async remove(name) {
      if (!registry.delete(name)) throw new ApiError('rejected', 'agent not found')
    },
  }
}

export function httpAgents(settings: Settings): AgentsClient {
  const path = (name: string) => `/api/agents/${encodeURIComponent(name)}`
  return {
    async list(signal) {
      return ((await (await request(settings, '/api/agents', { signal })).json()) as { agents: Agent[] }).agents
    },
    async get(name, signal) {
      return (await (await request(settings, path(name), { signal })).json()) as AgentDetail
    },
    async save(name, fields) {
      return (await (await request(settings, path(name), { method: 'PATCH', body: JSON.stringify(fields) })).json()) as AgentDetail
    },
    async remove(name) {
      await request(settings, path(name), { method: 'DELETE' })
    },
  }
}

export function agentsClientFor(settings: Settings): AgentsClient {
  return settings.demo ? demoAgentsClient() : httpAgents(settings)
}
