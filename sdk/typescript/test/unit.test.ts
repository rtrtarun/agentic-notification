// Unit tests of the TypeScript SDK. No network: each test gives the client a fake `fetch`, and the
// tool timing tests give it a fake clock.

import { afterEach, beforeEach, describe, expect, it } from 'vitest'

import {
  AgentPulse,
  AgentPulseError,
  cut,
  DEFAULT_TIMEOUT_MS,
  describeThrown,
  STEP_KINDS,
  toMetadata,
  USER_AGENT,
  VERSION,
  type AgentPulseOptions,
  type FetchFunction,
} from '../src/index.js'

const KEY = 'unit-secret-key-1234'
const BASE = 'https://agentpulse.example.com'

interface Sent {
  url: string
  method: string
  headers: Record<string, string>
  body: Record<string, unknown> | null
  redirect: string | undefined
}

interface Reply {
  status?: number
  body?: unknown
  raw?: string
  headers?: Record<string, string>
  /** The fake fetch rejects with this, as fetch does when nothing listens. */
  reject?: Error
  /** The fake fetch waits for the abort signal and never answers. */
  hang?: boolean
  /** The body read fails, as when the connection drops while the body comes. */
  brokenBody?: boolean
}

/** A fake `fetch` that records each request and gives the replies in order (the last repeats). */
function fakeFetch(...replies: Reply[]): { fetch: FetchFunction; sent: Sent[] } {
  const sent: Sent[] = []
  const fetch: FetchFunction = async (url, init) => {
    const headers: Record<string, string> = {}
    for (const [name, value] of Object.entries((init.headers ?? {}) as Record<string, string>)) {
      headers[name.toLowerCase()] = value
    }
    sent.push({
      url,
      method: init.method ?? 'GET',
      headers,
      body: typeof init.body === 'string' ? (JSON.parse(init.body) as Record<string, unknown>) : null,
      redirect: init.redirect,
    })
    const reply = replies[Math.min(sent.length - 1, replies.length - 1)] ?? {}
    if (reply.reject) throw reply.reject
    if (reply.hang) {
      return new Promise<Response>((_, reject) => {
        init.signal?.addEventListener('abort', () => reject(new DOMException('aborted', 'AbortError')))
      })
    }
    const text = reply.raw ?? (reply.body === undefined ? '' : JSON.stringify(reply.body))
    const response = new Response(text, { status: reply.status ?? 202, headers: reply.headers ?? {} })
    if (reply.brokenBody) {
      Object.defineProperty(response, 'text', { value: () => Promise.reject(new TypeError('terminated')) })
    }
    return response
  }
  return { fetch, sent }
}

function client(options: Partial<AgentPulseOptions> & { fetch: FetchFunction }, lines: string[] = []): AgentPulse {
  return new AgentPulse({
    baseUrl: BASE,
    apiKey: KEY,
    agentName: 'researcher',
    logger: { warn: (message) => lines.push(message) },
    ...options,
  })
}

const accepted: Reply = { status: 202, body: { status: 'accepted', attentionClass: 'standard' } }

