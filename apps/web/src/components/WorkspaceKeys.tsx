import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { useApp } from '../app/AppState'
import { useAuth } from '../app/AuthGate'
import { ApiError } from '../lib/api'
import { useI18n } from '../lib/i18n/I18nContext'
import { activeKeys, createWorkspaceKey, listWorkspaceKeys, revokeWorkspaceKey, type NewWorkspaceKey, type WorkspaceKey } from '../lib/workspaceKeys'

const message = (err: unknown) => (err instanceof ApiError ? err.message : String(err))

/** The agent keys of a hosted workspace. Only the signed-in owner sees this section. */
export function WorkspaceKeys() {
  const { t } = useI18n()
  const { settings } = useApp()
  const { identity } = useAuth()
  const [keys, setKeys] = useState<WorkspaceKey[] | null>(null)
  const [name, setName] = useState('')
  const [fresh, setFresh] = useState<NewWorkspaceKey | null>(null)
  const [problem, setProblem] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  const load = useCallback(
    async (signal?: AbortSignal) => {
      try {
        setKeys(activeKeys(await listWorkspaceKeys(settings, signal)))
      } catch (err) {
        if (err instanceof DOMException && err.name === 'AbortError') return
        setProblem(message(err))
      }
    },
    [settings],
  )

  useEffect(() => {
    const ctl = new AbortController()
    void load(ctl.signal)
    return () => ctl.abort()
  }, [load])

  if (identity?.via !== 'session') return null

  const create = async (e: FormEvent) => {
    e.preventDefault()
    setBusy(true)
    setProblem(null)
    try {
      setFresh(await createWorkspaceKey(settings, name.trim()))
      setName('')
      await load()
    } catch (err) {
      setProblem(message(err))
    } finally {
      setBusy(false)
    }
  }

  const revoke = async (key: WorkspaceKey) => {
    if (!window.confirm(t('wkeys.revokeConfirm', { name: key.name }))) return
    setBusy(true)
    setProblem(null)
    try {
      await revokeWorkspaceKey(settings, key.id)
      if (fresh?.id === key.id) setFresh(null)
      await load()
    } catch (err) {
      setProblem(message(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="card" aria-labelledby="wkeys-title">
      <h2 className="card-title" id="wkeys-title">
        {t('wkeys.title')}
      </h2>
      <p className="prose">{t('wkeys.body')}</p>
      {fresh && (
        <div className="panel panel-note" role="status">
          <p className="prose">{t('wkeys.once', { name: fresh.name })}</p>
          <code className="wkeys-secret">{fresh.key}</code>
          <button type="button" className="button" onClick={() => void navigator.clipboard?.writeText(fresh.key)}>
            {t('wkeys.copy')}
          </button>
        </div>
      )}
      {keys && keys.length === 0 && <p className="prose">{t('wkeys.none')}</p>}
      {keys && keys.length > 0 && (
        <ul className="wkeys-list">
          {keys.map((k) => (
            <li key={k.id}>
              <strong>{k.name}</strong> <code>{k.prefix}…</code>{' '}
              <button type="button" className="button" disabled={busy} onClick={() => void revoke(k)}>
                {t('wkeys.revoke')}
              </button>
            </li>
          ))}
        </ul>
      )}
      <form onSubmit={(e) => void create(e)}>
        <label>
          {t('wkeys.name')}
          <input value={name} onChange={(e) => setName(e.target.value)} maxLength={100} />
        </label>{' '}
        <button type="submit" className="button button-primary" disabled={busy || name.trim() === ''}>
          {t('wkeys.create')}
        </button>
      </form>
      {problem && (
        <p className="field-error" role="alert">
          {problem}
        </p>
      )}
    </section>
  )
}
