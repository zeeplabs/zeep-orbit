import { describe, test, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useApproveBuilderPlan: () => ({ mutate: vi.fn(), isPending: false, isSuccess: false }),
  useBuilderPlanEstimate: () => ({ data: undefined, isLoading: false, isError: false }),
  useRenameBuilderSession: () => ({ mutate: vi.fn(), isPending: false }),
  useReviseBuilderPlan: () => ({ mutate: vi.fn(), isPending: false, isSuccess: false, variables: undefined }),
}))

import { PlanCard } from './PlanCard'
import type { BuilderProposal, BuilderTurn } from '@/lib/api'

const turn = { id: 't1', seq: 1, kind: 'chat', status: 'awaiting_confirmation' } as unknown as BuilderTurn
const proposal = {
  tool_call_id: 'c1',
  name: 'propose_build_plan',
  operation: {
    summary: 'A site for a bakery.',
    screens: [{ name: 'Home', purpose: 'Show the menu' }],
    assumptions: [],
    milestones: [{ title: 'Home page', deliverable: 'See the menu' }],
  },
} as unknown as BuilderProposal

describe('PlanCard: Add a backend (NB-08g)', () => {
  test('a project with no backend offers it next to Approve and says what happens', async () => {
    const onAddBackend = vi.fn()
    render(<PlanCard sessionId="s1" turn={turn} proposal={proposal} onAddBackend={onAddBackend} />)
    await userEvent.click(screen.getByRole('button', { name: 'Add a backend' }))
    expect(onAddBackend).toHaveBeenCalledTimes(1)
    expect(screen.getByText(/the pending plan is closed/)).toBeInTheDocument()
  })

  test('a project that already has a backend does not', () => {
    render(<PlanCard sessionId="s1" turn={turn} proposal={proposal} />)
    expect(screen.queryByRole('button', { name: 'Add a backend' })).not.toBeInTheDocument()
  })

  test('it is inert while the builder cannot take actions', () => {
    render(<PlanCard sessionId="s1" turn={turn} proposal={proposal} disabled onAddBackend={vi.fn()} />)
    expect(screen.getByRole('button', { name: 'Add a backend' })).toBeDisabled()
  })
})
