import { useEffect, useMemo, useState } from 'react'
import { useApp } from '../../app/AppState'
import { useToast } from '../../design/Toast'
import { ApiError } from '../../lib/api'
import { useI18n } from '../../lib/i18n/I18nContext'
import {
  DIGEST_CHANNELS,
  DIGEST_EVERY,
  DIGEST_WEEKDAYS,
  digestProblem,
  personalDigestClientFor,
  sameSchedule,
  scheduleOf,
  toggleChannel,
  withDigest,
  type PersonalDigestView,
} from '../../lib/personalDigest'
import type { DigestSchedule } from '../../lib/preferences'
import { LoadGate, useLoad } from './useLoad'

/** When a person's own digest arrives and where. It never holds a critical notification. */
export function PersonalDigestPanel() {
  const { t } = useI18n()
  const { settings } = useApp()
  const client = useMemo(() => personalDigestClientFor(settings), [settings])
  const { state, reload } = useLoad((signal) => client.load(signal), [client])

  return (
    <div className="panel">
      <h2 className="panel-title">{t('pref.digest.title')}</h2>
      <p className="panel-note">{t('pref.digest.note')}</p>
      <p className="form-help">{t('pref.digest.critical')}</p>
      <LoadGate state={state} onRetry={reload}>
        {(view) => (view === null ? <p className="form-help">{t('pref.digest.needSignIn')}</p> : <DigestForm initial={view} client={client} />)}
      </LoadGate>
    </div>
  )
}

function DigestForm({ initial, client }: { initial: PersonalDigestView; client: ReturnType<typeof personalDigestClientFor> }) {
  const { t, tag } = useI18n()
  const toast = useToast()
  const [view, setView] = useState(initial)
  const [draft, setDraft] = useState<DigestSchedule>(scheduleOf(initial.preferences))
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    setView(initial)
    setDraft(scheduleOf(initial.preferences))
  }, [initial])

  const saved = scheduleOf(view.preferences)
  const dirty = !sameSchedule(draft, saved)
  const problem = digestProblem(draft)
  const on = draft.every !== 'off'
  const patch = (change: Partial<DigestSchedule>) => setDraft({ ...draft, ...change })

  const save = async () => {
    if (problem) return
    setBusy(true)
    setError('')
    try {
      const next = await client.save(withDigest(view.preferences, draft))
      setView(next)
      setDraft(scheduleOf(next.preferences))
      toast.push(t('pref.digest.saved'), 'success')
    } catch (err) {
      const message = err instanceof ApiError ? err.message : ''
      setError(message)
      toast.push(t('pref.digest.failed', { message }), 'error')
    } finally {
      setBusy(false)
    }
  }

  const sendNow = async () => {
    setBusy(true)
    try {
      const result = await client.sendNow()
      if (!result.generated) toast.push(t('pref.digest.nothingNew'), 'info')
      else if (result.delivered.length === 0) toast.push(t('pref.digest.sentNowNothing'), 'info')
      else toast.push(t('pref.digest.sentNow', { channels: result.delivered.map((c) => t(`pref.digest.channel.${c}`)).join(', ') }), 'success')
    } catch (err) {
      toast.push(t('pref.digest.sendFailed', { message: err instanceof ApiError ? err.message : '' }), 'error')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div>
      <div className="form-grid" style={{ marginBlockStart: '0.75rem' }}>
        <label>
          <span className="field-label">{t('pref.digest.every')}</span>
          <select className="field select" value={draft.every} onChange={(e) => patch({ every: e.target.value as DigestSchedule['every'] })}>
            {DIGEST_EVERY.map((e) => (
              <option key={e} value={e}>
                {t(`pref.digest.every.${e}`)}
              </option>
            ))}
          </select>
        </label>
        {on && (
          <label>
            <span className="field-label">{t('pref.digest.at')}</span>
            <input className="field" type="time" value={draft.at} aria-invalid={problem === 'at'} onChange={(e) => patch({ at: e.target.value })} />
          </label>
        )}
        {draft.every === 'weekly' && (
          <label>
            <span className="field-label">{t('pref.digest.weekday')}</span>
            <select className="field select" value={draft.weekday ?? ''} aria-invalid={problem === 'weekday'} onChange={(e) => patch({ weekday: e.target.value as DigestSchedule['weekday'] })}>
              <option value="" disabled>
                —
              </option>
              {DIGEST_WEEKDAYS.map((d) => (
                <option key={d} value={d}>
                  {t(`pref.digest.day.${d}`)}
                </option>
              ))}
            </select>
          </label>
        )}
      </div>
      {on && (
        <fieldset className="chip-group" style={{ border: 0, padding: 0, marginBlockStart: '0.75rem' }}>
          <legend className="field-label">{t('pref.digest.channels')}</legend>
          {DIGEST_CHANNELS.map((c) => (
            <label key={c} className="switch">
              <input type="checkbox" checked={draft.channels.includes(c)} onChange={(e) => patch({ channels: toggleChannel(draft.channels, c, e.target.checked) })} />
              {t(`pref.digest.channel.${c}`)}
            </label>
          ))}
        </fieldset>
      )}
      {problem && (
        <p className="field-error" role="alert">
          {t(`pref.digest.problem.${problem}`)}
        </p>
      )}
      {error && (
        <p className="field-error" role="alert">
          {error}
        </p>
      )}
      {on && <p className="form-help">{t('pref.digest.zone', { zone: view.preferences.quietHours.timezone })} {t('pref.digest.quietNote')}</p>}
      <p className="form-help" aria-live="polite">
        {view.nextDueAt ? t('pref.digest.next', { when: new Date(view.nextDueAt).toLocaleString(tag) }) : t('pref.digest.none')}
      </p>
      <div className="form-actions">
        <button type="button" className="button button-primary" disabled={busy || problem !== null || !dirty} onClick={() => void save()}>
          {t('pref.digest.save')}
        </button>
        <button type="button" className="button" disabled={busy} onClick={() => void sendNow()}>
          {t('pref.digest.sendNow')}
        </button>
      </div>
    </div>
  )
}
