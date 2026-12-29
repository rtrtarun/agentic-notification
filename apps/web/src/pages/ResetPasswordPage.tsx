import { useState, type FormEvent } from 'react'
import { useSearchParams } from 'react-router-dom'
import { LinkScreen } from '../components/LinkScreen'
import { linkFailure, passwordProblem, type AuthClient } from '../lib/auth'
import { useI18n } from '../lib/i18n/I18nContext'

interface ResetPasswordPageProps {
  client: AuthClient
  onDone: () => void
}

/** Set a new password with the token of a reset link. */
export default function ResetPasswordPage({ client, onDone }: ResetPasswordPageProps) {
  const { t } = useI18n()
  const [params] = useSearchParams()
  const token = params.get('token') ?? ''
  const [password, setPassword] = useState('')
  const [confirm, setConfirm] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(token ? '' : t('auth.link.invalid'))
  const [done, setDone] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    const problem = passwordProblem(password, confirm)
    if (problem) {
      setError(t(`users.problem.${problem}`))
      return
    }
    setBusy(true)
    setError('')
    try {
      await client.confirmPasswordReset(token, password)
      setDone(true)
    } catch (err) {
      const failure = linkFailure(err)
      setError(failure.key === 'detail' ? failure.detail : t(`auth.link.${failure.key}`))
    } finally {
      setBusy(false)
    }
  }

  return (
    <LinkScreen title={t('auth.reset.title')}>
      {done ? (
        <p className="lead-detail" role="status">
          {t('auth.reset.done')}
        </p>
      ) : null}
      <form onSubmit={submit} className="form-grid" noValidate>
        {!done && token && (
          <>
            <label className="span-all">
              <span className="field-label">{t('auth.reset.newPassword')}</span>
              <input className="field" type="password" autoComplete="new-password" value={password} onChange={(e) => setPassword(e.target.value)} autoFocus required />
              <span className="form-help">{t('signup.passwordHelp')}</span>
            </label>
            <label className="span-all">
              <span className="field-label">{t('users.confirmPassword')}</span>
              <input className="field" type="password" autoComplete="new-password" value={confirm} onChange={(e) => setConfirm(e.target.value)} required />
            </label>
          </>
        )}
        {error && (
          <p className="field-error span-all" role="alert">
            {error}
          </p>
        )}
        <div className="form-actions span-all">
          {!done && token && (
            <button type="submit" className="button button-primary" disabled={busy || password === '' || confirm === ''}>
              {t('auth.reset.submit')}
            </button>
          )}
          <button type="button" className="button" onClick={onDone}>
            {t('signup.backToSignIn')}
          </button>
        </div>
      </form>
    </LinkScreen>
  )
}
