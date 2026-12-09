import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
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

const createReset = vi.fn()

// The name step asks the repo-name route: the suggestion for a title is free, a typed name is free
// unless it is 'taken-name'.
vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useBuilderGitHubStatus: () => status,
  useCreateBuilderRepo: () => ({ mutate: createMutate, reset: createReset, ...createState }),
  useRetryBuilderRepoSync: () => ({ mutate: retryMutate, ...retryState }),
  useBuilderRepoName: (kind: string, value: string, enabled: boolean) => {
    if (!enabled) return { data: undefined, isLoading: false, isError: false }
    if (kind === 'title') return { data: { suggestion: 'my-app', available: true }, isLoading: false, isError: false }
    if (value === 'taken-name') {
      return { data: { valid: true, available: false, reason: 'name_taken' }, isLoading: false, isError: false }
    }
    return { data: { valid: true, available: true, reason: '' }, isLoading: false, isError: false }
  },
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
  remote_sha: '',
  ...over,
})

const wrap = (ui: React.ReactElement) => render(<MemoryRouter>{ui}</MemoryRouter>)

beforeEach(() => {
  status = { data: okStatus }
  createState = { isPending: false, error: null }
  retryState = { isPending: false, error: null }
  createMutate.mockReset()
  createReset.mockReset()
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

  test('diverged tells which commit to put the branch back on when Orbit recorded one', () => {
    wrap(<RepoNotices repo={repo({ state: 'diverged', reason: 'remote_moved', remote_sha: 'abc123def' })} archived={false} />)
    const alert = screen.getByRole('alert')
    expect(alert).toHaveTextContent('commit abc123def')
    expect(alert).toHaveTextContent('Check and resume sync')
  })

  test('diverged on the first copy says there is nothing to compare with and does not promise a resume', () => {
    wrap(<RepoNotices repo={repo({ state: 'diverged', reason: 'remote_moved', remote_sha: '' })} archived={false} />)
    const alert = screen.getByRole('alert')
    expect(alert).toHaveTextContent('no earlier commit to compare with')
    expect(alert).not.toHaveTextContent('Check and resume sync')
  })

  test('synced, pending and off say nothing below the header', () => {
    for (const state of ['synced', 'pending', 'off'] as const) {
      const { container, unmount } = wrap(<RepoNotices repo={repo({ state })} archived={false} />)
      expect(container).toBeEmptyDOMElement()
      unmount()
    }
  })
})

