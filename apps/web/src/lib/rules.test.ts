import { describe, expect, it } from 'vitest'
import contract from '../../../../docs/contract/11-rule-predicates.json?raw'
import type { Channel } from './channels'
import {
  EMPTY_DRAFT,
  channelChoices,
  cleanDraft,
  describeWhen,
  draftOf,
  draftProblem,
  evaluate,
  makeDemoRules,
  parseSamplePayload,
  predicateOf,
  predicateProblem,
  rowOf,
  withOp,
  type Predicate,
  type PredicateOp,
  type PredicateRow,
  type Rule,
  type RuleDraft,
  type Sample,
} from './rules'

const rule = (over: Partial<Rule>): Rule => ({
  id: over.id ?? over.name ?? 'r',
  name: 'r',
  when: {},
  then: { attentionClass: 'standard', reason: 'x' },
  ...over,
})

describe('evaluate', () => {
  const list = [
    rule({ name: 'security', locked: true, when: { source: 'github', eventType: 'security_advisory' }, then: { attentionClass: 'critical', reason: 'sec' } }),
    rule({ name: 'acme', when: { repository: 'acme/*' }, then: { attentionClass: 'background', reason: 'acme' } }),
    rule({ name: 'off', disabled: true, when: { source: 'jira' }, then: { attentionClass: 'critical', reason: 'off' } }),
  ]

  it('picks the first enabled match and marks critical as bypassing AI', () => {
    const r = evaluate(list, { source: 'github', eventType: 'security_advisory', repository: 'acme/api' })
    expect(r).toMatchObject({ matched: true, matchedRule: 'security', attentionClass: 'critical', aiBypassed: true })
    expect(r.steps.map((s) => [s.name, s.matched, !!s.winner])).toEqual([
      ['security', true, true],
      ['acme', true, false],
      ['off', false, false],
    ])
  })

  it('uses * as a wildcard that does not cross a slash', () => {
    expect(evaluate(list, { source: 'x', eventType: 'y', repository: 'acme/api' }).matchedRule).toBe('acme')
    expect(evaluate(list, { source: 'x', eventType: 'y', repository: 'acme/api/v2' }).matched).toBe(false)
  })

  it('never matches a disabled rule and falls back to standard', () => {
    const r = evaluate(list, { source: 'jira', eventType: '', repository: '' })
    expect(r).toMatchObject({ matched: false, attentionClass: 'standard', aiBypassed: false })
  })

  it('treats regular expression characters in a pattern literally', () => {
    const r = evaluate([rule({ name: 'dots', when: { repository: 'a.b/c+d' } })], { source: '', eventType: '', repository: 'axb/c+d' })
    expect(r.matched).toBe(false)
  })
})

describe('draft helpers', () => {
  it('rejects empty, duplicate and overlong drafts but lets a rule keep its own name', () => {
    const others = [rule({ id: '1', name: 'Quiet' })]
    expect(draftProblem({ ...EMPTY_DRAFT, name: '  ' }, others)).toBe('name')
    expect(draftProblem({ ...EMPTY_DRAFT, name: 'quiet' }, others)).toBe('duplicate')
    expect(draftProblem({ ...EMPTY_DRAFT, name: 'quiet' }, others, '1')).toBeNull()
    expect(draftProblem({ ...EMPTY_DRAFT, name: 'ok', description: 'x'.repeat(301) }, others)).toBe('long')
  })

  it('round-trips a rule to a draft and describes its condition', () => {
    const r = rule({ name: 'n', when: { source: 'github', repository: 'a/b' }, description: 'd' })
    expect(draftOf(r)).toMatchObject({ name: 'n', description: 'd', when: { source: 'github', repository: 'a/b' } })
    expect(describeWhen(r.when)).toEqual(['github', 'a/b'])
    expect(describeWhen({})).toEqual([])
  })
})

