import { describe, test, expect, vi, beforeAll } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { TableDef } from '@/lib/api'
import TableCard from './TableCard'

// Issue #78: a unique index can carry an optional condition (partial index), edited as structured
// clauses and sent to the backend as `where`.
beforeAll(() => {
  const proto = Element.prototype as unknown as Record<string, unknown>
  proto.hasPointerCapture ??= () => false
  proto.setPointerCapture ??= () => {}
  proto.releasePointerCapture ??= () => {}
  proto.scrollIntoView ??= () => {}
})

const draft = {
  name: 'orders',
  rls: '',
  columns: [
    { name: 'email', type: 'text' },
    { name: 'status', type: 'text' },
  ],
  indexes: [{ name: 'one_open_per_email', columns: ['email'], unique: true }],
} as unknown as TableDef

function setup() {
  const onCreate = vi.fn().mockResolvedValue({ ...draft, id: 't-1' })
  render(
    <TableCard
      appId="app-1"
      table={draft}
      otherTables={[]}
      endUserAuthEnabled={false}
      locked={false}
      startInEdit
      onEnterEdit={vi.fn()}
      onExitEdit={vi.fn()}
      onCreate={onCreate}
      onUpdate={vi.fn()}
      onDelete={vi.fn()}
      onSaved={vi.fn()}
      onDiscardDraft={vi.fn()}
      onDeleted={vi.fn()}
    />,
  )
  return { onCreate, user: userEvent.setup() }
}

describe('TableCard partial index condition', () => {
  test('a condition added to an index is sent as where', async () => {
    const { onCreate, user } = setup()

    await user.click(screen.getByRole('button', { name: /add condition/i }))
    // The new clause row adds two comboboxes (column, operator); the column one comes first.
    const combos = screen.getAllByRole('combobox')
    await user.click(combos[combos.length - 2])
    await user.click(within(await screen.findByRole('listbox')).getByRole('option', { name: 'status' }))
    await user.type(screen.getByPlaceholderText('Value'), 'open')

    await user.click(screen.getByRole('button', { name: /save table/i }))

    expect(onCreate).toHaveBeenCalledTimes(1)
    const sent = onCreate.mock.calls[0][0]
    expect(sent.indexes[0].where).toEqual([{ column: 'status', operator: '=', value: 'open' }])
  })

  test('a condition without a value blocks the save with an explanation', async () => {
    const { onCreate, user } = setup()

    await user.click(screen.getByRole('button', { name: /add condition/i }))
    const combos = screen.getAllByRole('combobox')
    await user.click(combos[combos.length - 2])
    await user.click(within(await screen.findByRole('listbox')).getByRole('option', { name: 'status' }))

    await user.click(screen.getByRole('button', { name: /save table/i }))

    expect(onCreate).not.toHaveBeenCalled()
    expect(screen.getByText(/every index condition needs a column/i)).toBeInTheDocument()
  })
})
