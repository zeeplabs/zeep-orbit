import { describe, test, expect, vi, beforeAll, beforeEach } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ApiError, type ColumnDef, type TableRetention, type TableRetentionInput } from '@/lib/api'
import TableRetentionTab from './TableRetentionTab'

// The hooks hit the dashboard API through react-query; the tab is tested against
// mocked hooks so it needs no QueryClientProvider or network.
let retention: TableRetention | null = null
const saveMutate = vi.fn<(input: TableRetentionInput) => Promise<TableRetention>>()
const previewMutate = vi.fn<(input: TableRetentionInput) => void>()
let previewData: { count: number } | undefined
let retentionError: Error | null = null
const refetch = vi.fn()

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useTableRetention: () => ({ data: retentionError ? undefined : retention, isLoading: false, error: retentionError, refetch }),
  useSetTableRetention: () => ({ mutateAsync: saveMutate, isPending: false }),
  useDeleteTableRetention: () => ({ mutateAsync: vi.fn(), isPending: false }),
  usePreviewTableRetention: () => ({
    mutate: previewMutate,
    reset: vi.fn(),
    data: previewData,
    isPending: false,
    isError: false,
  }),
  useTableRetentionRuns: () => ({ data: [], isLoading: false }),
}))

// jsdom lacks the pointer-capture and scroll APIs the Radix Select calls when it opens.
beforeAll(() => {
  const proto = Element.prototype as unknown as Record<string, unknown>
  proto.hasPointerCapture ??= () => false
  proto.setPointerCapture ??= () => {}
  proto.releasePointerCapture ??= () => {}
  proto.scrollIntoView ??= () => {}
})

beforeEach(() => {
  retention = null
  previewData = undefined
  retentionError = null
  refetch.mockReset()
  saveMutate.mockReset()
  saveMutate.mockResolvedValue({} as TableRetention)
  previewMutate.mockReset()
})

const columns: ColumnDef[] = [
  { name: 'title', type: 'text' },
  { name: 'expires_at', type: 'timestamptz' },
] as ColumnDef[]

const renderTab = () => render(<TableRetentionTab appId="app-1" tableName="events" columns={columns} />)

describe('TableRetentionTab', () => {
  test('the reference column picker lists system and timestamptz columns, not text ones', async () => {
    renderTab()
    const user = userEvent.setup()
    await user.click(screen.getByRole('combobox', { name: /reference column/i }))
    const options = await screen.findAllByRole('option')
    expect(options).toHaveLength(4)
    for (const name of ['created_at', 'updated_at', 'deleted_at', 'expires_at']) {
      expect(screen.getByRole('option', { name })).toBeInTheDocument()
    }
    expect(screen.queryByRole('option', { name: 'title' })).not.toBeInTheDocument()
  })

  test('saving an enabled config asks for confirmation first, then sends clauses explicitly', async () => {
    renderTab()
    const user = userEvent.setup()
    await user.clear(screen.getByRole('spinbutton', { name: /days/i }))
    await user.type(screen.getByRole('spinbutton', { name: /days/i }), '30')
    await user.click(screen.getByRole('button', { name: /^save$/i }))

    // Nothing is saved until the permanent-deletion warning is confirmed.
    expect(saveMutate).not.toHaveBeenCalled()
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/permanently deleted/i)).toBeInTheDocument()
    // Opening the confirmation fetches a fresh count for it.
    expect(previewMutate).toHaveBeenCalledTimes(1)

    await user.click(within(dialog).getByRole('button', { name: /save and enable/i }))
    expect(saveMutate).toHaveBeenCalledWith({ column: 'created_at', days: 30, clauses: [], enabled: true })
  })

  test('saving a disabled config needs no confirmation and still sends an empty clause list', async () => {
    retention = {
      app_id: 'app-1',
      table_name: 'events',
      column: 'expires_at',
      days: 7,
      clauses: [{ column: 'title', operator: '=', value_source: 'literal', value: 'x' }],
      enabled: true,
      last_run_at: null,
      last_deleted: null,
      last_outcome: null,
      created_at: '2026-12-01T00:00:00Z',
      updated_at: '2026-12-01T00:00:00Z',
    }
    renderTab()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /remove condition/i }))
    await user.click(screen.getByRole('switch'))
    await user.click(screen.getByRole('button', { name: /^save$/i }))
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    expect(saveMutate).toHaveBeenCalledWith({ column: 'expires_at', days: 7, clauses: [], enabled: false })
  })

  test('preview shows how many rows would be deleted now, and the confirmation repeats it', async () => {
    previewData = { count: 42 }
    renderTab()
    expect(screen.getByText('42 rows would be deleted now.')).toBeInTheDocument()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /^save$/i }))
    const dialog = await screen.findByRole('dialog')
    expect(within(dialog).getByText(/42 rows match right now/i)).toBeInTheDocument()
  })

  test('the preview button sends the unsaved draft with literal-only clauses', async () => {
    renderTab()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /add condition/i }))
    await user.type(screen.getByRole('textbox', { name: /value/i }), 'draft')
    await user.click(screen.getByRole('button', { name: /preview/i }))
    expect(previewMutate).toHaveBeenCalledWith({
      column: 'created_at',
      days: 90,
      clauses: [{ column: 'title', operator: '=', value_source: 'literal', value: 'draft' }],
      enabled: true,
    })
  })

  test('an editor (403) sees a no-access state, not an editable form', () => {
    retentionError = new ApiError('forbidden', 403)
    renderTab()
    expect(screen.getByText(/only app admins can manage retention/i)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^save/i })).not.toBeInTheDocument()
    expect(screen.queryByRole('combobox', { name: /reference column/i })).not.toBeInTheDocument()
  })

  test('another load error shows a retry instead of a blank form', async () => {
    retentionError = new ApiError('internal error', 500)
    renderTab()
    expect(screen.getByRole('alert')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^save/i })).not.toBeInTheDocument()
    await userEvent.setup().click(screen.getByRole('button', { name: /try again/i }))
    expect(refetch).toHaveBeenCalledTimes(1)
  })
})
