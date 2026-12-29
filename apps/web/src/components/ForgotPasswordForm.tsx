import { useState, type FormEvent } from 'react'
import { linkFailure, type AuthClient, type LinkFailure } from '../lib/auth'
import { useI18n } from '../lib/i18n/I18nContext'

interface ForgotPasswordFormProps {
  client: AuthClient
  initialEmail: string
  onBack: () => void
}

/** Ask for a password reset link. The answer never tells if the email has an account. */
export function ForgotPasswordForm({ client, initialEmail, onBack }: ForgotPasswordFormProps) {
  const { t } = useI18n()
  const [email, setEmail] = useState(initialEmail)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<LinkFailure | null>(null)
  const [done, setDone] = useState(false)

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (busy) return
    setBusy(true)
    setFailure(null)
    try {
      await client.requestPasswordReset(email.trim())
      setDone(true)
    } catch (err) {
      setFailure(linkFailure(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <>
      <h1 id="login-title" className="welcome-title">
        {t('auth.forgot.title')}
      </h1>
      {done ? (
        <p className="lead-detail" role="status">
          {t('auth.forgot.done')}
        </p>
      ) : (
        <p className="lead-detail">{t('auth.forgot.lede')}</p>
      )}
      <form onSubmit={submit} className="form-grid" noValidate>
        {!done && (
          <label className="span-all">
            <span className="field-label">{t('auth.email')}</span>
            <input className="field" type="email" autoComplete="username" value={email} onChange={(e) => setEmail(e.target.value)} autoFocus required />
          </label>
        )}
        {failure && (
          <p className="field-error span-all" role="alert">
            {failure.key === 'detail' ? failure.detail : t(`auth.link.${failure.key}`)}
          </p>
        )}
        <div className="form-actions span-all">
          {!done && (
            <button type="submit" className="button button-primary" disabled={busy || email.trim() === ''}>
              {t('auth.forgot.submit')}
            </button>
          )}
          <button type="button" className="button" onClick={onBack}>
            {t('signup.backToSignIn')}
          </button>
        </div>
      </form>
    </>
  )
}
