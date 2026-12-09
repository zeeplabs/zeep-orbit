import { describe, test, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import type { AppDef } from '@/lib/api'

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useUpdateAppEnduserRoles: () => ({ mutate: vi.fn(), isPending: false }),
}))

import { EnduserRolesSection } from './AppDetailsPage'

// An app that only uses Google login had no way to define end-user roles or the default: the panel
// was shown only with email/password on. The Google login creates its users with the app's default
// role (the `_auth_users.role` column default), so the roles apply to it too.
const base = {
  id: 'app-1',
  name: 'nexus',
  enduser_roles_config: ['member', 'viewer'],
  default_enduser_role: 'member',
} as unknown as AppDef

const title = /end-user roles|papéis de usuário final/i

describe('EnduserRolesSection', () => {
  test('shown with email/password on', () => {
    render(<EnduserRolesSection app={{ ...base, auth_email_enabled: true }} />)
    expect(screen.getByText(title)).toBeInTheDocument()
  })

  test('shown for an app that only uses Google, with the roles and the default to change', () => {
    render(<EnduserRolesSection app={{ ...base, auth_email_enabled: false, auth_providers: { google: { enabled: true } } }} />)
    expect(screen.getByText(title)).toBeInTheDocument()
    expect(screen.getByText('viewer')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /set as default|definir como padrão/i })).toBeInTheDocument()
  })

  test('hidden when no end-user login is on', () => {
    const { container } = render(
      <EnduserRolesSection app={{ ...base, auth_email_enabled: false, auth_providers: { google: { enabled: false } } }} />,
    )
    expect(container).toBeEmptyDOMElement()
  })
})
