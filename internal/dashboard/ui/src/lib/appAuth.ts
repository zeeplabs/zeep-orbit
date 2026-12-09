import type { AppDef } from '@/lib/api'

/**
 * Whether the app has any end-user login turned on: email/password or any provider (Google).
 * The end-user role of a signed-in user (the JWT `role` claim, row policies, the default role of a
 * first login) exists for every provider, not only email/password: a Google-only app creates its
 * users in the same `_auth_users` table, with the app's default role. Gating the roles panel on
 * email alone left an app that only uses Google with no way to define roles or the default.
 *
 * Reads the saved app, the way the email flag is read, so an unsaved toggle on the Login tab does
 * not move the panel.
 */
export function endUserAuthEnabled(
  app: Pick<AppDef, 'auth_email_enabled'> & { auth_providers?: Record<string, { enabled?: boolean } | undefined> },
): boolean {
  if (app.auth_email_enabled) return true
  return Object.values(app.auth_providers ?? {}).some((cfg) => cfg?.enabled === true)
}
