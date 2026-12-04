import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { Icon } from '@/components/ui/icon'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { useApps, type AttachBuilderBackendInput } from '@/lib/api'

const NEW_BACKEND = '__new__'

interface AddBackendDialogProps {
  open: boolean
  /** True while the request is in flight: the choice is locked. */
  pending: boolean
  onConfirm: (input: AttachBuilderBackendInput) => void
  onCancel: () => void
}

/**
 * Adds a backend to a project that has none (NB-08): a new empty Orbit app, or one of the user's
 * own. The dialog says what is created and that it cannot be undone, because a project keeps its
 * backend once it has one and the versions from before it can no longer be restored.
 */
export function AddBackendDialog({ open, pending, onConfirm, onCancel }: AddBackendDialogProps) {
  const { t } = useTranslation()
  const apps = useApps().data ?? []
  const [choice, setChoice] = useState(NEW_BACKEND)

  // A closed dialog forgets the last choice: the next one starts on "New backend".
  useEffect(() => {
    if (!open) setChoice(NEW_BACKEND)
  }, [open])

  const existing = choice === NEW_BACKEND ? undefined : apps.find((a) => a.id === choice)
  const submit = () => onConfirm(existing ? { mode: 'existing', app_id: existing.id } : { mode: 'new' })

  return (
    <Dialog
      open={open}
      onOpenChange={(o) => {
        if (!o && !pending) onCancel()
      }}
    >
      <DialogContent className="max-w-[460px] gap-0 p-6">
        <DialogHeader className="text-left">
          <div
            className="mb-4 flex h-11 w-11 items-center justify-center rounded-[12px]"
            style={{ background: 'var(--primary-tint)', color: 'var(--primary)' }}
          >
            <Icon name="database" size={20} />
          </div>
          <DialogTitle className="mb-2 text-base font-bold">{t('builder.page.addBackend.title')}</DialogTitle>
          <DialogDescription className="mb-4 text-[13px] leading-relaxed">
            {t('builder.page.addBackend.description')}
          </DialogDescription>
        </DialogHeader>

        <label className="mb-1 text-[12.5px] font-medium" htmlFor="add-backend-choice" style={{ color: 'var(--text-secondary)' }}>
          {t('builder.page.addBackend.choiceLabel')}
        </label>
        <select
          id="add-backend-choice"
          value={choice}
          onChange={(e) => setChoice(e.target.value)}
          disabled={pending}
          className="mb-4 w-full rounded-[8px] border border-[var(--border-strong)] bg-transparent px-2.5 py-2 text-[13px] text-[var(--text-primary)] focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          <option value={NEW_BACKEND}>{t('builder.newSession.backendNew')}</option>
          {apps.length > 0 && (
            <optgroup label={t('home.backendExistingGroup')}>
              {apps.map((app) => (
                <option key={app.id} value={app.id}>
                  {app.name}
                </option>
              ))}
            </optgroup>
          )}
        </select>

        <ul className="mb-4 flex list-disc flex-col gap-1.5 pl-5 text-[12.5px] leading-relaxed" style={{ color: 'var(--text-secondary)' }}>
          <li>{existing ? t('builder.page.addBackend.whatExisting', { name: existing.name }) : t('builder.page.addBackend.whatNew')}</li>
          <li>{t('builder.page.addBackend.whatFiles')}</li>
          <li>{t('builder.page.addBackend.irreversible')}</li>
        </ul>

        <DialogFooter className="flex flex-row gap-2.5 sm:justify-start sm:space-x-0">
          <Button variant="outline" className="flex-1" onClick={onCancel} disabled={pending}>
            {t('builder.page.cancel')}
          </Button>
          <Button className="flex-1 gap-2" onClick={submit} disabled={pending}>
            {pending ? (
              <>
                <Icon name="progress_activity" size={14} className="animate-spin" />
                {t('builder.page.addBackend.adding')}
              </>
            ) : (
              t('builder.page.addBackend.confirm')
            )}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
