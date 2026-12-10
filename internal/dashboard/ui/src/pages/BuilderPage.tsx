import { useMemo, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { useQueryClient } from '@tanstack/react-query'
import { PageHeader } from '@/components/patterns/PageHeader'
import { ConfirmDialog } from '@/components/patterns/ConfirmDialog'
import { EmptyState, ErrorState } from '@/components/patterns/states'
import { Skeleton } from '@/components/ui/skeleton'
import { Icon } from '@/components/ui/icon'
import { NetworkIsolationBanner } from '@/components/patterns/builder/NetworkIsolationBanner'
import { BriefButton } from '@/components/patterns/builder/BriefDrawer'
import { ChatPanel } from '@/components/patterns/builder/ChatPanel'
import { AddBackendDialog } from '@/components/patterns/builder/AddBackendDialog'
import { BackendLink } from '@/components/patterns/builder/BackendLink'
import { PreviewPanel } from '@/components/patterns/builder/PreviewPanel'
import { ProjectTitleField } from '@/components/patterns/builder/ProjectTitleField'
import { RepoActions, RepoChip, RepoNotices } from '@/components/patterns/builder/RepoStatus'
import { SessionActions } from '@/components/patterns/builder/SessionActions'
import { SessionUsageStrip } from '@/components/patterns/builder/UsageSummary'
import { usePlanAfterAttach } from '@/components/patterns/builder/usePlanAfterAttach'
import {
  buildTurnViews,
  knownCode,
  latestPublishEvent,
  pendingProposal,
  proposalCardKind,
  summarizeBuild,
  UNAVAILABLE_REASONS,
} from '@/components/patterns/builder/builderModel'
import {
  builderKeys,
  classifyBuilderError,
  isBuilderSessionActive,
  useAttachBuilderBackend,
  useBuilderEvents,
  useBuilderSession,
  useBuilderSessionUsage,
  useBuilderStatus,
  useRenameBuilderSession,
  useRevertBuilderSession,
  type BuilderEvent,
} from '@/lib/api'

const NO_EVENTS: BuilderEvent[] = []

// BuilderPage — ai-frontend-builder T36 (chat, activity timeline, proposal card) and T37
// (sandboxed preview, restore, publish, download). All server state comes from the T33 hooks;
// this page owns no fetching of its own.
export default function BuilderPage() {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const qc = useQueryClient()
  const { sessionId = '' } = useParams()

  const sessionQuery = useBuilderSession(sessionId)
  const eventsQuery = useBuilderEvents(sessionId)
  const usageQuery = useBuilderSessionUsage(sessionId)
  const statusQuery = useBuilderStatus()
  const revert = useRevertBuilderSession(sessionId)
  const rename = useRenameBuilderSession(sessionId)
  const attach = useAttachBuilderBackend(sessionId)
  const [restoreSeq, setRestoreSeq] = useState<number | null>(null)
  const [addBackendOpen, setAddBackendOpen] = useState(false)

  const session = sessionQuery.data
  const planAfterAttach = usePlanAfterAttach(sessionId, session, statusQuery.data?.planning_mode ?? '')
  const events = eventsQuery.data?.events ?? NO_EVENTS

  const turnViews = useMemo(() => (session ? buildTurnViews(session.turns, events) : []), [session, events])
  const build = useMemo(() => summarizeBuild(events), [events])
  const publishEvent = useMemo(() => latestPublishEvent(events), [events])

  if (!sessionId) {
    return <NotFound onBack={() => navigate('/projetos')} />
  }

  if (sessionQuery.isLoading) {
    return (
      <div className="flex flex-col gap-4" aria-busy="true" aria-label={t('builder.page.loading')}>
        <Skeleton className="h-9 w-72" />
        <div className="grid gap-4 lg:grid-cols-[minmax(340px,440px)_minmax(0,1fr)]">
          <Skeleton className="h-[60vh] w-full" />
          <Skeleton className="h-[60vh] w-full" />
        </div>
      </div>
    )
  }

  if (sessionQuery.isError || !session) {
    const kind = classifyBuilderError(sessionQuery.error).kind
    if (kind === 'not_found' || kind === 'forbidden') {
      return <NotFound onBack={() => navigate('/projetos')} />
    }
    if (kind === 'not_configured' || kind === 'unavailable') {
      return (
        <ErrorState
          icon="smart_toy"
          title={t('builder.page.unavailableTitle')}
          description={t(kind === 'not_configured' ? 'builder.page.unavailable.not_configured' : 'builder.page.unavailable.unknown')}
          action={{ label: t('builder.page.back'), onClick: () => navigate('/projetos') }}
        />
      )
    }
    return (
      <ErrorState
        title={t('builder.page.loadErrorTitle')}
        description={t('builder.page.loadErrorDesc')}
        action={{ label: t('builder.page.retry'), onClick: () => void sessionQuery.refetch() }}
      />
    )
  }

  const active = isBuilderSessionActive(session)
  const archived = session.status === 'archived'
  const unavailableReason =
    statusQuery.data && !statusQuery.data.available ? statusQuery.data.reason : null
  const unavailable = unavailableReason !== null
  const unavailableText = unavailable
    ? t(`builder.page.unavailable.${knownCode(unavailableReason, UNAVAILABLE_REASONS, 'unknown')}`)
    : null

  let blockedReason: string | null = null
  if (archived) blockedReason = t('builder.page.chat.disabledArchived')
  else if (unavailableText) blockedReason = unavailableText
  else if (active) blockedReason = t('builder.page.chat.disabledRunning')
  else if (session.status === 'awaiting_confirmation') {
    const pending = pendingProposal(session.turns)
    const kind = pending ? proposalCardKind(pending) : 'backend'
    blockedReason = t(
      kind === 'questions'
        ? 'builder.page.chat.disabledQuestions'
        : kind === 'plan'
          ? 'builder.page.chat.disabledPlan'
          : 'builder.page.chat.disabledAwaiting',
    )
  }

  const actionsDisabled = archived || unavailable

  // Adding a backend (NB-08): only a project with none, made from the built-in template. A running
  // turn blocks it (one turn at a time); a pending plan or question card does not, because the
  // server ends the card in the same step.
  const canAddBackend = session.backend_origin === 'none' && session.backend_app_id === null && session.template_kind === 'default'
  const closeAddBackend = () => setAddBackendOpen(false)
  const confirmAddBackend = (input: Parameters<typeof attach.mutate>[0]) =>
    attach.mutate(input, {
      onSuccess: () => {
        planAfterAttach.arm()
        closeAddBackend()
      },
      // A 409 means another tab got there first: the session was refreshed, so just close.
      onError: (error) => {
        if (classifyBuilderError(error).kind !== 'other') closeAddBackend()
      },
    })

  const closeRestore = () => setRestoreSeq(null)
  const confirmRestore = () => {
    if (restoreSeq === null) return
    revert.mutate(restoreSeq, {
      onSuccess: closeRestore,
      onError: (error) => {
        closeRestore()
        // 409: a turn started elsewhere (another tab). Resync instead of showing a stale screen.
        if (classifyBuilderError(error).kind === 'turn_active') {
          void qc.invalidateQueries({ queryKey: builderKeys.session(sessionId) })
          void qc.invalidateQueries({ queryKey: builderKeys.events(sessionId) })
        }
      },
    })
  }

  return (
    <div className="flex flex-col p-6 max-md:p-4 lg:h-[calc(100vh-3.5rem)]">
      <PageHeader
        className="mb-4 lg:flex-nowrap"
        title={
          <ProjectTitleField
            value={session.title || t('builder.page.untitled')}
            onSave={(next) => rename.mutate(next)}
            saving={rename.isPending}
          />
        }
        subtitle={
          <span className="flex flex-wrap items-center gap-x-4 gap-y-1">
            <Link
              to="/projetos"
              className="inline-flex items-center gap-1 underline-offset-2 hover:underline"
              style={{ color: 'var(--text-secondary)' }}
            >
              <Icon name="arrow_back" size={14} />
              {t('builder.page.back')}
            </Link>
            <BackendLink
              backendAppId={session.backend_app_id}
              onAdd={canAddBackend ? () => setAddBackendOpen(true) : undefined}
              addDisabled={archived || unavailable || active}
            />
            {session.backend_origin === 'builder' && (
              <span className="inline-flex items-center gap-1" style={{ color: 'var(--text-tertiary)' }}>
                <Icon name="auto_awesome" size={14} />
                {t('builder.page.backendCreated')}
              </span>
            )}
            {session.repo && <RepoChip repo={session.repo} />}
            <RepoActions
              sessionId={sessionId}
              title={session.title}
              repo={session.repo}
              archived={archived}
              published={session.frontend_app_id !== null || session.published_sha !== ''}
              phase={session.phase}
            />
          </span>
        }
        actions={
          <SessionActions
            sessionId={sessionId}
            session={session}
            active={active}
            build={build}
            publishEvent={publishEvent}
            unavailable={unavailable}
            leading={<BriefButton sessionId={sessionId} session={session} />}
          />
        }
      />

      <NetworkIsolationBanner state={statusQuery.data?.network_isolation} />

      {(archived || unavailableText) && (
        <div
          role="status"
          className="mb-4 flex items-start gap-2 rounded-[10px] px-3 py-2 text-[13px]"
          style={{ background: 'var(--warning-tint)', color: 'var(--warning-text)' }}
        >
          <Icon name={archived ? 'inventory_2' : 'cloud_off'} size={16} className="mt-[1px] shrink-0" />
          <span>{archived ? t('builder.page.archivedNotice') : unavailableText}</span>
        </div>
      )}

      <RepoNotices repo={session.repo} archived={archived} phase={session.phase} />

      {eventsQuery.isError && (
        <div
          role="alert"
          className="mb-4 flex flex-wrap items-center gap-2 rounded-[10px] px-3 py-2 text-[13px]"
          style={{ background: 'var(--danger-tint)', color: 'var(--danger-text)' }}
        >
          <Icon name="error" size={16} />
          <span>{t('builder.page.eventsError')}</span>
          <button
            type="button"
            onClick={() => void eventsQuery.refetch()}
            className="underline underline-offset-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            {t('builder.page.retry')}
          </button>
        </div>
      )}

      <SessionUsageStrip usage={usageQuery.data} />

      <div className="grid min-h-0 flex-1 gap-4 lg:grid-cols-[minmax(340px,440px)_minmax(0,1fr)]">
        <div className="h-[70vh] min-h-[420px] lg:h-auto lg:min-h-0">
          <ChatPanel
            sessionId={sessionId}
            session={session}
            turnViews={turnViews}
            usage={usageQuery.data}
            active={active}
            blockedReason={blockedReason}
            actionsDisabled={actionsDisabled}
            planningMode={statusQuery.data?.planning_mode ?? ''}
            onRestore={setRestoreSeq}
            onAddBackend={canAddBackend && !active ? () => setAddBackendOpen(true) : undefined}
          />
        </div>
        <div className="min-h-0 lg:h-auto">
          <PreviewPanel
            sessionId={sessionId}
            archived={archived}
            build={build}
            eventsLoading={eventsQuery.isLoading}
          />
        </div>
      </div>

      <AddBackendDialog
        open={addBackendOpen}
        pending={attach.isPending}
        onConfirm={confirmAddBackend}
        onCancel={closeAddBackend}
      />

      <ConfirmDialog
        open={restoreSeq !== null}
        title={t('builder.page.restore.title')}
        message={t(restoreSeq === 0 ? 'builder.page.restore.templateMessage' : 'builder.page.restore.message', {
          seq: restoreSeq ?? 0,
        })}
        confirmLabel={t(revert.isPending ? 'builder.page.restore.restoring' : 'builder.page.restore.confirm')}
        cancelLabel={t('builder.page.cancel')}
        icon="history"
        loading={revert.isPending}
        onConfirm={confirmRestore}
        onCancel={closeRestore}
      />
    </div>
  )
}

function NotFound({ onBack }: { onBack: () => void }) {
  const { t } = useTranslation()
  return (
    <EmptyState
      icon="search_off"
      title={t('builder.page.notFoundTitle')}
      description={t('builder.page.notFoundDesc')}
      action={{ label: t('builder.page.back'), onClick: onBack }}
    />
  )
}
