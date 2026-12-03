package dashboard

// builder_proposals.go — confirm / reject a schema proposal (ai-frontend-builder
// T27, AFB-12; plans: ai-builder-backend B06). A turn that called
// propose_backend_change or propose_backend_plan is paused in
// 'awaiting_confirmation' (internal/agent loop); these routes are how the owner
// resolves it. Methods of *BuilderHandler, mounted by the router under
// /dashboard behind RequireAuth (and the AI chat limiter, they mutate):
//
//	POST /api/builder/sessions/{id}/turns/{turn}/confirm   ConfirmProposal
//	POST /api/builder/sessions/{id}/turns/{turn}/reject    RejectProposal
//
// {turn} is the turn id (uuid) or its seq number.
//
// Confirm needs write access (editor or admin) on the BACKEND app, checked on
// the live role, not on who owned the session when it was created: a viewer, or
// someone who lost access, gets 403/404 and the turn stays paused. The change is
// applied through the same path as the edit chat (applyEditOperation) with the
// audit origin "ai_builder", then the model's tool call is answered and the turn
// goes back to 'pending' for a worker. Reject answers it with "rejected by
// user" and applies nothing.
//
// Both are idempotent: a repeated confirm (reject) of a proposal that was
// already confirmed (rejected) answers 200 without doing anything, so a
// double-click can never run the DDL twice. A concurrent duplicate blocks on the
// turn row (store.ResolveProposal) and then takes the same no-op path.
//
// A proposal the app refuses (validation, duplicate name, ...) is not a server
// failure: the safe message goes to the user (400) AND to the model as an error
// tool result, and the turn resumes so the agent can adapt.
//
// A plan is re-validated against the schema at confirm time (it may have
// changed while the card was open; a plan that no longer fits is a 400 and the
// turn stays paused so the user can reject it), then applied in order, stopping
// at the first failure. It is not atomic: the model is told which operations
// were applied, which one failed and which were not touched.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
	"github.com/zeeplabs/zeep-orbit/internal/agent/tools"
	"github.com/zeeplabs/zeep-orbit/internal/db"
	"github.com/zeeplabs/zeep-orbit/internal/provisioner"
)

// isBuilderLockTimeout reports a DDL lock-wait timeout: the change was rolled
// back and can be retried in a few seconds.
func isBuilderLockTimeout(err error) bool {
	return errors.Is(err, provisioner.ErrDDLLockTimeout) || db.IsLockTimeout(err)
}

// builderAuditOrigin is the audit ip_address (origin marker) of schema changes
// applied from a confirmed builder proposal.
const builderAuditOrigin = "ai_builder"

// Public messages of the proposal routes.
const (
	builderTurnNotFoundMsg     = "turn not found"
	builderProposalNotPending  = "proposal is not awaiting confirmation"
	builderProposalBusyMsg     = "proposal is being resolved, try again in a moment"
	builderForbiddenMsg        = "forbidden"
	builderBackendNotFoundMsg  = "backend app not found"
	builderNoBackendMsg        = "this project has no backend"
	builderPlanStaleMsg        = "the backend schema changed since this plan was proposed; reject it and ask the agent to re-plan"
	builderProposalRejectedMsg = "The user rejected this proposal (rejected by user). It was NOT applied. Do not retry the same change; ask the user what they want instead, or continue without it."
)

const (
	// A duplicate request that finds the proposal being resolved by another
	// request waits for it in short steps (never holding a connection), so a
	// double click ends as "already resolved" instead of an error.
	proposalBusyRetries = 30
	proposalBusyWait    = 100 * time.Millisecond
)

// resolveProposal is store.ResolveProposal with a bounded retry while another
// request holds the proposal (store.ErrProposalBusy).
func (h *BuilderHandler) resolveProposal(ctx context.Context, userID, sessionID, turnID string,
	decide func(context.Context, store.PendingProposal) (*store.ProposalResolution, error)) (*store.Turn, error) {
	for attempt := 0; ; attempt++ {
		turn, err := h.store.ResolveProposal(ctx, userID, sessionID, turnID, decide)
		if !errors.Is(err, store.ErrProposalBusy) || attempt >= proposalBusyRetries {
			return turn, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(proposalBusyWait):
		}
	}
}

// BuilderProposalView is the API shape of a pending proposal.
type BuilderProposalView struct {
	ToolCallID string `json:"tool_call_id"`
	Name       string `json:"name"`
	// Operation is the model's arguments: for propose_backend_change
	// {"operation": {"kind": ..., "<kind>": {...}}}, for propose_backend_plan
	// {"summary": ..., "operations": [...]}. Schema names only; no row data.
	Operation json.RawMessage `json:"operation"`
}

