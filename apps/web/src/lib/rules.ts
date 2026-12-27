// Rules and policies. The service stores and enforces them (go-server pkg/rules
// and pkg/policy); demo mode keeps an in-memory copy with the same guards, so
// the screens behave the same with or without a service.

import { request, type AttentionClass, type Settings } from './api'
import type { Channel } from './channels'
import { tEn, type Translator } from './i18n'

export interface RuleCondition {
  source?: string
  eventType?: string
  repository?: string
  /** Conditions on the event payload. All of them must hold. */
  payloadMatch?: Predicate[]
}

export const PREDICATE_OPS = ['eq', 'ne', 'gt', 'gte', 'lt', 'lte', 'exists'] as const
export type PredicateOp = (typeof PREDICATE_OPS)[number]
export type PredicateValue = string | number | boolean

/** Mirrors go-server pkg/policy Predicate. An empty op means eq. */
export interface Predicate {
  field: string
  op?: PredicateOp
  value?: PredicateValue
}

/** Short names the service looks up in the places each source puts them. */
export const FIELD_ALIASES = ['branch', 'author', 'severity'] as const

export const MAX_PREDICATES = 5
const MAX_FIELD = 100
const MAX_VALUE = 200
const FIELD_PATTERN = /^[A-Za-z0-9_][A-Za-z0-9_.-]*$/

/** The channels a rule may route to (go-server pkg/policy KnownChannels). */
export const RULE_CHANNELS: Channel['id'][] = ['email', 'slack', 'teams', 'sms']
export const CHANNEL_NAMES: Record<Channel['id'], string> = { email: 'Email', slack: 'Slack', teams: 'Microsoft Teams', sms: 'SMS' }

export interface Rule {
  id: string
  name: string
  description?: string
  when: RuleCondition
  /** channels replace the usual route for the class. A critical rule never has any. */
  then: { attentionClass: AttentionClass; reason: string; adaptive?: boolean; channels?: string[] }
  disabled?: boolean
  /** Locked rules protect critical routing and cannot be changed here. */
  locked?: boolean
}

/** What a person can edit. The id, position and lock are the service's. */
export type RuleDraft = Omit<Rule, 'id' | 'locked'>

export interface Sample {
  source: string
  eventType: string
  repository: string
  /** Sample content for rules that match on the payload. */
  payload?: Record<string, unknown>
}

export interface TestStep {
  id: string
  name: string
  disabled?: boolean
  matched: boolean
  winner?: boolean
}

export interface TestResult {
  matched: boolean
  attentionClass: AttentionClass
  reason: string
  matchedRule?: string
  /** The deciding rule's channels, if it chose any. Never set for critical. */
  channels?: string[]
  aiBypassed: boolean
  steps: TestStep[]
}

export interface Guardrail {
  id: string
  title: string
  description: string
}

export interface ClassPolicy {
  class: AttentionClass
  level: string
  delivery: string
  dedup: string
  aiEligible: boolean
  description: string
}

export interface PolicySummary {
  guardrails: Guardrail[]
  classes: ClassPolicy[]
  dedupWindowSeconds: number
  retentionHours: number
  lockedRules: string[]
  ruleCount: number
  disabledRuleCount: number
}

export interface RulesClient {
  list(signal?: AbortSignal): Promise<Rule[]>
  create(draft: RuleDraft): Promise<Rule>
  update(id: string, draft: RuleDraft): Promise<Rule>
  remove(id: string): Promise<void>
  reorder(ids: string[]): Promise<Rule[]>
  test(sample: Sample): Promise<TestResult>
  policies(signal?: AbortSignal): Promise<PolicySummary>
}

export const EMPTY_DRAFT: RuleDraft = { name: '', description: '', when: {}, then: { attentionClass: 'standard', reason: '' } }

export function draftOf(rule: Rule): RuleDraft {
  return { name: rule.name, description: rule.description ?? '', when: { ...rule.when }, then: { ...rule.then }, disabled: rule.disabled }
}

const OP_SIGNS = { eq: '=', ne: '≠', gt: '>', gte: '≥', lt: '<', lte: '≤' } as const

export function describePredicate(p: Predicate, t: Translator = tEn): string {
  const op = p.op || 'eq'
  if (op === 'exists') return t(p.value === false ? 'rules.predicate.describe.missing' : 'rules.predicate.describe.present', { field: p.field })
  return `${p.field} ${OP_SIGNS[op]} ${String(p.value)}`
}