describe('the client', () => {
  it('refuses a bad address, a missing key and a bad time limit', () => {
    expect(() => new AgentPulse({ baseUrl: 'ftp://x', apiKey: KEY })).toThrow(TypeError)
    expect(() => new AgentPulse({ baseUrl: '', apiKey: KEY })).toThrow(/baseUrl/)
    expect(() => new AgentPulse({ baseUrl: BASE, apiKey: '  ' })).toThrow(/apiKey/)
    expect(() => new AgentPulse({ baseUrl: BASE, apiKey: KEY, timeoutMs: 0 })).toThrow(RangeError)
    expect(() => new AgentPulse({ baseUrl: BASE, apiKey: KEY, timeoutMs: Number.NaN })).toThrow(RangeError)
  })

  it('has safe defaults and trims the address', () => {
    const pulse = new AgentPulse({ baseUrl: ` ${BASE}/// `, apiKey: KEY })
    expect(pulse.baseUrl).toBe(BASE)
    expect(pulse.source).toBe('agent')
    expect(pulse.agentName).toBe('')
    expect(pulse.timeoutMs).toBe(DEFAULT_TIMEOUT_MS)
    expect(pulse.raiseErrors).toBe(false)
    expect(USER_AGENT).toBe(`agentpulse-typescript/${VERSION}`)
  })

  it('never shows the key as a property', () => {
    const pulse = new AgentPulse({ baseUrl: BASE, apiKey: KEY })
    expect(JSON.stringify(pulse)).not.toContain(KEY)
    expect(Object.values(pulse)).not.toContain(KEY)
  })

  it('sends the key only in X-API-Key, names the SDK and does not follow redirects', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    await client({ fetch }).run({ traceId: 't' }).plan()
    const request = sent[0] as Sent
    expect(request.url).toBe(`${BASE}/api/events`)
    expect(request.headers['x-api-key']).toBe(KEY)
    expect(request.headers['user-agent']).toBe(USER_AGENT)
    expect(request.headers['content-type']).toBe('application/json')
    expect(request.redirect).toBe('manual')
    expect(JSON.stringify(request.body)).not.toContain(KEY)
  })

  it('uses the global fetch and the real clock when none is given', async () => {
    const original = globalThis.fetch
    const { fetch, sent } = fakeFetch(accepted)
    globalThis.fetch = ((input: string, init: RequestInit) => fetch(input, init)) as typeof globalThis.fetch
    try {
      const pulse = new AgentPulse({ baseUrl: BASE, apiKey: KEY, raiseErrors: true })
      expect(await pulse.publish({ id: 'x' })).toMatchObject({ status: 'accepted' })
      expect(sent).toHaveLength(1)
      expect(pulse.now()).toBeGreaterThan(0)
    } finally {
      globalThis.fetch = original
    }
  })

  it('makes a trace id of run- and 12 hexadecimal digits, new for each run', () => {
    const pulse = client({ fetch: fakeFetch(accepted).fetch })
    const a = pulse.run().traceId
    const b = pulse.run().traceId
    expect(a).toMatch(/^run-[0-9a-f]{12}$/)
    expect(a).not.toBe(b)
    expect(pulse.run({ traceId: 'mine', repository: 'acme/api' })).toMatchObject({ traceId: 'mine', repository: 'acme/api' })
  })
})

describe('steps', () => {
  it('map camelCase telemetry to the wire names and leave out unset keys', () => {
    expect(
      toMetadata({ toolName: 'x', attempt: 2, durationMs: 5, tokensIn: 1, tokensOut: 2, costUsd: 0.5, confidence: 0, error: 'e' }, 'retry'),
    ).toEqual({
      tool_name: 'x',
      attempt: 2,
      duration_ms: 5,
      tokens_in: 1,
      tokens_out: 2,
      cost_usd: 0.5,
      confidence: 0,
      error: 'e',
      step_kind: 'retry',
    })
    expect(toMetadata({})).toEqual({})
    expect(toMetadata({ metadata: { custom: true, gone: null, tokens_in: 1 }, tokensIn: 9 })).toEqual({ custom: true, tokens_in: 9 })
  })

  it('are chained, numbered and carry the run fields', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    const pulse = client({ fetch, source: 'ci-bot' })
    const run = pulse.run({ traceId: 'run-1', repository: 'acme/api' })
    await run.plan({ tokensIn: 500 })
    await run.retry(2, { toolName: 'web_search' })
    await run.reflect()
    await run.needsApproval('deploy')
    await run.event('agent.note', { severity: 'critical', payload: { a: 1 } })
    await run.event('agent.empty', { payload: {} })
    await run.complete()
    expect(sent.map((s) => s.body?.['id'])).toEqual(['run-1-001', 'run-1-002', 'run-1-003', 'run-1-004', 'run-1-005', 'run-1-006', 'run-1-007'])
    expect(sent.map((s) => s.body?.['parentEventId'])).toEqual([undefined, 'run-1-001', 'run-1-002', 'run-1-003', 'run-1-004', 'run-1-005', 'run-1-006'])
    expect(sent[0]?.body).toMatchObject({ source: 'ci-bot', agentName: 'researcher', repository: 'acme/api', eventType: 'agent.plan' })
    expect(sent[1]?.body?.['metadata']).toEqual({ step_kind: 'retry', attempt: 2, tool_name: 'web_search' })
    expect(sent[3]?.body).toMatchObject({ eventType: 'agent.approval.requested', payload: { request: 'deploy' } })
    // severity is passed through untouched; the SDK never sets an attention class.
    expect(sent[4]?.body).toMatchObject({ severity: 'critical', payload: { a: 1 } })
    expect(sent[4]?.body).not.toHaveProperty('attentionClass')
    expect(sent[4]?.body?.['metadata']).toEqual({})
    expect(sent[5]?.body).not.toHaveProperty('payload')
    expect(run.lastEventId).toBe('run-1-007')
    expect(run.lastAnswer).toMatchObject({ status: 'accepted' })
    expect(run.isFinished).toBe(true)
  })

  it('started together without await still chain in call order', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    const run = client({ fetch }).run({ traceId: 't' })
    await Promise.all([run.plan(), run.reflect(), run.complete()])
    expect(sent.map((s) => [s.body?.['id'], s.body?.['parentEventId']])).toEqual([
      ['t-001', undefined],
      ['t-002', 't-001'],
      ['t-003', 't-002'],
    ])
  })

  it('refuse an unknown step kind before anything is sent', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    const run = client({ fetch }).run({ traceId: 't' })
    // @ts-expect-error: the type allows only the known kinds; JavaScript callers can still pass one.
    await expect(run.event('agent.dance', { stepKind: 'dance' })).rejects.toThrow(RangeError)
    expect(sent).toHaveLength(0)
    expect(STEP_KINDS).toContain('human_approval')
  })

  it('complete only once', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    const run = client({ fetch }).run({ traceId: 't' })
    expect(await run.complete()).toMatchObject({ status: 'accepted' })
    expect(await run.complete()).toBeNull()
    expect(sent).toHaveLength(1)
  })
})

