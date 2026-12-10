import { describe, test, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

vi.mock('@/lib/api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/lib/api')>()),
  useBuilderPreviewToken: () => ({
    mutateAsync: vi.fn().mockResolvedValue({
      url: '/dashboard/api/builder/sessions/s1/p/tok/',
      expires_at: new Date(Date.now() + 10 * 60_000).toISOString(),
    }),
  }),
}))

import { PreviewPanel, PREVIEW_SANDBOX } from './PreviewPanel'

const build = { state: 'succeeded', reloadId: 3 } as const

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
