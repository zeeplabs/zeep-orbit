import { useState } from 'react'
import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { Icon } from '@/components/ui/icon'
import { StatusPill, type StatusTone } from '@/components/patterns/StatusPill'
import { useBuilderGitHubStatus, type BuilderRepo, type BuilderRepoState } from '@/lib/api'
import { formatDateTime } from '@/lib/format'
import { knownCode, safeHttpsUrl } from './builderModel'

// ai-builder-github-sync T24 (GHS-07, GHS-10, GHS-11, GHS-13): where the project's GitHub copy is
// and in what state. The repository actions (retry, create) arrive with the routes of T15.

const STATE_TONE: Record<BuilderRepoState, StatusTone> = {
  synced: 'success',
  pending: 'neutral',
  failed: 'danger',
  diverged: 'warning',
  off: 'neutral',
}

/** `reason` codes of a repository row the UI has a message for (githubsync.Reason* and repo_name_taken). */
const REPO_REASONS = [
  'github_unavailable',
  'rate_limited',
  'permission',
  'repo_not_found',
  'tree_too_large',
  'remote_moved',
  'repo_name_taken',
] as const

/** Where the integration settings live; the page is superadmin only, others are told to ask. */
const INTEGRATION_PATH = '/integracoes/github'

// Dismissing the "saved in Orbit only" notice lasts for the browser session (GHS-07): it comes back
// in the next one. Storage can be missing or throw (private window), so every access is guarded.
const NOTICE_DISMISSED_KEY = 'orbit.builder.repoNotice.dismissed'

function readDismissed(): boolean {
  try {
    return window.sessionStorage.getItem(NOTICE_DISMISSED_KEY) === '1'
  } catch {
    return false
  }
}

function writeDismissed(): void {
  try {
    window.sessionStorage.setItem(NOTICE_DISMISSED_KEY, '1')
  } catch {
    // The notice is just dismissed for this render.
  }
}

/** owner/name linked to the repository, with the sync state and the last sync time. */
export function RepoChip({ repo }: { repo: BuilderRepo }) {
  const { t } = useTranslation()
  const url = safeHttpsUrl(repo.html_url)
  const label = `${repo.owner}/${repo.name}`

  return (
    <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-1" data-testid="repo-chip">
      <Icon name="code" size={14} style={{ color: 'var(--text-tertiary)' }} />
      {url ? (
        <a
          href={url}
          target="_blank"
          rel="noreferrer"
          className="inline-flex items-center gap-1 font-mono text-[12px] underline-offset-2 hover:underline"
          style={{ color: 'var(--primary-text)' }}
        >
          {label}
          <Icon name="open_in_new" size={12} />
          <span className="sr-only">{t('builder.page.repo.openOnGithub')}</span>
        </a>
      ) : (
        <span className="font-mono text-[12px]" style={{ color: 'var(--text-secondary)' }}>
          {label}
        </span>
      )}
      <StatusPill label={t(`builder.page.repo.state.${repo.state}`)} tone={STATE_TONE[repo.state]} />
      {repo.state !== 'off' && repo.synced_at && (
        <span className="text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
          {t('builder.page.repo.lastSync', { when: formatDateTime(repo.synced_at) })}
        </span>
      )}
    </span>
  )
}

interface RepoNoticesProps {
  repo: BuilderRepo | null
  archived: boolean
}

/**
 * The explanations below the header: `failed` and `diverged` say what happened and that the
 * project is safe in Orbit, and a project with no repository because GitHub is not set up says it
 * is saved in Orbit only (persistent, dismissible per browser session, never blocking).
 */
export function RepoNotices({ repo, archived }: RepoNoticesProps) {
  const { t } = useTranslation()
  const status = useBuilderGitHubStatus()
  const [dismissed, setDismissed] = useState(readDismissed)

  const notices: React.ReactNode[] = []

  if (repo?.state === 'failed') {
    const code = knownCode(repo.reason, REPO_REASONS, 'unknown')
    notices.push(
      <Notice key="failed" tone="danger" icon="error" role="alert">
        {t('builder.page.repo.failed')} {t(`builder.page.repo.reason.${code}`)}
      </Notice>,
    )
  }

  if (repo?.state === 'diverged') {
    notices.push(
      <Notice key="diverged" tone="warning" icon="warning" role="alert">
        {t('builder.page.repo.diverged')}
      </Notice>,
    )
  }

  // No repository and none is coming: GitHub is not set up (or the administrator turned the sync
  // off). Only said once the status is known, so it never flashes while loading.
  if (!repo && !archived && status.data && !status.data.eligible && !dismissed) {
    const reason = status.data.reason === 'ok' ? 'github_not_configured' : status.data.reason
    notices.push(
      <Notice
        key="orbit-only"
        tone="neutral"
        icon="cloud_off"
        role="status"
        onDismiss={() => {
          writeDismissed()
          setDismissed(true)
        }}
        dismissLabel={t('builder.page.repo.dismiss')}
      >
        {t(`builder.page.repo.orbitOnly.${reason}`)}{' '}
        {status.data.can_configure ? (
          <Link to={INTEGRATION_PATH} className="underline underline-offset-2" style={{ color: 'var(--primary-text)' }}>
            {t('builder.page.repo.configureLink')}
          </Link>
        ) : (
          t('builder.page.repo.askAdmin')
        )}
      </Notice>,
    )
  }

  if (notices.length === 0) return null
  return <div className="mb-4 flex flex-col gap-2">{notices}</div>
}

const NOTICE_COLORS: Record<'danger' | 'warning' | 'neutral', { bg: string; fg: string }> = {
  danger: { bg: 'var(--danger-tint)', fg: 'var(--danger-text)' },
  warning: { bg: 'var(--warning-tint)', fg: 'var(--warning-text)' },
  neutral: { bg: 'var(--hover-surface)', fg: 'var(--text-secondary)' },
}

interface NoticeProps {
  tone: keyof typeof NOTICE_COLORS
  icon: string
  role: 'alert' | 'status'
  children: React.ReactNode
  onDismiss?: () => void
  dismissLabel?: string
}

function Notice({ tone, icon, role, children, onDismiss, dismissLabel }: NoticeProps) {
  const { bg, fg } = NOTICE_COLORS[tone]
  return (
    <div
      role={role}
      className="flex items-start gap-2 rounded-[10px] px-3 py-2 text-[13px]"
      style={{ background: bg, color: fg }}
    >
      <Icon name={icon} size={16} className="mt-[1px] shrink-0" />
      <span className="min-w-0 flex-1">{children}</span>
      {onDismiss && (
        <button
          type="button"
          onClick={onDismiss}
          aria-label={dismissLabel}
          className="shrink-0 rounded focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <Icon name="close" size={16} />
        </button>
      )}
    </div>
  )
}
