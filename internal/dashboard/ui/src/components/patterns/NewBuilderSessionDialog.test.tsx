import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import type { BuilderGitHubStatus, BuilderRepoNameResult } from '@/lib/api'

// New-project dialog with the repository-name step (ai-builder-github-sync GHS-01, GHS-03, GHS-05).
// The server hooks answer fixed values; what is under test is when the step appears, what the
// user sees for each answer, and that nothing is sent until the final submit.
const eligibleStatus: BuilderGitHubStatus = {
  eligible: true,
  reason: 'ok',
  org: 'acme-org',
  deploy_configured: true,
  can_configure: true,
}
const notEligibleStatus: BuilderGitHubStatus = {
  ...eligibleStatus,
  eligible: false,
  reason: 'github_not_configured',
  org: '',
}

let status: { data: BuilderGitHubStatus | undefined; isLoading: boolean }
const mutate = vi.fn()
const repoNameCalls: Array<[string, string, boolean]> = []

// A name per behaviour the server can answer with.
function answerFor(kind: string, value: string): { data?: BuilderRepoNameResult; isError?: boolean } {
  if (kind === 'title') {
    return { data: { suggestion: value ? value.toLowerCase().replace(/\s+/g, '-') : 'orbit-project', available: true } }
  }
  if (value === 'taken-name') return { data: { valid: true, available: false, reason: 'name_taken' } }
  if (value === 'bad name!') return { data: { valid: false, available: false, reason: 'invalid_characters' } }
  if (value === 'github-down') return { isError: true }
  return { data: { valid: true, available: true, reason: '' } }
}

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useBuilderGitHubStatus: () => status,
  useBuilderTemplates: () => ({
    data: [{ kind: 'default', id: '', name: 'Default', framework: 'react' }],
    isLoading: false,
    isError: false,
  }),
  useCreateBuilderSession: () => ({ mutate, isPending: false }),
  useBuilderRepoName: (kind: string, value: string, enabled: boolean) => {
    repoNameCalls.push([kind, value, enabled])
    if (!enabled) return { data: undefined, isLoading: false, isError: false }
    const a = answerFor(kind, value)
    return { data: a.data, isLoading: false, isError: a.isError ?? false }
  },
}))

import { NewBuilderSessionDialog } from './NewBuilderSessionDialog'

function setup() {
  const onOpenChange = vi.fn()
  render(
    <MemoryRouter>
      <NewBuilderSessionDialog open onOpenChange={onOpenChange} apps={[]} />
    </MemoryRouter>,
  )
  return { onOpenChange, user: userEvent.setup() }
}

const submit = () => screen.getByRole('button', { name: /^(Start building|Continue)$/ })

beforeEach(() => {
  status = { data: eligibleStatus, isLoading: false }
  mutate.mockReset()
  repoNameCalls.length = 0
})

