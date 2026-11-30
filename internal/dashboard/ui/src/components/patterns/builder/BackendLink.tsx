import { Link } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { Icon } from '@/components/ui/icon'

/**
 * The backend part of the builder header: a link to the backend app, or, for a project with no
 * backend (a site), a note that says so and the way to add one (NB-08): a button that opens the
 * "Add a backend" dialog. `onAdd` is undefined when adding is not possible now (archived project,
 * builder unavailable, a turn running): the button is then disabled.
 */
export function BackendLink({
  backendAppId,
  onAdd,
  addDisabled = false,
}: {
  backendAppId: string | null
  onAdd?: () => void
  addDisabled?: boolean
}) {
  const { t } = useTranslation()
  if (backendAppId) {
    return (
      <Link
        to={`/apps/${encodeURIComponent(backendAppId)}`}
        className="inline-flex items-center gap-1 underline-offset-2 hover:underline"
        style={{ color: 'var(--text-secondary)' }}
      >
        <Icon name="database" size={14} />
        {t('builder.page.backendApp')}
      </Link>
    )
  }
  return (
    <span className="inline-flex flex-wrap items-center gap-x-2" style={{ color: 'var(--text-tertiary)' }}>
      <span className="inline-flex items-center gap-1">
        <Icon name="web" size={14} />
        {t('builder.page.noBackend')}
      </span>
      <span>{t('builder.page.noBackendNeedData')}</span>
      <button
        type="button"
        onClick={onAdd}
        disabled={!onAdd || addDisabled}
        className="underline underline-offset-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:cursor-not-allowed disabled:no-underline disabled:opacity-50"
        style={{ color: 'var(--text-secondary)' }}
      >
        {t('builder.page.addBackend.button')}
      </button>
    </span>
  )
}
