import { useRef } from 'react'
import { useI18n } from '../../lib/i18n/I18nContext'
import {
  EMPTY_ROW,
  FIELD_ALIASES,
  MAX_PREDICATES,
  PREDICATE_OPS,
  predicateOf,
  predicateProblem,
  withOp,
  type PredicateOp,
  type PredicateRow,
} from '../../lib/rules'

interface PredicateEditorProps {
  rows: PredicateRow[]
  /** True once the person has tried to save. */
  showProblems: boolean
  onChange: (rows: PredicateRow[]) => void
}

/** A rule's payload conditions, one per row. */
export function PredicateEditor({ rows, showProblems, onChange }: PredicateEditorProps) {
  const { t } = useI18n()
  const section = useRef<HTMLFieldSetElement>(null)
  const addButton = useRef<HTMLButtonElement>(null)
  const set = (index: number, row: PredicateRow) => onChange(rows.map((r, i) => (i === index ? row : r)))

  const add = () => {
    onChange([...rows, EMPTY_ROW])
    // Move to the new row once it is on screen.
    requestAnimationFrame(() => section.current?.querySelector<HTMLInputElement>('.predicate-row:last-of-type input')?.focus())
  }
  const remove = (index: number) => {
    onChange(rows.filter((_, i) => i !== index))
    addButton.current?.focus()
  }

  return (
    <fieldset className="form-section" ref={section}>
      <legend>{t('rules.predicate.title')}</legend>
      <p className="form-help">{t('rules.predicate.help')}</p>
      <datalist id="predicate-fields">
        {FIELD_ALIASES.map((alias) => (
          <option key={alias} value={alias} />
        ))}
      </datalist>
      {rows.map((row, i) => {
        const problem = showProblems ? predicateProblem(predicateOf(row)) : null
        const errorId = `predicate-${i}-error`
        const invalid = (on: boolean) => ({ 'aria-invalid': on, 'aria-describedby': on ? errorId : undefined })
        return (
          <fieldset className="form-section form-grid predicate-row" key={i}>
            <legend>{t('rules.predicate.legend', { n: i + 1 })}</legend>
            <label>
              <span className="field-label">{t('rules.predicate.field')}</span>
              <input
                className="field"
                value={row.field}
                list="predicate-fields"
                placeholder="severity"
                autoCapitalize="none"
                autoCorrect="off"
                spellCheck={false}
                {...invalid(problem === 'field')}
                onChange={(e) => set(i, { ...row, field: e.target.value })}
              />
            </label>
            <label>
              <span className="field-label">{t('rules.predicate.op')}</span>
              <select className="field select" value={row.op} onChange={(e) => set(i, withOp(row, e.target.value as PredicateOp))}>
                {PREDICATE_OPS.map((op) => (
                  <option key={op} value={op}>
                    {t(`rules.predicate.op.${op}`)}
                  </option>
                ))}
              </select>
            </label>
            <label>
              <span className="field-label">{t('rules.predicate.value')}</span>
              {row.op === 'exists' ? (
                <select className="field select" value={row.value} onChange={(e) => set(i, { ...row, value: e.target.value })}>
                  <option value="true">{t('rules.predicate.present')}</option>
                  <option value="false">{t('rules.predicate.missing')}</option>
                </select>
              ) : (
                <input
                  className="field"
                  value={row.value}
                  autoCapitalize="none"
                  autoCorrect="off"
                  spellCheck={false}
                  {...invalid(problem !== null && problem !== 'field')}
                  onChange={(e) => set(i, { ...row, value: e.target.value })}
                />
              )}
            </label>
            <button type="button" className="button predicate-remove" aria-label={t('rules.predicate.remove', { n: i + 1 })} onClick={() => remove(i)}>
              {t('rules.predicate.removeShort')}
            </button>
            {problem && (
              <span className="field-error span-all" id={errorId} role="alert">
                {t(`rules.predicate.problem.${problem}`)}
              </span>
            )}
          </fieldset>
        )
      })}
      <div className="form-actions">
        <button type="button" className="button" ref={addButton} disabled={rows.length >= MAX_PREDICATES} onClick={add}>
          {t('rules.predicate.add')}
        </button>
      </div>
      {rows.length >= MAX_PREDICATES && <p className="form-help">{t('rules.predicate.full', { max: MAX_PREDICATES })}</p>}
    </fieldset>
  )
}
