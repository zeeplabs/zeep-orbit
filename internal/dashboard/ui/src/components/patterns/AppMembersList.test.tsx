import { describe, test, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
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

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useAppMembers: () => ({ data: { members }, isLoading: false, error: null }),
  // What a non-superadmin gets from GET /users: a 403, so no data.
  useUsers: () => ({ data: undefined, isLoading: false, error: new Error('forbidden') }),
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
