import { describe, test, expect } from 'vitest'
import { summarizeBuild } from './builderModel'
import type { BuilderEvent } from '@/lib/api'

const ev = (id: number, type: string, payload: Record<string, unknown> = {}): BuilderEvent =>
  ({ id, turn_id: 't1', type, payload, created_at: '2026-12-10T00:00:00Z' }) as BuilderEvent

describe('summarizeBuild', () => {
  test('a successful install is not a new build: the preview reloads after the build step', () => {
    const afterInstall = summarizeBuild([
      ev(1, 'build_started', { step: 'install' }),
      ev(2, 'build_succeeded', { step: 'install' }),
    ])
    expect(afterInstall).toEqual({ state: 'building', reloadId: 0 })

    const afterBuild = summarizeBuild([
      ev(1, 'build_started', { step: 'install' }),
      ev(2, 'build_succeeded', { step: 'install' }),
      ev(3, 'build_started', { step: 'build' }),
      ev(4, 'build_succeeded', { step: 'build' }),
    ])
    expect(afterBuild).toEqual({ state: 'succeeded', reloadId: 4 })
  })

  test('a build_succeeded without a step still counts', () => {
    expect(summarizeBuild([ev(5, 'build_succeeded')])).toEqual({ state: 'succeeded', reloadId: 5 })
  })

  test('a failed install leaves the build failed', () => {
    expect(summarizeBuild([ev(1, 'build_started', { step: 'install' }), ev(2, 'build_failed', { step: 'install' })])).toEqual({
      state: 'failed',
      reloadId: 0,
    })
  })
})
