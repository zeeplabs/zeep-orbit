package githubsync

// runner.go — the scheduler of the GitHub sync (ai-builder-github-sync design
// section 3.1 and T10). The engine is not called when a turn ends: the runner
// polls Postgres for repositories that are behind and mirrors them, so a crash,
// a restart or a second replica cannot lose a wake-up. It is modelled on the
// agent Worker: a poll loop, a few slots, Poke, and a grace period on stop.
//
// Every pass:
//
//  1. read builder_settings.github_sync. With "off", repositories that were
//     receiving turns move to state off and the pass ends; nothing is deleted.
//  2. with "auto", off repositories resume (they catch up from synced_sha) and
//     synced repositories whose session moved ahead go back to pending.
//  3. when GitHub is configured (RunnerConfig.Engine returns an engine), take
//     the due repositories, up to the free slots, and sync each under the
//     session's advisory lock (PGStore.TryLock), so two replicas, or publish,
//     never mirror one session at the same time.
//
// Logging carries the session id, the outcome and the fixed reason only: never
// a GitHub response body, a token or a repository path beyond the session id.

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// Runner defaults.
const (
	DefaultRunnerPollInterval = 3 * time.Second
	DefaultRunnerConcurrency  = 2
	DefaultRunnerGrace        = 30 * time.Second
)

// RunnerConfig tunes a Runner; zero values use the defaults above.
type RunnerConfig struct {
	// Store is the sync state (required).
	Store *PGStore
	// Engine returns the engine to sync with, resolved on every pass so a
	// change of the GitHub configuration applies without a restart. A nil
	// engine with a nil error means GitHub is not configured: the pass only
	// does the setting bookkeeping and syncs nothing.
	Engine func(ctx context.Context) (*Engine, error)

	Concurrency  int
	PollInterval time.Duration
	// ShutdownGrace is how long Run waits for in-flight syncs after its context
	// is cancelled before it cancels them (state is left untouched then).
	ShutdownGrace time.Duration
	Logger        *slog.Logger
}

// Runner mirrors due repositories until stopped.
type Runner struct {
	cfg  RunnerConfig
	log  *slog.Logger
	poke chan struct{}

	slots chan struct{}
	wg    sync.WaitGroup

	mu       sync.Mutex
	inflight map[string]struct{}
}

// NewRunner returns a Runner. Store and Engine are required.
func NewRunner(cfg RunnerConfig) (*Runner, error) {
	if cfg.Store == nil {
		return nil, errors.New("githubsync: runner store is required")
	}
	if cfg.Engine == nil {
		return nil, errors.New("githubsync: runner engine function is required")
	}
	if cfg.Concurrency < 1 {
		cfg.Concurrency = DefaultRunnerConcurrency
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultRunnerPollInterval
	}
	if cfg.ShutdownGrace <= 0 {
		cfg.ShutdownGrace = DefaultRunnerGrace
	}
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Runner{
		cfg: cfg, log: log,
		poke:     make(chan struct{}, 1),
		slots:    make(chan struct{}, cfg.Concurrency),
		inflight: make(map[string]struct{}),
	}, nil
}

// Poke wakes the runner so a just-finished turn is mirrored without waiting for
// the next poll. It never blocks and is safe on a nil Runner. Other replicas
// find the work by polling.
func (r *Runner) Poke() {
	if r == nil {
		return
	}
	select {
	case r.poke <- struct{}{}:
	default:
	}
}

// Run polls until ctx is cancelled, then stops gracefully: it starts nothing
// more, waits up to ShutdownGrace for the syncs in flight and cancels the ones
// still running after that. Run returns once every sync goroutine is done and
// every session lock is released.
func (r *Runner) Run(ctx context.Context) {
	// Syncs run on their own context so cancelling ctx lets them finish.
	runCtx, cancelRuns := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelRuns()

	ticker := time.NewTicker(r.cfg.PollInterval)
	defer ticker.Stop()

	for ctx.Err() == nil {
		r.pass(ctx, runCtx)
		select {
		case <-ctx.Done():
		case <-r.poke:
		case <-ticker.C:
		}
	}

	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(r.cfg.ShutdownGrace):
		r.log.Warn("github sync: grace period over, cancelling running syncs")
		cancelRuns()
		<-done
	}
}