describe('timed tool calls', () => {
  it('publish tool.call with the duration from the injected clock and return the result', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    const ticks = [100, 342.6]
    const pulse = client({ fetch, now: () => ticks.shift() ?? 0 })
    const run = pulse.run({ traceId: 't' })
    const value = await run.tool('web_search', async () => 'three results', { tokensIn: 3 })
    expect(value).toBe('three results')
    expect(sent[0]?.body).toMatchObject({
      eventType: 'tool.call',
      metadata: { step_kind: 'tool_call', tool_name: 'web_search', attempt: 1, duration_ms: 243, tokens_in: 3 },
    })
    expect(run.lastAnswer).toMatchObject({ status: 'accepted' })
  })

  it('publish tool.call.failed with the error and throw the same error again', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    const ticks = [0, 30_000]
    const run = client({ fetch, now: () => ticks.shift() ?? 0 }).run({ traceId: 't' })
    const failure = new TypeError('search timed out after 30 s')
    await expect(run.tool('web_search', () => Promise.reject(failure), { attempt: 3 })).rejects.toBe(failure)
    expect(sent[0]?.body).toMatchObject({
      eventType: 'tool.call.failed',
      metadata: { attempt: 3, duration_ms: 30_000, error: 'TypeError: search timed out after 30 s' },
    })
  })

  it('never hide the agent error behind a failed publish, also when errors are raised', async () => {
    const lines: string[] = []
    const { fetch } = fakeFetch({ status: 500, body: { error: KEY } })
    const run = client({ fetch, raiseErrors: true }, lines).run({ traceId: 't' })
    const failure = new Error('boom')
    await expect(run.tool('x', () => { throw failure })).rejects.toBe(failure)
    expect(lines).toEqual(['agentpulse: AgentPulse had a problem (status 500)'])
    expect(run.lastEventId).toBe('t-001')
    expect(run.lastAnswer).toBeNull()
  })

  it('reject with the publish error when the tool succeeds and errors are raised', async () => {
    const { fetch } = fakeFetch({ status: 429, body: { error: 'rate limit exceeded' }, headers: { 'Retry-After': '9' } })
    const run = client({ fetch, raiseErrors: true }).run({ traceId: 't' })
    await expect(run.tool('x', () => 1)).rejects.toMatchObject({ status: 429, retryAfter: 9 })
  })

  it('cut a long error and describe a thrown value that is not an Error', () => {
    expect(describeThrown(new RangeError('x'.repeat(400)))).toHaveLength(300)
    expect(describeThrown('plain text')).toBe('plain text')
    expect(cut('short')).toBe('short')
    // A pair of surrogates counts as one character and is not split.
    expect(cut('😀'.repeat(5), 3)).toBe('😀😀😀')
  })
})

describe('withRun', () => {
  it('completes the run and returns the value', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    const value = await client({ fetch }).withRun(async (run) => {
      await run.plan()
      return 42
    }, { traceId: 'w' })
    expect(value).toBe(42)
    expect(sent.map((s) => s.body?.['eventType'])).toEqual(['agent.plan', 'agent.complete'])
  })

  it('does not complete again a run that the code completed', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    await client({ fetch }).withRun((run) => run.complete())
    expect(sent).toHaveLength(1)
  })

  it('publishes agent.failed and throws the error again, never swallowed', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    const failure = new Error('the model refused')
    await expect(client({ fetch }).withRun(() => { throw failure })).rejects.toBe(failure)
    expect(sent[0]?.body).toMatchObject({
      eventType: 'agent.failed',
      metadata: { step_kind: 'tool_call', error: 'Error: the model refused' },
    })
  })

  it('reports nothing more for a run that is finished when the code fails', async () => {
    const { fetch, sent } = fakeFetch(accepted)
    await expect(
      client({ fetch }).withRun(async (run) => {
        await run.complete()
        throw new Error('late')
      }),
    ).rejects.toThrow('late')
    expect(sent.map((s) => s.body?.['eventType'])).toEqual(['agent.complete'])
  })
})

