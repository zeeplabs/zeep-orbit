import { useTranslation } from 'react-i18next'
import { Icon } from '@/components/ui/icon'
import type { BuilderNetworkIsolation } from '@/lib/api'

/**
 * Tells a superadmin that the builder's network self-test did not pass. The server only sends
 * `network_isolation` to a superadmin, so a missing value (any other user, or a builder that did
 * not answer) renders nothing; `verified` renders nothing too.
 */
export function NetworkIsolationBanner({ state }: { state?: BuilderNetworkIsolation }) {
  const { t } = useTranslation()
  if (state !== 'failed' && state !== 'unverified') return null
  const failed = state === 'failed'
  return (
    <div
      role="status"
      data-testid="network-isolation-banner"
      className="mb-4 flex items-start gap-2 rounded-[10px] px-3 py-2 text-[13px]"
      style={{
        background: failed ? 'var(--danger-tint)' : 'var(--warning-tint)',
        color: failed ? 'var(--danger)' : 'var(--warning-text)',
      }}
    >
      <Icon name="warning" size={16} className="mt-[1px] shrink-0" />
      <span>{t(failed ? 'builder.networkIsolation.failed' : 'builder.networkIsolation.unverified')}</span>
    </div>
  )
}
