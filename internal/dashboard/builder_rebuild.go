package dashboard

// builder_rebuild.go — POST /api/builder/sessions/{id}/preview/rebuild
// (builder-preview-rehydrate T3).
//
// The preview is derived data that lives in the builder's workspace; when the
// workspace is lost the code is restorable from the snapshots but the preview
// is gone. A rebuild is a turn of kind `rebuild_preview`: the worker restores
// the workspace if needed, installs and builds, with no model call and no
// commit. The build events it writes are what reload the iframe.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
)

// builderNothingToRebuildMsg is the 409 body when the session has no snapshot.
const builderNothingToRebuildMsg = "no build to restore the preview from"

// Reasons of the 409 answers, so the UI can tell "wait, a turn is running" (its
// build will bring the preview) from "there is nothing to rebuild from".
const (
	rebuildReasonTurnActive       = "turn_active"
	rebuildReasonNothingToRebuild = "nothing_to_rebuild"
)

// previewProbeTimeout bounds the "is there a preview" check that rides on the
// preview-token request, so a slow builder never delays the iframe.
const previewProbeTimeout = 5 * time.Second

// RebuildPreview handles POST /dashboard/api/builder/sessions/{id}/preview/rebuild:
// 202 with the new turn, 409 when a turn is already in progress (a rebuild
// included, so the request is idempotent) or the session has nothing to rebuild
// from (the body's `reason` says which: turn_active or nothing_to_rebuild), 404 for a session that is not the caller's or is archived, 503 when the
// builder is unavailable.
func (h *BuilderHandler) RebuildPreview(w http.ResponseWriter, r *http.Request) {
	user, sess, ok := h.ownedSession(w, r, false)
	if !ok {
		return
	}
	if _, ok := h.requireAvailable(w, r); !ok {
		return
	}

	turn, err := h.store.CreateRebuildTurn(r.Context(), user.ID, sess.ID)
	switch {
	case errors.Is(err, store.ErrNothingToRebuild):
		writeJSON(w, http.StatusConflict, map[string]string{"error": builderNothingToRebuildMsg, "reason": rebuildReasonNothingToRebuild})
		return
	case errors.Is(err, store.ErrTurnActive):
		writeJSON(w, http.StatusConflict, map[string]string{"error": builderTurnActiveMsg, "reason": rebuildReasonTurnActive})
		return
	}
	if !h.turnCreated(w, r, turn, err) {
		return
	}
	h.audit(r.Context(), user, "builder.session.rebuild_preview", sess.ID, sess.Title,
		map[string]any{"turn_seq": turn.Seq}, r.RemoteAddr)
}

// previewAvailable reports whether the builder serves a preview for the
// session. Only a 404 (no preview directory, or the workspace is gone) answers
// false. A probe that fails, times out or finds no sandbox answers true: a
// builder hiccup must never trigger a rebuild or hide a working preview.
func (h *BuilderHandler) previewAvailable(ctx context.Context, sessionID string) bool {
	if h.sandbox == nil {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, previewProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, "/", nil)
	if err != nil {
		return true
	}
	probe := &probeWriter{header: http.Header{}, status: http.StatusOK}
	h.sandbox.Preview(sessionID).ServeHTTP(probe, req)
	return probe.status != http.StatusNotFound
}

// probeWriter records the status of a response and drops the body.
type probeWriter struct {
	header http.Header
	status int
}

func (p *probeWriter) Header() http.Header         { return p.header }
func (p *probeWriter) Write(b []byte) (int, error) { return len(b), nil }
func (p *probeWriter) WriteHeader(status int)      { p.status = status }
