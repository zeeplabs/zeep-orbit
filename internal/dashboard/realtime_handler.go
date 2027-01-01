package dashboard

// realtime_handler.go — the dashboard API for an app's realtime settings and
// channel rules (.specs/features/realtime-channels). Changes reach every pod
// through the state_version trigger, so nothing is pushed from here.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/zeeplabs/zeep-orbit/internal/realtime"
)

// RealtimeStatus is what this installation can do for realtime.
type RealtimeStatus struct {
	// Enabled is REALTIME_ENABLED.
	Enabled bool `json:"enabled"`
	// Available is false while this instance refuses connections.
	Available bool `json:"available"`
	// Limits are the installation's; an app may only lower them.
	Limits realtime.Quotas `json:"limits"`
}

// SetRealtimeStatus tells the dashboard what realtime is doing.
func (h *Handler) SetRealtimeStatus(fn func() RealtimeStatus) { h.realtimeStatus = fn }

func (h *Handler) installationRealtime() RealtimeStatus {
	if h.realtimeStatus == nil {
		return RealtimeStatus{Limits: realtime.Quotas{}.WithDefaults()}
	}
	return h.realtimeStatus()
}

const (
	maxRealtimeBodyBytes = 64 * 1024
	maxRealtimeOrigins   = 50
)

// realtimeApp authorizes the caller to manage the app of the request. It
// answers the request itself when it returns false.
func (h *Handler) realtimeApp(w http.ResponseWriter, r *http.Request) (*DashboardUser, *AppRow, bool) {
	user, ok := UserFromContext(r.Context())
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return nil, nil, false
	}
	app, role, err := GetApp(r.Context(), h.pool, chi.URLParam(r, "id"), user)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return nil, nil, false
	}
	if !role.CanManage() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return nil, nil, false
	}
	return user, app, true
}

// decodeStrict reads one JSON object, refusing unknown fields and extra data.
func decodeStrict(body []byte, out any) error {
	if !bytes.HasPrefix(bytes.TrimSpace(body), []byte("{")) {
		return errors.New("a JSON object is required")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return errors.New("invalid JSON body")
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("invalid JSON body")
	}
	return nil
}

func readRealtimeBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	return io.ReadAll(http.MaxBytesReader(w, r.Body, maxRealtimeBodyBytes))
}

// GetRealtime returns the app's settings and what the installation offers.
func (h *Handler) GetRealtime(w http.ResponseWriter, r *http.Request) {
	_, app, ok := h.realtimeApp(w, r)
	if !ok {
		return
	}
	h.writeRealtime(w, r, app.ID)
}

func (h *Handler) writeRealtime(w http.ResponseWriter, r *http.Request, appID string) {
	settings, err := GetRealtimeSettings(r.Context(), h.pool, appID)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to get realtime settings", err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		RealtimeSettings
		Installation RealtimeStatus `json:"installation"`
	}{settings, h.installationRealtime()})
}

// UpdateRealtime changes the settings present in the body. A present key
// replaces the value, so an empty list or object clears it.
func (h *Handler) UpdateRealtime(w http.ResponseWriter, r *http.Request) {
	user, app, ok := h.realtimeApp(w, r)
	if !ok {
		return
	}
	body, err := readRealtimeBody(w, r)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	patch, err := parseRealtimePatch(body, h.installationRealtime().Limits)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := UpdateRealtimeSettings(r.Context(), h.pool, app.ID, patch); err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to save realtime settings", err)
		return
	}
	h.auditRealtime(r, user, app, "app.realtime.update", json.RawMessage(body))
	h.writeRealtime(w, r, app.ID)
}

func (h *Handler) auditRealtime(r *http.Request, user *DashboardUser, app *AppRow, action string, metadata json.RawMessage) {
	// The change is committed: a client that hangs up must not lose the record.
	h.audit(context.WithoutCancel(r.Context()), user.ID, user.Email, action, "app", app.ID, app.Name, metadata, r.RemoteAddr)
}