/** One-line description of a condition, for list rows. Empty fields are left out. */
export function describeWhen(when: RuleCondition, t: Translator = tEn): string[] {
  return [
    ...[when.source, when.eventType, when.repository].filter((v): v is string => !!v),
    ...(when.payloadMatch ?? []).map((p) => describePredicate(p, t)),
  ]
}

export function channelName(id: string): string {
  return CHANNEL_NAMES[id as Channel['id']] ?? id
}

// ---------- Predicate editor: form rows to API predicates ----------

/** One row of the editor. Values are text on screen; `original` keeps the stored type. */
export interface PredicateRow {
  field: string
  op: PredicateOp
  value: string
  original?: Predicate
}

export const EMPTY_ROW: PredicateRow = { field: '', op: 'eq', value: '' }

export function rowOf(p: Predicate): PredicateRow {
  const op = p.op || 'eq'
  const value = op === 'exists' ? String(p.value !== false) : String(p.value ?? '')
  return { field: p.field, op, value, original: p }
}

/** Switching to or from "exists" changes what the value means, so it starts again. */
export function withOp(row: PredicateRow, op: PredicateOp): PredicateRow {
  if ((op === 'exists') === (row.op === 'exists')) return { ...row, op }
  return { field: row.field, op, value: op === 'exists' ? 'true' : '' }
}

const DECIMAL = /^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$/

/** A number as the service reads it: numeric strings count. */
function toNumber(v: unknown): number | null {
  if (typeof v === 'number') return Number.isNaN(v) ? null : v
  if (typeof v !== 'string' || !DECIMAL.test(v.trim())) return null
  const n = Number(v.trim())
  return Number.isFinite(n) ? n : null
}

/**
 * The API form of a row. An untouched value keeps its stored type. A typed value
 * becomes a number only when nothing is lost, and "true" or "false" become yes/no.
 */
export function predicateOf(row: PredicateRow): Predicate {
  const field = row.field.trim()
  const { op, value: text, original } = row
  const kept = original && rowOf(original).value === text && (original.op === 'exists') === (op === 'exists') ? original.value : undefined
  if (op === 'exists') {
    if (text === 'false') return { field, op, value: false }
    return kept === true ? { field, op, value: true } : { field, op }
  }
  if (kept !== undefined) return { field, op, value: kept }
  if (text === '') return { field, op }
  const n = toNumber(text)
  if (n !== null && String(n) === text) return { field, op, value: n }
  if ((op === 'eq' || op === 'ne') && (text === 'true' || text === 'false')) return { field, op, value: text === 'true' }
  return { field, op, value: text }
}

/** Mirrors go-server ValidatePredicates for one predicate. Returns a message key suffix or null. */
export function predicateProblem(p: Predicate): 'field' | 'op' | 'value' | 'number' | 'boolean' | 'long' | null {
  if (!p.field || [...p.field].length > MAX_FIELD || !FIELD_PATTERN.test(p.field)) return 'field'
  const op = p.op || 'eq'
  if (!PREDICATE_OPS.includes(op)) return 'op'
  if (op === 'exists') {
    if (p.value !== undefined && typeof p.value !== 'boolean') return 'boolean'
  } else if (op === 'eq' || op === 'ne') {
    if (!['string', 'number', 'boolean'].includes(typeof p.value)) return 'value'
  } else if (toNumber(p.value) === null) return 'number'
  return typeof p.value === 'string' && [...p.value].length > MAX_VALUE ? 'long' : null
}

/**
 * The body to save. A critical rule carries no channels (critical events go to
 * every channel) and is never adaptive. Empty lists are left out.
 */
export function cleanDraft(draft: RuleDraft, predicates: Predicate[]): RuleDraft {
  const { payloadMatch: _payloadMatch, ...when } = draft.when
  const { channels, adaptive, ...then } = draft.then
  const critical = then.attentionClass === 'critical'
  return {
    ...draft,
    when: { ...when, ...(predicates.length ? { payloadMatch: predicates } : {}) },
    then: {
      ...then,
      ...(!critical && adaptive !== undefined ? { adaptive } : {}),
      ...(!critical && channels?.length ? { channels } : {}),
    },
  }
}

export interface ChannelChoice {
  id: string
  name: string
  /** Unknown when the channel setup could not be read. */
  configured?: boolean
}

/** The channels to offer: the ones a rule may use, plus any the rule already names. */
export function channelChoices(reported: Channel[] | null, selected: string[]): ChannelChoice[] {
  const ids: string[] = [...RULE_CHANNELS, ...selected.filter((id) => !RULE_CHANNELS.includes(id as Channel['id']))]
  return ids.map((id) => ({ id, name: channelName(id), configured: reported?.find((c) => c.id === id)?.configured }))
}

