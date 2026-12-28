// One run of an agent: chained steps, timed tool calls and the end of the run.
//
// Steps are chained: each step names the previous one as its parent. The id and the parent of a
// step are fixed when the step is called, before the request goes out. Thus steps that are
// started together, without `await`, still chain in call order, and the chain continues after a
// step that could not be sent.

/** The step kinds the platform understands. */
export const STEP_KINDS = ['plan', 'tool_call', 'retry', 'reflect', 'human_approval', 'complete'] as const

/** One of {@link STEP_KINDS}. */
export type StepKind = (typeof STEP_KINDS)[number]

/** The longest error text the SDK sends or shows, in characters. */
export const MAX_ERROR_TEXT = 300

/**
 * Telemetry is the data the platform reads from a step. Each field is sent in `metadata` with its
 * wire name (`tokensIn` becomes `tokens_in`). A field that is not set is left out.
 */
export interface Telemetry {
  /** The tool that was called. Sent as `tool_name`. */
  toolName?: string
  /** The number of this attempt, from 1. */
  attempt?: number
  /** How long the step took, in milliseconds. Sent as `duration_ms`. */
  durationMs?: number
  /** Tokens read by the model. Sent as `tokens_in`. */
  tokensIn?: number
  /** Tokens written by the model. Sent as `tokens_out`. */
  tokensOut?: number
  /** The cost of the step in US dollars. Sent as `cost_usd`. */
  costUsd?: number
  /** How sure the agent is, from 0 to 1. */
  confidence?: number
  /** What went wrong. Cut to 300 characters by the tool and run helpers. */
  error?: string
  /** More metadata keys, sent as they are. A telemetry field above wins over a key here. */
  metadata?: Record<string, unknown>
}

/** The options of {@link Run.event}. */
export interface EventOptions extends Telemetry {
  /** The step kind; one of {@link STEP_KINDS}. Without it the step has no `step_kind`. */
  stepKind?: StepKind
  /** Only data for the platform's rules. It never makes an event critical: rules decide that. */
  severity?: string
  /** Free-form data that goes with the step. */
  payload?: Record<string, unknown>
}

/** The options of {@link Run.tool}. */
export interface ToolOptions extends Omit<Telemetry, 'toolName' | 'durationMs'> {
  /** The number of this attempt. The default is 1. */
  attempt?: number
}

/** The service's answer to a step: the attention class and the decision, among other fields. */
export interface EventAnswer {
  status?: string
  eventId?: string
  traceId?: string
  attentionClass?: string
  decisionState?: Record<string, unknown>
  [key: string]: unknown
}

/** What a run needs from its client. The {@link AgentPulse} client gives it. */
export interface StepPublisher {
  readonly source: string
  readonly agentName: string
  publish(event: Record<string, unknown>): Promise<EventAnswer | null>
  /** A clock in milliseconds, for tool timing. */
  now(): number
  /** Writes a warning that never contains the API key. */
  warn(message: string): void
}

const WIRE_NAMES: ReadonlyArray<readonly [keyof Telemetry, string]> = [
  ['toolName', 'tool_name'],
  ['attempt', 'attempt'],
  ['durationMs', 'duration_ms'],
  ['tokensIn', 'tokens_in'],
  ['tokensOut', 'tokens_out'],
  ['costUsd', 'cost_usd'],
  ['confidence', 'confidence'],
  ['error', 'error'],
]

/** Maps telemetry to the wire's `metadata` keys and leaves out each key that is not set. */
export function toMetadata(telemetry: Telemetry, stepKind?: StepKind): Record<string, unknown> {
  const metadata: Record<string, unknown> = {}
  for (const [key, value] of Object.entries(telemetry.metadata ?? {})) {
    if (value !== undefined && value !== null) metadata[key] = value
  }
  for (const [field, wire] of WIRE_NAMES) {
    const value = telemetry[field]
    if (value !== undefined && value !== null) metadata[wire] = value
  }
  if (stepKind !== undefined) metadata['step_kind'] = stepKind
  return metadata
}

/** Cuts a text to at most `max` characters (code points, so a pair of surrogates is not split). */
export function cut(text: string, max: number = MAX_ERROR_TEXT): string {
  if (text.length <= max) return text
  return Array.from(text).slice(0, max).join('')
}

/** The short text of an error the agent's code threw: `Name: message`, cut to 300 characters. */
export function describeThrown(thrown: unknown): string {
  if (thrown instanceof Error) return cut(`${thrown.name}: ${thrown.message}`)
  return cut(String(thrown))
}

/** One run of an agent. Make it with `AgentPulse.run()`. */
export class Run {
  /** The trace id that every step of this run carries. */
  readonly traceId: string
  /** The repository sent with each step, or empty. */
  readonly repository: string
  /** The id of the last step, which the next step names as its parent. */
  lastEventId: string | null = null
  /** The service's answer to the last step, or `null` when it failed or was not sent. */
  lastAnswer: EventAnswer | null = null

