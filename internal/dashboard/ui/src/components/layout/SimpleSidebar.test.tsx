import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import type { BuilderSession } from '@/lib/api'

const sessions = vi.hoisted(() => ({ data: [] as unknown[], loaded: true }))
vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useBuilderSessions: () => ({ data: sessions.loaded ? sessions.data : undefined, isSuccess: sessions.loaded }),
}))

import { SimpleSidebar, recentSessions } from './SimpleSidebar'

const s = (id: string, updated_at: string, title = id) => ({ id, title, updated_at }) as BuilderSession

describe('recentSessions', () => {
  test('latest first, does not mutate the input', () => {
    const input = [s('a', '2026-01-01T00:00:00Z'), s('c', '2026-03-01T00:00:00Z'), s('b', '2026-02-01T00:00:00Z')]
    expect(recentSessions(input).map((x) => x.id)).toEqual(['c', 'b', 'a'])
    expect(input.map((x) => x.id)).toEqual(['a', 'c', 'b'])
  })

  test('caps at 20 by default', () => {
    const many = Array.from({ length: 25 }, (_, i) => s(`s${i}`, `2026-01-${String(i + 1).padStart(2, '0')}T00:00:00Z`))
    expect(recentSessions(many)).toHaveLength(20)
    expect(recentSessions(many)[0].id).toBe('s24')
  })
})

describe('SimpleSidebar', () => {
  beforeEach(() => {
    sessions.loaded = true
  })

  function setup() {
    return render(
      <MemoryRouter initialEntries={['/builder/b']}>
        <SimpleSidebar footer={<div>footer</div>} />
      </MemoryRouter>,
    )
  }

  test('lists recents as links, marks the current one, falls back for an empty title', () => {
    sessions.data = [s('a', '2026-01-01T00:00:00Z', 'Clinic app'), s('b', '2026-02-01T00:00:00Z', '')]
    setup()
    const nav = screen.getByRole('navigation', { name: 'Recent' })
    const clinic = within(nav).getByRole('link', { name: 'Clinic app' })
    expect(clinic).toHaveAttribute('href', '/builder/a')
    const untitled = within(nav).getByRole('link', { name: 'Untitled project' })
    expect(untitled).toHaveAttribute('aria-current', 'page')
  })

  test('has the New project action and the footer', () => {
    sessions.data = []
    setup()
    expect(screen.getByRole('link', { name: 'New project' })).toHaveAttribute('href', '/')
    expect(screen.getByText('footer')).toBeInTheDocument()
  })

  test('with no projects yet, "Recent" shows a placeholder instead of an empty list', () => {
    sessions.data = []
    setup()
    const nav = screen.getByRole('navigation', { name: 'Recent' })
    expect(within(nav).getByText('No projects yet')).toBeInTheDocument()
    expect(within(nav).getByText(/your projects show up here/)).toBeInTheDocument()
    expect(within(nav).queryByRole('link')).not.toBeInTheDocument()
  })

  test('no placeholder while the list is loading, and none when there are projects', () => {
    sessions.data = []
    sessions.loaded = false
    const { unmount } = setup()
    expect(screen.queryByTestId('recents-empty')).not.toBeInTheDocument()
    unmount()

    sessions.loaded = true
    sessions.data = [s('a', '2026-01-01T00:00:00Z', 'Clinic app')]
    setup()
    expect(screen.queryByTestId('recents-empty')).not.toBeInTheDocument()
  })
})

describe('SimpleSidebar collapsed (builder route)', () => {
  function setup() {
    return render(
      <MemoryRouter initialEntries={['/builder/b']}>
        <SimpleSidebar collapsed footer={<div>footer</div>} />
      </MemoryRouter>,
    )
  }

  test('is 68 px wide and every entry is a link with an accessible name', () => {
    sessions.data = [s('a', '2026-01-01T00:00:00Z', 'Clinic app'), s('b', '2026-02-01T00:00:00Z', '')]
    const { container } = setup()
    expect(container.querySelector('aside')).toHaveClass('w-[68px]')
    expect(screen.getByRole('link', { name: 'New project' })).toHaveAttribute('href', '/')
    const nav = screen.getByRole('navigation', { name: 'Recent' })
    expect(within(nav).getByRole('link', { name: 'Clinic app' })).toHaveAttribute('href', '/builder/a')
  })

  test('highlights the current project and falls back for an empty title', () => {
    sessions.data = [s('b', '2026-02-01T00:00:00Z', '')]
    setup()
    expect(screen.getByRole('link', { name: 'Untitled project' })).toHaveAttribute('aria-current', 'page')
  })

  test('renders no visible text label for the entries, only the footer', () => {
    sessions.data = [s('a', '2026-01-01T00:00:00Z', 'Clinic app')]
    setup()
    expect(screen.queryByText('Clinic app')).not.toBeInTheDocument()
    expect(screen.queryByText('Recent')).not.toBeInTheDocument()
    expect(screen.getByText('footer')).toBeInTheDocument()
  })

  test('each project shows its own initial, an untitled one keeps the chat icon', () => {
    sessions.data = [
      s('a', '2026-01-01T00:00:00Z', 'clinic app'),
      s('b', '2026-02-01T00:00:00Z', 'Nutrition tracker'),
      s('c', '2026-03-01T00:00:00Z', ''),
    ]
    setup()
    const nav = screen.getByRole('navigation', { name: 'Recent' })
    expect(within(within(nav).getByRole('link', { name: 'clinic app' })).getByText('C')).toBeInTheDocument()
    expect(within(within(nav).getByRole('link', { name: 'Nutrition tracker' })).getByText('N')).toBeInTheDocument()
    expect(within(within(nav).getByRole('link', { name: 'Untitled project' })).getByText('chat_bubble')).toBeInTheDocument()
  })
})