// newBuilderProposalView returns the pending proposal of t, or nil unless t is
// awaiting confirmation with a well-formed proposal.
func newBuilderProposalView(t *store.Turn) *BuilderProposalView {
	if t == nil || t.Status != store.TurnAwaitingConfirmation {
		return nil
	}
	p, ok := store.ParsePendingProposal(t.PendingProposal)
	if !ok {
		return nil
	}
	return &BuilderProposalView{ToolCallID: p.ToolCallID, Name: p.Name, Operation: p.Arguments}
}

// errBuilderPlanStale: the stored plan no longer validates against the schema
// at confirm time. Nothing is applied and the turn stays paused (400).
var errBuilderPlanStale = errors.New("dashboard: builder plan no longer matches the schema")

// builderProposalResult is the body of the confirm and reject routes.
type builderProposalResult struct {
	// Applied is true when the change was applied (or had been before).
	Applied bool `json:"applied"`
	// Rejected is true for a rejected proposal.
	Rejected bool   `json:"rejected,omitempty"`
	Kind     string `json:"kind,omitempty"`
	// AppliedCount and Total describe a confirmed plan (kind "plan").
	AppliedCount int `json:"applied_count,omitempty"`
	Total        int `json:"total,omitempty"`
	// AlreadyResolved marks a repeated request that did nothing.
	AlreadyResolved bool             `json:"already_resolved,omitempty"`
	Turn            *BuilderTurnView `json:"turn,omitempty"`
}

// resolveTurnParam maps the {turn} URL parameter (turn id or seq) to a turn of
// the session. ok is false when the session has no such turn.
func (h *BuilderHandler) resolveTurnParam(ctx context.Context, userID, sessionID, param string) (*store.Turn, bool, error) {
	turns, err := h.store.ListTurns(ctx, userID, sessionID)
	if err != nil {
		return nil, false, err
	}
	byID := looksLikeUUID(param)
	seq, seqErr := strconv.Atoi(param)
	for i := range turns {
		if (byID && turns[i].ID == param) || (!byID && seqErr == nil && turns[i].Seq == seq) {
			return &turns[i], true, nil
		}
	}
	return nil, false, nil
}

// proposalRoute is the common prologue of confirm and reject: it resolves the
// caller, session and turn. ok=false means the response was written.
func (h *BuilderHandler) proposalRoute(w http.ResponseWriter, r *http.Request) (*DashboardUser, *store.Session, *store.Turn, bool) {
	user, sess, ok := h.ownedSession(w, r, false)
	if !ok {
		return nil, nil, nil, false
	}
	turn, found, err := h.resolveTurnParam(r.Context(), user.ID, sess.ID, chi.URLParam(r, "turn"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			h.writeError(w, http.StatusNotFound, builderSessionNotFoundMsg)
			return nil, nil, nil, false
		}
		h.serverError(w, r, err)
		return nil, nil, nil, false
	}
	if !found {
		h.writeError(w, http.StatusNotFound, builderTurnNotFoundMsg)
		return nil, nil, nil, false
	}
	return user, sess, turn, true
}

