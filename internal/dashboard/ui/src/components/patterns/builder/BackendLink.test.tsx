import { describe, test, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { BackendLink } from './BackendLink'

const wrap = (id: string | null, props: { onAdd?: () => void; addDisabled?: boolean } = {}) =>
  render(
    <MemoryRouter>
      <BackendLink backendAppId={id} {...props} />
    </MemoryRouter>,
  )

describe('BackendLink', () => {
  test('a project with a backend links to the app, with the id encoded', () => {
    wrap('a/b c')
    expect(screen.getByRole('link', { name: 'Backend app' })).toHaveAttribute('href', '/apps/a%2Fb%20c')
    expect(screen.queryByText('No backend')).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Add a backend' })).not.toBeInTheDocument()
  })

  test('a project with no backend says so and offers to add one', async () => {
    const onAdd = vi.fn()
    wrap(null, { onAdd })
    expect(screen.getByText('No backend')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Backend app' })).not.toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Add a backend' }))
    expect(onAdd).toHaveBeenCalledTimes(1)
  })

  test('adding is disabled while a turn runs, and when it is not possible at all', async () => {
    const onAdd = vi.fn()
    const { unmount } = wrap(null, { onAdd, addDisabled: true })
    expect(screen.getByRole('button', { name: 'Add a backend' })).toBeDisabled()
    unmount()
    wrap(null)
    expect(screen.getByRole('button', { name: 'Add a backend' })).toBeDisabled()
  })
})
