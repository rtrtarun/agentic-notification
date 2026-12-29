import { useMemo, useState, type FormEvent } from 'react'
import { useApp } from '../../app/AppState'
import { useAuth } from '../../app/AuthGate'
import { ConfirmDialog } from '../../design/ConfirmDialog'
import { useToast } from '../../design/Toast'
import { agentsClientFor, fieldsOf, type Agent, type AgentDetail, type AgentFields, type AgentsClient } from '../../lib/agents'
import { classLabel } from '../../lib/events'
import { useI18n } from '../../lib/i18n/I18nContext'
import { LoadGate, useLoad } from './useLoad'

/** The agents tab of the traces screen: who reports to the workspace, and who owns each agent. */
export function AgentsPanel() {
  const { t } = useI18n()
  const { settings } = useApp()
  const client = useMemo(() => agentsClientFor(settings), [settings])
  const { state, reload } = useLoad((signal) => client.list(signal), [client], 30_000)
  const [selected, setSelected] = useState<string | null>(null)

  return (
    <>
      <p className="form-help">{t('tr.ag.note')}</p>
      <LoadGate state={state} onRetry={reload}>
        {(agents) =>
          agents.length === 0 ? (
            <p className="form-help">{t('tr.ag.none')}</p>
          ) : (
            <div className="traces-layout">
              <nav aria-label={t('tr.ag.tab')}>
                <ul className="item-list">
                  {agents.map((agent) => (
                    <li key={agent.name}>
                      <AgentCard agent={agent} active={agent.name === selected} onSelect={() => setSelected(agent.name)} />
                    </li>
                  ))}
                </ul>
              </nav>
              {selected === null ? (
                <p className="form-help">{t('tr.ag.pick')}</p>
              ) : (
                <AgentSheet key={selected} name={selected} client={client} onChanged={reload} onGone={() => setSelected(null)} />
              )}
            </div>
          )
        }
      </LoadGate>
    </>
  )
}

function AgentCard({ agent, active, onSelect }: { agent: Agent; active: boolean; onSelect: () => void }) {
  const { t, tag } = useI18n()
  return (
    <button type="button" className="item-card trace-card" aria-pressed={active} onClick={onSelect}>
      <strong>{agent.displayName || agent.name}</strong>
      <span className="trace-id">{agent.name}</span>
      <span className="trace-status">{agent.status ? t(`tr.ag.status.${agent.status}`) : t('tr.ag.unregistered')}</span>
      {(agent.owner || agent.team) && <span className="form-help">{[agent.owner, agent.team].filter(Boolean).join(' · ')}</span>}
      <span className="form-help">{agent.lastSeenAt ? t('tr.ag.lastSeen', { time: new Date(agent.lastSeenAt).toLocaleString(tag) }) : t('tr.ag.neverSeen')}</span>
      <span className="form-help">
        {t('tr.ag.day', { steps: agent.steps24h, failures: agent.failures24h })}
        {agent.worstClass24h && ` · ${t('tr.worst', { class: classLabel(agent.worstClass24h, t) })}`}
      </span>
    </button>
  )
}

function AgentSheet({ name, client, onChanged, onGone }: { name: string; client: AgentsClient; onChanged: () => void; onGone: () => void }) {
  const { isAdmin } = useAuth()
  const { state, reload } = useLoad((signal) => client.get(name, signal), [client, name])
  return (
    <div>
      <LoadGate state={state} onRetry={reload}>
        {(agent) =>
          isAdmin ? (
            <AgentForm
              key={`${agent.name}:${agent.registered}`}
              agent={agent}
              client={client}
              onSaved={() => {
                reload()
                onChanged()
              }}
              onRemoved={() => {
                // An agent that was never seen disappears with its registration.
                if (agent.lastSeenAt) reload()
                else onGone()
                onChanged()
              }}
            />
          ) : (
            <AgentFacts agent={agent} />
          )
        }
      </LoadGate>
    </div>
  )
}

function AgentFacts({ agent }: { agent: AgentDetail }) {
  const { t } = useI18n()
  return (
    <div className="trace-detail">
      <h2 className="sheet-subtitle">{agent.displayName || agent.name}</h2>
      <p>{agent.description || t('tr.ag.noDescription')}</p>
      <p className="form-help">{t('tr.ag.adminOnly')}</p>
    </div>
  )
}

function AgentForm({ agent, client, onSaved, onRemoved }: { agent: AgentDetail; client: AgentsClient; onSaved: () => void; onRemoved: () => void }) {
  const { t } = useI18n()
  const toast = useToast()
  const [fields, setFields] = useState<AgentFields>(() => fieldsOf(agent))
  const [busy, setBusy] = useState(false)
  const [confirming, setConfirming] = useState(false)
  const set = (patch: Partial<AgentFields>) => setFields((f) => ({ ...f, ...patch }))

  const run = async (work: () => Promise<unknown>, done: string, after: () => void) => {
    setBusy(true)
    try {
      await work()
      toast.push(done, 'success')
      after()
    } catch (err) {
      toast.push(t('tr.ag.failed', { message: err instanceof Error ? err.message : '' }), 'error')
    } finally {
      setBusy(false)
    }
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    void run(() => client.save(agent.name, fields), t('tr.ag.saved'), onSaved)
  }

  const input = (key: 'displayName' | 'owner' | 'team', max = 100) => (
    <label>
      <span className="field-label">{t(`tr.ag.${key}`)}</span>
      <input className="field" maxLength={max} value={fields[key]} onChange={(e) => set({ [key]: e.target.value })} />
    </label>
  )

  return (
    <form className="panel" onSubmit={submit} aria-labelledby="agent-form-title">
      <h2 className="panel-title" id="agent-form-title">
        {agent.registered ? t('tr.ag.edit', { name: agent.name }) : t('tr.ag.register', { name: agent.name })}
      </h2>
      <div className="form-grid">
        {input('displayName')}
        {input('owner')}
        {input('team')}
        <label>
          <span className="field-label">{t('tr.ag.status')}</span>
          <select className="field select" value={fields.status} onChange={(e) => set({ status: e.target.value as AgentFields['status'] })}>
            <option value="active">{t('tr.ag.status.active')}</option>
            <option value="retired">{t('tr.ag.status.retired')}</option>
          </select>
        </label>
        <label className="span-all">
          <span className="field-label">{t('tr.ag.description')}</span>
          <textarea className="field" rows={3} maxLength={500} value={fields.description} onChange={(e) => set({ description: e.target.value })} />
        </label>
      </div>
      <div className="form-actions">
        <button type="submit" className="button button-primary" disabled={busy}>
          {t('tr.ag.save')}
        </button>
        {agent.registered && (
          <button type="button" className="button button-danger" disabled={busy} onClick={() => setConfirming(true)}>
            {t('tr.ag.remove')}
          </button>
        )}
      </div>
      <ConfirmDialog
        open={confirming}
        title={t('tr.ag.removeTitle')}
        body={t('tr.ag.removeBody', { name: agent.name })}
        confirmLabel={t('tr.ag.remove')}
        onCancel={() => setConfirming(false)}
        onConfirm={() => {
          setConfirming(false)
          void run(() => client.remove(agent.name), t('tr.ag.removed'), onRemoved)
        }}
      />
    </form>
  )
}
