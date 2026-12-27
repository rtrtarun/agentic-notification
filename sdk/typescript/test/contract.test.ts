// Replays the SDK test contract (sdk/contract/*.json) against the TypeScript SDK.
//
// The format is in sdk/contract/README.md. The Python runner (sdk/python/test_contract.py) is the
// reference; this runner follows it.
//
// - Fake-mode files run against a local fake server that records each request and answers as the
//   file says. No request leaves the machine.
// - The live-mode file runs against a real service, only when SDK_LIVE_URL is set.
//   sdk/contract/start-service.sh sets it (and SDK_LIVE_KEY). Without it the live cases are skipped.

import { readdirSync, readFileSync } from 'node:fs'
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http'
import type { AddressInfo } from 'node:net'
import { dirname, join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { afterEach, describe, expect, it } from 'vitest'

import { AgentPulse, AgentPulseError, type Run, type StepKind, type ToolOptions } from '../src/index.js'

const CONTRACT_DIR = resolve(dirname(fileURLToPath(import.meta.url)), '..', '..', 'contract')
/** The API key of every fake-mode case. Files can check it in X-API-Key. */
const FAKE_KEY = 'sdk-contract-key'
const LIVE_URL = process.env['SDK_LIVE_URL'] ?? ''
const LIVE_KEY = process.env['SDK_LIVE_KEY'] || 'sdk-live-key'

const TELEMETRY_ARGS = ['toolName', 'attempt', 'durationMs', 'tokensIn', 'tokensOut', 'costUsd', 'confidence']

/** The arguments each step can have, so a misspelt argument fails the file. */
const STEP_ARGS: Record<string, readonly string[]> = {
  'run.start': ['traceId', 'repository'],
  'run.plan': TELEMETRY_ARGS,
  'run.reflect': TELEMETRY_ARGS,
  'run.complete': TELEMETRY_ARGS,
  'run.retry': TELEMETRY_ARGS,
  'run.needsApproval': [...TELEMETRY_ARGS, 'what'],
  'run.event': [...TELEMETRY_ARGS, 'eventType', 'stepKind', 'severity', 'payload'],
  'run.tool': [...TELEMETRY_ARGS, 'outcome', 'errorMessage'],
  publish: ['event'],
  traces: ['limit'],
  trace: ['traceId'],
  explain: ['eventId'],
  notify: ['agentName', 'title', 'message', 'emailRecipients', 'slackWebhookUrls', 'teamsWebhookUrls'],
}
const CLIENT_OPTIONS = ['agentName', 'source', 'timeoutMs', 'raiseErrors', 'apiKey']

type Json = null | boolean | number | string | Json[] | { [key: string]: Json }
type Args = Record<string, Json>

interface Answer {
  status: number
  body?: Json
  rawBody?: string
  headers?: Record<string, string>
  delayMs?: number
}

interface ExpectedRequest {
  method?: string
  path?: string
  headers?: Record<string, Json>
  json?: Json
  absent?: string[]
}

interface Case {
  name: string
  client?: Record<string, Json>
  server?: Array<Answer | 'closed'>
  steps: Array<{ call: string; args?: Args }>
  expect?: {
    requests?: ExpectedRequest[]
    result?: Json
    error?: { status?: number | null; retryAfter?: number | null; messageContains?: string; message?: string }
    refusedLocally?: boolean
    maxDurationMs?: number
  }
}

interface ContractFile {
  name: string
  mode?: 'fake' | 'live'
  cases: Case[]
}

/** An error in a contract file, never an SDK refusal. */
class ContractFileError extends Error {}

/** The error a case throws inside a timed tool call (`outcome: "error"`). */
class ToolFailure extends Error {
  override name = 'ToolFailure'
}

const MISSING = Symbol('missing')
type Actual = unknown | typeof MISSING

// -- the fake server -------------------------------------------------------------------------

interface SeenRequest {
  method: string
  path: string
  headers: Record<string, string>
  raw: string
}

/** Answers with the file's `server` list in order (the last one repeats) and records requests. */
class FakeServer {
  readonly requests: SeenRequest[] = []
  private readonly server: Server
  private readonly timers = new Set<NodeJS.Timeout>()

  private constructor(private readonly answers: Answer[]) {
    this.server = createServer((req, res) => this.answer(req, res))
  }

  static async start(answers: Answer[]): Promise<{ fake: FakeServer; url: string }> {
    const fake = new FakeServer(answers)
    await new Promise<void>((done) => fake.server.listen(0, '127.0.0.1', done))
    const { port } = fake.server.address() as AddressInfo
    return { fake, url: `http://127.0.0.1:${port}` }
  }

  private answer(req: IncomingMessage, res: ServerResponse): void {
    const chunks: Buffer[] = []
    req.on('data', (chunk: Buffer) => chunks.push(chunk))
    req.on('end', () => {
      const index = Math.min(this.requests.length, this.answers.length - 1)
      const headers: Record<string, string> = {}
      for (const [name, value] of Object.entries(req.headers)) {
        headers[name.toLowerCase()] = Array.isArray(value) ? value.join(', ') : (value ?? '')
      }
      this.requests.push({ method: req.method ?? '', path: req.url ?? '', headers, raw: Buffer.concat(chunks).toString('utf8') })
      const answer = this.answers[index] as Answer
      const send = (): void => {
        let body = ''
        if (answer.rawBody !== undefined) body = answer.rawBody
        else if (answer.body !== undefined) body = JSON.stringify(answer.body)
        const out: Record<string, string> = { ...(answer.headers ?? {}) }
        if (answer.body !== undefined && !Object.keys(out).some((name) => name.toLowerCase() === 'content-type')) {
          out['Content-Type'] = 'application/json'
        }
        out['Content-Length'] = String(Buffer.byteLength(body))
        try {
          res.writeHead(answer.status, out)
          res.end(body)
        } catch {
          // The client gave up (a timeout case).
        }
      }
      if (answer.delayMs) {
        const timer = setTimeout(() => {
          this.timers.delete(timer)
          send()
        }, answer.delayMs)
        this.timers.add(timer)
      } else {
        send()
      }
    })
  }

  async close(): Promise<void> {
    for (const timer of this.timers) clearTimeout(timer)
    this.server.closeAllConnections()
    await new Promise<void>((done) => this.server.close(() => done()))
  }
}

/** An address where nothing listens: a port taken from the system and released at once. */
async function closedUrl(): Promise<string> {
  const server = createServer()
  await new Promise<void>((done) => server.listen(0, '127.0.0.1', done))
  const { port } = server.address() as AddressInfo
  await new Promise<void>((done) => server.close(() => done()))
  return `http://127.0.0.1:${port}`
}

// -- matching --------------------------------------------------------------------------------

function show(value: Actual): string {
  return value === MISSING ? '<missing>' : JSON.stringify(value)
}

/** Subset match with the contract's matchers. Returns the differences (empty when it matches). */
export function match(expected: Json, actual: Actual, where = '$'): string[] {
  if (typeof expected === 'string' && expected.startsWith('$')) {
    if (expected === '$any') return actual === MISSING ? [`${where}: missing`] : []
    if (expected === '$number') return typeof actual === 'number' ? [] : [`${where}: ${show(actual)} is not a number`]
    if (expected.startsWith('$regex:')) {
      const ok = typeof actual === 'string' && new RegExp(expected.slice('$regex:'.length)).test(actual)
      return ok ? [] : [`${where}: ${show(actual)} does not match ${expected}`]
    }
    throw new ContractFileError(`unknown matcher ${expected} at ${where}`)
  }
  if (actual === MISSING) return [`${where}: missing`]
  if (Array.isArray(expected)) {
    if (!Array.isArray(actual) || actual.length !== expected.length) {
      return [`${where}: ${show(actual)} is not a list of ${expected.length}`]
    }
    return expected.flatMap((want, i) => match(want, actual[i] as Actual, `${where}[${i}]`))
  }
  if (expected !== null && typeof expected === 'object') {
    if (actual === null || typeof actual !== 'object' || Array.isArray(actual)) {
      return [`${where}: ${show(actual)} is not an object`]
    }
    const object = actual as Record<string, unknown>
    return Object.entries(expected).flatMap(([key, value]) =>
      match(value, key in object ? object[key] : MISSING, `${where}.${key}`),
    )
  }
  return expected === actual ? [] : [`${where}: ${show(actual)} != ${JSON.stringify(expected)}`]
}

/** The value at a dotted path such as `metadata.tool_name`, or MISSING. */
function lookup(document: unknown, dotted: string): Actual {
  let value: unknown = document
  for (const part of dotted.split('.')) {
    if (value === null || typeof value !== 'object' || Array.isArray(value) || !(part in value)) return MISSING
    value = (value as Record<string, unknown>)[part]
  }
  return value
}

// -- driving the SDK -------------------------------------------------------------------------

/** Maps the contract's neutral step names and arguments onto this SDK. */
class Driver {
  private run: Run | null = null

  constructor(private readonly client: AgentPulse) {}

  async call(name: string, args: Args): Promise<unknown> {
    const allowed = STEP_ARGS[name]
    if (!allowed) throw new ContractFileError(`unknown step ${name}`)
    const unknown = Object.keys(args).filter((key) => !allowed.includes(key))
    if (unknown.length) throw new ContractFileError(`${name} does not take ${unknown.join(', ')}`)
    const telemetry: Record<string, Json> = {}
    for (const key of TELEMETRY_ARGS) if (key in args) telemetry[key] = args[key] as Json

    if (name === 'run.start') {
      this.run = this.client.run({ traceId: args['traceId'] as string, repository: (args['repository'] as string) ?? '' })
      return null
    }
    if (name.startsWith('run.') && this.run === null) this.run = this.client.run()
    const run = this.run as Run
    switch (name) {
      case 'run.plan':
        return run.plan(telemetry)
      case 'run.reflect':
        return run.reflect(telemetry)
      case 'run.complete':
        return run.complete(telemetry)
      case 'run.retry': {
        const { attempt, ...rest } = telemetry
        return run.retry(attempt as number, rest)
      }
      case 'run.needsApproval':
        return run.needsApproval(args['what'] as string, telemetry)
      case 'run.event':
        return run.event(args['eventType'] as string, {
          ...telemetry,
          stepKind: args['stepKind'] as StepKind | undefined,
          severity: (args['severity'] as string | undefined) ?? '',
          payload: args['payload'] as Record<string, unknown> | undefined,
        })
      case 'run.tool':
        return this.tool(run, args, telemetry)
      case 'publish':
        return this.client.publish(args['event'] as Record<string, unknown>)
      case 'traces':
        return 'limit' in args ? this.client.traces(args['limit'] as number) : this.client.traces()
      case 'trace':
        return this.client.trace(args['traceId'] as string)
      case 'explain':
        return this.client.explain(args['eventId'] as string)
      case 'notify':
        return this.client.notify({
          agentName: args['agentName'] as string,
          title: args['title'] as string,
          message: (args['message'] as string | undefined) ?? '',
          emailRecipients: args['emailRecipients'] as string[] | undefined,
          slackWebhookUrls: args['slackWebhookUrls'] as string[] | undefined,
          teamsWebhookUrls: args['teamsWebhookUrls'] as string[] | undefined,
        })
      default:
        throw new ContractFileError(`unknown step ${name}`)
    }
  }

  private async tool(run: Run, args: Args, telemetry: Record<string, Json>): Promise<unknown> {
    const outcome = (args['outcome'] as string | undefined) ?? 'ok'
    if (outcome !== 'ok' && outcome !== 'error') throw new ContractFileError('outcome must be ok or error')
    const { toolName, ...options } = telemetry
    try {
      await run.tool(
        toolName as string,
        () => {
          if (outcome === 'error') throw new ToolFailure((args['errorMessage'] as string | undefined) ?? '')
        },
        options as ToolOptions,
      )
    } catch (thrown) {
      // The SDK throws the agent's own error again; the agent would handle it.
      if (!(thrown instanceof ToolFailure)) throw thrown
    }
    return run.lastAnswer
  }
}

// -- one case --------------------------------------------------------------------------------

let openServer: FakeServer | null = null

afterEach(async () => {
  if (openServer) await openServer.close()
  openServer = null
})

async function runCase(testCase: Case, live: boolean): Promise<void> {
  const options = testCase.client ?? {}
  const unknownOptions = Object.keys(options).filter((key) => !CLIENT_OPTIONS.includes(key))
  expect(unknownOptions, 'contract file error: unknown client options').toEqual([])
  const want = testCase.expect ?? {}
  const raiseErrors = options['raiseErrors'] === true
  expect('error' in want && !raiseErrors, 'contract file error: expect.error needs raiseErrors').toBe(false)

  let fake: FakeServer | null = null
  let baseUrl: string
  let key: string
  if (live) {
    expect(testCase.server, 'contract file error: a live case has no server').toBeUndefined()
    expect(want.requests, 'contract file error: a live case cannot check requests').toBeUndefined()
    baseUrl = LIVE_URL
    key = LIVE_KEY
  } else {
    const answers = testCase.server ?? []
    key = FAKE_KEY
    if (answers.length === 1 && answers[0] === 'closed') {
      baseUrl = await closedUrl()
    } else {
      expect(answers.includes('closed'), 'contract file error: "closed" must be the only answer').toBe(false)
      const started = await FakeServer.start(answers as Answer[])
      fake = started.fake
      openServer = fake
      baseUrl = started.url
    }
  }
  if (typeof options['apiKey'] === 'string') key = options['apiKey']

  const lines: string[] = []
  const client = new AgentPulse({
    baseUrl,
    apiKey: key,
    agentName: (options['agentName'] as string | undefined) ?? '',
    raiseErrors,
    logger: { warn: (message) => lines.push(message) },
    ...(typeof options['source'] === 'string' ? { source: options['source'] } : {}),
    ...(typeof options['timeoutMs'] === 'number' ? { timeoutMs: options['timeoutMs'] } : {}),
  })

  const driver = new Driver(client)
  let result: unknown = null
  let error: AgentPulseError | null = null
  let refused = false
  const started = performance.now()
  for (const [i, step] of testCase.steps.entries()) {
    const last = i === testCase.steps.length - 1
    try {
      result = await driver.call(step.call, step.args ?? {})
    } catch (thrown) {
      if (thrown instanceof AgentPulseError) {
        expect(raiseErrors, `step ${i} (${step.call}) threw although raiseErrors is false: ${thrown.message}`).toBe(true)
        if (last) error = thrown
      } else if (last && want.refusedLocally && !(thrown instanceof ContractFileError)) {
        refused = true
      } else {
        throw thrown
      }
    }
  }
  const elapsedMs = performance.now() - started

  if (want.refusedLocally) {
    expect(refused, 'the last step was expected to be refused before sending').toBe(true)
  } else if (want.error) {
    expect(error, `the last step was expected to fail, but it returned ${JSON.stringify(result)}`).not.toBeNull()
    const failure = error as AgentPulseError
    if ('status' in want.error) expect(failure.status, 'error status').toBe(want.error.status)
    if ('retryAfter' in want.error) expect(failure.retryAfter, 'error retryAfter').toBe(want.error.retryAfter)
    if (want.error.messageContains !== undefined) expect(failure.message).toContain(want.error.messageContains)
    if (want.error.message !== undefined) expect(match(want.error.message, failure.message, 'error.message')).toEqual([])
  } else {
    expect(error, `the last step failed: ${error?.message}`).toBeNull()
    expect(refused).toBe(false)
    if ('result' in want) {
      // `null` means the call returned nothing.
      const actual = result === undefined ? null : result
      expect(match(want.result as Json, actual, 'result'), `result was ${JSON.stringify(actual)}`).toEqual([])
    }
  }

  if (want.maxDurationMs !== undefined) {
    expect(elapsedMs, 'the case took too long').toBeLessThanOrEqual(want.maxDurationMs)
  }

  if (fake && want.requests) {
    const seen = fake.requests
    expect(seen.length, `requests seen: ${JSON.stringify(seen.map((r) => [r.method, r.path]))}`).toBe(want.requests.length)
    want.requests.forEach((request, i) => checkRequest(i, request, seen[i] as SeenRequest))
  }

  // The key is never in an error or in a log record that the SDK writes.
  if (error) expect(error.message).not.toContain(key)
  for (const line of lines) expect(line).not.toContain(key)
}

function checkRequest(index: number, want: ExpectedRequest, got: SeenRequest): void {
  const where = `request ${index}`
  if (want.method !== undefined) expect(got.method, where).toBe(want.method)
  if (want.path !== undefined) expect(got.path, where).toBe(want.path)
  for (const [name, value] of Object.entries(want.headers ?? {})) {
    const header = got.headers[name.toLowerCase()]
    expect(match(value, header === undefined ? MISSING : header, `${where} header ${name}`)).toEqual([])
  }
  const body: unknown = got.raw ? JSON.parse(got.raw) : null
  if ('json' in want) {
    if (want.json === null) {
      expect(got.raw, `${where} should have no body`).toBe('')
    } else {
      expect(match(want.json as Json, body === null ? MISSING : body, `${where} body`), `body was ${got.raw}`).toEqual([])
    }
  }
  for (const dotted of want.absent ?? []) {
    expect(lookup(body, dotted), `${where} body should not have ${dotted}`).toBe(MISSING)
  }
}

// -- one test per case -----------------------------------------------------------------------

function contractFiles(): string[] {
  return readdirSync(CONTRACT_DIR)
    .filter((name) => name.endsWith('.json'))
    .sort()
}

function load(name: string): ContractFile {
  const file = JSON.parse(readFileSync(join(CONTRACT_DIR, name), 'utf8')) as ContractFile
  const mode = file.mode ?? 'fake'
  if (mode !== 'fake' && mode !== 'live') throw new ContractFileError(`${name}: mode must be fake or live`)
  for (const testCase of file.cases) {
    for (const step of testCase.steps) {
      if (!(step.call in STEP_ARGS)) throw new ContractFileError(`${name}: unknown step ${step.call}`)
    }
  }
  return file
}

it('the contract folder has files, and the live file is last', () => {
  const files = contractFiles()
  expect(files.length).toBeGreaterThan(0)
  const modes = files.map((name) => load(name).mode ?? 'fake')
  expect(modes.indexOf('live')).toBe(modes.length - 1)
})

for (const name of contractFiles()) {
  const file = load(name)
  if ((file.mode ?? 'fake') === 'live') {
    // The cases run in order against one service, so a later case can read what an earlier sent.
    describe.skipIf(!LIVE_URL)(`live contract ${name}: ${file.name}`, () => {
      for (const testCase of file.cases) {
        it(testCase.name, () => runCase(testCase, true))
      }
    })
  } else {
    describe(`${name}: ${file.name}`, () => {
      for (const testCase of file.cases) {
        it(testCase.name, () => runCase(testCase, false))
      }
    })
  }
}
