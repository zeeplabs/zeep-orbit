import { describe, test, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { NetworkIsolationBanner } from './NetworkIsolationBanner'

describe('NetworkIsolationBanner', () => {
  test('a failed self-test says the builder reaches destinations that must be blocked', () => {
    render(<NetworkIsolationBanner state="failed" />)
    expect(screen.getByTestId('network-isolation-banner')).toHaveTextContent(/can reach destinations that should be blocked/)
  })

  test('an unverified state asks for the docs, not for a fix', () => {
    render(<NetworkIsolationBanner state="unverified" />)
    expect(screen.getByTestId('network-isolation-banner')).toHaveTextContent(/not verified/)
  })

  test('verified, missing (any user but a superadmin) and unknown values render nothing', () => {
    const { container, rerender } = render(<NetworkIsolationBanner state="verified" />)
    expect(container).toBeEmptyDOMElement()
    rerender(<NetworkIsolationBanner />)
    expect(container).toBeEmptyDOMElement()
    rerender(<NetworkIsolationBanner state={'something-new' as never} />)
    expect(container).toBeEmptyDOMElement()
  })
})