// pass is one poll: setting bookkeeping, then the due repositories.
func (r *Runner) pass(ctx, runCtx context.Context) {
	mode, err := r.cfg.Store.SyncSetting(ctx)
	if err != nil {
		r.logStoreErr(ctx, "read setting", err)
		return
	}
	if mode != SettingAuto {
		n, err := r.cfg.Store.ParkOff(ctx)
		if err != nil {
			r.logStoreErr(ctx, "park repositories", err)
		} else if n > 0 {
			r.log.Info("github sync: turned off, repositories parked", "repositories", n)
		}
		return
	}
	if n, err := r.cfg.Store.ResumeFromOff(ctx); err != nil {
		r.logStoreErr(ctx, "resume repositories", err)
		return
	} else if n > 0 {
		r.log.Info("github sync: turned on, repositories resumed", "repositories", n)
	}
	if _, err := r.cfg.Store.MarkBehindPending(ctx); err != nil {
		r.logStoreErr(ctx, "wake behind repositories", err)
		return
	}

	eng, err := r.cfg.Engine(ctx)
	if err != nil {
		r.logStoreErr(ctx, "resolve engine", err)
		return
	}
	if eng == nil {
		return // GitHub is not configured
	}
	r.fill(ctx, runCtx, eng)
}

// fill starts a sync for each due repository while there are free slots.
func (r *Runner) fill(ctx, runCtx context.Context, eng *Engine) {
	free := cap(r.slots) - len(r.slots)
	if free <= 0 {
		return
	}
	// Ask for more than the free slots: some due rows are already in flight on
	// this replica and are skipped below.
	due, err := r.cfg.Store.Due(ctx, free+cap(r.slots))
	if err != nil {
		r.logStoreErr(ctx, "scan due repositories", err)
		return
	}
	for _, d := range due {
		if ctx.Err() != nil {
			return
		}
		if !r.claimInflight(d.SessionID) {
			continue
		}
		select {
		case r.slots <- struct{}{}:
		default:
			r.releaseInflight(d.SessionID)
			return // at concurrency
		}
		r.wg.Add(1)
		go func(sessionID string) {
			defer r.wg.Done()
			defer func() { <-r.slots }()
			defer r.releaseInflight(sessionID)
			r.syncOne(runCtx, eng, sessionID)
			r.Poke() // a slot freed up: the next due repository need not wait
		}(d.SessionID)
	}
}

func (r *Runner) claimInflight(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.inflight[id]; ok {
		return false
	}
	r.inflight[id] = struct{}{}
	return true
}

func (r *Runner) releaseInflight(id string) {
	r.mu.Lock()
	delete(r.inflight, id)
	r.mu.Unlock()
}

// syncOne mirrors one session under its advisory lock. A panic in the engine
// or an adapter is contained: it is logged and the session stays as it was.
func (r *Runner) syncOne(ctx context.Context, eng *Engine, sessionID string) {
	defer func() {
		if rec := recover(); rec != nil {
			r.log.Error("github sync: panic while mirroring a session", "session_id", sessionID)
		}
	}()
	lock, err := r.cfg.Store.TryLock(ctx, sessionID)
	if err != nil {
		if !errors.Is(err, ErrLocked) {
			r.logStoreErr(ctx, "lock session", err)
		}
		return // another replica, or publish, has it
	}
	defer lock.Release()

	res, err := eng.Sync(ctx, sessionID)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Error("github sync: could not account for a pass", "session_id", sessionID, "err", err)
		}
		return
	}
	r.log.Info("github sync: pass done", "session_id", sessionID,
		"outcome", string(res.Outcome), "reason", res.Reason,
		"pushed", res.Mirror.Pushed, "recovered", res.Mirror.Recovered, "advanced", res.Mirror.Advanced)
}

// logStoreErr logs a failure of the runner's own queries, except the ones
// caused by a cancelled context (a shutdown).
func (r *Runner) logStoreErr(ctx context.Context, what string, err error) {
	if ctx.Err() != nil {
		return
	}
	r.log.Error("github sync: "+what+" failed", "err", err)
}
