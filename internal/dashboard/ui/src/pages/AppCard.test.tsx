import { describe, test, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'
import type { AppDef } from '@/lib/api'
import { AppCard } from './AppsPage'

// The whole backend-app card opens the app (it used to need the pencil button). The title is the
// one real link, stretched over the card, and the footer buttons keep their own actions.
const app = {
  id: 'app-1',
  name: 'okrcenter',
  auth_email_enabled: true,
  owner_id: 'u1',
  owner_name: 'Vitor',
  tables: [],
} as unknown as AppDef

function Where() {
  const l = useLocation()
  return <div data-testid="where">{l.pathname + l.search}</div>
}

function setup(over: { onDelete?: () => void; onUsers?: () => void } = {}) {
  const onDelete = over.onDelete ?? vi.fn()
  const onUsers = over.onUsers ?? vi.fn()
  render(
    <MemoryRouter initialEntries={['/apps']}>
      <Routes>
        <Route path="/apps" element={<AppCard app={app} currentUserId="u2" onDelete={onDelete} onUsers={onUsers} />} />
        <Route path="*" element={<Where />} />
      </Routes>
    </MemoryRouter>,
  )
  return { onDelete, onUsers }
}

describe('AppCard', () => {
  test('the app name is a link to the details, and there is no edit button', () => {
    setup()
    expect(screen.getByRole('link', { name: 'okrcenter' })).toHaveAttribute('href', '/apps/app-1')
    expect(screen.queryByRole('button', { name: /edit/i })).not.toBeInTheDocument()
    expect(screen.queryByTitle(/edit app/i)).not.toBeInTheDocument()
  })

  test('the link covers the card: stretched over it, with a visible keyboard focus', () => {
    setup()
    const cls = screen.getByRole('link', { name: 'okrcenter' }).className
    expect(cls).toContain('after:absolute')
    expect(cls).toContain('after:inset-0')
    expect(cls).toContain('focus-visible:after:ring-2')
  })

  test('the footer sits above the stretched link, so its buttons are not covered', () => {
    setup()
    const footer = screen.getByRole('button', { name: /users/i }).parentElement as HTMLElement
    expect(footer).toHaveClass('relative', 'z-10')
  })

  test('Users, API docs and Delete keep their own actions and do not open the details', async () => {
    const open = vi.spyOn(window, 'open').mockImplementation(() => null)
    const { onDelete, onUsers } = setup()
    const user = userEvent.setup()

    await user.click(screen.getByRole('button', { name: /users/i }))
    expect(onUsers).toHaveBeenCalledWith(app)

    await user.click(screen.getByRole('button', { name: /api docs/i }))
    expect(open).toHaveBeenCalledWith('/docs/okrcenter', '_blank')

    await user.click(screen.getByTitle(/delete app/i))
    expect(onDelete).toHaveBeenCalledWith(app)

    expect(screen.queryByTestId('where')).not.toBeInTheDocument()
    open.mockRestore()
  })

  test('Enter on the link opens the details', async () => {
    setup()
    const user = userEvent.setup()
    screen.getByRole('link', { name: 'okrcenter' }).focus()
    await user.keyboard('{Enter}')
    expect(screen.getByTestId('where')).toHaveTextContent('/apps/app-1')
  })
})