describe('notify and the reads', () => {
  it('notify sends the body of service contract 07 and only the given lists', async () => {
    const { fetch, sent } = fakeFetch({ status: 202, body: { status: 'accepted' } })
    const pulse = client({ fetch })
    expect(await pulse.notify({ agentName: 'bot', title: 'hi', message: 'm' })).toEqual({ status: 'accepted' })
    expect(sent[0]).toMatchObject({ url: `${BASE}/notify`, method: 'POST', body: { agent: { name: 'bot' }, title: 'hi', message: 'm' } })
    expect(Object.keys(sent[0]?.body ?? {})).toEqual(['agent', 'title', 'message'])
    await pulse.notify({ agentName: 'bot', title: 'hi', message: 'm', emailRecipients: ['a@example.com'], slackWebhookUrls: [], teamsWebhookUrls: ['https://t'] })
    expect(sent[1]?.body).toEqual({ agent: { name: 'bot' }, title: 'hi', message: 'm', emailRecipients: ['a@example.com'], teamsWebhookUrls: ['https://t'] })
  })

  it('notify cannot send SMS numbers, even from JavaScript', async () => {
    const { fetch, sent } = fakeFetch({ status: 202, body: { status: 'accepted' } })
    const smuggled = { agentName: 'bot', title: 'hi', message: '', smsRecipients: ['+15550100'] }
    await client({ fetch }).notify(smuggled)
    expect(sent[0]?.body).not.toHaveProperty('smsRecipients')
  })

  it('the reads use GET without a body on escaped paths', async () => {
    const { fetch, sent } = fakeFetch({ status: 200, body: { traces: [{ traceId: 'a' }] } })
    const pulse = client({ fetch })
    expect(await pulse.traces(5.9)).toEqual([{ traceId: 'a' }])
    await pulse.trace("run/1 (a)!*'")
    await pulse.explain('evt 1')
    expect(sent.map((s) => [s.method, s.url, s.body, s.headers['content-type']])).toEqual([
      ['GET', `${BASE}/api/traces?limit=5`, null, undefined],
      ['GET', `${BASE}/api/traces/run%2F1%20%28a%29%21%2A%27`, null, undefined],
      ['GET', `${BASE}/api/explain/evt%201`, null, undefined],
    ])
  })

  it('traces gives an empty list when the answer has none, and an empty answer is an empty object', async () => {
    const pulse = client({ fetch: fakeFetch({ status: 200, raw: '' }).fetch })
    expect(await pulse.traces()).toEqual([])
    expect(await pulse.trace('x')).toEqual({})
  })
})