describe('demo client guards', () => {
  const draft = (name: string): RuleDraft => ({ ...EMPTY_DRAFT, name, then: { attentionClass: 'background', reason: '' } })

  it('seeds locked critical rules that cannot be edited or deleted', async () => {
    const c = makeDemoRules()
    const locked = (await c.list()).filter((r) => r.locked)
    expect(locked.length).toBeGreaterThan(0)
    await expect(c.remove(locked[0].id)).rejects.toThrow(/locked/)
    await expect(c.update(locked[0].id, draft('x'))).rejects.toThrow(/locked/)
  })

  it('creates, edits and deletes an unlocked rule', async () => {
    const c = makeDemoRules()
    const created = await c.create(draft(' mine '))
    expect(created.name).toBe('mine')
    expect(created.then.reason).toBe('matched rule mine')
    await c.update(created.id, { ...draft('mine'), disabled: true })
    expect((await c.list()).find((r) => r.id === created.id)?.disabled).toBe(true)
    await c.remove(created.id)
    expect((await c.list()).some((r) => r.id === created.id)).toBe(false)
  })

  it('rejects duplicates and bad orders but allows a valid reorder', async () => {
    const c = makeDemoRules()
    await expect(c.create(draft('default-github'))).rejects.toThrow(/invalid/)
    const list = await c.list()
    const ids = list.map((r) => r.id)
    await expect(c.reorder(ids.slice(1))).rejects.toThrow(/every rule id/)
    const lockedLast = [...ids.slice(2), ids[0], ids[1]]
    await expect(c.reorder(lockedLast)).rejects.toThrow(/locked rules must stay/)
    const swapped = [ids[0], ids[1], ids[3], ids[2], ...ids.slice(4)]
    expect((await c.reorder(swapped)).map((r) => r.id)).toEqual(swapped)
  })

  it('reports policies from the current rules', async () => {
    const c = makeDemoRules()
    const p = await c.policies()
    expect(p.lockedRules.length).toBe(2)
    expect(p.classes.find((x) => x.class === 'critical')?.aiEligible).toBe(false)
  })
})

describe('predicate rows', () => {
  const row = (op: PredicateOp, value: string, field = 'severity'): PredicateRow => ({ field, op, value })

  it('types a value only when nothing is lost', () => {
    expect(predicateOf(row('gte', '7', ' severity '))).toEqual({ field: 'severity', op: 'gte', value: 7 })
    expect(predicateOf(row('eq', 'main', 'branch'))).toEqual({ field: 'branch', op: 'eq', value: 'main' })
    expect(predicateOf(row('eq', 'false'))).toMatchObject({ value: false })
    expect(predicateOf(row('eq', '007'))).toMatchObject({ value: '007' })
    expect(predicateOf(row('eq', '12345678901234567890'))).toMatchObject({ value: '12345678901234567890' })
  })

  it('keeps the stored type of an untouched value', () => {
    for (const p of [{ field: 'a', op: 'eq', value: '7' }, { field: 'a', op: 'ne', value: 'true' }, { field: 'a', op: 'eq', value: '' }, { field: 'a', op: 'exists', value: true }] as Predicate[]) {
      expect(predicateOf(rowOf(p))).toEqual(p)
    }
  })

  it('serialises exists and starts the value again when the test changes kind', () => {
    const exists = withOp(row('eq', 'x'), 'exists')
    expect(predicateOf(exists)).toEqual({ field: 'severity', op: 'exists' })
    expect(predicateOf({ ...exists, value: 'false' })).toMatchObject({ value: false })
    expect(withOp(exists, 'gt')).toMatchObject({ value: '' })
    expect(withOp(row('gt', '3'), 'lt')).toMatchObject({ value: '3' })
  })

  it('finds the problems the service would refuse', () => {
    const problem = (r: PredicateRow) => predicateProblem(predicateOf(r))
    expect(problem(row('eq', 'x', 'a b'))).toBe('field')
    expect(problem(row('eq', 'x', ''))).toBe('field')
    expect(problem(row('eq', ''))).toBe('value')
    expect(problem(row('gt', 'many'))).toBe('number')
    expect(problem(row('gt', ''))).toBe('number')
    expect(problem(row('eq', 'x'.repeat(201)))).toBe('long')
    expect(problem(row('gt', '7.50'))).toBeNull()
  })
})

