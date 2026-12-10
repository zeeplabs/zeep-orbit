package agent

// rebuild.go — the rebuild-preview turn (builder-preview-rehydrate T2). No
// model call and no commit: when the builder lost its workspace the code is
// restored from the snapshots (the restoring sandbox does it on the first
// call), then installed and built, so the preview exists again. The build
// events it emits are what makes the dashboard reload the iframe.

import (
	"context"

	"github.com/zeeplabs/zeep-orbit/internal/agent/sandbox"
	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
)

// CodeRebuildFailed is the generic error code of a rebuild turn whose install
// or build did not succeed (the build_failed event carries the output tail).
const CodeRebuildFailed = "rebuild_failed"

// runRebuild executes a rebuild-preview turn: install, then build. It never
// changes the tree, so the turn has no commit and the session head stays put.
// A failed step fails the turn, unlike revert and attach whose turn also did
// something else the user asked for: here the build is the whole job.
func (r *run) runRebuild(ctx context.Context) (*outcome, error) {
	if err := r.emit(ctx, EventTurnStarted, map[string]any{"seq": r.turn.Seq, "kind": store.KindRebuildPreview}); err != nil {
		return nil, err
	}
	tctx, cancel := context.WithTimeout(ctx, r.lim.MaxTurnDuration)
	defer cancel()

	for _, step := range []sandbox.BuildStep{sandbox.StepInstall, sandbox.StepBuild} {
		status, err := r.buildStep(ctx, tctx, step, "rebuild-"+r.turn.ID+"-"+string(step))
		if err != nil {
			return nil, err
		}
		if status != RevertBuildSucceeded {
			return &outcome{status: store.TurnFailed, code: CodeRebuildFailed}, nil
		}
	}
	return &outcome{status: store.TurnCompleted}, nil
}