describe('New project dialog: repository name step', () => {
  test('not eligible: no step, the dialog behaves as today and sends no repository name', async () => {
    status = { data: notEligibleStatus, isLoading: false }
    const { user } = setup()
    expect(screen.queryByText('Continue')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Start building' }))
    expect(mutate).toHaveBeenCalledOnce()
    expect(mutate.mock.calls[0][0]).not.toHaveProperty('github_repo_name')
    expect(screen.queryByLabelText('Repository name')).not.toBeInTheDocument()
  })

  test('while the status loads the button waits instead of skipping the step', () => {
    status = { data: undefined, isLoading: true }
    setup()
    expect(screen.getByRole('button', { name: 'Start building' })).toBeDisabled()
  })

  test('if the status cannot be read the dialog still works as before', async () => {
    status = { data: undefined, isLoading: false }
    const { user } = setup()
    await user.click(screen.getByRole('button', { name: 'Start building' }))
    expect(mutate).toHaveBeenCalledOnce()
  })

  test('eligible: Continue opens the step with the organization and the suggestion, and sends nothing', async () => {
    const { user } = setup()
    await user.type(screen.getByLabelText('Title (optional)'), 'My Clinic')
    await user.click(submit())

    expect(mutate).not.toHaveBeenCalled()
    expect(screen.getByText(/private repository in acme-org/)).toBeInTheDocument()
    expect(screen.getByLabelText('Repository name')).toHaveValue('my-clinic')
    // The suggestion is asked for the title the user typed.
    expect(repoNameCalls).toContainEqual(['title', 'My Clinic', true])
    expect(await screen.findByText('acme-org/my-clinic is available.')).toBeInTheDocument()
  })

  test('confirming creates the project with the shown name', async () => {
    const { user } = setup()
    await user.type(screen.getByLabelText('Title (optional)'), 'My Clinic')
    await user.click(submit())
    await screen.findByText('acme-org/my-clinic is available.')

    await user.click(screen.getByRole('button', { name: 'Start building' }))
    expect(mutate).toHaveBeenCalledOnce()
    expect(mutate.mock.calls[0][0]).toMatchObject({ title: 'My Clinic', github_repo_name: 'my-clinic' })
  })

  test('an edited name is checked after the pause and sent as typed', async () => {
    const { user } = setup()
    await user.click(submit())
    const field = screen.getByLabelText('Repository name')
    await user.clear(field)
    await user.type(field, 'clinic-site')
    expect(await screen.findByText('acme-org/clinic-site is available.')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Start building' }))
    expect(mutate.mock.calls[0][0]).toMatchObject({ github_repo_name: 'clinic-site' })
  })

  test('a taken name shows the error, keeps the step and blocks the submit', async () => {
    const { user } = setup()
    await user.click(submit())
    const field = screen.getByLabelText('Repository name')
    await user.clear(field)
    await user.type(field, 'taken-name')

    const alert = await screen.findByRole('alert')
    expect(alert).toHaveTextContent('acme-org/taken-name already exists. Pick another name.')
    expect(field).toHaveAttribute('aria-invalid', 'true')
    expect(screen.getByRole('button', { name: 'Start building' })).toBeDisabled()
    expect(mutate).not.toHaveBeenCalled()
    expect(screen.getByLabelText('Repository name')).toBeInTheDocument()
  })

  test('an invalid name shows its own localized reason', async () => {
    const { user } = setup()
    await user.click(submit())
    const field = screen.getByLabelText('Repository name')
    await user.clear(field)
    await user.type(field, 'bad name!')
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'Use only letters, numbers, hyphens, underscores and dots.',
    )
    expect(screen.getByRole('button', { name: 'Start building' })).toBeDisabled()
  })

  test('an empty name blocks the submit', async () => {
    const { user } = setup()
    await user.click(submit())
    await user.clear(screen.getByLabelText('Repository name'))
    expect(screen.getByText('Enter a repository name.')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Start building' })).toBeDisabled()
  })

  test('when GitHub cannot be asked the user is warned but not stopped', async () => {
    const { user } = setup()
    await user.click(submit())
    const field = screen.getByLabelText('Repository name')
    await user.clear(field)
    await user.type(field, 'github-down')
    expect(await screen.findByText(/Couldn't check availability on GitHub right now/)).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: 'Start building' }))
    expect(mutate.mock.calls[0][0]).toMatchObject({ github_repo_name: 'github-down' })
  })

  test('Back returns to the details with what was typed', async () => {
    const { user } = setup()
    await user.type(screen.getByLabelText('Title (optional)'), 'My Clinic')
    await user.click(submit())
    await user.click(screen.getByRole('button', { name: 'Back' }))
    expect(screen.getByLabelText('Title (optional)')).toHaveValue('My Clinic')
    expect(mutate).not.toHaveBeenCalled()
  })

  test('closing the dialog on the step sends nothing (GHS-05)', async () => {
    const { user, onOpenChange } = setup()
    await user.click(submit())
    await user.keyboard('{Escape}')
    expect(onOpenChange).toHaveBeenCalledWith(false)
    expect(mutate).not.toHaveBeenCalled()
  })
})
