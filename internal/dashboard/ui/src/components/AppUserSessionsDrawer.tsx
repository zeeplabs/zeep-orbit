import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { useAppUserSessions, useRevokeAppUserSession, type AppUserSession } from '@/lib/api'
import { ConfirmDialog, EmptyState, ErrorState, FormDrawer, LoadingState } from '@/components/patterns'
import { Button } from '@/components/ui/button'
import { Icon } from '@/components/ui/icon'
import { formatDateTime } from '@/lib/format'

export default function AppUserSessionsDrawer({ appId, userId, email, onClose }: {
  appId: string
  userId: string
  email: string
  onClose: () => void
}) {
  const { t } = useTranslation()
  const { data: sessions, isLoading, error, refetch } = useAppUserSessions(appId, userId)
  const revoke = useRevokeAppUserSession(appId, userId)
  const [revoking, setRevoking] = useState<AppUserSession | null>(null)

  const label = (s: AppUserSession) => s.name || t('appUsers.sessions.unnamed')

  return (
    <FormDrawer open onOpenChange={(open) => { if (!open) onClose() }} title={t('appUsers.sessions.title')} description={email}>
      {isLoading ? (
        <LoadingState rows={3} />
      ) : error ? (
        <ErrorState title={t('appUsers.sessions.loadError')} description={error.message} action={{ label: t('realtime.retry'), onClick: () => void refetch() }} />
      ) : !sessions?.length ? (
        <EmptyState icon="devices" title={t('appUsers.sessions.empty')} />
      ) : (
        <ul className="flex flex-col divide-y divide-[var(--border)]">
          {sessions.map((s) => (
            <li key={s.id} className="flex items-center justify-between gap-3 py-3">
              <div className="min-w-0">
                <p className="text-[13px] font-bold [overflow-wrap:anywhere]">{label(s)}</p>
                <p className="text-[12px] text-[var(--text-secondary)]">
                  {t('appUsers.sessions.lastUsed', { date: formatDateTime(s.last_used_at) })}
                </p>
              </div>
              <Button variant="outline" size="icon" aria-label={t('appUsers.sessions.revokeNamed', { name: label(s) })} onClick={() => setRevoking(s)}>
                <Icon name="logout" size={14} />
              </Button>
            </li>
          ))}
        </ul>
      )}
      <ConfirmDialog
        open={!!revoking}
        destructive
        title={t('appUsers.sessions.revokeTitle')}
        message={t('appUsers.sessions.revokeMessage')}
        confirmLabel={t('appUsers.sessions.revoke')}
        cancelLabel={t('realtime.cancel')}
        loading={revoke.isPending}
        onConfirm={() => { if (revoking) revoke.mutate(revoking.id, { onSettled: () => setRevoking(null) }) }}
        onCancel={() => setRevoking(null)}
      />
    </FormDrawer>
  )
}