// parseRealtimePatch validates a settings change. Its errors are safe to show.
func parseRealtimePatch(body []byte, limits realtime.Quotas) (RealtimePatch, error) {
	var patch RealtimePatch
	var keys map[string]json.RawMessage
	if err := decodeStrict(body, &keys); err != nil {
		return patch, err
	}
	for key, value := range keys {
		// null is neither a value nor "leave as it is".
		if string(value) == "null" {
			return patch, fmt.Errorf("%s must not be null", key)
		}
		switch key {
		case "enabled":
			if err := json.Unmarshal(value, &patch.Enabled); err != nil {
				return patch, errors.New("enabled must be a boolean")
			}
		case "allowed_origins":
			var origins []string
			if err := json.Unmarshal(value, &origins); err != nil {
				return patch, errors.New("allowed_origins must be a list of strings")
			}
			origins, err := normalizeOrigins(origins)
			if err != nil {
				return patch, err
			}
			patch.AllowedOrigins = &origins
		case "quotas":
			if err := validateQuotas(value, limits); err != nil {
				return patch, err
			}
			patch.Quotas = value
		default:
			return patch, fmt.Errorf("unknown field %q", key)
		}
	}
	return patch, nil
}

// normalizeOrigins writes each origin the way a browser sends it, since the
// WebSocket handshake compares them exactly.
func normalizeOrigins(origins []string) ([]string, error) {
	if len(origins) > maxRealtimeOrigins {
		return nil, fmt.Errorf("at most %d allowed_origins", maxRealtimeOrigins)
	}
	out := []string{}
	for _, raw := range origins {
		u, err := url.Parse(strings.ToLower(strings.TrimSpace(raw)))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(u.Host, "*") {
			return nil, fmt.Errorf("invalid origin %q: use scheme://host[:port], without wildcards or path", raw)
		}
		host := u.Host
		if port := u.Port(); port == "" || u.Scheme == "http" && port == "80" || u.Scheme == "https" && port == "443" {
			host = strings.TrimSuffix(host, ":"+port)
		}
		if origin := u.Scheme + "://" + host; !slices.Contains(out, origin) {
			out = append(out, origin)
		}
	}
	return out, nil
}

// validateQuotas requires known keys between 1 and the installation's limit,
// so nothing is saved that would silently not apply.
func validateQuotas(raw json.RawMessage, limits realtime.Quotas) error {
	var quotas map[string]int
	if err := json.Unmarshal(raw, &quotas); err != nil {
		return errors.New("quotas must be an object of positive integers")
	}
	encoded, err := json.Marshal(limits)
	if err != nil {
		return err
	}
	var ceiling map[string]int
	if err := json.Unmarshal(encoded, &ceiling); err != nil {
		return err
	}
	for name, value := range quotas {
		maximum, known := ceiling[name]
		if !known {
			return fmt.Errorf("unknown quota %q", name)
		}
		if value < 1 || value > maximum {
			return fmt.Errorf("quota %s must be from 1 to %d", name, maximum)
		}
	}
	return nil
}

type ruleInput struct {
	Pattern    string                   `json:"pattern"`
	Actions    []realtime.Action        `json:"actions"`
	Principals []realtime.PrincipalKind `json:"principals,omitempty"`
	Roles      []string                 `json:"roles,omitempty"`
	Public     bool                     `json:"public,omitempty"`
}

func (in ruleInput) rule() realtime.Rule {
	return realtime.Rule{Pattern: in.Pattern, Actions: in.Actions, Principals: in.Principals, Roles: in.Roles, Public: in.Public}
}

type ruleOutput struct {
	ID         string                   `json:"id"`
	Pattern    string                   `json:"pattern"`
	Actions    []realtime.Action        `json:"actions"`
	Principals []realtime.PrincipalKind `json:"principals"`
	Roles      []string                 `json:"roles"`
	Public     bool                     `json:"public"`
}

func ruleJSON(id string, r realtime.Rule) ruleOutput {
	out := ruleOutput{ID: id, Pattern: r.Pattern, Actions: r.Actions, Principals: r.Principals, Roles: r.Roles, Public: r.Public}
	if len(out.Principals) == 0 {
		out.Principals = []realtime.PrincipalKind{realtime.PrincipalUser}
	}
	if out.Roles == nil {
		out.Roles = []string{}
	}
	return out
}

