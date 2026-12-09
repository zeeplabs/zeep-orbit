import { describe, test, expect, vi, beforeAll } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { TableDef } from '@/lib/api'
import TableCard from './TableCard'

// Restricted access needs `_auth_users`, which exists for every end-user login: email/password or a
// provider such as Google. The card used to enable it only for email, so a Google-only app could not
// pick Restricted or point a column at `_auth_users`.
beforeAll(() => {
  const proto = Element.prototype as unknown as Record<string, unknown>
  proto.hasPointerCapture ??= () => false
  proto.setPointerCapture ??= () => {}
  proto.releasePointerCapture ??= () => {}
  proto.scrollIntoView ??= () => {}
})

const draft: TableDef = { name: 'notes', rls: '', columns: [{ name: 'owner_ref', type: 'uuid' }] } as unknown as TableDef

function setup(endUserAuthEnabled: boolean) {
  return render(
    <TableCard
      appId="app-1"
      table={draft}
      otherTables={[]}
      endUserAuthEnabled={endUserAuthEnabled}
      locked={false}
      startInEdit
      onEnterEdit={vi.fn()}
      onExitEdit={vi.fn()}
      onCreate={vi.fn()}
      onUpdate={vi.fn()}
      onDelete={vi.fn()}
      onSaved={vi.fn()}
      onDiscardDraft={vi.fn()}
      onDeleted={vi.fn()}
    />,
  )
}

describe('TableCard access level', () => {
  test('with an end-user login on, Restricted and Policy can be picked and there is no warning', async () => {
    setup(true)
    expect(screen.queryByText(/requires an end-user login/i)).not.toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getAllByRole('combobox')[0])
    expect(await screen.findByRole('option', { name: /restricted|restrito/i })).not.toHaveAttribute('aria-disabled', 'true')
  })

  test('with no end-user login, Restricted is disabled and the hint says what is needed (email/password or Google)', async () => {
    setup(false)
    expect(screen.getByText(/requires an end-user login \(email\/password or Google\)/i)).toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getAllByRole('combobox')[0])
    expect(await screen.findByRole('option', { name: /restricted|restrito/i })).toHaveAttribute('aria-disabled', 'true')
  })
})
