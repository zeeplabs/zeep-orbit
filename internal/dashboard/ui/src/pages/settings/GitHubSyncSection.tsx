import { useTranslation } from 'react-i18next'
import { Switch } from '@/components/ui/switch'
import { useBuilderSettings, useUpdateBuilderSettings } from '@/lib/api'

/**
 * The `github_sync` operator setting (ai-builder-github-sync GHS-17): whether AI Builder
 * projects get a private repository in the connected organization and have every turn
 * mirrored there. Superadmin only: the page that renders it is already gated, and the route
 * answers 403 to anyone else. A failed save toasts through useUpdateBuilderSettings.
 */
export function GitHubSyncSection() {
  const { t } = useTranslation()
  const settings = useBuilderSettings()
  const update = useUpdateBuilderSettings()

  // Nothing to show until the stored value is known: a switch that guesses 'auto' would
  // flash the wrong state for an installation that turned it off.
  if (!settings.data) return null

  const enabled = settings.data.github_sync !== 'off'

  return (
    <section
      aria-labelledby="gh-sync-title"
      className="flex flex-col gap-3 rounded-[14px] border p-6"
      style={{ background: 'var(--surface)', borderColor: 'var(--border)' }}
    >
      <div className="flex items-start justify-between gap-4">
        <div className="min-w-0">
          <h3 id="gh-sync-title" className="text-[15px] font-bold" style={{ color: 'var(--text-primary)' }}>
            {t('github.sync.title')}
          </h3>
          <p id="gh-sync-desc" className="mt-0.5 text-[12px]" style={{ color: 'var(--text-secondary)' }}>
            {t('github.sync.description')}
          </p>
        </div>
        <div className="flex shrink-0 items-center gap-2">
          <Switch
            checked={enabled}
            disabled={update.isPending}
            onCheckedChange={(checked) => update.mutate({ github_sync: checked ? 'auto' : 'off' })}
            aria-labelledby="gh-sync-title"
            aria-describedby={enabled ? 'gh-sync-desc' : 'gh-sync-desc gh-sync-note'}
          />
          <span
            className="text-[12px] font-medium"
            style={{ color: enabled ? 'var(--success)' : 'var(--text-tertiary)' }}
          >
            {enabled ? t('github.sync.on') : t('github.sync.off')}
          </span>
        </div>
      </div>
      {!enabled && (
        <p id="gh-sync-note" className="text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
          {t('github.sync.noteOff')}
        </p>
      )}
    </section>
  )
}
