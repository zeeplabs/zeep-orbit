import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { Button } from '@/components/ui/button'
import { Icon } from '@/components/ui/icon'
import { EmptyState, ErrorState } from '@/components/patterns/states'
import { StatusPill } from '@/components/patterns/StatusPill'
import { ApiError, useBuilderPreviewToken, useRebuildBuilderPreview } from '@/lib/api'
import { isSameOriginPath, type BuildSummary } from './builderModel'

/**
 * The preview runs LLM-generated code. It must stay in an opaque origin so it can never call
 * the dashboard API as the signed-in user (design section 10). Never grant the sandbox its
 * origin back: the token list below is closed on purpose.
 */
export const PREVIEW_SANDBOX = 'allow-scripts allow-forms allow-popups allow-modals'

/** Mint a new preview token this long before the current one (10 minutes) expires. */
const TOKEN_REFRESH_MARGIN_MS = 60_000
/** A cached token with less than this left is not reused for a (re)load. */
const TOKEN_MIN_REMAINING_MS = 90_000
/** Used only if the server's expires_at cannot be parsed. */
const TOKEN_FALLBACK_TTL_MS = 9 * 60_000
/** A rebuild turn is bounded to 10 minutes server side; give up waiting a little after that. */
const REBUILD_GIVE_UP_MS = 11 * 60_000

interface PreviewToken {
  url: string
  expiresAt: number
  /** The builder has a preview to serve. False means its workspace was lost. */
  available: boolean
}

interface PreviewPanelProps {
  sessionId: string
  archived: boolean
  build: BuildSummary
  /** The event log has not loaded yet, so `build` is not meaningful. */
  eventsLoading: boolean
}

