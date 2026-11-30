import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { BuilderGitHubSync } from '@/lib/api'

// The server hooks answer fixed values: what is under test is the section's reading of the
// setting, what it writes, and that only a superadmin ever reaches it.
let stored: BuilderGitHubSync | undefined = 'auto'
let role = 'superadmin'
const mutate = vi.fn()
let pending = false

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  authFetch: vi.fn(async (url: string) => {
    const json = (body: unknown, ok = true) => ({ ok, json: async () => body }) as Response
    if (url === '/dashboard/api/me') return json({ id: 'u1', email: 'a@b.c', name: 'A', role, language: 'en' })
    if (url === '/dashboard/api/github/status') return json({ connected: false, configured: false, org_login: '' })
    if (url === '/dashboard/api/github/templates') return json([])
    return json({}, false)
  }),
  useBuilderSettings: () => ({ data: stored === undefined ? undefined : { github_sync: stored } }),
  useUpdateBuilderSettings: () => ({ mutate, isPending: pending }),
  useBuilderCatalog: () => ({ data: undefined }),
}))

import { GitHubSyncSection } from './GitHubSyncSection'
import GitHubIntegrationPage from '../GitHubIntegrationPage'

function wrap(ui: React.ReactElement) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  stored = 'auto'
  role = 'superadmin'
  pending = false
  mutate.mockReset()
})

describe('GitHub sync setting (GHS-17)', () => {
  test('auto reads as on and turning it off writes only github_sync', async () => {
    wrap(<GitHubSyncSection />)
    const sw = screen.getByRole('switch', { name: 'Save AI Builder projects to GitHub' })
    expect(sw).toBeChecked()
    expect(screen.queryByText(/Nothing already on GitHub is deleted/)).not.toBeInTheDocument()

    await userEvent.setup().click(sw)
    expect(mutate).toHaveBeenCalledExactlyOnceWith({ github_sync: 'off' })
  })

  test('off reads as off, says nothing is deleted, and turning it on writes auto', async () => {
    stored = 'off'
    wrap(<GitHubSyncSection />)
    const sw = screen.getByRole('switch', { name: 'Save AI Builder projects to GitHub' })
    expect(sw).not.toBeChecked()
    expect(screen.getByText(/Nothing already on GitHub is deleted/)).toBeInTheDocument()
    // The explanation is wired to the control for assistive technology.
    expect(sw.getAttribute('aria-describedby')).toContain('gh-sync-note')

    await userEvent.setup().click(sw)
    expect(mutate).toHaveBeenCalledExactlyOnceWith({ github_sync: 'auto' })
  })

  test('renders nothing until the stored value is known', () => {
    stored = undefined
    wrap(<GitHubSyncSection />)
    expect(screen.queryByRole('switch')).not.toBeInTheDocument()
  })

  test('the switch is disabled while a save is in flight', () => {
    pending = true
    wrap(<GitHubSyncSection />)
    expect(screen.getByRole('switch', { name: 'Save AI Builder projects to GitHub' })).toBeDisabled()
  })

  test('a superadmin finds it on the GitHub integration page', async () => {
    wrap(<GitHubIntegrationPage />)
    expect(await screen.findByRole('switch', { name: 'Save AI Builder projects to GitHub' })).toBeInTheDocument()
  })

  test('a regular user gets the forbidden page and never the switch', async () => {
    role = 'member'
    wrap(<GitHubIntegrationPage />)
    await waitFor(() => expect(screen.getByRole('heading', { level: 2 })).toBeInTheDocument())
    expect(screen.queryByRole('switch')).not.toBeInTheDocument()
  })
})