describe('channel rules and saved body', () => {
  const draft: RuleDraft = { name: 'n', when: { source: 's' }, then: { attentionClass: 'standard', reason: '', adaptive: true, channels: ['slack'] } }

  it('sends channels for a non-critical rule and leaves out empty lists', () => {
    expect(cleanDraft(draft, []).then.channels).toEqual(['slack'])
    const bare = cleanDraft({ ...draft, then: { ...draft.then, channels: [] } }, [])
    expect('channels' in bare.then).toBe(false)
    expect('payloadMatch' in bare.when).toBe(false)
  })

  it('never sends channels or adaptive for a critical rule', () => {
    const body = cleanDraft({ ...draft, then: { ...draft.then, attentionClass: 'critical' } }, [])
    expect(body.then).toEqual({ attentionClass: 'critical', reason: '' })
  })

  it('offers the four channels, with their setup when it is known', () => {
    expect(channelChoices(null, []).map((c) => [c.id, c.configured])).toEqual([['email', undefined], ['slack', undefined], ['teams', undefined], ['sms', undefined]])
    const reported: Channel[] = [{ id: 'teams', name: 'Microsoft Teams', configured: false, receives: [], setup: '' }]
    expect(channelChoices(reported, ['pager']).map((c) => c.id)).toEqual(['email', 'slack', 'teams', 'sms', 'pager'])
    expect(channelChoices(reported, [])[2].configured).toBe(false)
  })

  it('reads the sample payload box', () => {
    expect(parseSamplePayload('  ')).toEqual({ ok: true })
    expect(parseSamplePayload('{"a":1}')).toEqual({ ok: true, payload: { a: 1 } })
    for (const bad of ['{', '[1]', '7', 'null']) expect(parseSamplePayload(bad)).toEqual({ ok: false })
  })

  it('describes predicates in a list row', () => {
    expect(describeWhen({ source: 'ci', payloadMatch: [{ field: 'severity', op: 'gte', value: 7 }, { field: 'a', op: 'exists', value: false }] })).toEqual(['ci', 'severity ≥ 7', 'a is missing'])
  })

  it('matches the demo rule by alias and reports its channels', async () => {
    const c = makeDemoRules()
    const hit = await c.test({ source: 'ci', eventType: 'scan', repository: '', payload: { alert: { severity: '8' }, ref: 'refs/heads/main' } })
    expect(hit).toMatchObject({ matchedRule: 'severe-on-main', channels: ['slack'] })
    const miss = await c.test({ source: 'ci', eventType: 'scan', repository: '', payload: { severity: 8, ref: 'refs/heads/dev' } })
    expect(miss.matched).toBe(false)
  })
})

/** Replays the shared contract file against demo mode, so the mirror cannot drift from the service. */
describe('demo client against contract file 11', () => {
  interface Step {
    name: string
    request: { method: string; path: string; body?: unknown }
    expect: { status: number; json: Record<string, unknown>; absent?: string[] }
    save?: Record<string, string>
  }

  it('accepts, refuses and matches as the service does', async () => {
    const client = makeDemoRules()
    const saved: Record<string, string> = {}
    let refused = 0
    for (const step of (JSON.parse(contract) as { steps: Step[] }).steps) {
      const { method, path, body } = step.request
      if (method === 'GET') continue
      if (path === '/api/rules/test') {
        const result = await client.test(Object.assign({ eventType: '', repository: '' }, body as Sample))
        expect(result, step.name).toMatchObject(step.expect.json)
        for (const key of step.expect.absent ?? []) expect((result as unknown as Record<string, unknown>)[key], step.name).toBeUndefined()
        continue
      }
      const id = path.replace('/api/rules', '').replace('/', '').replace(/\{\{(\w+)\}\}/, (_, k: string) => saved[k])
      const work = method === 'PUT' ? client.update(id, body as RuleDraft) : client.create(body as RuleDraft)
      if (step.expect.status === 400) {
        refused++
        await expect(work, step.name).rejects.toThrow(step.expect.json.error as string)
        continue
      }
      const rule = await work
      expect(rule, step.name).toMatchObject(step.expect.json)
      for (const [key, from] of Object.entries(step.save ?? {})) saved[key] = String((rule as unknown as Record<string, unknown>)[from])
    }
    expect(refused).toBe(9)
  })
})
