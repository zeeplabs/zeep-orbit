import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { AppUserSession } from '@/lib/api'
import AppUserSessionsDrawer from './AppUserSessionsDrawer'

let sessions: AppUserSession[]
const revoke = vi.fn()

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useAppUserSessions: () => ({ data: sessions, isLoading: false, error: null, refetch: vi.fn() }),
  useRevokeAppUserSession: () => ({ mutate: revoke, isPending: false }),
}))

beforeEach(() => {
  revoke.mockReset()
  sessions = [
    {
      id: 's1',
      name: 'Reception tablet',
      created_at: '2026-12-01T10:00:00Z',
      last_used_at: '2026-12-02T10:00:00Z',
      expires_at: '2027-01-01T10:00:00Z',
    },
  ]
})

const renderDrawer = () =>
  render(<AppUserSessionsDrawer appId="app-1" userId="u1" email="a@example.com" onClose={() => {}} />)

describe('AppUserSessionsDrawer', () => {
  test('revoking a session asks first', async () => {
    renderDrawer()
    const user = userEvent.setup()
    expect(screen.getByText('Reception tablet')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /revoke session reception tablet/i }))
    expect(revoke).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: /^revoke$/i }))
    expect(revoke).toHaveBeenCalledWith('s1', expect.anything())
  })

  test('says when there is no session', () => {
    sessions = []
    renderDrawer()
    expect(screen.getByText(/no active sessions/i)).toBeInTheDocument()
  })
})
