import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'

const h = vi.hoisted(() => ({ apps: [] as { id: string; name: string }[] }))

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useApps: () => ({ data: h.apps }),
}))

import { AddBackendDialog } from './AddBackendDialog'

function setup(props: Partial<Parameters<typeof AddBackendDialog>[0]> = {}) {
  const onConfirm = vi.fn()
  const onCancel = vi.fn()
  render(<AddBackendDialog open pending={false} onConfirm={onConfirm} onCancel={onCancel} {...props} />)
  return { onConfirm, onCancel }
}

beforeEach(() => {
  h.apps = [{ id: 'a-1', name: 'clinic-api' }]
})

describe('AddBackendDialog', () => {
  test('says what is created and that it cannot be undone', () => {
    setup()
    expect(screen.getByText('Add a backend to this project')).toBeInTheDocument()
    expect(screen.getByText(/Creates a new, empty Orbit app/)).toBeInTheDocument()
    expect(screen.getByText(/This cannot be undone/)).toBeInTheDocument()
  })

  test('starts on a new backend and confirms it', async () => {
    const { onConfirm } = setup()
    await userEvent.click(screen.getByRole('button', { name: 'Add backend' }))
    expect(onConfirm).toHaveBeenCalledWith({ mode: 'new' })
  })

  test('an existing app is offered by name and confirmed with its id', async () => {
    const { onConfirm } = setup()
    await userEvent.selectOptions(screen.getByLabelText('Backend'), 'a-1')
    expect(screen.getByText(/Connects this project to the existing app “clinic-api”/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Add backend' }))
    expect(onConfirm).toHaveBeenCalledWith({ mode: 'existing', app_id: 'a-1' })
  })

  test('no existing apps: only the new backend is offered', () => {
    h.apps = []
    setup()
    expect(screen.getByLabelText('Backend').querySelectorAll('option')).toHaveLength(1)
  })

  test('while the request runs the choice and the buttons are locked', () => {
    setup({ pending: true })
    expect(screen.getByLabelText('Backend')).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Adding…' })).toBeDisabled()
  })

  test('cancel calls onCancel', async () => {
    const { onCancel } = setup()
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onCancel).toHaveBeenCalledTimes(1)
  })
})
