import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ApiError } from '@/lib/api'

const api = vi.hoisted(() => ({ mint: vi.fn(), rebuild: vi.fn() }))

vi.mock('@/lib/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/api')>()),
  useBuilderPreviewToken: () => ({ mutateAsync: api.mint }),
  useRebuildBuilderPreview: () => ({ mutateAsync: api.rebuild }),
}))

import { PreviewPanel, PREVIEW_SANDBOX } from './PreviewPanel'

const build = { state: 'succeeded', reloadId: 3 } as const

const token = (available = true) => ({
  url: '/dashboard/api/builder/sessions/s1/p/tok/',
  expires_at: new Date(Date.now() + 10 * 60_000).toISOString(),
  available,
})

beforeEach(() => {
  api.mint.mockReset().mockResolvedValue(token())
  api.rebuild.mockReset().mockResolvedValue({})
})

function renderPanel(props: Partial<React.ComponentProps<typeof PreviewPanel>> = {}) {
  return render(
    <PreviewPanel sessionId="s1" archived={false} build={build} eventsLoading={false} {...props} />,
  )
}

describe('PreviewPanel full screen', () => {
  test('the button expands the panel and Escape collapses it, keeping the same iframe', async () => {
    const user = userEvent.setup()
    renderPanel()
    const frame = await screen.findByTitle(/live preview/i)
    const region = screen.getByRole('region', { name: /preview/i })
    expect(region.className).not.toMatch(/fixed/)

    await user.click(screen.getByRole('button', { name: /view full screen/i }))
    expect(region.className).toMatch(/fixed inset-0/)
    expect(screen.getByRole('button', { name: /exit full screen/i })).toHaveAttribute('aria-pressed', 'true')
    expect(document.body.style.overflow).toBe('hidden')
    // Same element, not a remount: the running app keeps its state.
    expect(screen.getByTitle(/live preview/i)).toBe(frame)

    await user.keyboard('{Escape}')
    expect(region.className).not.toMatch(/fixed/)
    expect(document.body.style.overflow).not.toBe('hidden')
    expect(screen.getByRole('button', { name: /view full screen/i })).toHaveFocus()
  })

  test('the sandbox is unchanged in full screen', async () => {
    const user = userEvent.setup()
    renderPanel()
    await user.click(await screen.findByRole('button', { name: /view full screen/i }))
    expect(screen.getByTitle(/live preview/i)).toHaveAttribute('sandbox', PREVIEW_SANDBOX)
  })

  test('an archived session cannot be expanded', () => {
    renderPanel({ archived: true })
    expect(screen.getByRole('button', { name: /view full screen/i })).toBeDisabled()
  })
})

describe('PreviewPanel rebuild after a workspace loss', () => {
  const panel = (b: { state: 'none' | 'building' | 'succeeded' | 'failed'; reloadId: number }) => (
    <PreviewPanel sessionId="s1" archived={false} build={b} eventsLoading={false} />
  )

  test('a missing preview asks for one rebuild and loads the iframe when the new build lands', async () => {
    api.mint.mockResolvedValueOnce(token(false)).mockResolvedValue(token(true))
    const { rerender } = render(panel(build))

    expect(await screen.findByText(/rebuilding the preview/i)).toBeInTheDocument()
    expect(api.rebuild).toHaveBeenCalledTimes(1)
    expect(screen.queryByTitle(/live preview/i)).not.toBeInTheDocument()

    // The worker's build step succeeds: a newer build event reloads the preview by itself.
    rerender(panel({ state: 'succeeded', reloadId: 9 }))
    expect(await screen.findByTitle(/live preview/i)).toBeInTheDocument()
    expect(screen.queryByText(/rebuilding the preview/i)).not.toBeInTheDocument()
    expect(api.rebuild).toHaveBeenCalledTimes(1)
  })

  test('an available preview never asks for a rebuild', async () => {
    render(panel(build))
    await screen.findByTitle(/live preview/i)
    expect(api.rebuild).not.toHaveBeenCalled()
  })

  test('a failed request shows the error and the button asks again', async () => {
    const user = userEvent.setup()
    api.mint.mockResolvedValue(token(false))
    api.rebuild.mockRejectedValueOnce(new Error('boom')).mockResolvedValue({})
    render(panel(build))

    expect(await screen.findByText(/couldn't rebuild the preview/i)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: /^rebuild preview$/i }))
    expect(api.rebuild).toHaveBeenCalledTimes(2)
    expect(await screen.findByText(/rebuilding the preview/i)).toBeInTheDocument()
  })

  test('a build that fails during the rebuild ends the wait, but only once this rebuild started building', async () => {
    api.mint.mockResolvedValue(token(false))
    // The latest event is an OLD failed build: it must not end the wait on its own.
    const { rerender } = render(panel({ state: 'failed', reloadId: 3 }))
    expect(await screen.findByText(/rebuilding the preview/i)).toBeInTheDocument()

    rerender(panel({ state: 'building', reloadId: 3 }))
    rerender(panel({ state: 'failed', reloadId: 3 }))
    expect(await screen.findByText(/couldn't rebuild the preview/i)).toBeInTheDocument()
  })

  test('there is no automatic loop: a second missing preview waits for the manual button', async () => {
    api.mint.mockResolvedValue(token(false))
    api.rebuild.mockRejectedValue(new Error('boom'))
    const { rerender } = render(panel(build))
    await screen.findByText(/couldn't rebuild the preview/i)

    rerender(panel({ state: 'succeeded', reloadId: 12 }))
    await screen.findByText(/couldn't rebuild the preview/i)
    expect(api.rebuild).toHaveBeenCalledTimes(1)
  })

  test('the empty state is not drawn under the rebuilding message', async () => {
    api.mint.mockResolvedValue(token(false))
    render(panel(build))
    expect(await screen.findByText(/rebuilding the preview/i)).toBeInTheDocument()
    expect(screen.queryByText(/no preview yet/i)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^load preview$/i })).not.toBeInTheDocument()
  })

  test('a running turn (409 turn_active) is waited for, not shown as an error', async () => {
    api.mint.mockResolvedValueOnce(token(false)).mockResolvedValue(token(true))
    api.rebuild.mockRejectedValue(new ApiError('a turn is already in progress', 409, 'turn_active'))
    const { rerender } = render(panel(build))

    expect(await screen.findByText(/rebuilding the preview/i)).toBeInTheDocument()
    expect(screen.queryByText(/couldn't rebuild the preview/i)).not.toBeInTheDocument()

    // The assistant's turn builds: the new build event brings the preview in.
    rerender(panel({ state: 'succeeded', reloadId: 15 }))
    expect(await screen.findByTitle(/live preview/i)).toBeInTheDocument()
  })

  test('nothing to rebuild from (409 nothing_to_rebuild) is an error with the button', async () => {
    api.mint.mockResolvedValue(token(false))
    api.rebuild.mockRejectedValue(new ApiError('no build to restore the preview from', 409, 'nothing_to_rebuild'))
    render(panel(build))
    expect(await screen.findByText(/couldn't rebuild the preview/i)).toBeInTheDocument()
  })
})
