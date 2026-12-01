import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import {
  ApiError,
  type BuilderGitHubStatus,
  type BuilderPublishResult,
  type BuilderRepo,
  type BuilderSessionDetail,
} from '@/lib/api'
import { isPublishedUpToDate, publishConfigBlock } from './builderModel'

// Publish gating (ai-builder-github-sync GHS-19) and the "up to date" check (GHS-08). The server
// hooks answer fixed values; what is under test is which reason the button shows, for whom, and
// that it follows the status without a reload.
const okStatus: BuilderGitHubStatus = {
  eligible: true,
  reason: 'ok',
  org: 'acme-org',
  deploy_configured: true,
  can_configure: true,
}
let status: { data: BuilderGitHubStatus | undefined }
const mutate = vi.fn()

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useBuilderGitHubStatus: () => status,
  usePublishBuilderSession: () => ({ mutate, isPending: false }),
}))

import { SessionActions } from './SessionActions'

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

const session = (over: Partial<BuilderSessionDetail> = {}): BuilderSessionDetail =>
  ({
    id: 's1',
    status: 'idle',
    head_sha: 'local-head',
    frontend_app_id: null,
    published_sha: '',
    repo: repo(),
    ...over,
  }) as BuilderSessionDetail

function setup(s: BuilderSessionDetail = session()) {
  return render(
    <MemoryRouter>
      <SessionActions
        sessionId="s1"
        session={s}
        active={false}
        build={{ state: 'succeeded', reloadId: 1 }}
        publishEvent={undefined}
        unavailable={false}
      />
    </MemoryRouter>,
  )
}

const publishButton = () => screen.getByRole('button', { name: /^Publish$|^Publish update$/ })

beforeEach(() => {
  status = { data: okStatus }
  mutate.mockReset()
})

describe('publishConfigBlock', () => {
  test.each([
    ['github_not_configured', true, 'github_not_configured'],
    ['github_not_configured', false, 'github_not_configured'],
    ['not_organization', false, 'not_organization'],
  ] as const)('%s blocks a published=%s project', (reason, published, want) => {
    expect(publishConfigBlock({ reason, deploy_configured: true }, published)).toBe(want)
  })

  test('a missing deploy provider blocks only the first publish', () => {
    expect(publishConfigBlock({ reason: 'ok', deploy_configured: false }, false)).toBe('deploy_not_configured')
    expect(publishConfigBlock({ reason: 'ok', deploy_configured: false }, true)).toBeNull()
  })

  test('sync_off is not a block, and neither is an unknown status', () => {
    expect(publishConfigBlock({ reason: 'sync_off', deploy_configured: true }, false)).toBeNull()
    expect(publishConfigBlock(undefined, false)).toBeNull()
  })
})

describe('isPublishedUpToDate: published_sha is a GitHub sha', () => {
  const base = { frontend_app_id: 'app-1', published_sha: 'remote-head' }

  // The defect this fixes: the old check compared published_sha (GitHub) with head_sha (local),
  // so a project that had just been published never read as up to date.
  test('equal to the remote commit that mirrors the head is up to date', () => {
    expect(isPublishedUpToDate({ ...base, repo: repo({ head_remote_sha: 'remote-head' }) })).toBe(true)
  })

  test('the local head sha is never what published_sha is compared with', () => {
    expect(
      isPublishedUpToDate({ frontend_app_id: 'app-1', published_sha: 'local-head', repo: repo({ head_remote_sha: 'remote-head' }) }),
    ).toBe(false)
  })

  test('a mirror behind the head, or a head published earlier, is not up to date', () => {
    expect(isPublishedUpToDate({ ...base, repo: repo({ head_remote_sha: '' }) })).toBe(false)
    expect(isPublishedUpToDate({ ...base, repo: repo({ head_remote_sha: 'newer-remote' }) })).toBe(false)
  })

  test('never published, or no published sha, or no mirror: not up to date', () => {
    expect(isPublishedUpToDate({ ...base, frontend_app_id: null, repo: repo() })).toBe(false)
    expect(isPublishedUpToDate({ frontend_app_id: 'app-1', published_sha: '', repo: repo({ head_remote_sha: '' }) })).toBe(false)
    expect(isPublishedUpToDate({ ...base, repo: null })).toBe(false)
  })
})

