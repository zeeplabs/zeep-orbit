import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { ApiError, type BuilderGitHubStatus, type BuilderRepo } from '@/lib/api'

// Repository chip and notices (ai-builder-github-sync GHS-07, GHS-10, GHS-11). The status hook
// answers a fixed value; what is under test is what each state and reason says, for whom, and
// that the "saved in Orbit only" notice is dismissible for the browser session and never blocks.
const okStatus: BuilderGitHubStatus = {
  eligible: true,
  reason: 'ok',
  org: 'acme-org',
  deploy_configured: true,
  can_configure: true,
}
let status: { data: BuilderGitHubStatus | undefined }
const createMutate = vi.fn()
const retryMutate = vi.fn()
let createState: { isPending: boolean; error: Error | null }
let retryState: { isPending: boolean; error: Error | null }

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useBuilderGitHubStatus: () => status,
  useCreateBuilderRepo: () => ({ mutate: createMutate, ...createState }),
  useRetryBuilderRepoSync: () => ({ mutate: retryMutate, ...retryState }),
}))

import { RepoActions, RepoChip, RepoNotices } from './RepoStatus'

const repo = (over: Partial<BuilderRepo> = {}): BuilderRepo => ({
  owner: 'acme-org',
  name: 'my-app',
  html_url: 'https://github.com/acme-org/my-app',
  state: 'synced',
  reason: '',
  synced_at: '2026-11-20T10:00:00Z',
  synced_turn_seq: 2,
  head_remote_sha: 'remote-head',
  ...over,
})

const wrap = (ui: React.ReactElement) => render(<MemoryRouter>{ui}</MemoryRouter>)

beforeEach(() => {
  status = { data: okStatus }
  createState = { isPending: false, error: null }
  retryState = { isPending: false, error: null }
  createMutate.mockReset()
  retryMutate.mockReset()
  window.sessionStorage.clear()
})

describe('RepoChip', () => {
  test.each([
    ['synced', 'Synced'],
    ['pending', 'Syncing'],
    ['failed', 'Sync failed'],
    ['diverged', 'Branch changed'],
    ['off', 'Sync off'],
  ] as const)('%s reads as "%s" and links to the repository', (state, label) => {
    wrap(<RepoChip repo={repo({ state })} />)
    expect(screen.getByText(label)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /acme-org\/my-app/ })).toHaveAttribute(
      'href',
      'https://github.com/acme-org/my-app',
    )
  })

  test('shows the last sync time, except when the sync is off', () => {
    const { unmount } = wrap(<RepoChip repo={repo()} />)
    expect(screen.getByText(/^Last sync /)).toBeInTheDocument()
    unmount()
    wrap(<RepoChip repo={repo({ state: 'off' })} />)
    expect(screen.queryByText(/^Last sync /)).not.toBeInTheDocument()
  })

  test('no sync time before the first push', () => {
    wrap(<RepoChip repo={repo({ state: 'pending', synced_at: null })} />)
    expect(screen.queryByText(/^Last sync /)).not.toBeInTheDocument()
  })

  test('a repository that was never created is shown without a link', () => {
    wrap(<RepoChip repo={repo({ state: 'failed', html_url: '' })} />)
    expect(screen.getByText('acme-org/my-app')).toBeInTheDocument()
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
  })

  test('a non-https url is never turned into a link', () => {
    wrap(<RepoChip repo={repo({ html_url: 'javascript:alert(1)' })} />)
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
  })
})

