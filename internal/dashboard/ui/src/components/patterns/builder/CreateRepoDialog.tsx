import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { RepoNameStep, useRepoNameCheck } from '@/components/patterns/RepoNameStep'
import { useBuilderRepoName } from '@/lib/api'

interface CreateRepoDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  /** The GitHub organization the repository is created in. */
  org: string
  /** The project title: the suggestion comes from it. */
  title: string
  /**
   * The name a failed creation recorded (the user chose it in the new-project dialog). Empty when
   * there is none or when that name was the taken one: the suggestion from the title is used.
   */
  recordedName: string
  /**
   * The project already has a repository this makes a new one for: `diverged` (its first copy found
   * changes made outside Orbit) or `gone` (it was deleted on GitHub). null for a first repository.
   */
  replacing: 'diverged' | 'gone' | null
  pending: boolean
  /** Localized text of the last refusal, empty when there is none. */
  errorText: string
  onSubmit: (name: string) => void
}

/**
 * The name step of "Create GitHub repository" (ai-builder-github-sync GHS-11). The header button
 * used to send no name, so a project whose title slug was taken failed with `repo_name_taken` on
 * every click: here the user sees the suggestion, whether it is free, and can type another name.
 * Mounted only while open, so the field starts from the suggestion on every open.
 */
export function CreateRepoDialog(props: CreateRepoDialogProps) {
  const { open, onOpenChange, pending } = props
  return (
    <Dialog open={open} onOpenChange={(next) => !pending && onOpenChange(next)}>
      {open && <CreateRepoForm {...props} />}
    </Dialog>
  )
}

function CreateRepoForm({ onOpenChange, org, title, recordedName, replacing, pending, errorText, onSubmit }: CreateRepoDialogProps) {
  const { t } = useTranslation()
  const [typed, setTyped] = useState<string | null>(null)

  const suggestionQuery = useBuilderRepoName('title', title, recordedName === '')
  const suggestion = recordedName || (suggestionQuery.data?.suggestion ?? '')
  const name = typed ?? suggestion
  const known =
    recordedName !== '' || suggestionQuery.data?.available === undefined
      ? undefined
      : { name: suggestion, available: suggestionQuery.data.available }
  const check = useRepoNameCheck(name, true, known)
  const waiting = recordedName === '' && suggestionQuery.isLoading && typed === null
  const blocked = check.state === 'blocked' || check.state === 'empty' || check.state === 'checking' || waiting

  const submit = (e: React.FormEvent) => {
    e.preventDefault()
    if (blocked || pending) return
    onSubmit(name.trim())
  }

  return (
    <DialogContent>
      <form onSubmit={submit} noValidate className="flex flex-col gap-4">
        <DialogHeader>
          <DialogTitle>{t('builder.page.repo.createDialog.title')}</DialogTitle>
          <DialogDescription>
            {replacing === 'diverged' && t('builder.page.repo.createDialog.replacing')}
            {replacing === 'gone' && t('builder.page.repo.createDialog.replacingGone')}
            {replacing === null && t('builder.page.repo.createDialog.description')}
          </DialogDescription>
        </DialogHeader>
        <RepoNameStep org={org} value={name} onChange={setTyped} check={check} disabled={pending} loadingSuggestion={waiting} />
        {errorText && (
          <p role="alert" className="text-[12px]" style={{ color: 'var(--danger-text)' }}>
            {errorText}
          </p>
        )}
        <DialogFooter>
          <Button type="button" variant="outline" onClick={() => onOpenChange(false)} disabled={pending}>
            {t('builder.page.repo.createDialog.cancel')}
          </Button>
          <Button type="submit" disabled={blocked || pending} aria-busy={pending}>
            {pending ? t('builder.page.repo.action.creating') : t('builder.page.repo.createDialog.confirm')}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  )
}