describe('Publish button gating', () => {
  test.each([
    {
      name: 'GitHub not configured',
      status: { ...okStatus, eligible: false, reason: 'github_not_configured' as const, org: '' },
      reason: /GitHub isn't connected/,
      link: '/integracoes/github',
    },
    {
      name: 'no organization',
      status: { ...okStatus, eligible: false, reason: 'not_organization' as const, org: '' },
      reason: /isn't installed on an organization/,
      link: '/integracoes/github',
    },
    {
      name: 'no deploy provider',
      status: { ...okStatus, deploy_configured: false },
      reason: /No deploy provider is connected/,
      link: '/integracoes/github?tab=deploy',
    },
  ])('$name: a superadmin gets the reason and the link, a regular user the ask-an-administrator text', async ({ status: st, reason, link }) => {
    // Superadmin
    status = { data: { ...st, can_configure: true } }
    const view = setup()
    expect(publishButton()).toHaveAttribute('aria-disabled', 'true')
    const reasonText = screen.getByText(reason)
    expect(publishButton().getAttribute('aria-describedby')).toBe(reasonText.id)
    expect(screen.getByRole('link', { name: 'Open the integration settings.' })).toHaveAttribute('href', link)
    expect(screen.queryByText('Ask an administrator to configure it.')).not.toBeInTheDocument()
    await userEvent.setup().click(publishButton())
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    view.unmount()

    // Regular user
    status = { data: { ...st, can_configure: false } }
    setup()
    expect(publishButton()).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByText(/Ask an administrator to configure it\./)).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Open the integration settings.' })).not.toBeInTheDocument()
  })

  test('a missing deploy provider does not block a republish of a linked app', () => {
    status = { data: { ...okStatus, deploy_configured: false } }
    setup(session({ frontend_app_id: 'app-1', published_sha: 'older-remote' }))
    expect(publishButton()).toHaveAttribute('aria-disabled', 'false')
  })

  test('connecting the provider enables the button on the next status refresh, without a reload', () => {
    status = { data: { ...okStatus, deploy_configured: false } }
    const view = setup()
    expect(publishButton()).toHaveAttribute('aria-disabled', 'true')

    status = { data: okStatus }
    view.rerender(
      <MemoryRouter>
        <SessionActions
          sessionId="s1"
          session={session()}
          active={false}
          build={{ state: 'succeeded', reloadId: 1 }}
          publishEvent={undefined}
          unavailable={false}
        />
      </MemoryRouter>,
    )
    expect(publishButton()).toHaveAttribute('aria-disabled', 'false')
    expect(screen.queryByText(/No deploy provider is connected/)).not.toBeInTheDocument()
  })

  test('while the status is unknown nothing is blocked: the 409 stays the server-side guard', () => {
    status = { data: undefined }
    setup()
    expect(publishButton()).toHaveAttribute('aria-disabled', 'false')
  })

  test('an up to date app is disabled with its own reason', () => {
    setup(session({ frontend_app_id: 'app-1', published_sha: 'remote-head', repo: repo({ head_remote_sha: 'remote-head' }) }))
    expect(screen.getByRole('button', { name: 'Publish update' })).toHaveAttribute('aria-disabled', 'true')
    expect(screen.getByText('The published app is already up to date.')).toBeInTheDocument()
  })

  test('the server-side 409 reasons are still handled after a click that got through', async () => {
    mutate.mockImplementation((_v: unknown, opts: { onError: (e: Error) => void }) => {
      opts.onError(new ApiError('github not configured', 409, 'github_not_configured'))
    })
    setup()
    const user = userEvent.setup()
    await user.click(publishButton())
    await user.click(screen.getByRole('button', { name: 'Publish' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(/GitHub/)
  })

  test.each([
    ['no_repository', /no GitHub repository yet/],
    ['sync_off', /administrator has to turn it back on/],
    ['sync_failed', /last GitHub sync failed/],
    ['sync_diverged', /changed on GitHub outside Orbit/],
    ['sync_pending', /still being saved to GitHub/],
  ])('the %s 409 shows its own localized message', async (reason, text) => {
    mutate.mockImplementation((_v: unknown, opts: { onError: (e: Error) => void }) => {
      opts.onError(new ApiError(reason, 409, reason))
    })
    setup()
    const user = userEvent.setup()
    await user.click(publishButton())
    await user.click(screen.getByRole('button', { name: 'Publish' }))
    expect(await screen.findByRole('alert')).toHaveTextContent(text)
  })

  test('confirming an enabled Publish calls the publish mutation once', async () => {
    mutate.mockImplementation((_v: unknown, opts: { onSuccess: (r: BuilderPublishResult) => void }) => {
      opts.onSuccess({ frontend_app: { custom_domain: '', deploy_url: 'https://x.example.com' }, published_sha: 'r', republish: false } as BuilderPublishResult)
    })
    setup()
    const user = userEvent.setup()
    await user.click(publishButton())
    await user.click(screen.getByRole('button', { name: 'Publish' }))
    expect(mutate).toHaveBeenCalledOnce()
  })
})
