package dashboard

// builder_rebuild_test.go — builder-preview-rehydrate T3: POST .../preview/rebuild
// and the `available` field of the preview-token response.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/agent"
	"github.com/zeeplabs/zeep-orbit/internal/agent/sandbox"
	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
	"github.com/zeeplabs/zeep-orbit/internal/agent/tools"
	"github.com/zeeplabs/zeep-orbit/internal/builder"
)

func (e *bhEnv) rebuildPreview(t *testing.T, user *DashboardUser, sessionID string) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, e.h.RebuildPreview, user, http.MethodPost,
		"/dashboard/api/builder/sessions/"+sessionID+"/preview/rebuild", "", "id", sessionID)
}

func TestBuilderRebuildPreview_QueuesARebuildTurnAndPokesTheWorker(t *testing.T) {
	e := newBHEnv(t)
	pokes := e.withPoke()
	sess := e.createOK(t, e.viewer, e.appA) // the template commit is the snapshot to rebuild from
	e.chatTurn(t, sess, store.TurnCompleted, "sha-turn-1")

	w := e.rebuildPreview(t, e.viewer, sess.ID)
	if w.Code != http.StatusAccepted {
		t.Fatalf("want 202, got %d: %s", w.Code, w.Body.String())
	}
	got := decodeJSON[BuilderTurnView](t, w)
	if got.Kind != store.KindRebuildPreview || got.Status != store.TurnPending || got.Seq != 2 {
		t.Errorf("turn = %+v, want a pending rebuild_preview turn with seq 2", got)
	}
	if pokes.Load() != 1 {
		t.Errorf("pokes = %d, want 1", pokes.Load())
	}
	// A rebuild adds nothing to the conversation.
	if msgs, _ := e.st.ListMessages(context.Background(), sess.ID); len(msgs) != 1 {
		t.Errorf("messages = %d, a rebuild must not add any", len(msgs))
	}
}

func TestBuilderRebuildPreview_IsIdempotentWhileOneIsActive(t *testing.T) {
	e := newBHEnv(t)
	sess := e.createOK(t, e.viewer, e.appA)

	if w := e.rebuildPreview(t, e.viewer, sess.ID); w.Code != http.StatusAccepted {
		t.Fatalf("first: want 202, got %d: %s", w.Code, w.Body.String())
	}
	w := e.rebuildPreview(t, e.viewer, sess.ID)
	if w.Code != http.StatusConflict || bhErrorBody(t, w) != "a turn is already in progress" {
		t.Fatalf("second: want 409, got %d: %s", w.Code, w.Body.String())
	}
	if got := decodeJSON[map[string]string](t, w)["reason"]; got != rebuildReasonTurnActive {
		t.Errorf("reason = %q, want %q (the UI waits for the running turn instead of showing an error)", got, rebuildReasonTurnActive)
	}
	if e.turnCount(t, sess.ID) != 1 {
		t.Error("a repeated request must not queue a second install")
	}
	if w := e.message(t, e.viewer, sess.ID, `{"content":"x"}`); w.Code != http.StatusConflict {
		t.Errorf("message during a rebuild: want 409, got %d", w.Code)
	}
}

func TestBuilderRebuildPreview_NothingToRebuildFromIs409(t *testing.T) {
	e := newBHEnv(t)
	sess := e.createOK(t, e.viewer, e.appA)
	// Drop every snapshot: the code can no longer be restored.
	if _, err := e.pool.Exec(context.Background(),
		`DELETE FROM zeep_system.builder_snapshots WHERE session_id = $1`, sess.ID); err != nil {
		t.Fatal(err)
	}
	w := e.rebuildPreview(t, e.viewer, sess.ID)
	if w.Code != http.StatusConflict || bhErrorBody(t, w) != builderNothingToRebuildMsg {
		t.Fatalf("want 409 %q, got %d: %s", builderNothingToRebuildMsg, w.Code, w.Body.String())
	}
	if got := decodeJSON[map[string]string](t, w)["reason"]; got != rebuildReasonNothingToRebuild {
		t.Errorf("reason = %q, want %q", got, rebuildReasonNothingToRebuild)
	}
	if e.turnCount(t, sess.ID) != 0 {
		t.Error("a refused rebuild must not create a turn")
	}
}

func TestBuilderRebuildPreview_OwnerOnlyArchivedAndAvailability(t *testing.T) {
	e := newBHEnv(t)
	sess := e.createOK(t, e.viewer, e.appA)
	for name, u := range map[string]*DashboardUser{"outsider": e.outsider, "app admin": e.owner, "superadmin": e.super} {
		if w := e.rebuildPreview(t, u, sess.ID); w.Code != http.StatusNotFound {
			t.Errorf("%s: want 404, got %d", name, w.Code)
		}
	}
	if w := e.rebuildPreview(t, nil, sess.ID); w.Code != http.StatusUnauthorized {
		t.Errorf("no user: want 401, got %d", w.Code)
	}
	if w := e.rebuildPreview(t, e.viewer, "nope"); w.Code != http.StatusNotFound {
		t.Errorf("malformed id: want 404, got %d", w.Code)
	}
	if e.turnCount(t, sess.ID) != 0 {
		t.Error("rejected requests must not create turns")
	}

	e.fake.mu.Lock()
	e.fake.healthErr = fmt.Errorf("dial tcp builder.internal:8080: refused")
	e.fake.mu.Unlock()
	w := e.rebuildPreview(t, e.viewer, sess.ID)
	if w.Code != http.StatusServiceUnavailable || strings.Contains(w.Body.String(), "builder.internal") {
		t.Errorf("builder down: want a generic 503, got %d: %s", w.Code, w.Body.String())
	}
	e.fake.mu.Lock()
	e.fake.healthErr = nil
	e.fake.mu.Unlock()

	if err := e.st.ArchiveSession(context.Background(), e.viewer.ID, sess.ID); err != nil {
		t.Fatal(err)
	}
	if w := e.rebuildPreview(t, e.viewer, sess.ID); w.Code != http.StatusNotFound {
		t.Errorf("archived: want 404, got %d", w.Code)
	}
}

