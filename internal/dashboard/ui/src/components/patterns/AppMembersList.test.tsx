import { describe, test, expect, vi, beforeAll } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { AppMember } from '@/lib/api'
import { memberIdentity, AppMembersList } from './AppMembersList'

// The members tab of an app admin who is not a superadmin showed only user ids: the names came from
// GET /users, which is superadmin-only (403 for everyone else). The list endpoint now returns
// user_name and user_email, and the tab reads them from there.
const members: AppMember[] = [
  { id: 'm1', user_id: '3f1c0000-aaaa-bbbb-cccc-000000000001', role: 'admin', created_at: '2026-01-01', user_name: 'Ana Souza', user_email: 'ana@acme.com' },
  { id: 'm2', user_id: '3f1c0000-aaaa-bbbb-cccc-000000000002', role: 'editor', created_at: '2026-01-02', user_name: '', user_email: 'bruno@acme.com' },
  { id: 'm3', user_id: '3f1c0000-aaaa-bbbb-cccc-000000000003', role: 'viewer', created_at: '2026-01-03' },
]

let candidates: { id: string; name?: string; email: string }[] = []
const candidatesEnabled: boolean[] = []

// useUsers (GET /users, superadmin-only) is deliberately NOT mocked: the real hook needs a
// QueryClientProvider this test does not mount, so any use of it here fails the test.
vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useAppMembers: () => ({ data: { members }, isLoading: false, error: null }),
  useAppMemberCandidates: (_appId: string, _axis: string, enabled: boolean) => {
    candidatesEnabled.push(enabled)
    return { data: enabled ? { candidates } : undefined, isLoading: false }
  },
  useAddAppMember: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useUpdateAppMember: () => ({ mutateAsync: vi.fn(), isPending: false }),
  useRemoveAppMember: () => ({ mutateAsync: vi.fn(), isPending: false }),
}))

describe('memberIdentity', () => {
  test('name and email come from the member', () => {
    expect(memberIdentity(members[0])).toEqual({ name: 'Ana Souza', email: 'ana@acme.com' })
  })
  test('a member without a name shows the email, and one the server could not resolve shows the id', () => {
    expect(memberIdentity(members[1])).toEqual({ name: 'bruno@acme.com', email: 'bruno@acme.com' })
    expect(memberIdentity(members[2])).toEqual({ name: members[2].user_id, email: '' })
  })
})

// jsdom lacks the pointer-capture and scroll APIs the Radix Select calls when it opens.
beforeAll(() => {
  const proto = Element.prototype as unknown as Record<string, unknown>
  proto.hasPointerCapture ??= () => false
  proto.setPointerCapture ??= () => {}
  proto.releasePointerCapture ??= () => {}
  proto.scrollIntoView ??= () => {}
})

describe('Add member drawer', () => {
  test('lists the candidates of the app route, for an app admin who is not a superadmin', async () => {
    candidates = [
      { id: 'u-carla', name: 'Carla Dias', email: 'carla@acme.com' },
      { id: 'u-davi', email: 'davi@acme.com' },
    ]
    candidatesEnabled.length = 0
    render(<AppMembersList appId="app-1" axis="backend" />)
    // Not fetched while the drawer is closed.
    expect(candidatesEnabled.every((e) => e === false)).toBe(true)

    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /add member|adicionar membro/i }))
    expect(candidatesEnabled).toContain(true)
    await user.click(screen.getByRole('combobox', { name: /user|usuário/i }))
    expect(await screen.findByRole('option', { name: 'Carla Dias (carla@acme.com)' })).toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'davi@acme.com' })).toBeInTheDocument()
  })

  test('a user who is already a member is not offered', async () => {
    candidates = [
      { id: members[0].user_id, name: 'Ana Souza', email: 'ana@acme.com' },
      { id: 'u-carla', name: 'Carla Dias', email: 'carla@acme.com' },
    ]
    render(<AppMembersList appId="app-1" axis="backend" />)
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /add member|adicionar membro/i }))
    await user.click(screen.getByRole('combobox', { name: /user|usuário/i }))
    expect(await screen.findByRole('option', { name: 'Carla Dias (carla@acme.com)' })).toBeInTheDocument()
    expect(screen.queryByRole('option', { name: 'Ana Souza (ana@acme.com)' })).not.toBeInTheDocument()
  })

  test('with nobody left to add, it says so', async () => {
    candidates = []
    render(<AppMembersList appId="app-1" axis="backend" />)
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /add member|adicionar membro/i }))
    await user.click(screen.getByRole('combobox', { name: /user|usuário/i }))
    expect(await screen.findByText(/already members of this app/i)).toBeInTheDocument()
  })
})

describe('AppMembersList without access to GET /users', () => {
  test('shows each member by name and email, not by id', () => {
    render(<AppMembersList appId="app-1" axis="backend" />)
    expect(screen.getByText('Ana Souza')).toBeInTheDocument()
    expect(screen.getByText('ana@acme.com')).toBeInTheDocument()
    expect(screen.getAllByText('bruno@acme.com').length).toBeGreaterThan(0)
    // The ids of the resolved members are not the label.
    expect(screen.queryByText(members[0].user_id)).not.toBeInTheDocument()
    expect(screen.queryByText(members[1].user_id)).not.toBeInTheDocument()
  })
})
