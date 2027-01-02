// A person's own digest: when it arrives and where (go-server pkg/attention, phase 47e).
// The schedule lives in the person's preferences (`/api/me/preferences`). The service makes
// the digest at the chosen time and never puts a critical notification in it. Demo mode
// keeps an in-memory copy and never calls the network.

import { ApiError, request, type Settings } from './api'
import { DEFAULT_PREFERENCES, type DigestChannel, type DigestEvery, type DigestSchedule, type DigestWeekday, type Preferences } from './preferences'

export const DIGEST_EVERY: DigestEvery[] = ['off', 'daily', 'weekdays', 'weekly']
export const DIGEST_CHANNELS: DigestChannel[] = ['email', 'slack']
export const DIGEST_WEEKDAYS: DigestWeekday[] = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun']

const CLOCK = /^([01]\d|2[0-3]):[0-5]\d$/

/** The schedule before a person sets one: off. */
export const DEFAULT_DIGEST: DigestSchedule = { every: 'off', at: '09:00', channels: ['email'] }

/** A schedule as the form edits it. Preferences from an older service have none, so it is filled in. */
export function scheduleOf(prefs: Preferences): DigestSchedule {
  const d = prefs.digest
  if (!d) return { ...DEFAULT_DIGEST, channels: [...DEFAULT_DIGEST.channels] }
  return { every: d.every || 'off', at: d.at || DEFAULT_DIGEST.at, weekday: d.weekday, channels: [...(d.channels ?? [])] }
}

export type DigestProblem = 'at' | 'weekday' | 'channels' | null

/** Checks a schedule the way the service does, so the form can answer before sending. */
export function digestProblem(d: DigestSchedule): DigestProblem {
  if (!CLOCK.test(d.at)) return 'at'
  if (d.every === 'off') return null
  if (d.every === 'weekly' && !DIGEST_WEEKDAYS.includes(d.weekday as DigestWeekday)) return 'weekday'
  if (d.channels.length === 0) return 'channels'
  return null
}

/** Adds or removes one channel, keeping the fixed order (email, then Slack). */
export function toggleChannel(list: DigestChannel[], channel: DigestChannel, on: boolean): DigestChannel[] {
  const next = new Set(list)
  if (on) next.add(channel)
  else next.delete(channel)
  return DIGEST_CHANNELS.filter((c) => next.has(c))
}

/** Puts a changed schedule back into the preferences. A schedule that is not weekly keeps no weekday. */
export function withDigest(prefs: Preferences, d: DigestSchedule): Preferences {
  const digest: DigestSchedule = d.every === 'weekly' ? d : { every: d.every, at: d.at, channels: d.channels }
  return { ...prefs, digest }
}

/** True when two schedules say the same thing. */
export function sameSchedule(a: DigestSchedule, b: DigestSchedule): boolean {
  return a.every === b.every && a.at === b.at && (a.weekday ?? '') === (b.weekday ?? '') && a.channels.join(',') === b.channels.join(',')
}

const DAY_OF_WEEK: Record<DigestWeekday, number> = { sun: 0, mon: 1, tue: 2, wed: 3, thu: 4, fri: 5, sat: 6 }

/**
 * The next due time in the browser's own time zone. Demo mode uses it, because it has no service.
 * The service computes the real time in the zone of the quiet hours, also across summer time.
 */
export function demoNextDue(d: DigestSchedule, now: Date): Date | null {
  if (d.every === 'off' || !CLOCK.test(d.at)) return null
  const [hour, minute] = d.at.split(':').map(Number)
  for (let offset = 0; offset <= 8; offset++) {
    const due = new Date(now.getFullYear(), now.getMonth(), now.getDate() + offset, hour, minute, 0, 0)
    const day = due.getDay()
    const onDay = d.every === 'daily' || (d.every === 'weekdays' && day >= 1 && day <= 5) || (d.every === 'weekly' && d.weekday !== undefined && DAY_OF_WEEK[d.weekday] === day)
    if (onDay && due.getTime() > now.getTime()) return due
  }
  return null
}

/** What the screen shows: the person's preferences, whether they are the person's own, and the next due time. */
export interface PersonalDigestView {
  preferences: Preferences
  personal: boolean
  nextDueAt: string | null
}

export interface SendNowResult {
  /** False when nothing new was held back, so no digest was made. */
  generated: boolean
  /** The channels that received a message. */
  delivered: DigestChannel[]
}

export interface PersonalDigestClient {
  /** Resolves to null for a caller that is not a signed-in person (for example an API key). */
  load(signal?: AbortSignal): Promise<PersonalDigestView | null>
  save(prefs: Preferences): Promise<PersonalDigestView>
  sendNow(): Promise<SendNowResult>
}

let demoPrefs: Preferences = structuredClone({ ...DEFAULT_PREFERENCES, digest: DEFAULT_DIGEST })
let demoPersonal = false

/** Puts the demo copy back to its start. Tests use it. */
export function resetDemoDigest(): void {
  demoPrefs = structuredClone({ ...DEFAULT_PREFERENCES, digest: DEFAULT_DIGEST })
  demoPersonal = false
}

function demoView(now: Date): PersonalDigestView {
  const due = demoNextDue(scheduleOf(demoPrefs), now)
  return { preferences: structuredClone(demoPrefs), personal: demoPersonal, nextDueAt: due ? due.toISOString() : null }
}

export function demoPersonalDigest(now: () => Date = () => new Date()): PersonalDigestClient {
  return {
    async load() {
      return demoView(now())
    },
    async save(prefs) {
      const problem = digestProblem(scheduleOf(prefs))
      if (problem) throw new ApiError('rejected', `invalid preferences: digest.${problem} is not valid`)
      demoPrefs = { ...structuredClone(prefs), updatedAt: now().toISOString() }
      demoPersonal = true
      return demoView(now())
    },
    async sendNow() {
      return { generated: true, delivered: scheduleOf(demoPrefs).channels }
    },
  }
}

export function httpPersonalDigest(settings: Settings): PersonalDigestClient {
  return {
    async load(signal) {
      try {
        const [prefs, digests] = await Promise.all([
          request(settings, '/api/me/preferences', { signal }).then((r) => r.json() as Promise<{ preferences: Preferences; personal: boolean }>),
          request(settings, '/api/digests?scope=me&limit=1', { signal }).then((r) => r.json() as Promise<{ nextDueAt: string | null }>),
        ])
        return { preferences: prefs.preferences, personal: prefs.personal, nextDueAt: digests.nextDueAt ?? null }
      } catch (err) {
        // The service refuses personal views for an API key. That is not a failure of the screen.
        if (err instanceof ApiError && err.kind === 'rejected') return null
        throw err
      }
    },
    async save(prefs) {
      const saved = (await (await request(settings, '/api/me/preferences', { method: 'PUT', body: JSON.stringify(prefs) })).json()) as { preferences: Preferences; personal: boolean }
      const digests = (await (await request(settings, '/api/digests?scope=me&limit=1')).json()) as { nextDueAt: string | null }
      return { preferences: saved.preferences, personal: saved.personal, nextDueAt: digests.nextDueAt ?? null }
    },
    async sendNow() {
      const out = (await (await request(settings, '/api/digests/generate?scope=me&deliver=true', { method: 'POST' })).json()) as { generated: boolean; delivered?: DigestChannel[] }
      return { generated: out.generated, delivered: out.delivered ?? [] }
    },
  }
}

export function personalDigestClientFor(settings: Settings): PersonalDigestClient {
  return settings.demo ? demoPersonalDigest() : httpPersonalDigest(settings)
}