/** The dry run's payload box: empty means no payload, otherwise it must be a JSON object. */
export function parseSamplePayload(text: string): { ok: true; payload?: Record<string, unknown> } | { ok: false } {
  if (!text.trim()) return { ok: true }
  try {
    const value: unknown = JSON.parse(text)
    return isObject(value) ? { ok: true, payload: value } : { ok: false }
  } catch {
    return { ok: false }
  }
}

// ---------- Payload matching, for demo mode. Mirrors go-server pkg/policy. ----------

function isObject(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

function lookup(payload: unknown, path: string[]): { value: unknown } | null {
  let current = payload
  for (const key of path) {
    if (!isObject(current) || !Object.prototype.hasOwnProperty.call(current, key)) return null
    current = current[key]
  }
  return { value: current }
}

const ALIAS_PATHS: Record<(typeof FIELD_ALIASES)[number], string[]> = {
  branch: ['branch', 'pull_request.head.ref', 'ref'],
  author: ['author', 'sender.login', 'pusher.name', 'metadata.author'],
  severity: ['severity', 'metadata.severity', 'alert.severity', 'security_advisory.severity'],
}

function resolve(payload: unknown, field: string): { value: unknown } | null {
  const paths = (ALIAS_PATHS as Record<string, string[] | undefined>)[field]
  if (!paths || !Object.prototype.hasOwnProperty.call(ALIAS_PATHS, field)) return lookup(payload, field.split('.'))
  const found = paths.map((p) => lookup(payload, p.split('.'))).find((v) => v !== null) ?? null
  if (field !== 'branch' || !found) return found
  return typeof found.value === 'string' ? { value: found.value.replace(/^refs\/heads\//, '') } : null
}

function predicateMatches(p: Predicate, payload: unknown): boolean {
  const found = resolve(payload, p.field)
  const op = p.op || 'eq'
  if (op === 'exists') return (found !== null) === (typeof p.value === 'boolean' ? p.value : true)
  if (!found) return false
  const a = toNumber(found.value)
  const b = toNumber(p.value)
  if (op === 'eq' || op === 'ne') {
    const got = found.value
    const same =
      a !== null && b !== null
        ? a === b
        : typeof got === 'boolean'
          ? got === p.value
          : typeof got === 'string' && typeof p.value === 'string' && got.toLowerCase() === p.value.toLowerCase()
    return op === 'eq' ? same : !same
  }
  if (a === null || b === null) return false
  return op === 'gt' ? a > b : op === 'gte' ? a >= b : op === 'lt' ? a < b : a <= b
}

/** `*` matches any run of characters except `/`; `?` matches one. Same as Go's path.Match for these cases. */
function globToRegExp(pattern: string): RegExp {
  const escaped = pattern.replace(/[.+^${}()|\\]/g, '\\$&').replace(/\*/g, '[^/]*').replace(/\?/g, '[^/]')
  return new RegExp(`^${escaped}$`)
}

function fieldMatches(pattern: string | undefined, value: string): boolean {
  return !pattern || globToRegExp(pattern).test(value)
}

/** Mirrors go-server pkg/rules Evaluate. */
export function evaluate(list: Rule[], sample: Sample): TestResult {
  let result: TestResult = {
    matched: false,
    attentionClass: 'standard',
    reason: 'no matching rule, default standard',
    aiBypassed: false,
    steps: [],
  }
  for (const r of list) {
    const matched =
      !r.disabled &&
      fieldMatches(r.when.source, sample.source) &&
      fieldMatches(r.when.eventType, sample.eventType) &&
      fieldMatches(r.when.repository, sample.repository) &&
      (r.when.payloadMatch ?? []).every((p) => predicateMatches(p, sample.payload))
    const winner = matched && !result.matched
    const step: TestStep = { id: r.id, name: r.name, disabled: r.disabled, matched, winner: winner || undefined }
    result = winner
      ? { ...result, matched: true, attentionClass: r.then.attentionClass, reason: r.then.reason, matchedRule: r.name, channels: r.then.attentionClass !== 'critical' && r.then.channels?.length ? [...r.then.channels] : undefined, steps: [...result.steps, step] }
      : { ...result, steps: [...result.steps, step] }
  }
  return { ...result, aiBypassed: result.attentionClass === 'critical' }
}

export const MAX_RULES = 100

/** Validates a draft the way the service does, so the form can answer before sending. Returns a message key suffix or null. */
export function draftProblem(draft: RuleDraft, others: Rule[], ownId?: string): 'name' | 'duplicate' | 'long' | null {
  const name = draft.name.trim()
  if (name === '' || [...name].length > 80) return 'name'
  if (others.some((r) => r.id !== ownId && r.name.toLowerCase() === name.toLowerCase())) return 'duplicate'
  if ([...(draft.description ?? '')].length > 300 || [...(draft.then.reason ?? '')].length > 200) return 'long'
  return null
}

const SEED: Rule[] = [
  {
    id: 'demo-security',
    name: 'github-security-advisory',
    when: { source: 'github', eventType: 'security_advisory' },
    then: { attentionClass: 'critical', reason: 'security vulnerability detected' },
    locked: true,
  },
  {
    id: 'demo-dependabot',
    name: 'github-dependabot-alert',
    when: { source: 'github', eventType: 'dependabot_alert' },
    then: { attentionClass: 'critical', reason: 'dependency vulnerability detected' },
    locked: true,
  },
  {
    id: 'demo-star',
    name: 'github-star',
    when: { source: 'github', eventType: 'star' },
    then: { attentionClass: 'background', reason: 'low-priority social signal' },
  },
  {
    id: 'demo-severe',
    name: 'severe-on-main',
    description: 'Tell the on-call channel about severe findings on the main branch',
    when: {
      source: 'ci',
      payloadMatch: [
        { field: 'severity', op: 'gte', value: 7 },
        { field: 'branch', op: 'eq', value: 'main' },
      ],
    },
    then: { attentionClass: 'standard', reason: 'severe finding on main', channels: ['slack'] },
  },
  { id: 'demo-default', name: 'default-github', when: { source: 'github' }, then: { attentionClass: 'standard', reason: 'default routing', adaptive: true } },
]

/** An in-memory client for demo mode, with the service's guards. Each call to makeDemoRules starts from the seed. */
export function makeDemoRules(): RulesClient {
  let rules: Rule[] = SEED.map((r) => ({ ...r }))
  let counter = 0
  const fail = (message: string): never => {
    throw new Error(message)
  }
  const find = (id: string) => rules.find((r) => r.id === id) ?? fail('rule not found')
  const checked = (draft: RuleDraft, ownId?: string): RuleDraft => {
    if (draftProblem(draft, rules, ownId)) fail('invalid rule: check the name and lengths')
    const predicates = (draft.when.payloadMatch ?? []).map((p) => ({ ...p, field: p.field.trim(), ...(p.op ? { op: p.op.trim().toLowerCase() as PredicateOp } : {}) }))
    checkPredicates(predicates)
    const channels = (draft.then.channels ?? []).map((c) => c.trim().toLowerCase())
    checkChannels(draft.then.attentionClass, channels)
    return {
      ...draft,
      name: draft.name.trim(),
      when: { ...draft.when, ...(predicates.length ? { payloadMatch: predicates } : {}) },
      then: { ...draft.then, ...(channels.length ? { channels } : {}), reason: (draft.then.reason ?? '').trim() || `matched rule ${draft.name.trim()}` },
    }
  }
  return {
    async list() {
      return rules.map((r) => ({ ...r }))
    },
    async create(draft) {
      if (rules.length >= MAX_RULES) fail(`invalid rule: at most ${MAX_RULES} rules`)
      const rule: Rule = { ...checked(draft), id: `demo-${++counter}-${Date.now()}` }
      rules = [...rules, rule]
      return rule
    },
    async update(id, draft) {
      if (find(id).locked) fail('this rule is locked: it protects critical routing')
      const rule: Rule = { ...checked(draft, id), id }
      rules = rules.map((r) => (r.id === id ? rule : r))
      return rule
    },
    async remove(id) {
      if (find(id).locked) fail('this rule is locked: it protects critical routing')
      rules = rules.filter((r) => r.id !== id)
    },
    async reorder(ids) {
      const byId = new Map(rules.map((r) => [r.id, r]))
      if (ids.length !== rules.length || new Set(ids).size !== ids.length || ids.some((id) => !byId.has(id))) fail('invalid rule: send every rule id exactly once')
      const next = ids.map((id) => byId.get(id)!)
      const firstOpen = next.findIndex((r) => !r.locked)
      if (firstOpen >= 0 && next.slice(firstOpen).some((r) => r.locked)) fail('invalid rule: locked rules must stay above all other rules')
      rules = next
      return rules.map((r) => ({ ...r }))
    },
    async test(sample) {
      return evaluate(rules, sample)
    },
    async policies() {
      return {
        guardrails: DEMO_GUARDRAILS,
        classes: DEMO_CLASSES,
        dedupWindowSeconds: 600,
        retentionHours: 0,
        lockedRules: rules.filter((r) => r.locked).map((r) => r.name),
        ruleCount: rules.length,
        disabledRuleCount: rules.filter((r) => r.disabled).length,
      }
    },
  }
}

/** Demo mode refuses what the service refuses, in the service's words. */
function checkPredicates(predicates: Predicate[]): void {
  const fail = (message: string): never => {
    throw new Error(`invalid rule: ${message}`)
  }
  if (predicates.length > MAX_PREDICATES) fail(`a rule can have at most ${MAX_PREDICATES} payload predicates`)
  predicates.forEach((p, i) => {
    const problem = predicateProblem(p)
    if (!problem) return
    const at = `payload predicate ${i + 1}:`
    const op = p.op || 'eq'
    if (problem === 'field') fail(`${at} field must be a dotted name such as metadata.attempt`)
    if (problem === 'op') fail(`${at} unknown operator "${op}" (use eq, ne, gt, gte, lt, lte or exists)`)
    if (problem === 'value') fail(`${at} ${op} needs a string, number or true/false value`)
    if (problem === 'number') fail(`${at} ${op} needs a number`)
    if (problem === 'boolean') fail(`${at} exists takes true or false`)
    fail(`${at} value is at most ${MAX_VALUE} characters`)
  })
}

function checkChannels(attentionClass: AttentionClass, channels: string[]): void {
  const fail = (message: string): never => {
    throw new Error(`invalid rule: ${message}`)
  }
  if (!channels.length) return
  if (attentionClass === 'critical') fail('a critical rule cannot choose channels; critical events always go to every configured channel')
  channels.forEach((c, i) => {
    if (!RULE_CHANNELS.includes(c as Channel['id'])) fail(`unknown channel "${c}" (use email, slack, teams or sms)`)
    if (channels.indexOf(c) !== i) fail(`channel "${c}" is listed twice`)
  })
}

const DEMO_GUARDRAILS: Guardrail[] = [
  { id: 'never-suppress-critical', title: 'Critical events are never suppressed', description: 'Critical events skip deduplication, budgets and digests. They are delivered to every configured channel.' },
  { id: 'no-ai-in-layer-1', title: 'No AI in the policy layer', description: 'Classification by rules, deduplication and threading are deterministic. Critical events never reach the AI layer.' },
  { id: 'locked-rules-first', title: 'Locked rules run first', description: 'Rules that protect critical routing cannot be edited, disabled, removed or placed below other rules.' },
  { id: 'critical-priority-fixed', title: 'Critical priority cannot be lowered', description: 'A person can raise or lower standard and background notifications, never a critical one.' },
]

const DEMO_CLASSES: ClassPolicy[] = [
  { class: 'critical', level: 'critical', delivery: 'immediate, every configured channel', dedup: 'never merged', aiEligible: false, description: 'Security alerts, incidents, payment failures and outages.' },
  { class: 'standard', level: 'high or normal', delivery: 'held and shown in the inbox', dedup: 'repeats merged inside the window', aiEligible: true, description: 'Normal work that does not need an interruption.' },
  { class: 'background', level: 'low', delivery: 'recorded quietly', dedup: 'repeats merged inside the window', aiEligible: true, description: 'Low-value signals such as stars and watches.' },
]

const demoRules = makeDemoRules()

export function httpRules(settings: Settings): RulesClient {
  const send = (path: string, method: string, body?: unknown, signal?: AbortSignal) =>
    request(settings, path, { method, signal, ...(body === undefined ? {} : { body: JSON.stringify(body) }) })
  return {
    async list(signal) {
      return ((await (await send('/api/rules', 'GET', undefined, signal)).json()) as { rules: Rule[] }).rules
    },
    async create(draft) {
      return (await (await send('/api/rules', 'POST', draft)).json()) as Rule
    },
    async update(id, draft) {
      return (await (await send(`/api/rules/${encodeURIComponent(id)}`, 'PUT', draft)).json()) as Rule
    },
    async remove(id) {
      await send(`/api/rules/${encodeURIComponent(id)}`, 'DELETE')
    },
    async reorder(ids) {
      return ((await (await send('/api/rules/reorder', 'POST', { ids })).json()) as { rules: Rule[] }).rules
    },
    async test(sample) {
      return (await (await send('/api/rules/test', 'POST', sample)).json()) as TestResult
    },
    async policies(signal) {
      return (await (await send('/api/policies', 'GET', undefined, signal)).json()) as PolicySummary
    },
  }
}

export function rulesClientFor(settings: Settings): RulesClient {
  return settings.demo ? demoRules : httpRules(settings)
}
