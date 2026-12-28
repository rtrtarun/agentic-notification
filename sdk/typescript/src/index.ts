// AgentPulse SDK for TypeScript: report the steps of an AI agent's run, and send plain
// notifications, through the service's HTTP API.
//
// Server-side only (Node.js 18 or later). Never put the API key in a browser bundle.
//
// Reporting never breaks the agent. Each request has a time limit (10 seconds by default). By
// default a failure is written to the logger and the call resolves to `null`; with
// `raiseErrors: true` it rejects with an `AgentPulseError`. The SDK never retries by itself.
//
// The SDK decides nothing. `severity` is only data for the platform's rules: it never makes an
// event critical.

import { randomUUID } from 'node:crypto'
import { cut, Run, type EventAnswer, type StepPublisher } from './run.js'

export {
  cut,
  describeThrown,
  MAX_ERROR_TEXT,
  Run,
  STEP_KINDS,
  toMetadata,
  type EventAnswer,
  type EventOptions,
  type StepKind,
  type StepPublisher,
  type Telemetry,
  type ToolOptions,
} from './run.js'

/** The version of this SDK. It is in the `User-Agent` of each request. */
export const VERSION = '0.1.0'

/** Sent with each request, so operators can see which SDK and version call the service. */
export const USER_AGENT = `agentpulse-typescript/${VERSION}`

/** The time limit of one request when `timeoutMs` is not set: 10 seconds. */
export const DEFAULT_TIMEOUT_MS = 10_000

/** The number of runs `traces()` asks for when no limit is given. */
export const DEFAULT_TRACE_LIMIT = 30

const REJECTED_KEY_TEXT = 'the API key was rejected'
const UNREACHABLE_TEXT = 'AgentPulse could not be reached'
const TIMEOUT_TEXT = 'AgentPulse did not answer in time'
const NOT_JSON_TEXT = 'AgentPulse answered with something that is not JSON'
const REFUSED_TEXT = 'request refused'
const REDACTED = '[redacted]'

/** Where the SDK writes a failure when errors are not raised. `console` is the default. */
export interface Logger {
  warn(message: string): void
}

/** The `fetch` function the SDK uses. The global `fetch` is the default; tests give a fake. */
export type FetchFunction = (input: string, init: RequestInit) => Promise<Response>

/** The options of {@link AgentPulse}. */
export interface AgentPulseOptions {
  /** The service address, for example `https://agentpulse.example.com`. */
  baseUrl: string
  /** The API key. It is sent only as `X-API-Key` to `baseUrl`, and never logged. */
  apiKey: string
  /** Sent with each step. The default is empty. */
  agentName?: string
  /** Where the steps come from. The default is `agent`. */
  source?: string
  /** The time limit of one request, in milliseconds. The default is 10 000. */
  timeoutMs?: number
  /** `true`: a failure rejects with {@link AgentPulseError}. `false` (the default): it resolves to `null`. */
  raiseErrors?: boolean
  /** Gets a warning for each failure when errors are not raised. The default is `console`. */
  logger?: Logger
  /** The `fetch` to use. The default is the global `fetch`. */
  fetch?: FetchFunction
  /** A clock in milliseconds, for tool timing. The default is `performance.now()`. */
  now?: () => number
}

/** The options of {@link AgentPulse.run}. */
export interface RunOptions {
  /** The trace id. Without it the SDK makes `run-` and 12 hexadecimal digits. */
  traceId?: string
  /** Sent with each step of the run. */
  repository?: string
}

/** The arguments of {@link AgentPulse.notify}. There is no SMS argument. */
export interface Notification {
  /** The name of the agent that sends the notification. */
  agentName: string
  title: string
  message: string
  /** Plain email addresses. The service checks them. */
  emailRecipients?: readonly string[]
  /** https Slack webhooks on the service's allow-list. */
  slackWebhookUrls?: readonly string[]
  /** https Teams webhooks on the service's allow-list. */
  teamsWebhookUrls?: readonly string[]
}

/** One run in the list that `traces()` returns. */
export interface TraceSummary {
  traceId?: string
  [key: string]: unknown
}

/** One run with its ordered steps, from `trace()`. */
export interface Trace {
  traceId?: string
  stepList?: Array<Record<string, unknown>>
  [key: string]: unknown
}

