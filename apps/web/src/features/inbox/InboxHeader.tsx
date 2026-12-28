import { useI18n } from '../../lib/i18n/I18nContext'

interface InboxHeaderProps {
  unread: number
  critical: number
  onMarkAllRead: () => void
}

/** The inbox heading, the unread count as plain text, and the one bulk action. Same layout as the other pages. */
export function InboxHeader({ unread, critical, onMarkAllRead }: InboxHeaderProps) {
  const { t } = useI18n()
  const clear = unread === 0
  return (
    <div className="mpage-head inbox-head">
      <div>
        <h1 className="page-title" id="inbox-title">
          {t('page.title')}
        </h1>
        <p className="mpage-lede" role="status">
          {clear ? (
            t('inboxHead.upToDate')
          ) : (
            <>
              {t('inboxHead.unread', { n: unread })}
              {critical > 0 && <> {t('inboxHead.critical', { n: critical })}</>}
            </>
          )}
        </p>
      </div>
      <button type="button" className="button" disabled={clear} onClick={onMarkAllRead}>
        {t('list.markAll')}
      </button>
    </div>
  )
}
