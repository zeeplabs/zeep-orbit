import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Icon } from '@/components/ui/icon'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useBuilderRepoName, type BuilderRepoNameReason } from '@/lib/api'

// Wait this long after the last keystroke before asking GitHub: the route is rate limited per user.
const CHECK_DEBOUNCE_MS = 400

// Server `reason` codes of a ?name= check the UI has a message for (anything else reads as 'unknown').
const BLOCKING_REASONS = [
  'empty',
  'too_long',
  'invalid_characters',
  'leading_dot',
  'reserved_name',
  'name_taken',
] as const satisfies readonly BuilderRepoNameReason[]

export type RepoNameCheck =
  | { state: 'empty' }
  | { state: 'checking' }
  | { state: 'ok' }
  /** The name cannot be used: the user must change it. */
  | { state: 'blocked'; reason: (typeof BLOCKING_REASONS)[number] }
  /** GitHub could not be asked (rate limit, outage, setup changed): not a reason to stop the user. */
  | { state: 'unverified' }

function useDebounced<T>(value: T, ms: number): T {
  const [debounced, setDebounced] = useState(value)
  useEffect(() => {
    const id = setTimeout(() => setDebounced(value), ms)
    return () => clearTimeout(id)
  }, [value, ms])
  return debounced
}

/**
 * Validity and availability of a typed repository name (ai-builder-github-sync GHS-01, GHS-03).
 * `known` is the suggestion the server already checked: the name equal to it needs no second
 * request. Only `blocked` stops the user; `unverified` does not, because the server checks the
 * name again when the project is created.
 */
export function useRepoNameCheck(
  name: string,
  enabled: boolean,
  known?: { name: string; available: boolean },
): RepoNameCheck {
  const trimmed = name.trim()
  const debounced = useDebounced(trimmed, CHECK_DEBOUNCE_MS)
  const isKnown = known !== undefined && known.name === trimmed
  const query = useBuilderRepoName('name', debounced, enabled && debounced !== '' && !isKnown)

  if (trimmed === '') return { state: 'empty' }
  if (isKnown) return known.available ? { state: 'ok' } : { state: 'blocked', reason: 'name_taken' }
  if (debounced !== trimmed || query.isLoading) return { state: 'checking' }
  if (query.isError) return { state: 'unverified' }
  const data = query.data
  if (!data) return { state: 'checking' }
  if (data.valid === false || data.available === false) {
    const reason = data.reason ?? ''
    return {
      state: 'blocked',
      reason: (BLOCKING_REASONS as readonly string[]).includes(reason)
        ? (reason as (typeof BLOCKING_REASONS)[number])
        : data.valid === false
          ? 'invalid_characters'
          : 'name_taken',
    }
  }
  return { state: 'ok' }
}

interface RepoNameStepProps {
  org: string
  value: string
  onChange: (value: string) => void
  check: RepoNameCheck
  disabled?: boolean
  /** The suggestion is still being fetched: the field shows it as soon as it arrives. */
  loadingSuggestion?: boolean
}

/**
 * The repository-name step of the new-project dialog: the organization the private repository
 * is created in, the pre-filled editable name, and its availability. The submit button lives in
 * the dialog and reads `check`.
 */
export function RepoNameStep({ org, value, onChange, check, disabled, loadingSuggestion }: RepoNameStepProps) {
  const { t } = useTranslation()
  const trimmed = value.trim()
  const blocked = check.state === 'blocked' || check.state === 'empty'
  const describedBy = 'builder-repo-name-hint builder-repo-name-status'

  return (
    <div className="flex flex-col gap-3">
      <p id="builder-repo-name-hint" className="text-[13px] text-[var(--text-secondary)]">
        {t('builder.newSession.repo.description', { org })}
      </p>
      <div className="flex flex-col gap-1.5">
        <Label htmlFor="builder-repo-name">{t('builder.newSession.repo.label')}</Label>
        <div className="flex items-center gap-2">
          <span className="shrink-0 font-mono text-[13px] text-[var(--text-tertiary)]">{org}/</span>
          <Input
            id="builder-repo-name"
            value={value}
            onChange={(e) => onChange(e.target.value)}
            disabled={disabled}
            autoComplete="off"
            autoCapitalize="off"
            spellCheck={false}
            maxLength={100}
            aria-invalid={blocked ? true : undefined}
            aria-busy={loadingSuggestion || check.state === 'checking'}
            aria-describedby={describedBy}
            className="font-mono"
          />
        </div>
        {/* One live region for every state, so a screen reader hears the change in place. */}
        <p
          id="builder-repo-name-status"
          role={check.state === 'blocked' ? 'alert' : 'status'}
          className="flex min-h-[18px] items-start gap-1.5 text-[12px]"
          style={{
            color:
              check.state === 'blocked'
                ? 'var(--danger)'
                : check.state === 'ok'
                  ? 'var(--success-text)'
                  : check.state === 'unverified'
                    ? 'var(--warning-text)'
                    : 'var(--text-tertiary)',
          }}
        >
          {check.state === 'checking' && (
            <>
              <Icon name="progress_activity" size={14} className="mt-[1px] shrink-0 animate-spin" />
              {t('builder.newSession.repo.checking')}
            </>
          )}
          {check.state === 'ok' && (
            <>
              <Icon name="check_circle" size={14} className="mt-[1px] shrink-0" />
              {t('builder.newSession.repo.available', { org, name: trimmed })}
            </>
          )}
          {check.state === 'blocked' && (
            <>
              <Icon name="error" size={14} className="mt-[1px] shrink-0" />
              {t(`builder.newSession.repo.error.${check.reason}`, { org, name: trimmed })}
            </>
          )}
          {check.state === 'empty' && loadingSuggestion === false && t('builder.newSession.repo.error.empty')}
          {check.state === 'unverified' && (
            <>
              <Icon name="warning" size={14} className="mt-[1px] shrink-0" />
              {t('builder.newSession.repo.unverified')}
            </>
          )}
        </p>
      </div>
    </div>
  )
}