describe('RepoNotices: repository created when the plan is approved', () => {
  const text = /created when you approve the plan/

  test('a project being briefed with no repository says it is coming, while GitHub is ready', () => {
    wrap(<RepoNotices repo={null} archived={false} phase="briefing" />)
    expect(screen.getByRole('status')).toHaveTextContent(text)
  })

  test.each([
    ['a project that is being built', { repo: null, phase: 'building' }],
    ['a project that already has a repository', { repo: repo(), phase: 'briefing' }],
  ])('%s does not say it', (_name, props) => {
    wrap(<RepoNotices repo={props.repo} archived={false} phase={props.phase} />)
    expect(screen.queryByText(text)).not.toBeInTheDocument()
  })

  test('an archived project does not say it', () => {
    wrap(<RepoNotices repo={null} archived phase="briefing" />)
    expect(screen.queryByText(text)).not.toBeInTheDocument()
  })

  test('it does not promise a repository when GitHub is not ready', () => {
    status = { data: { ...okStatus, eligible: false, reason: 'github_not_configured' } }
    wrap(<RepoNotices repo={null} archived={false} phase="briefing" />)
    expect(screen.queryByText(text)).not.toBeInTheDocument()
    expect(screen.getByRole('status')).toHaveTextContent('saved in Orbit only')
  })

  test('it does not flash while the status is loading', () => {
    status = { data: undefined }
    wrap(<RepoNotices repo={null} archived={false} phase="briefing" />)
    expect(screen.queryByText(text)).not.toBeInTheDocument()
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

describe('RepoActions: while the plan is awaited', () => {
  const create = /Create GitHub repository/

  test('no Create button for a project being briefed that has no repository', () => {
    wrap(<RepoActions sessionId="s1" title="My App" repo={null} archived={false} published={false} phase="briefing" />)
    expect(screen.queryByRole('button', { name: create })).not.toBeInTheDocument()
  })

  test.each([
    ['a project being built', null, 'building'],
    ['a briefed project whose creation failed', repo({ state: 'failed', html_url: '', name: 'x' }), 'briefing'],
  ])('%s still offers Create', (_name, current, phase) => {
    wrap(<RepoActions sessionId="s1" title="My App" repo={current} archived={false} published={false} phase={phase} />)
    expect(screen.getByRole('button', { name: create })).toBeInTheDocument()
  })
})

describe('RepoActions', () => {
  const actions = (over: Partial<React.ComponentProps<typeof RepoActions>> = {}) =>
    wrap(<RepoActions sessionId="s1" title="My App" repo={null} archived={false} published={false} {...over} />)

  // The button opens the name step; the repository is created from its confirm button.
  const openCreate = async (name = 'Create GitHub repository') => {
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name }))
    return user
  }

  test('a project with no repository gets Create repository: the click asks for a name, the confirm sends it', async () => {
    actions()
    const user = await openCreate()
    expect(createMutate).not.toHaveBeenCalled()
    // Pre-filled with the suggestion from the title, which is free.
    expect(screen.getByRole('textbox', { name: 'Repository name' })).toHaveValue('my-app')
    await user.click(screen.getByRole('button', { name: 'Create repository' }))
    expect(createMutate).toHaveBeenCalledOnce()
    expect(createMutate.mock.calls[0][0]).toEqual({ name: 'my-app' })
    expect(retryMutate).not.toHaveBeenCalled()
  })

  test('the name can be changed, and a taken name blocks the confirm', async () => {
    actions()
    const user = await openCreate()
    const field = screen.getByRole('textbox', { name: 'Repository name' })
    await user.clear(field)
    await user.type(field, 'taken-name')
    expect(await screen.findByText(/already exists/)).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Create repository' })).toBeDisabled()

    await user.clear(field)
    await user.type(field, 'my-other-app')
    // The check is debounced: the confirm stays disabled until it answered.
    await waitFor(() => expect(screen.getByRole('button', { name: 'Create repository' })).toBeEnabled())
    await user.click(screen.getByRole('button', { name: 'Create repository' }))
    expect(createMutate.mock.calls[0][0]).toEqual({ name: 'my-other-app' })
  })

  test('a creation that failed (no url) offers Create again, not Retry', () => {
    actions({ repo: repo({ state: 'failed', html_url: '' }) })
    expect(screen.getByRole('button', { name: 'Create GitHub repository' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Retry sync' })).not.toBeInTheDocument()
  })

  // The defect: after repo_name_taken the same slug was sent on every click. The field starts from
  // a fresh suggestion, not from the taken name.
  test('after repo_name_taken the field starts from the suggestion, not the taken name', async () => {
    actions({ repo: repo({ state: 'failed', html_url: '', name: 'taken-name', reason: 'repo_name_taken' }) })
    await openCreate()
    expect(screen.getByRole('textbox', { name: 'Repository name' })).toHaveValue('my-app')
  })

  test('after a failure that was not the name, the field keeps the name the user chose', async () => {
    actions({ repo: repo({ state: 'failed', html_url: '', name: 'chosen-name', reason: 'github_unavailable' }) })
    await openCreate()
    expect(screen.getByRole('textbox', { name: 'Repository name' })).toHaveValue('chosen-name')
  })

  test('a diverged first push (no recorded head) offers a new repository, not the resume', async () => {
    actions({ repo: repo({ state: 'diverged', reason: 'remote_moved', remote_sha: '' }) })
    expect(screen.queryByRole('button', { name: 'Check and resume sync' })).not.toBeInTheDocument()
    const user = await openCreate('Create a new repository')
    expect(screen.getByText(/found changes made outside Orbit/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Create repository' }))
    expect(createMutate).toHaveBeenCalledOnce()
    expect(retryMutate).not.toHaveBeenCalled()
  })

  test('a repository deleted on GitHub (failed, repo_not_found) offers a new repository, not the retry', async () => {
    actions({ repo: repo({ state: 'failed', reason: 'repo_not_found' }) })
    expect(screen.queryByRole('button', { name: 'Retry sync' })).not.toBeInTheDocument()
    const user = await openCreate('Create a new repository')
    expect(screen.getByText(/was deleted on GitHub/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Create repository' }))
    expect(createMutate).toHaveBeenCalledOnce()
    expect(retryMutate).not.toHaveBeenCalled()
  })

  test('a failed sync with another reason keeps Retry sync, even when the repository answered 404 once', () => {
    actions({ repo: repo({ state: 'failed', reason: 'permission' }) })
    expect(screen.getByRole('button', { name: 'Retry sync' })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Create a new repository' })).not.toBeInTheDocument()
  })

  test('the new repository of a diverged first push needs GitHub ready and an unpublished project', () => {
    status = { data: { ...okStatus, eligible: false, reason: 'github_not_configured', org: '' } }
    const notReady = actions({ repo: repo({ state: 'diverged', remote_sha: '' }) })
    expect(notReady.container).toBeEmptyDOMElement()
    notReady.unmount()

    status = { data: okStatus }
    const published = actions({ repo: repo({ state: 'diverged', remote_sha: '' }), published: true })
    expect(published.container).toBeEmptyDOMElement()
  })

  test('while the create runs the confirm is disabled and busy', async () => {
    createState = { isPending: true, error: null }
    actions()
    await openCreate()
    const confirm = screen.getByRole('button', { name: 'Creating repository…' })
    expect(confirm).toBeDisabled()
    expect(confirm).toHaveAttribute('aria-busy', 'true')
  })

  test('a failed sync of an existing repository gets Retry sync, which calls the mutation once', async () => {
    actions({ repo: repo({ state: 'failed', reason: 'github_unavailable' }) })
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Retry sync' }))
    expect(retryMutate).toHaveBeenCalledOnce()
    expect(createMutate).not.toHaveBeenCalled()
    expect(screen.queryByRole('button', { name: 'Create GitHub repository' })).not.toBeInTheDocument()
  })

  test('a diverged repository with a recorded head gets Check and resume sync, which calls the retry mutation once', async () => {
    actions({ repo: repo({ state: 'diverged', reason: 'remote_moved', remote_sha: 'abc123' }) })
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
    ['repo_name_taken', /already exists in the organization/],
    ['a_code_from_a_newer_server', /That didn't work/],
  ])('a refused create with reason %s says so in a localized alert in the dialog', async (reason, text) => {
    createState = { isPending: false, error: new ApiError('raw english text', 409, reason) }
    actions()
    await openCreate()
    expect(screen.getByRole('dialog')).toHaveTextContent(text)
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
    actions({ repo: repo({ state: 'diverged', remote_sha: 'abc123' }) })
    expect(screen.getByRole('alert')).toHaveTextContent(text)
  })

  test('a failure that is not an API error gets the generic message', () => {
    retryState = { isPending: false, error: new Error('network down') }
    actions({ repo: repo({ state: 'failed' }) })
    expect(screen.getByRole('alert')).toHaveTextContent(/That didn't work/)
  })
})
