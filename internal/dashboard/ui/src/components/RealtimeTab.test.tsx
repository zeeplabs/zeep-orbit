import { describe, test, expect, vi, beforeEach } from 'vitest'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { RealtimeRule, RealtimeSettings } from '@/lib/api'
import RealtimeTab from './RealtimeTab'

let settings: RealtimeSettings
let rules: RealtimeRule[]
let loadError: Error | null
const update = vi.fn()
const saveRule = vi.fn()
const deleteRule = vi.fn()

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useRealtime: () => ({ data: loadError ? undefined : settings, isLoading: false, error: loadError, refetch: vi.fn() }),
  useUpdateRealtime: () => ({ mutateAsync: update, isPending: false }),
  useRealtimeRules: () => ({ data: rules, isLoading: false, error: null, refetch: vi.fn() }),
  useRealtimeTemplates: () => ({
    data: [
      {
        id: 'service_to_user',
        rules: [
          { pattern: 'notify:{uid}', actions: ['join', 'subscribe'] },
          { pattern: 'notify:*', actions: ['join', 'publish'], principals: ['service'], public: true },
        ],
      },
    ],
  }),
  useSaveRealtimeRule: () => ({ mutateAsync: saveRule, isPending: false }),
  useDeleteRealtimeRule: () => ({ mutateAsync: deleteRule, isPending: false }),
}))

const limits = {
  connections: 1000,
  messages_per_second: 100,
  connection_messages_per_second: 10,
  channels_per_connection: 20,
  presence_bytes: 2048,
  message_bytes: 65536,
}

beforeEach(() => {
  settings = {
    enabled: true,
    allowed_origins: ['https://app.example.com'],
    quotas: { connections: 50 },
    installation: { enabled: true, available: true, limits },
  }
  rules = [{ id: 'r1', pattern: 'room:*', actions: ['join'], principals: ['user'], roles: [], public: true }]
  loadError = null
  for (const fn of [update, saveRule, deleteRule]) {
    fn.mockReset()
    fn.mockResolvedValue({})
  }
})

const renderTab = () => render(<RealtimeTab appId="app-1" />)

describe('RealtimeTab', () => {
  test('warns when the installation has realtime off', () => {
    settings.installation = { enabled: false, available: false, limits }
    renderTab()
    expect(screen.getByRole('status')).toHaveTextContent(/REALTIME_ENABLED/)
  })

  test('warns when this instance refuses connections', () => {
    settings.installation.available = false
    renderTab()
    expect(screen.getByRole('status')).toHaveTextContent(/one replica/i)
  })

  test('shows a load failure instead of an empty form', () => {
    loadError = new Error('forbidden')
    renderTab()
    expect(screen.getByRole('alert')).toHaveTextContent('forbidden')
    expect(screen.queryByRole('switch')).not.toBeInTheDocument()
  })

  test('saving sends every key, so emptied fields are cleared', async () => {
    renderTab()
    const user = userEvent.setup()
    await user.clear(screen.getByRole('textbox', { name: /allowed origins/i }))
    await user.clear(screen.getByRole('spinbutton', { name: /^connections per app/i }))
    await user.click(screen.getByRole('button', { name: /^save$/i }))
    expect(update).toHaveBeenCalledWith({ enabled: true, allowed_origins: [], quotas: {} })
  })

  test('origins are one per line and only filled quotas are sent', async () => {
    renderTab()
    const user = userEvent.setup()
    const origins = screen.getByRole('textbox', { name: /allowed origins/i })
    await user.type(origins, '{enter}  http://localhost:3000  {enter}')
    await user.type(screen.getByRole('spinbutton', { name: /channels per connection/i }), '5')
    await user.click(screen.getByRole('button', { name: /^save$/i }))
    expect(update).toHaveBeenCalledWith({
      enabled: true,
      allowed_origins: ['https://app.example.com', 'http://localhost:3000'],
      quotas: { connections: 50, channels_per_connection: 5 },
    })
  })

  // A stored quota above a lowered installation limit must not block saving.
  test('untouched quotas are not sent', async () => {
    renderTab()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /^save$/i }))
    expect(update).toHaveBeenCalledWith({ enabled: true, allowed_origins: ['https://app.example.com'] })
  })

  test('turning realtime off asks first, because it closes connections', async () => {
    renderTab()
    const user = userEvent.setup()
    await user.click(screen.getByRole('switch'))
    await user.click(screen.getByRole('button', { name: /^save$/i }))
    expect(update).not.toHaveBeenCalled()
    const dialog = await screen.findByRole('dialog')
    await user.click(within(dialog).getByRole('button', { name: /turn off/i }))
    expect(update).toHaveBeenCalledWith(expect.objectContaining({ enabled: false }))
  })

  test('deleting a rule asks first', async () => {
    renderTab()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /delete rule room:\*/i }))
    expect(deleteRule).not.toHaveBeenCalled()
    await user.click(within(await screen.findByRole('dialog')).getByRole('button', { name: /^delete$/i }))
    expect(deleteRule).toHaveBeenCalledWith('r1')
  })

  test('a new rule declares exactly one scope', async () => {
    renderTab()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /add rule/i }))
    const drawer = await screen.findByRole('dialog')
    await user.type(within(drawer).getByRole('textbox', { name: /channel pattern/i }), 'staff:*')
    await user.click(within(drawer).getByRole('checkbox', { name: /^publish/i }))
    await user.click(within(drawer).getByRole('radio', { name: /roles/i }))
    await user.type(within(drawer).getByRole('textbox', { name: /role names/i }), 'admin, nurse')
    // Only public rules can admit app tokens.
    expect(within(drawer).queryByRole('checkbox', { name: /app token/i })).not.toBeInTheDocument()
    await user.click(within(drawer).getByRole('button', { name: /^save rule$/i }))
    expect(saveRule).toHaveBeenCalledWith({
      pattern: 'staff:*',
      actions: ['join', 'publish'],
      principals: ['user'],
      roles: ['admin', 'nurse'],
      public: false,
    })
  })

  test('editing sends the whole rule with its id', async () => {
    renderTab()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /edit rule room:\*/i }))
    const drawer = await screen.findByRole('dialog')
    await user.click(within(drawer).getByRole('checkbox', { name: /app token/i }))
    await user.click(within(drawer).getByRole('button', { name: /^save rule$/i }))
    expect(saveRule).toHaveBeenCalledWith({
      ruleId: 'r1',
      pattern: 'room:*',
      actions: ['join'],
      principals: ['user', 'service'],
      roles: [],
      public: true,
    })
  })

  test('a template shows its rules and creates them only after confirming', async () => {
    renderTab()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: /server to user/i }))
    const dialog = await screen.findByRole('dialog')
    expect(dialog).toHaveTextContent('notify:{uid}')
    expect(saveRule).not.toHaveBeenCalled()
    await user.click(within(dialog).getByRole('button', { name: /create rules/i }))
    expect(saveRule).toHaveBeenCalledTimes(2)
  })
})
