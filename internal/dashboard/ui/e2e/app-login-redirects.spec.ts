import { test, expect, Page } from '@playwright/test'

/**
 * Google redirect allowlist (google-redirect-allowlist, GRA-07/GRA-08): the app's Login tab
 * edits auth_providers.google.redirect_allowlist. The list must survive a reload, clearing
 * it must really empty it (the key is always sent), and an invalid entry must surface the
 * server's 400 message in a toast. Uses the shared storageState from global-setup.
 */

const ALLOWLIST_LABEL = 'Allowed redirect URLs'
const EMPTY_WARNING = /any Google login that passes a redirect URL will be rejected/

async function openLoginTab(page: Page, appId: string) {
  await page.goto(`/dashboard/apps/${appId}?tab=auth`)
  await expect(page.getByRole('tab', { name: 'Login' })).toHaveAttribute('aria-selected', 'true')
}

// The Google card mounts collapsed until the app's config loads, so open it when needed.
async function openGoogleCard(page: Page) {
  const trigger = page.getByRole('button', { name: /^Google Sign in with Google/ })
  await expect(trigger).toBeVisible()
  if ((await trigger.getAttribute('aria-expanded')) !== 'true') await trigger.click()
}

async function save(page: Page) {
  await page.getByRole('button', { name: 'Save', exact: true }).click()
}

test.describe('App Login tab: allowed redirect URLs', () => {
  let appId: string

  test.beforeEach(async ({ page }) => {
    const res = await page.request.post('/dashboard/api/apps', { data: { name: `e2e_redirects_${Date.now()}` } })
    expect(res.ok(), await res.text()).toBeTruthy()
    appId = (await res.json()).id
  })

  test.afterEach(async ({ page }) => {
    if (appId) await page.request.delete(`/dashboard/api/apps/${appId}`)
  })

  test('saves, reloads, clears and rejects an invalid entry', async ({ page }) => {
    await openLoginTab(page, appId)
    await openGoogleCard(page)
    // Switches are, in order, Email and Google.
    await page.getByRole('switch').nth(1).click()
    await page.getByPlaceholder('Google OAuth Client ID').fill('client-id.apps.googleusercontent.com')
    await page.getByPlaceholder('Client Secret').fill('client-secret')

    const allowlist = page.getByLabel(ALLOWLIST_LABEL)
    await expect(allowlist).toHaveValue('')
    await expect(page.getByText(EMPTY_WARNING)).toBeVisible()

    // Add two valid entries (blank lines and spaces are dropped on save).
    await allowlist.fill('https://app.example.com/auth/done\n\n  http://127.0.0.1:*/cb/*  \n')
    await expect(page.getByText(EMPTY_WARNING)).toHaveCount(0)
    await save(page)
    await expect(page.getByText('Saved.')).toBeVisible()

    await page.reload()
    await openGoogleCard(page)
    await expect(page.getByLabel(ALLOWLIST_LABEL)).toHaveValue(
      'https://app.example.com/auth/done\nhttp://127.0.0.1:*/cb/*',
    )
    await expect(page.getByText(EMPTY_WARNING)).toHaveCount(0)

    // Clear the list: the key is still sent (as []), so the stored list is emptied.
    await page.getByLabel(ALLOWLIST_LABEL).fill('')
    await expect(page.getByText(EMPTY_WARNING)).toBeVisible()
    await save(page)
    await expect(page.getByText('Saved.')).toBeVisible()

    await page.reload()
    await openGoogleCard(page)
    await expect(page.getByLabel(ALLOWLIST_LABEL)).toHaveValue('')
    await expect(page.getByText(EMPTY_WARNING)).toBeVisible()

    // http:// on a non-loopback host is rejected by the server with a 400.
    await page.getByLabel(ALLOWLIST_LABEL).fill('http://evil.example/')
    await save(page)
    const toast = page.locator('[data-sonner-toast]').filter({ hasText: 'redirect_allowlist' })
    await expect(toast).toBeVisible()
    await expect(toast).toContainText('http://evil.example/')
    await expect(page.getByText('Saved.')).toHaveCount(0)

    // Nothing invalid was stored.
    const stored = await page.request.get(`/dashboard/api/apps/${appId}`)
    expect(stored.ok()).toBeTruthy()
    const body = await stored.json()
    expect(body.auth_providers?.google?.redirect_allowlist ?? []).toEqual([])
  })
})
