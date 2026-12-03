import { describe, test, expect } from 'vitest'
import { endUserAuthEnabled } from './appAuth'

describe('endUserAuthEnabled', () => {
  test('email/password on', () => {
    expect(endUserAuthEnabled({ auth_email_enabled: true })).toBe(true)
  })

  // The reported case: an app that only uses Google login.
  test('Google only, email off', () => {
    expect(endUserAuthEnabled({ auth_email_enabled: false, auth_providers: { google: { enabled: true } } })).toBe(true)
  })

  test('a provider that is configured but turned off does not count', () => {
    expect(endUserAuthEnabled({ auth_email_enabled: false, auth_providers: { google: { enabled: false } } })).toBe(false)
  })

  test('no login at all', () => {
    expect(endUserAuthEnabled({ auth_email_enabled: false })).toBe(false)
    expect(endUserAuthEnabled({ auth_email_enabled: false, auth_providers: {} })).toBe(false)
  })
})