/** Why an event was handled as it was, from `explain()`. */
export interface Explanation {
  eventId?: string
  explanation?: string
  [key: string]: unknown
}

/**
 * The service refused a request, or did not answer. `status` is the HTTP status, or `null` when no
 * answer came. `retryAfter` is the number of seconds in `Retry-After` (sent with 429 and 503), or
 * `null`. The SDK never retries by itself: the caller decides. The message never has the API key.
 */
export class AgentPulseError extends Error {
  readonly status: number | null
  readonly retryAfter: number | null

  constructor(message: string, status: number | null = null, retryAfter: number | null = null) {
    super(message)
    this.name = 'AgentPulseError'
    this.status = status
    this.retryAfter = retryAfter
  }
}

/** A connection to an AgentPulse service. */
export class AgentPulse implements StepPublisher {
  /** The service address, without a trailing `/`. */
  readonly baseUrl: string
  readonly agentName: string
  readonly source: string
  readonly timeoutMs: number
  readonly raiseErrors: boolean

  readonly #apiKey: string
  readonly #logger: Logger
  readonly #fetch: FetchFunction
  readonly #now: () => number

  constructor(options: AgentPulseOptions) {
    const baseUrl = (options.baseUrl ?? '').trim().replace(/\/+$/, '')
    if (!/^https?:\/\//.test(baseUrl)) {
      throw new TypeError('baseUrl must start with http:// or https://')
    }
    if (typeof options.apiKey !== 'string' || options.apiKey.trim() === '') {
      throw new TypeError('apiKey is required')
    }
    const timeoutMs = options.timeoutMs ?? DEFAULT_TIMEOUT_MS
    if (!Number.isFinite(timeoutMs) || timeoutMs <= 0) {
      throw new RangeError('timeoutMs must be a number above 0')
    }
    this.baseUrl = baseUrl
    this.agentName = options.agentName ?? ''
    this.source = options.source ?? 'agent'
    this.timeoutMs = timeoutMs
    this.raiseErrors = options.raiseErrors ?? false
    this.#apiKey = options.apiKey
    this.#logger = options.logger ?? console
    this.#fetch = options.fetch ?? ((input, init) => fetch(input, init))
    this.#now = options.now ?? (() => performance.now())
  }

  /** Starts a run. Its steps share one trace id and are chained. */
  run(options: RunOptions = {}): Run {
    const traceId = options.traceId || `run-${randomUUID().replace(/-/g, '').slice(0, 12)}`
    return new Run(this, traceId, options.repository ?? '')
  }

  /**
   * Runs `fn` with a new run. When `fn` ends, the run is completed. If `fn` throws, the SDK
   * publishes `agent.failed` with the error and throws the error again unchanged. It resolves to
   * what `fn` returns.
   */
  async withRun<T>(fn: (run: Run) => T | Promise<T>, options: RunOptions = {}): Promise<T> {
    const run = this.run(options)
    let value: T
    try {
      value = await fn(run)
    } catch (thrown) {
      await run.fail(thrown)
      throw thrown
    }
    await run.complete()
    return value
  }

  /** Sends one event as it is. `Run.event` is usually what you want. */
  publish(event: Record<string, unknown>): Promise<EventAnswer | null> {
    return this.#request<EventAnswer>('POST', '/api/events', event)
  }

  /**
   * Sends one plain notification through `POST /notify`. The answer is `{ status: "accepted" }`.
   * The recipient lists are optional, and the service checks them. There is no way to give SMS
   * numbers: the service takes them only from its own settings.
   */
  notify(notification: Notification): Promise<{ status?: string; [key: string]: unknown } | null> {
    const body: Record<string, unknown> = {
      agent: { name: notification.agentName },
      title: notification.title,
      message: notification.message,
    }
    if (notification.emailRecipients?.length) body['emailRecipients'] = [...notification.emailRecipients]
    if (notification.slackWebhookUrls?.length) body['slackWebhookUrls'] = [...notification.slackWebhookUrls]
    if (notification.teamsWebhookUrls?.length) body['teamsWebhookUrls'] = [...notification.teamsWebhookUrls]
    return this.#request('POST', '/notify', body)
  }

