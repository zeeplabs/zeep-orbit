import { useCallback, useEffect, useRef } from 'react'
import { useTranslation } from 'react-i18next'
import { isBuilderSessionActive, useSendBuilderMessage, type BuilderPlanningMode, type BuilderSessionDetail } from '@/lib/api'

const keyOf = (sessionId: string) => `orbit.attach.plan.${sessionId}`

function readFlag(sessionId: string): boolean {
  try {
    return window.sessionStorage.getItem(keyOf(sessionId)) === '1'
  } catch {
    return false
  }
}

function writeFlag(sessionId: string, on: boolean): void {
  try {
    if (on) window.sessionStorage.setItem(keyOf(sessionId), '1')
    else window.sessionStorage.removeItem(keyOf(sessionId))
  } catch {
    // storage unavailable: the flag then lives only in the ref below
  }
}

/**
 * After a backend is attached (NB-08) the assistant should plan the part that saves data. The
 * server makes no model call for the attach itself, so the client sends the next message once the
 * attach turn has completed: a short text in the UI language (so the plan comes back in it) as a
 * plan-first turn, or a plain one when planning is off.
 *
 * `arm()` is called when the attach request is accepted. The flag survives a reload of the page
 * (sessionStorage) and is dropped when the attach turn fails, so a failed attach never sends it.
 */
export function usePlanAfterAttach(
  sessionId: string,
  session: BuilderSessionDetail | undefined,
  planningMode: BuilderPlanningMode | '',
): { arm: () => void } {
  const { t } = useTranslation()
  const { mutate: sendMessage } = useSendBuilderMessage(sessionId)
  // The ref covers a browser without storage and a second run of the effect before the send settles.
  const armed = useRef(false)
  const sending = useRef(false)

  const arm = useCallback(() => {
    armed.current = true
    writeFlag(sessionId, true)
  }, [sessionId])

  useEffect(() => {
    if (!session || sending.current) return
    if (!armed.current && !readFlag(sessionId)) return
    if (isBuilderSessionActive(session)) return

    const lastAttach = [...session.turns].reverse().find((turn) => turn.kind === 'attach_backend')
    if (lastAttach?.status === 'failed') {
      armed.current = false
      writeFlag(sessionId, false)
      return
    }
    // Wait for the backend to show up and for any pending card to be settled.
    if (!session.backend_app_id || session.status !== 'idle') return

    sending.current = true
    armed.current = false
    writeFlag(sessionId, false)
    sendMessage(
      { content: t('builder.page.addBackend.planMessage'), plan_first: planningMode !== 'off' },
      { onSettled: () => (sending.current = false) },
    )
  }, [session, sessionId, planningMode, sendMessage, t])

  return { arm }
}