describe('errors', () => {
  it('by default resolve to null and write a warning without the key', async () => {
    const lines: string[] = []
    const pulse = client({ fetch: fakeFetch({ status: 400, body: { error: `bad key ${KEY}` } }).fetch }, lines)
    expect(await pulse.publish({ id: 'x' })).toBeNull()
    expect(lines).toEqual(['agentpulse: bad key [redacted] (status 400)'])
  })

  it('reject with AgentPulseError when errors are raised', async () => {
    const pulse = client({ fetch: fakeFetch({ status: 404, body: { error: 'trace not found' } }).fetch, raiseErrors: true })
    const error = await pulse.trace('x').catch((thrown: unknown) => thrown)
    expect(error).toBeInstanceOf(AgentPulseError)
    expect(error).toMatchObject({ name: 'AgentPulseError', status: 404, retryAfter: null, message: 'trace not found (status 404)' })
  })

  it('give fixed texts for 401 and 5xx, and the service text cut to 300 for other 4xx', async () => {
    const cases: Array<[Reply, string]> = [
      [{ status: 401, body: { error: KEY } }, 'the API key was rejected'],
      [{ status: 503, body: { error: KEY } }, 'AgentPulse had a problem (status 503)'],
      [{ status: 413, raw: 'too large' }, 'request refused (status 413)'],
      [{ status: 400, body: { error: 7 } }, 'request refused (status 400)'],
      [{ status: 400, body: null }, 'request refused (status 400)'],
      [{ status: 400, body: { error: 'y'.repeat(400) } }, `${'y'.repeat(300)} (status 400)`],
      [{ status: 302, body: { error: 'moved' }, headers: { Location: 'https://elsewhere.example.com' } }, 'moved (status 302)'],
    ]
    for (const [reply, message] of cases) {
      const pulse = client({ fetch: fakeFetch(reply).fetch, raiseErrors: true })
      await expect(pulse.publish({ id: 'x' })).rejects.toMatchObject({ message, status: reply.status })
    }
  })

  it('read Retry-After only as a whole number of seconds', async () => {
    const values: Array<[string, number | null]> = [['7', 7], [' 30 ', 30], ['1.5', null], ['Wed, 21 Oct 2026 07:28:00 GMT', null], ['', null]]
    for (const [header, expected] of values) {
      const pulse = client({ fetch: fakeFetch({ status: 429, body: {}, headers: { 'Retry-After': header } }).fetch, raiseErrors: true })
      await expect(pulse.publish({ id: 'x' })).rejects.toMatchObject({ status: 429, retryAfter: expected })
    }
  })

  it('give a text without a status when the service cannot be reached, is too slow or is not JSON', async () => {
    const unreachable = client({ fetch: fakeFetch({ reject: new TypeError('fetch failed') }).fetch, raiseErrors: true })
    await expect(unreachable.publish({})).rejects.toMatchObject({ status: null, message: 'AgentPulse could not be reached' })

    const slow = client({ fetch: fakeFetch({ hang: true }).fetch, raiseErrors: true, timeoutMs: 20 })
    await expect(slow.publish({})).rejects.toMatchObject({ status: null, message: 'AgentPulse did not answer in time' })

    const html = client({ fetch: fakeFetch({ status: 200, raw: '<html>' }).fetch, raiseErrors: true })
    await expect(html.publish({})).rejects.toMatchObject({ status: null, message: expect.stringContaining('not JSON') })

    const broken = client({ fetch: fakeFetch({ status: 200, body: {}, brokenBody: true }).fetch, raiseErrors: true })
    await expect(broken.publish({})).rejects.toMatchObject({ status: null, message: 'AgentPulse could not be reached' })

    const brokenRefusal = client({ fetch: fakeFetch({ status: 400, body: {}, brokenBody: true }).fetch, raiseErrors: true })
    await expect(brokenRefusal.publish({})).rejects.toMatchObject({ status: 400, message: 'request refused (status 400)' })
  })

  it('send nothing again: a failed step is not retried', async () => {
    const { fetch, sent } = fakeFetch({ status: 503, body: {}, headers: { 'Retry-After': '5' } })
    const run = client({ fetch }).run({ traceId: 't' })
    expect(await run.plan()).toBeNull()
    expect(sent).toHaveLength(1)
  })

  it('a logger that throws does not break the agent', async () => {
    const pulse = new AgentPulse({
      baseUrl: BASE,
      apiKey: KEY,
      fetch: fakeFetch({ status: 500, body: {} }).fetch,
      logger: { warn: () => { throw new Error('disk full') } },
    })
    expect(await pulse.publish({})).toBeNull()
  })
})

describe('reporting never breaks the agent', () => {
  const unhandled: unknown[] = []
  const listener = (reason: unknown): void => {
    unhandled.push(reason)
  }

  beforeEach(() => {
    unhandled.length = 0
    process.on('unhandledRejection', listener)
  })

  afterEach(() => {
    process.off('unhandledRejection', listener)
  })

  it('no call rejects, and no rejection is left unhandled, when nothing listens', async () => {
    const lines: string[] = []
    const pulse = client({ fetch: fakeFetch({ reject: new TypeError('fetch failed') }).fetch }, lines)
    const run = pulse.run({ traceId: 't' })
    const results = await Promise.all([
      run.plan(),
      run.retry(2),
      run.reflect(),
      run.needsApproval('x'),
      run.event('agent.note'),
      run.tool('x', () => 'value'),
      pulse.publish({}),
      pulse.notify({ agentName: 'bot', title: 'hi', message: '' }),
      pulse.traces(),
      pulse.trace('t'),
      pulse.explain('e'),
      pulse.withRun(() => 'done'),
      run.complete(),
    ])
    expect(results).toEqual([null, null, null, null, null, 'value', null, null, null, null, null, 'done', null])
    // Let any stray rejection reach the process before the check.
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(unhandled).toEqual([])
    expect(lines.length).toBeGreaterThan(0)
    for (const line of lines) expect(line).not.toContain(KEY)
  })
})