// ConfirmProposal handles POST .../turns/{turn}/confirm.
func (h *BuilderHandler) ConfirmProposal(w http.ResponseWriter, r *http.Request) {
	user, sess, turn, ok := h.proposalRoute(w, r)
	if !ok {
		return
	}
	if sess.BackendAppID == "" {
		h.writeError(w, http.StatusConflict, builderNoBackendMsg)
		return
	}
	if h.dashboard == nil {
		h.writeError(w, http.StatusServiceUnavailable, builderNotConfiguredMsg)
		return
	}

	// Live RBAC on the backend app, before anything is locked or changed. No
	// access (or app gone) is a 404, read-only is a 403; both leave the turn
	// paused so the user can still reject it.
	role, err := ResolveAppRole(r.Context(), h.pool, user, AppRef{BackendAppID: sess.BackendAppID})
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	switch {
	case !role.Effective():
		h.writeError(w, http.StatusNotFound, builderBackendNotFoundMsg)
		return
	case !role.CanWrite():
		h.writeError(w, http.StatusForbidden, builderForbiddenMsg)
		return
	}

	var (
		applied  bool
		kind     string
		userMsg  string // set when the app refused the change (400)
		applyErr error  // unexpected failure (500, turn stays paused)
		plan     *BuilderPlan
		outcome  builderPlanOutcome
	)
	resolved, err := h.resolveProposal(r.Context(), user.ID, sess.ID, turn.ID,
		func(ctx context.Context, p store.PendingProposal) (*store.ProposalResolution, error) {
			res := &store.ProposalResolution{EventType: store.EventProposalConfirmed}
			payload := map[string]any{"tool_call_id": p.ToolCallID}
			res.EventPayload = payload

			if p.Name == ToolProposeBackendPlan {
				kind = "plan"
				payload["kind"] = "plan"
				var perr error
				plan, perr = ParseBuilderPlan(p.Arguments)
				if perr != nil {
					userMsg = "the proposal is malformed."
					res.IsError, res.Content = true, "The plan could not be applied: it is malformed."
					payload["applied"] = false
					return res, nil
				}
				if err := h.revalidatePlan(ctx, user, sess.BackendAppID, plan, role); err != nil {
					return nil, err
				}
				var aerr error
				outcome, aerr = h.dashboard.applyBuilderPlan(ctx, user, sess.BackendAppID, plan)
				if aerr != nil {
					// Nothing applied: the turn stays paused and can be retried.
					if !errors.Is(aerr, ErrForbidden) && !isBuilderLockTimeout(aerr) {
						applyErr = aerr
					}
					return nil, aerr
				}
				applied = outcome.FailedIndex < 0
				payload["applied"] = applied
				payload["applied_count"] = outcome.Applied
				payload["total"] = len(plan.Ops)
				payload["ops"] = builderPlanEventOps(plan)
				payload["public_tables"] = builderPlanPublicTables(plan, outcome.Applied)
				res.Content = builderPlanResultText(plan, outcome)
				if !applied {
					payload["failed_index"] = outcome.FailedIndex
					res.IsError = true
					userMsg = fmt.Sprintf("applied %d of %d operations; operation %d (%s) failed: %s",
						outcome.Applied, len(plan.Ops), outcome.FailedIndex+1, builderOpLabel(plan.Ops[outcome.FailedIndex].Op), outcome.FailedMsg)
				}
				return res, nil
			}
			if p.Name != ToolProposeBackendChange {
				userMsg = "the proposal is not a backend change."
				res.IsError, res.Content = true, "The proposal could not be applied: it is not a backend change."
				payload["applied"] = false
				return res, nil
			}
			// Re-parse the stored arguments with the validator the proposal tool
			// used, so what is applied is exactly what was validated.
			op, perr := ParseBuilderProposal(p.Arguments)
			if perr != nil {
				userMsg = "the proposal is malformed."
				res.IsError, res.Content = true, "The proposal could not be applied: it is malformed."
				payload["applied"] = false
				return res, nil
			}
			kind = op.Kind
			payload["kind"] = op.Kind

			// Policies decide who can read and write rows: admin only, like
			// the dashboard. Checked before applying so an editor gets a clear
			// 403 and the proposal stays open to reject.
			if op.Kind == "add_policy" && !role.CanManage() {
				return nil, ErrForbidden
			}

			_, aerr := h.dashboard.applyEditOperation(ctx, user, sess.BackendAppID, op, builderAuditOrigin)
			switch {
			case aerr == nil:
				applied = true
				payload["applied"] = true
				res.Content = fmt.Sprintf("The user confirmed the proposal and it was applied (%s). The backend schema changed: call orbit_get_app_schema to see it before writing code that uses it.", op.Kind)
				return res, nil
			case errors.Is(aerr, ErrForbidden):
				// Lost write access between the check above and now.
				return nil, aerr
			case isBuilderLockTimeout(aerr):
				// Rolled back, nothing changed: keep the proposal paused so
				// the user can confirm again (409).
				return nil, aerr
			default:
				msg, safe := builderApplyErrorMessage(aerr)
				if !safe {
					applyErr = aerr
					return nil, aerr
				}
				userMsg = msg
				payload["applied"] = false
				res.IsError = true
				if builderPolicyPartial(aerr) {
					res.Content = "The proposal was only partly applied: " + msg + " Call orbit_get_app_schema to see what exists, then propose the missing part."
				} else {
					res.Content = "The proposal was NOT applied: " + msg + " Nothing was changed. Propose a corrected change, or ask the user."
				}
				return res, nil
			}
		})

	switch {
	case err == nil:
	case errors.Is(err, store.ErrProposalNotPending):
		h.alreadyResolved(w, r, turn, store.EventProposalConfirmed)
		return
	case errors.Is(err, store.ErrProposalBusy):
		h.writeError(w, http.StatusConflict, builderProposalBusyMsg)
		return
	case errors.Is(err, store.ErrProposalKind):
		h.writeError(w, http.StatusConflict, builderProposalIsPlanningMsg)
		return
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrSessionArchived):
		h.writeError(w, http.StatusNotFound, builderSessionNotFoundMsg)
		return
	case errors.Is(err, ErrForbidden):
		h.writeError(w, http.StatusForbidden, builderForbiddenMsg)
		return
	case isBuilderLockTimeout(err):
		h.logger.Warn("builder proposal confirm hit a DDL lock timeout",
			zap.String("session_id", sess.ID), zap.Int("turn_seq", turn.Seq), zap.Error(err))
		h.writeError(w, http.StatusConflict, provisioner.ErrDDLLockTimeout.Error())
		return
	case errors.Is(err, errBuilderPlanStale):
		msg := builderPlanStaleMsg
		var stale *builderPlanStaleError
		if errors.As(err, &stale) {
			msg += " (" + stale.reason + ")"
		}
		h.writeError(w, http.StatusBadRequest, msg)
		return
	default:
		if applyErr != nil {
			err = applyErr
		}
		h.serverError(w, r, err)
		return
	}

	if outcome.Cause != nil {
		// The plan stopped part way on an error with no safe message; the
		// turn was resolved with what applied, the real error is only logged.
		h.logger.Error("builder plan stopped by an unexpected error",
			zap.String("session_id", sess.ID), zap.Int("turn_seq", turn.Seq),
			zap.Int("applied_count", outcome.Applied), zap.Int("failed_index", outcome.FailedIndex),
			zap.Error(outcome.Cause))
	}
	if h.poke != nil {
		h.poke()
	}
	details := map[string]any{"turn_seq": turn.Seq, "kind": kind, "applied": applied}
	if plan != nil {
		// Kinds and counts only: never table contents or column defaults.
		details["total"] = len(plan.Ops)
		details["applied_count"] = outcome.Applied
		details["kinds"] = builderPlanKindCounts(plan)
	}
	h.audit(r.Context(), user, "builder.proposal.confirm", sess.ID, sess.Title, details, r.RemoteAddr)

	if userMsg != "" {
		h.writeError(w, http.StatusBadRequest, userMsg)
		return
	}
	view := newBuilderTurnView(resolved)
	result := builderProposalResult{Applied: true, Kind: kind, Turn: &view}
	if plan != nil {
		result.AppliedCount, result.Total = outcome.Applied, len(plan.Ops)
	}
	writeJSON(w, http.StatusOK, result)
}