// previewAvailable rides on the preview-token request. The stub upstream of the
// token tests answers 200, so a preview exists; a 404 upstream means it does not.
func TestMintPreviewToken_AvailableFollowsTheBuilder(t *testing.T) {
	e := newBPrevEnv(t)
	w := e.do(t, e.h.MintPreviewToken, e.owner, http.MethodPost, "/x", "", "id", e.sess.ID)
	if got := decodeJSON[BuilderPreviewToken](t, w); !got.Available {
		t.Error("a builder that serves the preview: want available=true")
	}

	e.mu.Lock()
	e.upstreamDown = true
	e.mu.Unlock()
	w = e.do(t, e.h.MintPreviewToken, e.owner, http.MethodPost, "/x", "", "id", e.sess.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("a failing probe must not fail the token request: %d", w.Code)
	}
	if got := decodeJSON[BuilderPreviewToken](t, w); !got.Available {
		t.Error("a probe that fails: want available=true, never trigger a rebuild on a hiccup")
	}
}

func TestMintPreviewToken_NoPreviewIsNotAvailable(t *testing.T) {
	// bhFakeSandbox.Preview answers 404, like a builder without .orbit/preview.
	e := newBHEnv(t)
	sess := e.createOK(t, e.viewer, e.appA)
	signer, err := builder.NewSigner([]byte(bprevSecret))
	if err != nil {
		t.Fatal(err)
	}
	h := NewBuilderHandler(e.pool, BuilderHandlerConfig{Store: e.st, Sandbox: e.fake, PreviewSigner: signer})
	w := e.do(t, h.MintPreviewToken, e.viewer, http.MethodPost, "/x", "", "id", sess.ID)
	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := decodeJSON[BuilderPreviewToken](t, w); got.Available {
		t.Error("a 404 from the builder: want available=false")
	}
}

// End to end against the real builder and git: the builder loses the session's
// workspace (what a restart without a persistent /work does), the preview probe
// says so, and the rebuild turn restores the code from the snapshots, installs,
// builds and brings the preview back with no model call.
func TestBuilderRebuildPreview_AgainstRealBuilderBringsBackALostPreview(t *testing.T) {
	e := newBHEnv(t)
	real := newRealBuilderWithBuildOutput(t, false) // skips when git is missing
	e.h = NewBuilderHandler(e.pool, BuilderHandlerConfig{
		Store: e.st, Sandbox: real, Logger: zap.NewNop(), PublicBaseURL: "https://orbit.test.example",
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	sess := e.createOK(t, e.viewer, e.appA)

	for _, step := range []sandbox.BuildStep{sandbox.StepInstall, sandbox.StepBuild} {
		if res, err := real.Build(ctx, sess.ID, "first-"+string(step), step, "./"); err != nil || res.ExitCode != 0 {
			t.Fatalf("first %s: %+v %v", step, res, err)
		}
	}
	if !e.h.previewAvailable(ctx, sess.ID) {
		t.Fatal("setup: the preview must exist after the first build")
	}

	if err := real.Destroy(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if e.h.previewAvailable(ctx, sess.ID) {
		t.Fatal("a lost workspace must read as no preview")
	}

	w := e.rebuildPreview(t, e.viewer, sess.ID)
	if w.Code != http.StatusAccepted {
		t.Fatalf("rebuild: %d %s", w.Code, w.Body.String())
	}
	view := decodeJSON[BuilderTurnView](t, w)
	claimed, err := e.st.ClaimTurn(ctx, "w", time.Minute)
	if err != nil || claimed.ID != view.ID {
		t.Fatalf("claim: %+v %v", claimed, err)
	}
	// The runtime wraps the builder so a lost workspace is restored on the first call.
	deps := agent.Deps{
		Store: e.st, Provider: neverProvider{t}, Tools: tools.NewRegistry(),
		Builder: sandbox.NewRestoring(real, agent.SnapshotProvider(e.st)), Budget: noBudget{t},
	}
	if err := agent.RunTurn(ctx, deps, store.Lease{TurnID: claimed.ID, Owner: "w"}); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}

	turn, err := e.st.GetTurn(ctx, view.ID)
	if err != nil {
		t.Fatal(err)
	}
	if turn.Status != store.TurnCompleted || turn.Kind != store.KindRebuildPreview || turn.CommitSHA != "" {
		t.Fatalf("turn = %+v, want a completed rebuild with no commit", turn)
	}
	if !e.h.previewAvailable(ctx, sess.ID) {
		t.Error("the preview must be back after the rebuild")
	}
	rec := httptest.NewRecorder()
	real.Preview(sess.ID).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "built") {
		t.Errorf("preview = %d %q, want the rebuilt index.html", rec.Code, rec.Body.String())
	}
	// The head did not move: a rebuild is not a version.
	got := decodeJSON[BuilderSessionDetail](t, e.get(t, e.viewer, sess.ID))
	if got.HeadSHA != sess.HeadSHA {
		t.Errorf("head = %s, want %s unchanged", got.HeadSHA, sess.HeadSHA)
	}
}
