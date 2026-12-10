package agent

// rebuild_test.go — the rebuild-preview turn of the loop (builder-preview-rehydrate T2):
// no model call, no commit, install then build, build events for the iframe reload.

import (
	"errors"
	"strings"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/agent/sandbox"
	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
)

func newRebuildHarness(t *testing.T) (*harness, *revertSandbox) {
	t.Helper()
	h, rs := newRevertHarness(t, nil)
	h.st.turn.Kind = store.KindRebuildPreview
	h.st.turn.PendingProposal = nil
	return h, rs
}

func TestRunTurn_Rebuild_InstallsThenBuildsWithoutTheModelOrACommit(t *testing.T) {
	h, rs := newRebuildHarness(t)
	snapsBefore := len(h.st.snaps)
	h.mustRun()

	fin := h.finished()
	if fin.Status != store.TurnCompleted || fin.CommitSHA != "" || fin.ErrorCode != "" {
		t.Fatalf("finish = %+v, want completed with no commit", fin)
	}
	if h.prov.calls() != 0 || h.bud.calls != 0 {
		t.Errorf("a rebuild makes no model call and needs no budget (provider calls %d, budget checks %d)", h.prov.calls(), h.bud.calls)
	}
	if len(rs.reverts) != 0 || len(h.st.snaps) != snapsBefore {
		t.Errorf("a rebuild writes nothing: reverts %d, snapshots %d -> %d", len(rs.reverts), snapsBefore, len(h.st.snaps))
	}
	if got := strings.Join(rs.buildOpIDs, ","); got != "rebuild-turn-1-install,rebuild-turn-1-build" {
		t.Errorf("build op ids = %s, want install then build with a stable id per turn", got)
	}
	// build.reloadId follows build_succeeded, which is what reloads the iframe.
	if got := strings.Join(h.st.eventTypes(), ","); got != "turn_started,build_started,build_succeeded,build_started,build_succeeded,turn_finished" {
		t.Errorf("events = %s", got)
	}
}

func TestRunTurn_Rebuild_UsesTheConfiguredPreviewBase(t *testing.T) {
	h, rs := newRebuildHarness(t)
	h.deps.PreviewBase = func(id string) string { return "/p/" + id + "/" }
	h.mustRun()
	for i, b := range rs.previewBase {
		if b != "/p/sess-1/" {
			t.Errorf("build %d preview base = %q", i, b)
		}
	}
}

func TestRunTurn_Rebuild_FailedInstallFailsTheTurnAndSkipsTheBuild(t *testing.T) {
	h, rs := newRebuildHarness(t)
	rs.fakeSandbox.builds = []sandbox.BuildResult{{ExitCode: 1, OutputTail: "npm ERR! network"}}
	h.mustRun()

	fin := h.finished()
	if fin.Status != store.TurnFailed || fin.ErrorCode != CodeRebuildFailed {
		t.Fatalf("finish = %+v, want failed with %s", fin, CodeRebuildFailed)
	}
	if len(rs.buildOpIDs) != 1 {
		t.Errorf("build calls = %v, want the install only", rs.buildOpIDs)
	}
	if got := strings.Join(h.st.eventTypes(), ","); got != "turn_started,build_started,build_failed,error,turn_finished" {
		t.Errorf("events = %s", got)
	}
}

func TestRunTurn_Rebuild_FailedBuildFailsTheTurn(t *testing.T) {
	h, rs := newRebuildHarness(t)
	rs.fakeSandbox.builds = []sandbox.BuildResult{{ExitCode: 0}, {ExitCode: 1, OutputTail: "error TS2304"}}
	h.mustRun()

	if fin := h.finished(); fin.Status != store.TurnFailed || fin.ErrorCode != CodeRebuildFailed {
		t.Fatalf("finish = %+v, want failed with %s", fin, CodeRebuildFailed)
	}
	if got := strings.Join(h.st.eventTypes(), ","); got != "turn_started,build_started,build_succeeded,build_started,build_failed,error,turn_finished" {
		t.Errorf("events = %s", got)
	}
}

func TestRunTurn_Rebuild_BuilderUnavailableFailsTheTurnWithAGenericCode(t *testing.T) {
	h, rs := newRebuildHarness(t)
	rs.buildErr = errors.New("builder down")
	h.mustRun()

	fin := h.finished()
	if fin.Status != store.TurnFailed || fin.ErrorCode != CodeRebuildFailed {
		t.Fatalf("finish = %+v, want failed with %s", fin, CodeRebuildFailed)
	}
	if strings.Contains(fin.ErrorCode, "down") {
		t.Errorf("the raw builder error must not reach the code: %q", fin.ErrorCode)
	}
}