describe('RepoNotices: failed and diverged', () => {
  test.each([
    ['github_unavailable', /couldn't be reached after several attempts/],
    ['rate_limited', /limiting requests/],
    ['permission', /doesn't have permission/],
    ['repo_not_found', /wasn't found on GitHub/],
    ['tree_too_large', /larger than the limits/],
    ['remote_moved', /changed on GitHub outside Orbit/],
    ['repo_name_taken', /already exists in the organization/],
    ['internal_error', /internal error stopped the copy/],
    ['a_code_from_a_newer_server', /Something went wrong while syncing/],
  ])('failed with %s says what happened and that the project is safe', (reason, text) => {
    wrap(<RepoNotices repo={repo({ state: 'failed', reason })} archived={false} />)
    const alert = screen.getByRole('alert')
    expect(alert).toHaveTextContent('It is safe in Orbit.')
    expect(alert).toHaveTextContent(text)
  })

  test('diverged explains that Orbit stopped and nothing was overwritten', () => {
    wrap(<RepoNotices repo={repo({ state: 'diverged', reason: 'remote_moved' })} archived={false} />)
    const alert = screen.getByRole('alert')
    expect(alert).toHaveTextContent('Orbit stopped copying this project there')
    expect(alert).toHaveTextContent('Nothing was overwritten')
  })

  test('synced, pending and off say nothing below the header', () => {
    for (const state of ['synced', 'pending', 'off'] as const) {
      const { container, unmount } = wrap(<RepoNotices repo={repo({ state })} archived={false} />)
      expect(container).toBeEmptyDOMElement()
      unmount()
    }
  })
})

describe('RepoNotices: saved in Orbit only', () => {
  test.each([
    ['github_not_configured', /Connect GitHub to also keep a copy/],
    ['not_organization', /installed on an organization/],
    ['sync_off', /copying projects to GitHub is turned off/],
  ] as const)('%s: a superadmin gets the link, a regular user the ask-an-administrator text', (reason, text) => {
    status = { data: { ...okStatus, eligible: false, reason, org: '', can_configure: true } }
    const view = wrap(<RepoNotices repo={null} archived={false} />)
    expect(screen.getByRole('status')).toHaveTextContent(text)
    expect(screen.getByRole('link', { name: 'Open the integration settings.' })).toHaveAttribute(
      'href',
      '/integracoes/github',
    )
    expect(screen.queryByText(/Ask an administrator/)).not.toBeInTheDocument()
    view.unmount()

    status = { data: { ...okStatus, eligible: false, reason, org: '', can_configure: false } }
    wrap(<RepoNotices repo={null} archived={false} />)
    expect(screen.getByRole('status')).toHaveTextContent('Ask an administrator to configure it.')
    expect(screen.queryByRole('link')).not.toBeInTheDocument()
  })

  test('dismissing hides it, survives a remount in the same browser session, and does not block anything', async () => {
    status = { data: { ...okStatus, eligible: false, reason: 'github_not_configured', org: '' } }
    const view = wrap(<RepoNotices repo={null} archived={false} />)
    await userEvent.setup().click(screen.getByRole('button', { name: 'Dismiss this notice' }))
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    view.unmount()

    wrap(<RepoNotices repo={null} archived={false} />)
    expect(screen.queryByRole('status')).not.toBeInTheDocument()

    // A new browser session shows it again.
    window.sessionStorage.clear()
    wrap(<RepoNotices repo={null} archived={false} />)
    expect(screen.getByRole('status')).toBeInTheDocument()
  })

  test('says nothing while the status is unknown, when archived, when eligible, or when there is a repository', () => {
    status = { data: undefined }
    expect(wrap(<RepoNotices repo={null} archived={false} />).container).toBeEmptyDOMElement()

    status = { data: { ...okStatus, eligible: false, reason: 'github_not_configured', org: '' } }
    expect(wrap(<RepoNotices repo={null} archived />).container).toBeEmptyDOMElement()
    expect(wrap(<RepoNotices repo={repo()} archived={false} />).container).toBeEmptyDOMElement()

    status = { data: okStatus }
    expect(wrap(<RepoNotices repo={null} archived={false} />).container).toBeEmptyDOMElement()
  })

  test('a blocked storage does not break the notice', async () => {
    status = { data: { ...okStatus, eligible: false, reason: 'github_not_configured', org: '' } }
    const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('blocked')
    })
    wrap(<RepoNotices repo={null} archived={false} />)
    await userEvent.setup().click(screen.getByRole('button', { name: 'Dismiss this notice' }))
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    spy.mockRestore()
  })
})

describe('RepoActions', () => {
  const actions = (over: Partial<React.ComponentProps<typeof RepoActions>> = {}) =>
    wrap(<RepoActions sessionId="s1" repo={null} archived={false} published={false} {...over} />)

  test('a project with no repository gets Create repository, which calls the mutation once', async () => {
    actions()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Create GitHub repository' }))
    expect(createMutate).toHaveBeenCalledOnce()
    expect(retryMutate).not.toHaveBeenCalled()
  })

  test('a creation that failed (no url) offers Create again, not Retry', () => {
    actions({ repo: repo({ state: 'failed', html_url: '' }) })
    expect(screen.getByRole('button', { name: 'Create GitHub repository' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Retry sync' })).not.toBeInTheDocument()
  })

  test('a failed sync of an existing repository gets Retry sync, which calls the mutation once', async () => {
    actions({ repo: repo({ state: 'failed', reason: 'github_unavailable' }) })
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Retry sync' }))
    expect(retryMutate).toHaveBeenCalledOnce()
    expect(createMutate).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: 'Create GitHub repository' })).not.toBeInTheDocument()
  })

  test('a diverged repository gets Check and resume sync, which calls the retry mutation once', async () => {
    actions({ repo: repo({ state: 'diverged', reason: 'remote_moved' }) })
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Check and resume sync' }))
    expect(retryMutate).toHaveBeenCalledOnce()
    expect(createMutate).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: 'Retry sync' })).not.toBeInTheDocument()
  })

  test.each(['synced', 'pending', 'off'] as const)('no button for a %s repository', (state) => {
    const { container } = actions({ repo: repo({ state }) })
    expect(container).toBeEmptyDOMElement()
  })

  test('no button for an archived project', () => {
    const { container } = actions({ archived: true })
    expect(container).toBeEmptyDOMElement()
  })

  test('no Create button while the status is unknown, when GitHub is not ready, or after a publish', () => {
    status = { data: undefined }
    const unknown = actions()
    expect(unknown.container).toBeEmptyDOMElement()
    unknown.unmount()

    status = { data: { ...okStatus, eligible: false, reason: 'github_not_configured', org: '' } }
    const notReady = actions()
    expect(notReady.container).toBeEmptyDOMElement()
    notReady.unmount()

    status = { data: okStatus }
    const published = actions({ published: true })
    expect(published.container).toBeEmptyDOMElement()
  })

  test('while the create runs the button is disabled and busy', () => {
    createState = { isPending: true, error: null }
    actions()
    const button = screen.getByRole('button', { name: 'Creating repository…' })
    expect(button).toBeDisabled()
    expect(button).toHaveAttribute('aria-busy', 'true')
  })

  test('while the retry runs the button is disabled and busy', () => {
    retryState = { isPending: true, error: null }
    actions({ repo: repo({ state: 'failed' }) })
    const button = screen.getByRole('button', { name: 'Retrying…' })
    expect(button).toBeDisabled()
    expect(button).toHaveAttribute('aria-busy', 'true')
  })

  test.each([
    ['repo_exists', /already has a repository/],
    ['already_published', /published before the GitHub sync existed/],
    ['sync_off', /An administrator has to turn it on/],
    ['github_not_configured', /An administrator has to connect it/],
    ['not_organization', /isn't installed on an organization/],
    ['sync_in_progress', /being synced right now/],
    ['github_unavailable', /couldn't be reached after several attempts/],
    ['a_code_from_a_newer_server', /That didn't work/],
  ])('a refused create with reason %s says so in a localized alert', (reason, text) => {
    createState = { isPending: false, error: new ApiError('raw english text', 409, reason) }
    actions()
    expect(screen.getByRole('alert')).toHaveTextContent(text)
    expect(screen.queryByText('raw english text')).not.toBeInTheDocument()
  })

  test.each([
    ['no_repository', /no repository to sync yet/],
    ['repo_not_created', /never created on GitHub/],
    ['diverged', /Reconcile it on GitHub first/],
    ['sync_in_progress', /being synced right now/],
    ['sync_off', /An administrator has to turn it on/],
  ])('a refused retry with reason %s says so in a localized alert', (reason, text) => {
    retryState = { isPending: false, error: new ApiError('raw english text', 409, reason) }
    actions({ repo: repo({ state: 'failed' }) })
    expect(screen.getByRole('alert')).toHaveTextContent(text)
  })

  // The diverged retry reads GitHub, so it can answer 502 with a fixed repository reason.
  test.each([
    ['github_unavailable', /couldn't be reached after several attempts/],
    ['rate_limited', /limiting requests/],
    ['permission', /doesn't have permission/],
    ['diverged', /Reconcile it on GitHub first/],
  ])('a diverged retry refused with %s says so in a localized alert', (reason, text) => {
    retryState = { isPending: false, error: new ApiError('raw english text', 502, reason) }
    actions({ repo: repo({ state: 'diverged' }) })
    expect(screen.getByRole('alert')).toHaveTextContent(text)
  })

  test('a failure that is not an API error gets the generic message', () => {
    retryState = { isPending: false, error: new Error('network down') }
    actions({ repo: repo({ state: 'failed' }) })
    expect(screen.getByRole('alert')).toHaveTextContent(/That didn't work/)
  })
})
