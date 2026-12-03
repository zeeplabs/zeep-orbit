import { describe, test, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { DataTable } from './DataTable'

type Row = { id: string; name: string }
const columns = [{ key: 'name', header: 'Name', render: (r: Row) => r.name }]

// A horizontal page scroll in the Data Browser (a wide table widened the whole page, not only the
// table). Cause: the `sr-only` cells of the table (position: absolute) have no positioned
// ancestor, so they escape the scroller's overflow clip and, in the last column, extend the page.
// jsdom has no layout, so this guards the cause: the scroller must be the containing block.
// Layout itself was checked in a real browser at 320 to 1920 px.
describe('DataTable scroller', () => {
  test('is positioned, so its sr-only cells cannot widen the page', () => {
    render(
      <DataTable<Row>
        rows={[{ id: '1', name: 'a' }]}
        columns={columns}
        getRowId={(r: Row) => r.id}
        rowActions={() => <button type="button">x</button>}
      />,
    )
    const scroller = screen.getByTestId('data-table-scroll')
    expect(scroller).toHaveClass('relative', 'overflow-x-auto')
    // The cell that triggered it: the hidden header of the actions column lives inside the scroller.
    expect(scroller.querySelector('th .sr-only')).not.toBeNull()
  })
})