// revalidatePlan checks a stored plan again at confirm time: the role it needs
// (admin for add_policy, checked before anything runs) and the schema, which
// may have changed while the card was open. A plan that no longer fits is
// errBuilderPlanStale; nothing is applied and the turn stays paused.
func (h *BuilderHandler) revalidatePlan(ctx context.Context, user *DashboardUser, appID string, plan *BuilderPlan, role AppRole) error {
	for _, po := range plan.Ops {
		if po.Op.Kind == "add_policy" && !role.CanManage() {
			return ErrForbidden
		}
	}
	app, _, err := GetApp(ctx, h.pool, appID, user)
	if err != nil {
		return fmt.Errorf("dashboard: builder: load app to revalidate plan: %w", err)
	}
	sysCfg, err := GetSystemConfig(ctx, h.pool)
	if err != nil {
		return fmt.Errorf("dashboard: builder: load system config to revalidate plan: %w", err)
	}
	if err := plan.Validate(app.Tables, app.AuthEmailEnabled, anyProviderEnabled(app.AuthProviders), sysCfg.RequireRLSDefault); err != nil {
		var te *tools.ToolError
		if errors.As(err, &te) {
			return &builderPlanStaleError{reason: te.Msg}
		}
		return errBuilderPlanStale
	}
	return nil
}

// builderPlanStaleError is errBuilderPlanStale with the validator's reason,
// which is a model-facing tool message and safe to show.
type builderPlanStaleError struct{ reason string }

func (e *builderPlanStaleError) Error() string { return errBuilderPlanStale.Error() + ": " + e.reason }
func (e *builderPlanStaleError) Unwrap() error { return errBuilderPlanStale }

