import { describe, test, expect } from 'vitest'
import { buildTurnViews, completedAttachSeq } from './builderModel'
import type { BuilderEvent, BuilderTurn } from '@/lib/api'

const turn = (seq: number, kind: BuilderTurn['kind'], status: BuilderTurn['status']): BuilderTurn => ({
  id: `t${seq}`,
  seq,
  kind,
  status,
  commit_sha: status === 'completed' ? `sha${seq}` : '',
  error_code: null,
  created_at: '2026-01-01T00:00:00Z',
  finished_at: null,
  mode: 'build',
  brief_version: null,
  milestone: null,
})

describe('completedAttachSeq', () => {
  test('is null without an attach turn', () => {
    expect(completedAttachSeq([turn(1, 'chat', 'completed')])).toBeNull()
  })

  test('ignores an attach that failed or is still running', () => {
    expect(completedAttachSeq([turn(1, 'attach_backend', 'failed'), turn(2, 'attach_backend', 'running')])).toBeNull()
  })

  test('is the seq of the completed attach', () => {
    expect(completedAttachSeq([turn(1, 'chat', 'completed'), turn(2, 'attach_backend', 'completed'), turn(3, 'chat', 'completed')])).toBe(2)
  })
})

describe('attach events in the timeline', () => {
  const ev = (id: number, type: BuilderEvent['type'], payload: object): BuilderEvent =>
    ({ id, turn_id: 't1', type, payload, created_at: '2026-01-01T00:00:00Z' }) as BuilderEvent

  const entries = (events: BuilderEvent[]) =>
    buildTurnViews([turn(1, 'attach_backend', 'completed')], events).flatMap((v) =>
      v.segments.flatMap((s) => (s.kind === 'activity' ? s.entries : [])),
    )

  test('backend_attached is a success row, and a warning when the rebuild failed', () => {
    const ok = entries([ev(1, 'backend_attached', { mode: 'new', build: 'succeeded' })])
    expect(ok).toHaveLength(1)
    expect(ok[0]).toMatchObject({ labelKey: 'backendAttached', tone: 'success' })
    const failed = entries([ev(2, 'backend_attached', { mode: 'new', build: 'failed' })])
    expect(failed[0]).toMatchObject({ labelKey: 'backendAttachedBuildFailed', tone: 'warning' })
  })

  test('plan_dismissed is a neutral row', () => {
    expect(entries([ev(3, 'plan_dismissed', { reason: 'backend_added' })])[0]).toMatchObject({
      labelKey: 'planDismissed',
      tone: 'neutral',
    })
  })
})
