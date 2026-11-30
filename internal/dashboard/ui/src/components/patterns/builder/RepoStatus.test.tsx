import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import type { BuilderGitHubStatus, BuilderRepo } from '@/lib/api'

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

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useBuilderGitHubStatus: () => status,
}))

import { RepoChip, RepoNotices } from './RepoStatus'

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
