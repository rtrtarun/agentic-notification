import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ApiError, type Settings } from './api'
import {
  DEFAULT_DIGEST,
  demoNextDue,
  demoPersonalDigest,
  digestProblem,
  httpPersonalDigest,
  resetDemoDigest,
  sameSchedule,
  scheduleOf,
  toggleChannel,
  withDigest,
} from './personalDigest'
import { DEFAULT_PREFERENCES, type DigestSchedule } from './preferences'

const daily: DigestSchedule = { every: 'daily', at: '09:00', channels: ['email'] }

describe('digestProblem', () => {
  it('accepts a schedule that is off, whatever its channels', () => {
    expect(digestProblem({ every: 'off', at: '09:00', channels: [] })).toBeNull()
  })
  it('names the field that is wrong, as the service does', () => {
    expect(digestProblem({ ...daily, at: '9am' })).toBe('at')
    expect(digestProblem({ ...daily, at: '24:00' })).toBe('at')
    expect(digestProblem({ ...daily, every: 'weekly' })).toBe('weekday')
    expect(digestProblem({ ...daily, channels: [] })).toBe('channels')
  })
  it('accepts a weekly schedule with a day and a channel', () => {
    expect(digestProblem({ every: 'weekly', at: '07:30', weekday: 'sun', channels: ['slack'] })).toBeNull()
  })
})

describe('schedule helpers', () => {
  it('fills in a schedule for preferences from an older service', () => {
    const got = scheduleOf(DEFAULT_PREFERENCES)
    expect(got).toEqual(DEFAULT_DIGEST)
    got.channels.push('slack')
    expect(DEFAULT_DIGEST.channels).toEqual(['email'])
  })
  it('keeps the channels in a fixed order and never twice', () => {
    expect(toggleChannel(['slack'], 'email', true)).toEqual(['email', 'slack'])
    expect(toggleChannel(['email', 'slack'], 'email', true)).toEqual(['email', 'slack'])
    expect(toggleChannel(['email', 'slack'], 'slack', false)).toEqual(['email'])
  })
  it('drops the weekday of a schedule that is not weekly', () => {
    const out = withDigest(DEFAULT_PREFERENCES, { every: 'daily', at: '08:00', weekday: 'mon', channels: ['email'] })
    expect(out.digest).toEqual({ every: 'daily', at: '08:00', channels: ['email'] })
    expect(withDigest(DEFAULT_PREFERENCES, { every: 'weekly', at: '08:00', weekday: 'mon', channels: ['email'] }).digest?.weekday).toBe('mon')
  })
  it('compares schedules by what they say', () => {
    expect(sameSchedule(daily, { ...daily })).toBe(true)
    expect(sameSchedule(daily, { ...daily, at: '10:00' })).toBe(false)
    expect(sameSchedule(daily, { ...daily, weekday: 'mon' })).toBe(false)
  })
})

describe('demoNextDue', () => {
  // 2027-01-01 is a Friday. The test builds dates in local time, as the function does.
  const friday10 = new Date(2027, 0, 1, 10, 0)
  it('is null while the schedule is off', () => expect(demoNextDue({ ...daily, every: 'off' }, friday10)).toBeNull())
  it('is later today when the time has not passed', () => {
    expect(demoNextDue(daily, new Date(2027, 0, 1, 8, 0))).toEqual(new Date(2027, 0, 1, 9, 0))
  })
  it('is tomorrow when the time has passed', () => {
    expect(demoNextDue(daily, friday10)).toEqual(new Date(2027, 0, 2, 9, 0))
  })
  it('skips the weekend for weekdays', () => {
    expect(demoNextDue({ ...daily, every: 'weekdays' }, friday10)).toEqual(new Date(2027, 0, 4, 9, 0))
  })
  it('uses the chosen day for weekly', () => {
    expect(demoNextDue({ every: 'weekly', at: '09:00', weekday: 'wed', channels: ['email'] }, friday10)).toEqual(new Date(2027, 0, 6, 9, 0))
  })
})

describe('demo client', () => {
  beforeEach(resetDemoDigest)
  const now = () => new Date(2027, 0, 1, 10, 0)

  it('starts off, saves a schedule and reports the next due time', async () => {
    const client = demoPersonalDigest(now)
    const first = await client.load()
    expect(first?.nextDueAt).toBeNull()
    expect(first?.personal).toBe(false)
    const saved = await client.save(withDigest(first!.preferences, daily))
    expect(saved.personal).toBe(true)
    expect(new Date(saved.nextDueAt!)).toEqual(new Date(2027, 0, 2, 9, 0))
    expect((await client.load())?.preferences.digest).toEqual(daily)
  })
  it('refuses a schedule the service would refuse, naming the field', async () => {
    const client = demoPersonalDigest(now)
    await expect(client.save(withDigest(DEFAULT_PREFERENCES, { ...daily, channels: [] }))).rejects.toThrow(/digest\.channels/)
  })
  it('sends now on the channels of the schedule, and never calls the network', async () => {
    const network = vi.fn()
    vi.stubGlobal('fetch', network)
    const client = demoPersonalDigest(now)
    await client.save(withDigest(DEFAULT_PREFERENCES, { ...daily, channels: ['email', 'slack'] }))
    expect(await client.sendNow()).toEqual({ generated: true, delivered: ['email', 'slack'] })
    expect(network).not.toHaveBeenCalled()
    vi.unstubAllGlobals()
  })
})

describe('http client', () => {
  const settings: Settings = { backendUrl: 'http://service.test', apiKey: '', demo: false }
  const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })

  it('reads the preferences and the next due time together', async () => {
    const fetchMock = vi.fn(async (url: string) =>
      url.includes('/api/me/preferences') ? json({ preferences: { ...DEFAULT_PREFERENCES, digest: daily }, personal: true }) : json({ digests: [], nextDueAt: '2027-01-02T09:00:00Z' }),
    )
    vi.stubGlobal('fetch', fetchMock)
    const view = await httpPersonalDigest(settings).load()
    expect(view).toMatchObject({ personal: true, nextDueAt: '2027-01-02T09:00:00Z' })
    expect(fetchMock.mock.calls.map((c) => String(c[0]))).toEqual(['http://service.test/api/me/preferences', 'http://service.test/api/digests?scope=me&limit=1'])
    vi.unstubAllGlobals()
  })
  it('answers null for a caller the service refuses as not a person', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => json({ error: 'personal views are for signed-in people' }, 400)))
    expect(await httpPersonalDigest(settings).load()).toBeNull()
    vi.unstubAllGlobals()
  })
  it('passes other failures on', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => json({}, 500)))
    await expect(httpPersonalDigest(settings).load()).rejects.toBeInstanceOf(ApiError)
    vi.unstubAllGlobals()
  })
  it('asks the service to deliver now with the deliver flag', async () => {
    const fetchMock = vi.fn(async () => json({ generated: true, digest: {}, delivered: ['email'] }, 201))
    vi.stubGlobal('fetch', fetchMock)
    expect(await httpPersonalDigest(settings).sendNow()).toEqual({ generated: true, delivered: ['email'] })
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('http://service.test/api/digests/generate?scope=me&deliver=true')
    expect(init.method).toBe('POST')
    vi.unstubAllGlobals()
  })
})
