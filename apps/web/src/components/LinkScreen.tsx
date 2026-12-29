import type { ReactNode } from 'react'
import { useI18n } from '../lib/i18n/I18nContext'
import { Appearance } from './Appearance'

/** The frame for a screen that a link in an account email opens. */
export function LinkScreen({ title, children }: { title: string; children: ReactNode }) {
  const { t } = useI18n()
  return (
    <div className="welcome-page">
      <header className="welcome-top">
        <p className="wordmark">{t('app.name')}</p>
        <Appearance />
      </header>
      <main className="welcome auth-card" aria-labelledby="link-title">
        <h1 id="link-title" className="welcome-title">
          {title}
        </h1>
        {children}
      </main>
    </div>
  )
}