  /** Recent runs with their totals and status. */
  async traces(limit: number = DEFAULT_TRACE_LIMIT): Promise<TraceSummary[] | null> {
    const body = await this.#request<{ traces?: TraceSummary[] }>('GET', `/api/traces?limit=${Math.trunc(limit)}`)
    return body === null ? null : (body.traces ?? [])
  }

  /** One run with its ordered steps and the decision for each. */
  trace(traceId: string): Promise<Trace | null> {
    return this.#request('GET', `/api/traces/${escapeSegment(traceId)}`)
  }

  /** Why an event was handled as it was. */
  explain(eventId: string): Promise<Explanation | null> {
    return this.#request('GET', `/api/explain/${escapeSegment(eventId)}`)
  }

  /** The clock for tool timing (part of {@link StepPublisher}). */
  now(): number {
    return this.#now()
  }

  /** Writes a warning to the logger, with the API key removed (part of {@link StepPublisher}). */
  warn(message: string): void {
    try {
      this.#logger.warn(this.#redact(message))
    } catch {
      // A logger that throws must not break the agent.
    }
  }

  async #request<T>(method: 'GET' | 'POST', path: string, body?: unknown): Promise<T | null> {
    const headers: Record<string, string> = { 'X-API-Key': this.#apiKey, 'User-Agent': USER_AGENT }
    if (body !== undefined) headers['Content-Type'] = 'application/json'
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), this.timeoutMs)
    try {
      let response: Response
      try {
        response = await this.#fetch(this.baseUrl + path, {
          method,
          headers,
          body: body === undefined ? null : JSON.stringify(body),
          signal: controller.signal,
          // Redirects are not followed, so the key never goes to an address other than baseUrl.
          redirect: 'manual',
        })
      } catch {
        return this.#fail(new AgentPulseError(controller.signal.aborted ? TIMEOUT_TEXT : UNREACHABLE_TEXT))
      }
      let raw: string
      try {
        raw = await response.text()
      } catch {
        if (response.ok) {
          return this.#fail(new AgentPulseError(controller.signal.aborted ? TIMEOUT_TEXT : UNREACHABLE_TEXT))
        }
        raw = ''
      }
      if (!response.ok) {
        return this.#fail(
          new AgentPulseError(this.#describe(response.status, raw), response.status, retryAfter(response.headers)),
        )
      }
      if (raw === '') return {} as T
      try {
        return JSON.parse(raw) as T
      } catch {
        return this.#fail(new AgentPulseError(NOT_JSON_TEXT))
      }
    } finally {
      clearTimeout(timer)
    }
  }

  /**
   * The service's own text for a refusal, cut to 300 characters. 401 and 5xx get a fixed text, so
   * nothing the server says (it could echo a header) reaches a log.
   */
  #describe(status: number, raw: string): string {
    if (status === 401) return REJECTED_KEY_TEXT
    if (status >= 500) return `AgentPulse had a problem (status ${status})`
    let text = ''
    try {
      const parsed: unknown = JSON.parse(raw)
      if (parsed !== null && typeof parsed === 'object' && typeof (parsed as { error?: unknown }).error === 'string') {
        text = (parsed as { error: string }).error
      }
    } catch {
      text = ''
    }
    return `${this.#redact(cut(text || REFUSED_TEXT))} (status ${status})`
  }

  #fail(error: AgentPulseError): null {
    if (this.raiseErrors) throw error
    this.warn(`agentpulse: ${error.message}`)
    return null
  }

  #redact(text: string): string {
    return text.split(this.#apiKey).join(REDACTED)
  }
}

/** The seconds in `Retry-After`; `null` when it is absent or not a whole number of seconds. */
function retryAfter(headers: Headers): number | null {
  const value = (headers.get('Retry-After') ?? '').trim()
  return /^\d+$/.test(value) ? Number.parseInt(value, 10) : null
}

/** Escapes an id as one path segment, as Python's `quote(id, safe="")` does. */
function escapeSegment(id: string): string {
  return encodeURIComponent(id).replace(/[!'()*]/g, (c) => `%${c.charCodeAt(0).toString(16).toUpperCase()}`)
}
