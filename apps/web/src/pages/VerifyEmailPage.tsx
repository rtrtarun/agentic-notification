import { useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { LinkScreen } from '../components/LinkScreen'
import { linkFailure, type AuthClient } from '../lib/auth'
import { useI18n } from '../lib/i18n/I18nContext'

interface VerifyEmailPageProps {
  client: AuthClient
  onDone: () => void
}

/**
 * Verify an email address with the token of a verification link. The person must press a button.
 * Thus a mail scanner that only opens the link does not use the token.
 */
export default function VerifyEmailPage({ client, onDone }: VerifyEmailPageProps) {
  const { t } = useI18n()
  const [params] = useSearchParams()
  const token = params.get('token') ?? ''
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(token ? '' : t('auth.link.invalid'))
  const [done, setDone] = useState(false)

  const verify = async () => {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await client.verifyEmail(token)
      setDone(true)
    } catch (err) {
      const failure = linkFailure(err)
      setError(failure.key === 'detail' ? failure.detail : t(`auth.link.${failure.key}`))
    } finally {
      setBusy(false)
    }
  }

  return (
    <LinkScreen title={t('auth.verify.title')}>
      <p className="lead-detail" role="status">
        {t(done ? 'auth.verify.done' : 'auth.verify.lede')}
      </p>
      {error && (
        <p className="field-error" role="alert">
          {error}
        </p>
      )}
      <div className="form-actions">
        {!done && token && (
          <button type="button" className="button button-primary" disabled={busy} onClick={() => void verify()}>
            {t('auth.verify.submit')}
          </button>
        )}
        <button type="button" className="button" onClick={onDone}>
          {t('signup.backToSignIn')}
        </button>
      </div>
    </LinkScreen>
  )
}