export function PreviewPanel({ sessionId, archived, build, eventsLoading }: PreviewPanelProps) {
  const { t } = useTranslation()
  const { mutateAsync: mintToken } = useBuilderPreviewToken(sessionId)
  const { mutateAsync: rebuild } = useRebuildBuilderPreview(sessionId)

  const mintRef = useRef(mintToken)
  const rebuildRef = useRef(rebuild)
  useEffect(() => {
    mintRef.current = mintToken
    rebuildRef.current = rebuild
  }, [mintToken, rebuild])

  const tokenRef = useRef<PreviewToken | null>(null)
  const loadSeq = useRef(0)
  const [expiresAt, setExpiresAt] = useState<number | null>(null)
  const [phase, setPhase] = useState<'idle' | 'loading' | 'ready' | 'error' | 'rebuilding' | 'rebuildError'>('idle')
  // The panel asks for one automatic rebuild per visit: a session whose build always fails must
  // not loop. The manual button is always allowed.
  const autoRebuildTried = useRef(false)
  const rebuilding = useRef(false)
  const sawBuilding = useRef(false)
  // `key` remounts the iframe, which is what forces a reload even when the src is unchanged.
  const [frame, setFrame] = useState<{ src: string; key: number } | null>(null)
  const [loaded, setLoaded] = useState(false)
  // Full-screen is an overlay inside the dashboard, not the browser Fullscreen API: the iframe is
  // the same element in both modes, so the running preview keeps its state and its sandbox.
  const [expanded, setExpanded] = useState(false)
  const expandBtnRef = useRef<HTMLButtonElement>(null)

  const ensureToken = useCallback(async (): Promise<PreviewToken> => {
    const cached = tokenRef.current
    if (cached && cached.expiresAt - Date.now() > TOKEN_MIN_REMAINING_MS) return cached
    const res = await mintRef.current()
    // The server answers a same-origin path; refuse anything else as an iframe src.
    if (!isSameOriginPath(res.url)) throw new Error('unexpected preview url')
    const parsed = Date.parse(res.expires_at)
    const token = {
      url: res.url,
      expiresAt: Number.isNaN(parsed) ? Date.now() + TOKEN_FALLBACK_TTL_MS : parsed,
      available: res.available !== false,
    }
    tokenRef.current = token
    setExpiresAt(token.expiresAt)
    return token
  }, [])

  const startRebuild = useCallback(async (manual: boolean) => {
    if (rebuilding.current) return
    if (!manual && autoRebuildTried.current) {
      setPhase('rebuildError')
      return
    }
    autoRebuildTried.current = true
    rebuilding.current = true
    sawBuilding.current = false
    setPhase('rebuilding')
    try {
      await rebuildRef.current()
      // The token minted before says "no preview": the next load must ask again.
      tokenRef.current = null
      setExpiresAt(null)
    } catch (err) {
      // A turn is already running (the assistant is working): its build brings the preview, so
      // keep waiting instead of showing an error. Anything else, including "nothing to rebuild
      // from", is a failure the user can retry.
      if (err instanceof ApiError && err.status === 409 && err.reason === 'turn_active') {
        tokenRef.current = null
        setExpiresAt(null)
        return
      }
      rebuilding.current = false
      setPhase('rebuildError')
    }
  }, [])

  const load = useCallback(
    async (manual = false) => {
      const seq = ++loadSeq.current
      // A rebuild is running: its build events call load() again when there is something to show.
      if (!rebuilding.current) setPhase('loading')
      try {
        const token = await ensureToken()
        if (seq !== loadSeq.current) return
        if (!token.available) {
          await startRebuild(manual)
          return
        }
        rebuilding.current = false
        setFrame((prev) => ({ src: token.url, key: (prev?.key ?? 0) + 1 }))
        setLoaded(false)
        setPhase('ready')
      } catch {
        // useBuilderPreviewToken already toasted a server failure.
        if (seq === loadSeq.current) setPhase('error')
      }
    },
    [ensureToken, startRebuild],
  )

  // Load on the first successful build and reload on every new one. build.reloadId is the id of
  // the newest build event, so a poll that brings nothing new does not touch the iframe.
  const autoLoad = !archived && !eventsLoading && build.reloadId > 0
  useEffect(() => {
    if (autoLoad) void load()
  }, [autoLoad, build.reloadId, load])

  // While a rebuild runs, a build that fails ends the wait. Ignore the failure of an earlier build
  // that is still the latest event until this rebuild's own build has started.
  useEffect(() => {
    if (phase !== 'rebuilding') return
    if (build.state === 'building') sawBuilding.current = true
    else if (sawBuilding.current && build.state === 'failed') {
      rebuilding.current = false
      setPhase('rebuildError')
    }
  }, [phase, build.state])
  useEffect(() => {
    if (phase !== 'rebuilding') return
    const id = window.setTimeout(() => {
      rebuilding.current = false
      setPhase('rebuildError')
    }, REBUILD_GIVE_UP_MS)
    return () => window.clearTimeout(id)
  }, [phase])

  // Keep a fresh token ready so a reload never waits on (or fails with) an expired one. This
  // does not navigate the iframe, so the running preview keeps its state.
  useEffect(() => {
    if (expiresAt === null || archived) return
    const delay = Math.max(5_000, expiresAt - Date.now() - TOKEN_REFRESH_MARGIN_MS)
    const id = window.setTimeout(() => {
      tokenRef.current = null
      // A hidden tab does not need a token; the next (re)load mints one.
      if (document.visibilityState !== 'visible') {
        setExpiresAt(null)
        return
      }
      ensureToken().catch(() => setExpiresAt(null))
    }, delay)
    return () => window.clearTimeout(id)
  }, [expiresAt, archived, ensureToken])

  useEffect(() => {
    if (!expanded) return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') setExpanded(false)
    }
    window.addEventListener('keydown', onKey)
    const prevOverflow = document.body.style.overflow
    document.body.style.overflow = 'hidden'
    const btn = expandBtnRef.current
    return () => {
      window.removeEventListener('keydown', onKey)
      document.body.style.overflow = prevOverflow
      btn?.focus()
    }
  }, [expanded])

  // An archived session has no preview to expand.
  useEffect(() => {
    if (archived) setExpanded(false)
  }, [archived])

  const visibleFrame = !archived && phase !== 'error' && phase !== 'rebuildError' ? frame : null
  const showFrame = visibleFrame !== null
  const showOverlay = phase === 'loading' || phase === 'rebuilding' || (showFrame && !loaded)
  // Between the render that sees the first build and the effect that starts loading it.
  const starting = autoLoad && phase === 'idle'

  return (
    <section
      aria-label={t('builder.page.preview.title')}
      className={
        expanded
          ? 'fixed inset-0 z-50 flex flex-col overflow-hidden'
          : 'flex h-[65vh] min-h-[420px] flex-col overflow-hidden rounded-[14px] border lg:h-full'
      }
      style={{ background: 'var(--surface)', borderColor: 'var(--border)' }}
    >
      <div className="flex items-center gap-2 border-b px-3 py-2" style={{ borderColor: 'var(--border)' }}>
        <Icon name="preview" size={16} style={{ color: 'var(--text-tertiary)' }} />
        <h2 className="text-[13px] font-semibold" style={{ color: 'var(--text-primary)' }}>
          {t('builder.page.preview.title')}
        </h2>
        {build.state === 'building' && (
          <StatusPill label={t('builder.page.preview.building')} tone="primary" />
        )}
        {build.state === 'failed' && (
          <StatusPill label={t('builder.page.preview.buildFailedPill')} tone="danger" />
        )}
        <Button
          type="button"
          variant="ghost"
          size="sm"
          className="ml-auto gap-1.5"
          disabled={archived || phase === 'loading' || phase === 'rebuilding'}
          onClick={() => void load(true)}
        >
          <Icon name="refresh" size={15} />
          {t('builder.page.preview.reload')}
        </Button>
        <Button
          ref={expandBtnRef}
          type="button"
          variant="ghost"
          size="sm"
          className="gap-1.5"
          disabled={archived}
          aria-pressed={expanded}
          onClick={() => setExpanded((v) => !v)}
        >
          <Icon name={expanded ? 'fullscreen_exit' : 'fullscreen'} size={15} />
          {expanded ? t('builder.page.preview.exitFullscreen') : t('builder.page.preview.fullscreen')}
        </Button>
      </div>

      {build.state === 'failed' && !archived && (
        <div
          className="flex items-start gap-2 px-3 py-2 text-[12.5px]"
          style={{ background: 'var(--danger-tint)', color: 'var(--danger-text)' }}
        >
          <Icon name="error" size={15} className="mt-[1px] shrink-0" />
          {showFrame ? t('builder.page.preview.buildFailed') : t('builder.page.preview.buildFailedNoPreview')}
        </div>
      )}

      <div className="relative min-h-0 flex-1">
        {archived ? (
          <EmptyState icon="inventory_2" title={t('builder.page.preview.archived')} />
        ) : phase === 'error' ? (
          <ErrorState
            title={t('builder.page.preview.error')}
            action={{ label: t('builder.page.retry'), onClick: () => void load() }}
          />
        ) : phase === 'rebuildError' ? (
          <ErrorState
            title={t('builder.page.preview.rebuildError')}
            description={t('builder.page.preview.rebuildErrorDesc')}
            action={{ label: t('builder.page.preview.rebuild'), onClick: () => void startRebuild(true) }}
          />
        ) : visibleFrame ? (
          <iframe
            key={visibleFrame.key}
            src={visibleFrame.src}
            title={t('builder.page.preview.frameTitle')}
            sandbox={PREVIEW_SANDBOX}
            referrerPolicy="no-referrer"
            onLoad={() => setLoaded(true)}
            className="absolute inset-0 h-full w-full border-0 bg-white"
          />
        ) : !eventsLoading && phase !== 'loading' && phase !== 'rebuilding' && !starting ? (
          <EmptyState
            icon="web"
            title={t('builder.page.preview.emptyTitle')}
            description={t('builder.page.preview.emptyDesc')}
            action={{ label: t('builder.page.preview.load'), onClick: () => void load() }}
          />
        ) : null}

        {!archived && (showOverlay || (eventsLoading && !showFrame)) && (
          <div
            role="status"
            className="pointer-events-none absolute inset-0 flex items-center justify-center gap-2 text-[13px]"
            style={{ background: 'color-mix(in srgb, var(--surface) 70%, transparent)', color: 'var(--text-secondary)' }}
          >
            <Icon name="progress_activity" size={16} className="animate-spin" />
            {phase === 'rebuilding' ? (
              <span className="flex flex-col items-center gap-1 text-center">
                <span>{t('builder.page.preview.rebuilding')}</span>
                <span className="text-[12px]" style={{ color: 'var(--text-tertiary)' }}>
                  {t('builder.page.preview.rebuildingDesc')}
                </span>
              </span>
            ) : (
              t('builder.page.preview.loading')
            )}
          </div>
        )}
      </div>
    </section>
  )
}
