import type { Channel } from '../../lib/channels'
import { useI18n } from '../../lib/i18n/I18nContext'
import { channelChoices } from '../../lib/rules'

interface ChannelPickerProps {
  selected: string[]
  /** The service's channel setup, or null while loading or when it could not be read. */
  channels: Channel[] | null
  failed?: boolean
  /** A critical rule cannot choose: critical events go to every channel. */
  critical: boolean
  onChange: (selected: string[]) => void
}

export function ChannelPicker({ selected, channels, failed, critical, onChange }: ChannelPickerProps) {
  const { t } = useI18n()
  return (
    <fieldset className="form-section" disabled={critical}>
      <legend>{t('rules.channels.title')}</legend>
      <p className="form-help">{t(critical ? 'rules.channels.critical' : 'rules.channels.help')}</p>
      <div className="check-list">
        {channelChoices(channels, selected).map(({ id, name, configured }) => (
          <label className="switch" key={id}>
            <input
              type="checkbox"
              checked={!critical && selected.includes(id)}
              onChange={(e) => onChange(e.target.checked ? [...selected, id] : selected.filter((c) => c !== id))}
            />
            {configured === false ? t('rules.channels.unset', { name }) : name}
          </label>
        ))}
      </div>
      {failed && !critical && <p className="form-help">{t('rules.channels.unknown')}</p>}
    </fieldset>
  )
}