// ListRealtimeRules returns the app's channel rules.
func (h *Handler) ListRealtimeRules(w http.ResponseWriter, r *http.Request) {
	_, app, ok := h.realtimeApp(w, r)
	if !ok {
		return
	}
	rules, err := ListRealtimeRules(r.Context(), h.pool, app.ID)
	if err != nil {
		h.writeError(w, r, http.StatusInternalServerError, "failed to list realtime rules", err)
		return
	}
	out := make([]ruleOutput, len(rules))
	for i, rule := range rules {
		out[i] = ruleJSON(rule.ID, rule.Rule)
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": out})
}

// saveRealtimeRule reads a rule, stores it with save and answers with it.
func (h *Handler) saveRealtimeRule(w http.ResponseWriter, r *http.Request, user *DashboardUser, app *AppRow, status int, action string,
	save func(realtime.Rule) (string, error)) {
	body, err := readRealtimeBody(w, r)
	var in ruleInput
	if err == nil {
		err = decodeStrict(body, &in)
	}
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}
	id, err := save(in.rule())
	switch {
	case errors.Is(err, ErrInvalidRealtimeRule):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "rule not found"})
	case err != nil:
		h.writeError(w, r, http.StatusInternalServerError, "failed to save realtime rule", err)
	default:
		out := ruleJSON(id, in.rule())
		metadata, _ := json.Marshal(out)
		h.auditRealtime(r, user, app, action, metadata)
		writeJSON(w, status, out)
	}
}

// CreateRealtimeRule adds a channel rule.
func (h *Handler) CreateRealtimeRule(w http.ResponseWriter, r *http.Request) {
	user, app, ok := h.realtimeApp(w, r)
	if !ok {
		return
	}
	h.saveRealtimeRule(w, r, user, app, http.StatusCreated, "app.realtime.rule.create", func(rule realtime.Rule) (string, error) {
		return CreateRealtimeRule(r.Context(), h.pool, app.ID, rule)
	})
}

// ruleID returns the {ruleId} of the request, answering 404 when it cannot be
// one.
func ruleID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := chi.URLParam(r, "ruleId")
	var uuid pgtype.UUID
	if err := uuid.Scan(id); err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "rule not found"})
		return "", false
	}
	return id, true
}

// UpdateRealtimeRule replaces a channel rule.
func (h *Handler) UpdateRealtimeRule(w http.ResponseWriter, r *http.Request) {
	user, app, ok := h.realtimeApp(w, r)
	if !ok {
		return
	}
	id, ok := ruleID(w, r)
	if !ok {
		return
	}
	h.saveRealtimeRule(w, r, user, app, http.StatusOK, "app.realtime.rule.update", func(rule realtime.Rule) (string, error) {
		return id, UpdateRealtimeRule(r.Context(), h.pool, app.ID, id, rule)
	})
}

// DeleteRealtimeRule removes a channel rule.
func (h *Handler) DeleteRealtimeRule(w http.ResponseWriter, r *http.Request) {
	user, app, ok := h.realtimeApp(w, r)
	if !ok {
		return
	}
	id, ok := ruleID(w, r)
	if !ok {
		return
	}
	switch err := DeleteRealtimeRule(r.Context(), h.pool, app.ID, id); {
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "rule not found"})
	case err != nil:
		h.writeError(w, r, http.StatusInternalServerError, "failed to delete realtime rule", err)
	default:
		metadata, _ := json.Marshal(map[string]string{"id": id})
		h.auditRealtime(r, user, app, "app.realtime.rule.delete", metadata)
		w.WriteHeader(http.StatusNoContent)
	}
}

type realtimeTemplate struct {
	// ID is what the UI translates into a name and a description.
	ID    string      `json:"id"`
	Rules []ruleInput `json:"rules"`
}

var realtimeTemplates = func() []realtimeTemplate {
	all := []realtime.Action{realtime.ActionJoin, realtime.ActionPublish, realtime.ActionSubscribe}
	return []realtimeTemplate{
		{ID: "own_channel", Rules: []ruleInput{{Pattern: "user:{uid}:*", Actions: all}}},
		{ID: "role", Rules: []ruleInput{{Pattern: "staff:*", Actions: all, Roles: []string{"admin"}}}},
		{ID: "public", Rules: []ruleInput{{Pattern: "public:*", Actions: all, Public: true}}},
		{ID: "service_to_user", Rules: []ruleInput{
			{Pattern: "notify:{uid}", Actions: []realtime.Action{realtime.ActionJoin, realtime.ActionSubscribe}},
			{Pattern: "notify:*", Actions: []realtime.Action{realtime.ActionJoin, realtime.ActionPublish},
				Principals: []realtime.PrincipalKind{realtime.PrincipalService}, Public: true},
		}},
	}
}()

// ListRealtimeTemplates returns ready-made rules to start from.
func (h *Handler) ListRealtimeTemplates(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.realtimeApp(w, r); !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": realtimeTemplates})
}