  private sequence = 0
  private finished = false

  constructor(
    private readonly client: StepPublisher,
    traceId: string,
    repository = '',
  ) {
    this.traceId = traceId
    this.repository = repository
  }

  /** `true` after `complete()`, or after `withRun` reported the end of the run. */
  get isFinished(): boolean {
    return this.finished
  }

  /**
   * Publishes one step, chained to the previous one. It resolves to the service's answer (with the
   * attention class and the decision), or to `null` if the step could not be sent and errors are
   * not raised. An unknown `stepKind` rejects with a `RangeError` and sends nothing.
   */
  async event(eventType: string, options: EventOptions = {}): Promise<EventAnswer | null> {
    const { stepKind, severity, payload, ...telemetry } = options
    if (stepKind !== undefined && !(STEP_KINDS as readonly string[]).includes(stepKind)) {
      throw new RangeError(`stepKind must be one of: ${STEP_KINDS.join(', ')}`)
    }
    this.sequence += 1
    const eventId = `${this.traceId}-${String(this.sequence).padStart(3, '0')}`
    const body: Record<string, unknown> = {
      id: eventId,
      source: this.client.source,
      eventType,
      traceId: this.traceId,
      agentName: this.client.agentName,
      metadata: toMetadata(telemetry, stepKind),
    }
    if (this.lastEventId) body['parentEventId'] = this.lastEventId
    if (this.repository) body['repository'] = this.repository
    if (severity) body['severity'] = severity
    if (payload && Object.keys(payload).length > 0) body['payload'] = payload
    // The chain continues even if this step cannot be sent (also when the error is raised), so
    // later steps still link up. The step is never sent again under a new id.
    this.lastEventId = eventId
    this.lastAnswer = null
    const answer = await this.client.publish(body)
    this.lastAnswer = answer
    return answer
  }

  /** The agent decided what to do. */
  plan(telemetry: Telemetry = {}): Promise<EventAnswer | null> {
    return this.event('agent.plan', { ...telemetry, stepKind: 'plan' })
  }

  /** The agent tries again. `attempt` is the number of this attempt. */
  retry(attempt: number, telemetry: Telemetry = {}): Promise<EventAnswer | null> {
    return this.event('agent.retry', { ...telemetry, attempt, stepKind: 'retry' })
  }

  /** The agent reconsidered. */
  reflect(telemetry: Telemetry = {}): Promise<EventAnswer | null> {
    return this.event('agent.reflect', { ...telemetry, stepKind: 'reflect' })
  }

  /** The run waits until a person approves `what`. The Traces screen shows the run as waiting. */
  needsApproval(what: string, telemetry: Telemetry = {}): Promise<EventAnswer | null> {
    return this.event('agent.approval.requested', {
      ...telemetry,
      stepKind: 'human_approval',
      payload: { request: what },
    })
  }

  /** The run finished. A second call sends nothing and resolves to `null`. */
  async complete(telemetry: Telemetry = {}): Promise<EventAnswer | null> {
    if (this.finished) return null
    this.finished = true
    return this.event('agent.complete', { ...telemetry, stepKind: 'complete' })
  }

  /**
   * Times a tool call. When `fn` ends, the step is published: `tool.call` on success, or
   * `tool.call.failed` with the error if `fn` throws. It resolves to what `fn` returns, and an
   * error from `fn` is thrown again unchanged. The service's answer is in {@link lastAnswer}.
   *
   * A failed publish never hides an error from `fn`: the agent's error is thrown, and the publish
   * failure is only written to the logger.
   */
  async tool<T>(toolName: string, fn: () => T | Promise<T>, options: ToolOptions = {}): Promise<T> {
    const started = this.client.now()
    let value: T
    try {
      value = await fn()
    } catch (thrown) {
      const durationMs = this.elapsed(started)
      await this.publishQuietly('tool.call.failed', {
        ...options,
        attempt: options.attempt ?? 1,
        toolName,
        durationMs,
        error: describeThrown(thrown),
      })
      throw thrown
    }
    await this.event('tool.call', {
      ...options,
      attempt: options.attempt ?? 1,
      toolName,
      durationMs: this.elapsed(started),
      stepKind: 'tool_call',
    })
    return value
  }

  /**
   * Reports that the run failed with `thrown` (`agent.failed`), unless the run is finished. A
   * failed publish is only written to the logger, so the caller can throw its own error.
   */
  async fail(thrown: unknown): Promise<void> {
    if (this.finished) return
    this.finished = true
    await this.publishQuietly('agent.failed', { error: describeThrown(thrown) })
  }

  private elapsed(started: number): number {
    return Math.max(0, Math.round(this.client.now() - started))
  }

  private async publishQuietly(eventType: string, telemetry: Telemetry): Promise<void> {
    try {
      await this.event(eventType, { ...telemetry, stepKind: 'tool_call' })
    } catch (error) {
      this.client.warn(`agentpulse: ${error instanceof Error ? error.message : String(error)}`)
    }
  }
}