// RejectProposal handles POST .../turns/{turn}/reject.
func (h *BuilderHandler) RejectProposal(w http.ResponseWriter, r *http.Request) {
	user, sess, turn, ok := h.proposalRoute(w, r)
	if !ok {
		return
	}
	resolved, err := h.resolveProposal(r.Context(), user.ID, sess.ID, turn.ID,
		func(_ context.Context, p store.PendingProposal) (*store.ProposalResolution, error) {
			return &store.ProposalResolution{
				EventType:    store.EventProposalRejected,
				EventPayload: map[string]any{"tool_call_id": p.ToolCallID},
				IsError:      true,
				Content:      builderProposalRejectedMsg,
			}, nil
		})
	switch {
	case err == nil:
	case errors.Is(err, store.ErrProposalNotPending):
		h.alreadyResolved(w, r, turn, store.EventProposalRejected)
		return
	case errors.Is(err, store.ErrProposalBusy):
		h.writeError(w, http.StatusConflict, builderProposalBusyMsg)
		return
	case errors.Is(err, store.ErrProposalKind):
		h.writeError(w, http.StatusConflict, builderProposalIsPlanningMsg)
		return
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrSessionArchived):
		h.writeError(w, http.StatusNotFound, builderSessionNotFoundMsg)
		return
	default:
		h.serverError(w, r, err)
		return
	}
	if h.poke != nil {
		h.poke()
	}
	h.audit(r.Context(), user, "builder.proposal.reject", sess.ID, sess.Title,
		map[string]any{"turn_seq": turn.Seq}, r.RemoteAddr)

	view := newBuilderTurnView(resolved)
	writeJSON(w, http.StatusOK, builderProposalResult{Rejected: true, Turn: &view})
}

// alreadyResolved answers a confirm/reject of a turn that is not awaiting
// confirmation: 200 (a no-op) when the same decision was already recorded,
// 409 otherwise (the other decision, or no proposal at all).
func (h *BuilderHandler) alreadyResolved(w http.ResponseWriter, r *http.Request, turn *store.Turn, want string) {
	eventType, payload, err := h.store.ProposalDecision(r.Context(), turn.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	if eventType == want {
		res := builderProposalResult{AlreadyResolved: true}
		switch want {
		case store.EventProposalConfirmed:
			var p struct {
				Applied bool   `json:"applied"`
				Kind    string `json:"kind"`
			}
			_ = json.Unmarshal(payload, &p)
			if !p.Applied {
				// The confirm was refused by the app: nothing to repeat.
				h.writeError(w, http.StatusConflict, builderProposalNotPending)
				return
			}
			res.Applied, res.Kind = true, p.Kind
		case store.EventProposalRejected:
			res.Rejected = true
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	h.writeError(w, http.StatusConflict, builderProposalNotPending)
}

// builderApplyErrorMessage maps an error of the schema write paths to a message
// that is safe to show the user and the model. safe=false means an unexpected
// (infrastructure) failure: log it, answer a generic 500, never expose it. The
// split mirrors respondEditChatConfirmError.
func builderApplyErrorMessage(err error) (msg string, safe bool) {
	var valErr *ValidationError
	var typeErr *provisioner.TypeChangeError
	var colErr *provisioner.ColumnConstraintError
	var fkErr *provisioner.ForeignKeyViolationError
	var pe *policyApplyError
	var polErr *provisioner.ValidationError
	switch {
	case errors.As(err, &pe):
		inner, ok := builderApplyErrorMessage(pe.Err)
		if !ok {
			return "", false
		}
		if pe.Created > 0 {
			return fmt.Sprintf("%d of %d policies were created before policy %q failed: %s", pe.Created, pe.Total, pe.Policy, inner), true
		}
		return fmt.Sprintf("policy %q could not be created: %s", pe.Policy, inner), true
	case errors.As(err, &polErr):
		return polErr.Error(), true
	case errors.Is(err, ErrNotFound):
		return "the table or column the change refers to does not exist.", true
	case errors.Is(err, ErrColumnAlreadyHasReference):
		return "that column already has a foreign key; remove it first before adding a new one.", true
	case errors.Is(err, ErrColumnHasNoReference):
		return "that column has no foreign key to remove.", true
	case errors.Is(err, ErrColumnAlreadyExists):
		return "that column already exists; adding a foreign key to (or recreating) an existing column is not supported. Use a differently named column.", true
	case errors.Is(err, ErrIndexAlreadyExists):
		return "an index with that name already exists on this table; use a different index name.", true
	case errors.Is(err, ErrPolicyAlreadyExists):
		return "a policy for that action already exists on this table.", true
	case errors.Is(err, ErrTableNotFound):
		return "the table the change refers to does not exist.", true
	case errors.As(err, &valErr):
		return valErr.Error(), true
	case errors.As(err, &typeErr):
		return typeErr.Error(), true
	case errors.As(err, &colErr):
		return colErr.Error(), true
	case errors.As(err, &fkErr):
		return fkErr.Error(), true
	}
	return "", false
}
