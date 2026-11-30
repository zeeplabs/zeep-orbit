import { describe, test, expect, vi, beforeEach } from 'vitest'
import { renderHook, act } from '@testing-library/react'

const h = vi.hoisted(() => ({ mutate: vi.fn() }))

vi.mock('@/lib/api', async (orig) => ({
  ...(await orig<typeof import('@/lib/api')>()),
  useSendBuilderMessage: () => ({ mutate: h.mutate }),
}))

import { usePlanAfterAttach } from './usePlanAfterAttach'
import type { BuilderSessionDetail } from '@/lib/api'

type Turn = { kind: string; status: string }

const session = (over: Partial<BuilderSessionDetail> = {}, turns: Turn[] = []): BuilderSessionDetail =>
  ({
    id: 's1',
    backend_app_id: null,
    backend_origin: 'none',
    status: 'idle',
    turns: turns.map((t, i) => ({ id: `t${i}`, seq: i + 1, ...t })),
    ...over,
  }) as unknown as BuilderSessionDetail

const PLAN_TEXT = "This project now has a backend. Let's plan the part that saves data: ask me what I need and propose a plan before you build."

beforeEach(() => {
  h.mutate.mockReset()
  window.sessionStorage.clear()
})

function setup(initial: BuilderSessionDetail, planningMode: 'required' | 'suggested' | 'off' | '' = 'required') {
  return renderHook(({ s }) => usePlanAfterAttach('s1', s, planningMode), { initialProps: { s: initial } })
}

describe('usePlanAfterAttach', () => {
  test('sends nothing when no attach was requested', () => {
    setup(session({ backend_app_id: 'app-1', backend_origin: 'builder' }))
    expect(h.mutate).not.toHaveBeenCalled()
  })

  test('waits for the backend, then sends one plan-first message in the UI language', () => {
    const view = setup(session({}, [{ kind: 'attach_backend', status: 'running' }]))
    act(() => view.result.current.arm())
    expect(h.mutate).not.toHaveBeenCalled() // still none, and running

    view.rerender({ s: session({}, [{ kind: 'attach_backend', status: 'completed' }]) })
    expect(h.mutate).not.toHaveBeenCalled() // completed but the session has not refreshed its backend yet

    view.rerender({ s: session({ backend_app_id: 'app-1', backend_origin: 'builder' }, [{ kind: 'attach_backend', status: 'completed' }]) })
    expect(h.mutate).toHaveBeenCalledTimes(1)
    expect(h.mutate.mock.calls[0][0]).toEqual({ content: PLAN_TEXT, plan_first: true })

    // A later refresh must not send it again.
    view.rerender({ s: session({ backend_app_id: 'app-1', backend_origin: 'builder' }, [{ kind: 'attach_backend', status: 'completed' }]) })
    expect(h.mutate).toHaveBeenCalledTimes(1)
  })

  test('a plain message when planning is off', () => {
    const view = setup(session(), 'off')
    act(() => view.result.current.arm())
    view.rerender({ s: session({ backend_app_id: 'app-1', backend_origin: 'builder' }) })
    expect(h.mutate.mock.calls[0][0]).toEqual({ content: PLAN_TEXT, plan_first: false })
  })

  test('a failed attach drops the request and sends nothing, even if the backend appears later', () => {
    const view = setup(session())
    act(() => view.result.current.arm())
    view.rerender({ s: session({}, [{ kind: 'attach_backend', status: 'failed' }]) })
    view.rerender({ s: session({ backend_app_id: 'app-1', backend_origin: 'existing' }, [{ kind: 'attach_backend', status: 'failed' }]) })
    expect(h.mutate).not.toHaveBeenCalled()
  })

  test('survives a reload: the request is remembered in sessionStorage', () => {
    const first = setup(session())
    act(() => first.result.current.arm())
    first.unmount()

    setup(session({ backend_app_id: 'app-1', backend_origin: 'builder' }))
    expect(h.mutate).toHaveBeenCalledTimes(1)
  })

  test('does not send while a turn is running or a card is pending', () => {
    const view = setup(session({ backend_app_id: 'app-1', backend_origin: 'builder', status: 'running' }))
    act(() => view.result.current.arm())
    expect(h.mutate).not.toHaveBeenCalled()
    view.rerender({ s: session({ backend_app_id: 'app-1', backend_origin: 'builder', status: 'awaiting_confirmation' }) })
    expect(h.mutate).not.toHaveBeenCalled()
    view.rerender({ s: session({ backend_app_id: 'app-1', backend_origin: 'builder', status: 'idle' }) })
    expect(h.mutate).toHaveBeenCalledTimes(1)
  })
})
