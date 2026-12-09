package dashboard

// builder_handlers.go — builder status and session create/list/get/delete
// (ai-frontend-builder T24 + T25; AFB-03, AFB-04, AFB-11 access, edge case "app
// deleted / access lost"). Methods of *BuilderHandler (builder_common.go);
// the router mounts them under /dashboard, all behind RequireAuth:
//
//	GET    /api/builder/status         Status          any authenticated user
//	POST   /api/builder/sessions       CreateSession   >= viewer on the backend app
//	GET    /api/builder/sessions       ListSessions    owner only
//	GET    /api/builder/sessions/{id}  GetSession      owner only (+ turns, usage)
//	PATCH  /api/builder/sessions/{id}  RenameSession   owner only (title)
//	DELETE /api/builder/sessions/{id}  DeleteSession   owner only
//
// Status answers even when no builder is wired. Every other route answers
// 503 {"error":"builder not configured"} in that case, and
// 503 {"error":"builder unavailable"} when the builder is wired but cannot take
// new work. Another user's session and an app the caller cannot see are 404,
// never 403.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/agent/provider"
	"github.com/zeeplabs/zeep-orbit/internal/agent/sandbox"
	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
	"github.com/zeeplabs/zeep-orbit/internal/github"
)

// Reasons of GET /api/builder/status when available is false.
const (
	BuilderReasonNotConfigured         = "not_configured"          // BUILDER_URL unset: no builder wired
	BuilderReasonDisabled              = "disabled"                // builder_settings.enabled is false
	BuilderReasonProviderNotConfigured = "provider_not_configured" // the settings' LLM provider is unusable
	BuilderReasonModelNotInCatalog     = "model_not_in_catalog"    // openai/anthropic row holds a model the catalog cannot price
	BuilderReasonBudgetNotConfigured   = "budget_not_configured"   // a token cap is 0 (unset): every turn would end budget_exceeded
	BuilderReasonBuilderUnreachable    = "builder_unreachable"     // builder Health failed

	// Only with BUILDER_REQUIRE_NETWORK_ISOLATION: the builder's network self-test
	// did not report "verified".
	BuilderReasonNetworkIsolationUnverified = "network_isolation_unverified" // the self-test could not prove isolation (or the builder reports none)
	BuilderReasonNetworkIsolationFailed     = "network_isolation_failed"     // the builder reached something that must be blocked
)

// Limits of the create-session request.
const (
	builderCreateBodyLimit = 16 << 10
	builderRenameBodyLimit = 2 << 10
	builderMaxTitleRunes   = 120
	builderMaxLocaleLen    = 35

	// builderInitTimeout bounds the whole create flow after validation
	// (template download, Init, snapshot).
	builderInitTimeout = 90 * time.Second
	// builderCleanupTimeout bounds best-effort cleanup after a failed create
	// and the Destroy of a deleted session.
	builderCleanupTimeout = 30 * time.Second

	// builderDefaultTemplateDir is the name of the template built into the
	// builder image (BUILDER_TEMPLATES_DIR/default).
	builderDefaultTemplateDir = "default"
	// builderSiteTemplateDir is the built-in template of a project with no
	// backend (builder-no-backend). It lives in the builder image next to the
	// default template; a builder image without it fails the create at Init.
	builderSiteTemplateDir = "site"
)

// BuilderStatus is the body of GET /api/builder/status.
type BuilderStatus struct {
	// Available is true when new sessions can be created.
	Available bool `json:"available"`
	// ProviderConfigured reports whether the LLM provider chosen in the
	// builder settings is usable (row enabled, model, key or base URL). It is
	// computed even when the builder itself is unavailable, so the UI can show
	// what is still missing.
	ProviderConfigured bool `json:"provider_configured"`
	// Reason says why Available is false; empty when it is true.
	Reason string `json:"reason"`
	// PlanningMode is the planning setting ("required", "suggested", "off"),
	// so the UI of any user knows whether to offer planning. Empty when the
	// settings could not be read (builder not wired).
	PlanningMode string `json:"planning_mode"`
	// NetworkIsolation is the builder's network self-test state ("verified",
	// "unverified" or "failed"). Present only for a superadmin and only when the
	// builder answered its health check: it is never a host, port or address.
	NetworkIsolation string `json:"network_isolation,omitempty"`
}

// availability evaluates the builder gate in this order, cheapest first:
// not wired (not_configured) -> settings.enabled (disabled) -> provider row
// (provider_not_configured) -> catalog model of openai/anthropic
// (model_not_in_catalog) -> token caps (budget_not_configured) -> builder
// Health (builder_unreachable). A cap of 0 means unset and blocks every turn
// (store.Budget.Check), so it is reported here instead of failing each chat. The error
// is only a database failure. Health is the builder's report, valid when
// Available.
func (h *BuilderHandler) availability(ctx context.Context) (BuilderStatus, sandbox.Health, error) {
	var st BuilderStatus
	if h.pool == nil {
		st.Reason = BuilderReasonNotConfigured
		return st, sandbox.Health{}, nil
	}
	settings, err := GetBuilderSettings(ctx, h.pool)
	if err != nil {
		return st, sandbox.Health{}, err
	}
	st.PlanningMode = settings.PlanningMode
	modelUsable := true
	if prt, perr := ResolveAIProviderRuntime(ctx, h.pool, settings.Provider); perr == nil {
		st.ProviderConfigured = true
		modelUsable = catalogModelUsable(prt.Provider, prt.Model)
	} else if !errors.Is(perr, ErrAIProviderUnavailable) {
		return st, sandbox.Health{}, perr
	} else if errors.Is(perr, ErrAIProviderKeyUndecryptable) {
		// Reported to the client as provider_not_configured, which hides that
		// the key exists but was saved under another encryption secret.
		h.logger.Warn("builder provider key cannot be decrypted; save the key again",
			zap.String("provider", settings.Provider), zap.Error(perr))
	}

	switch {
	case !h.configured():
		st.Reason = BuilderReasonNotConfigured
		return st, sandbox.Health{}, nil
	case !settings.Enabled:
		st.Reason = BuilderReasonDisabled
		return st, sandbox.Health{}, nil
	case !st.ProviderConfigured:
		st.Reason = BuilderReasonProviderNotConfigured
		return st, sandbox.Health{}, nil
	case !modelUsable:
		st.Reason = BuilderReasonModelNotInCatalog
		return st, sandbox.Health{}, nil
	case settings.SessionTokenCap <= 0 || settings.UserMonthlyTokenCap <= 0:
		st.Reason = BuilderReasonBudgetNotConfigured
		return st, sandbox.Health{}, nil
	}

	hctx, cancel := context.WithTimeout(ctx, h.healthTimeout)
	defer cancel()
	health, herr := h.sandbox.Health(hctx)
	if herr != nil {
		h.logger.Warn("builder health check failed", zap.Error(herr))
		st.Reason = BuilderReasonBuilderUnreachable
		return st, sandbox.Health{}, nil
	}
	// Network isolation (builder-network-isolation). The state comes from this
	// very health answer, on every call and on every replica: nothing is kept
	// between requests. Unknown or missing counts as unverified. It only gates
	// NEW sessions and turns (requireAvailable); a turn already running is not
	// touched.
	iso := sandbox.ParseNetworkIsolation(string(health.NetworkIsolation))
	st.NetworkIsolation = string(iso)
	if h.requireNetworkIsolation && iso != sandbox.IsolationVerified {
		if iso == sandbox.IsolationFailed {
			st.Reason = BuilderReasonNetworkIsolationFailed
		} else {
			st.Reason = BuilderReasonNetworkIsolationUnverified
		}
		return st, health, nil
	}
	st.Available = true
	return st, health, nil
}

// Status handles GET /dashboard/api/builder/status for any authenticated user
// (AFB-03). It answers 200 whether or not a builder is wired. Every user gets
// available and reason; the detailed network_isolation state is for a
// superadmin only (it describes the installation's security posture).
func (h *BuilderHandler) Status(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	st, _, err := h.availability(r.Context())
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	if user.Role != "superadmin" {
		st.NetworkIsolation = ""
	}
	writeJSON(w, http.StatusOK, st)
}

type createBuilderSessionRequest struct {
	// Backend selects the backend: {"mode":"new"} makes the builder create an
	// empty app together with the session, {"mode":"existing","app_id":...}
	// uses one the caller can see, {"mode":"none"} makes a project with no
	// backend (a site).
	Backend *builderBackendRequest `json:"backend"`
	// BackendAppID is the legacy form of Backend{existing}: the Orbit backend
	// app the project talks to. Still accepted when Backend is absent.
	BackendAppID string `json:"backend_app_id"`
	// TemplateID is a github_templates id from GET /api/builder/templates;
	// empty selects the built-in default template.
	TemplateID string `json:"template_id"`
	// Title is optional. Empty, it is generated from Prompt when one is sent,
	// else it defaults to the backend app's name ("Untitled app" for a new
	// backend). A title the caller sends is kept as is.
	Title string `json:"title"`
	// Prompt is the user's first message. It is only read to name the project
	// (title and new backend name); it is not stored and not sent to the agent.
	Prompt string `json:"prompt"`
	// Locale is the language of the user's UI (e.g. "pt-BR"); it defaults to
	// the first tag of Accept-Language, then "en". The agent replies in it.
	Locale string `json:"locale"`
	// GitHubRepoName is the optional name of the project's GitHub repository
	// (GHS-01). Empty means the suggestion derived from the title. Used only
	// when GitHub sync is eligible; validated either way.
	GitHubRepoName string `json:"github_repo_name"`
}

var builderLocalePattern = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8}){0,2}$`)

// normalizeBuilderLocale validates a locale tag and canonicalizes its case
// (language lower, 2-letter region upper). ok is false for anything else.
func normalizeBuilderLocale(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > builderMaxLocaleLen || !builderLocalePattern.MatchString(s) {
		return "", false
	}
	parts := strings.Split(s, "-")
	parts[0] = strings.ToLower(parts[0])
	for i := 1; i < len(parts); i++ {
		if len(parts[i]) == 2 {
			parts[i] = strings.ToUpper(parts[i])
		}
	}
	return strings.Join(parts, "-"), true
}

// localeFromAcceptLanguage returns the first usable tag of an Accept-Language
// header, or "en".
func localeFromAcceptLanguage(header string) string {
	for _, part := range strings.Split(header, ",") {
		tag, _, _ := strings.Cut(part, ";")
		if loc, ok := normalizeBuilderLocale(tag); ok {
			return loc
		}
	}
	return "en"
}

// cleanBuilderTitle trims s and drops control characters.
func cleanBuilderTitle(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	return strings.TrimSpace(s)
}

// apiBaseURL is the Orbit API base URL written into the generated project:
// the configured public URL, else ORBIT_PUBLIC_URL, else derived from the
// request (requestBaseURL). It must be an absolute http(s) URL without
// credentials, query or fragment.
func (h *BuilderHandler) apiBaseURL(r *http.Request) (string, bool) {
	base := strings.TrimRight(strings.TrimSpace(h.publicBaseURL), "/")
	if base == "" {
		base = requestBaseURL(r)
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	return strings.TrimRight(u.String(), "/"), true
}

// githubClient builds the GitHub client for template downloads; nil when the
// GitHub App is not installed.
func (h *BuilderHandler) githubClient(ctx context.Context) (*github.Client, error) {
	cfg, err := GetGitHubConfig(ctx, h.pool)
	if err != nil || cfg == nil || cfg.InstallationID == nil {
		return nil, err
	}
	return github.NewClient(github.AppConfig{
		AppID:          cfg.AppID,
		InstallationID: strconv.FormatInt(*cfg.InstallationID, 10),
		PrivateKeyPEM:  []byte(cfg.PrivateKey),
		HTTPClient:     h.githubHTTP,
	}), nil
}

// CreateSession handles POST /dashboard/api/builder/sessions (AFB-04).
//
// Order: authenticate, builder wired, validate the body, role on the backend
// app (>= viewer; no access is a 404), builder available, resolve the template
// (a failure here creates nothing), insert the session pinning the template and
// prompt versions and the locale, Init the workspace with the generated
// src/orbit.config.ts inside the turn 0 commit, store that commit as the
// initial snapshot. Any failure after the insert archives the session and
// destroys the workspace, so a failed create leaves nothing usable behind.
// Only then, when GitHub sync is eligible, the private repository is created
// (createSessionRepo); that step cannot fail the create.
func (h *BuilderHandler) CreateSession(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireBuilder(w, r)
	if !ok {
		return
	}
	var req createBuilderSessionRequest
	if !h.decodeBuilderBody(w, r, &req, builderCreateBodyLimit) {
		return
	}

	mode, backendID, err := resolveBuilderBackend(req.Backend, req.BackendAppID)
	if err != nil {
		h.writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if mode == builderBackendModeExisting && !looksLikeUUID(backendID) {
		h.writeError(w, http.StatusBadRequest, "backend_app_id must be a valid app id")
		return
	}
	if mode == builderBackendModeNone && strings.TrimSpace(req.TemplateID) != "" {
		// Company templates are written against a backend (SDK, orbit.config.ts).
		h.writeError(w, http.StatusBadRequest, `template_id cannot be combined with backend mode "none"`)
		return
	}
	title := cleanBuilderTitle(req.Title)
	if utf8.RuneCountInString(title) > builderMaxTitleRunes {
		h.writeError(w, http.StatusBadRequest, "title is too long")
		return
	}
	// A title the user typed is theirs: neither the plan nor the naming step
	// replaces it, and the repository is named after it right away.
	userTitle := title != ""
	locale := localeFromAcceptLanguage(r.Header.Get("Accept-Language"))
	if strings.TrimSpace(req.Locale) != "" {
		loc, valid := normalizeBuilderLocale(req.Locale)
		if !valid {
			h.writeError(w, http.StatusBadRequest, "invalid locale")
			return
		}
		locale = loc
	}
	templateID := strings.TrimSpace(req.TemplateID)
	repoName := strings.TrimSpace(req.GitHubRepoName)
	if repoName != "" {
		if reason := validateRepoName(repoName); reason != "" {
			h.writeError(w, http.StatusBadRequest, "invalid github_repo_name: "+reason)
			return
		}
	}

	// backendName is the app the generated project is wired to. An existing
	// backend must already be visible to the caller (AFB-11: at least viewer;
	// GetApp answers ErrNotFound both for a missing app and for no access). A
	// new backend only gets its name now; the app is created further down,
	// after every cheap check, so a rejected request leaves nothing behind.
	var (
		app         *AppRow
		backendName string
	)
	if mode == builderBackendModeExisting {
		app, _, err = GetApp(r.Context(), h.pool, backendID, user)
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				h.writeError(w, http.StatusNotFound, "app not found")
				return
			}
			h.serverError(w, r, err)
			return
		}
		backendName = app.Name
	} else if mode == builderBackendModeNew {
		if h.dashboard == nil {
			h.writeError(w, http.StatusServiceUnavailable, builderNotConfiguredMsg)
			return
		}
	}

	health, ok := h.requireAvailable(w, r)
	if !ok {
		return
	}

	// Naming runs after the cheap checks and the availability probe, and
	// before the backend exists, because the app name cannot change later.
	slugSource := title
	if title == "" && strings.TrimSpace(req.Prompt) != "" {
		var p provider.Provider
		if h.naming != nil {
			p = h.naming(r.Context())
		}
		names := generateProjectNames(r.Context(), p, h.logger, req.Prompt)
		title, slugSource = names.Title, names.Slug
	}
	if mode == builderBackendModeNew {
		backendName = deriveBuilderAppName(slugSource, randomSuffix())
	}

	// A project with no backend has no connection info to generate.
	var config []byte
	if mode != builderBackendModeNone {
		apiURL, ok := h.apiBaseURL(r)
		if !ok {
			h.serverError(w, r, errors.New("cannot determine the public API base URL for the generated project"))
			return
		}
		config = renderOrbitConfig(apiURL, backendName)
	}

	ctx, cancel := context.WithTimeout(r.Context(), builderInitTimeout)
	defer cancel()

	// Template resolution. For a company template the archive is downloaded
	// and its first entry read now, so an unusable template creates no row.
	params := store.CreateSessionParams{
		OwnerUserID:   user.ID,
		Title:         title,
		TitleLocked:   userTitle,
		Locale:        locale,
		BackendOrigin: store.BackendOriginExisting,
	}
	if app != nil {
		params.BackendAppID = app.ID
	}
	if mode == builderBackendModeNone {
		params.BackendOrigin = store.BackendOriginNone
	}
	if params.Title == "" {
		params.Title = backendName
		if app == nil {
			params.Title = builderDefaultSessionTitle
		}
	}
	var tt *templateTar
	if templateID == "" {
		params.TemplateKind = store.TemplateDefault
		params.TemplateVersion = health.DefaultTemplateVersion
		if mode == builderBackendModeNone {
			params.TemplateVersion = health.SiteTemplateVersion
		}
		if params.TemplateVersion == "" {
			params.TemplateVersion = "unknown"
		}
	} else {
		var tpl *GitHubTemplate
		tpl, tt, ok = h.resolveGitHubTemplate(ctx, w, r, templateID, config)
		if !ok {
			return
		}
		defer tt.Close()
		params.TemplateKind = store.TemplateGitHub
		params.TemplateID = &tpl.ID
		params.TemplateVersion = tt.Version
		if params.TemplateVersion == "" {
			params.TemplateVersion = "unknown"
		}
	}

	// New backend: create the empty app now. Any failure from here on removes
	// it again (BBE-02); sessionCommitted turns the removal off once the
	// session is fully created.
	sessionCommitted := false
	if mode == builderBackendModeNew {
		created, cerr := h.createBuilderBackend(ctx, user, backendName, r.RemoteAddr)
		if cerr != nil {
			h.serverError(w, r, cerr)
			return
		}
		params.BackendAppID = created.ID
		params.BackendOrigin = store.BackendOriginBuilder
		defer func() {
			if !sessionCommitted {
				h.removeCreatedBackend(ctx, user, created, r.RemoteAddr)
			}
		}()
	}

	// Pin the persona + rules in force now; later edits do not change this
	// session.
	prompt, err := GetActiveBuilderPrompt(ctx, h.pool)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	if prompt != nil {
		params.PromptVersionID = &prompt.ID
	}

	// With planning required, the session starts in the briefing phase: its
	// turns only plan until the user approves a build plan (ABP-01). Read at
	// creation, like the prompt version; a later change of the setting does
	// not move existing sessions back.
	settings, err := GetBuilderSettings(ctx, h.pool)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	if settings.PlanningMode == BuilderPlanningRequired {
		params.Phase = store.PhaseBriefing
	}

	sess, err := h.store.CreateSession(ctx, params)
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	var res sandbox.InitResult
	if mode == builderBackendModeNone {
		res, err = h.sandbox.Init(ctx, sess.ID, sandbox.TemplateSource{Name: builderSiteTemplateDir})
	} else {
		res, err = h.initWorkspace(ctx, sess.ID, tt, config)
	}
	if err != nil {
		h.abortNewSession(ctx, user.ID, sess.ID)
		h.createFailure(w, r, tt, err)
		return
	}
	if res.TemplateVersion != "" && res.TemplateVersion != sess.TemplateVersion && params.TemplateKind == store.TemplateDefault {
		h.logger.Warn("builder default template version changed during session create",
			zap.String("session_id", sess.ID),
			zap.String("recorded", sess.TemplateVersion), zap.String("actual", res.TemplateVersion))
	}
	if err := h.store.SaveInitialSnapshot(ctx, user.ID, sess.ID, res.SHA, res.Bundle); err != nil {
		h.abortNewSession(ctx, user.ID, sess.ID)
		h.serverError(w, r, err)
		return
	}

	created, err := h.store.GetSession(ctx, user.ID, sess.ID)
	if err != nil {
		h.abortNewSession(ctx, user.ID, sess.ID)
		h.serverError(w, r, err)
		return
	}
	sessionCommitted = true

	// Last step and non-fatal (GHS-01..03): the session is already usable, so
	// a repository problem is a failed builder_repos row, never a failed create.
	view := newBuilderSessionView(created)
	if !repoWaitsForPlan(created.Phase, created.TitleLocked, repoName) {
		view.Repo, _ = h.createSessionRepo(context.WithoutCancel(r.Context()), created.ID, created.Title, repoName)
		// A repository named after the title (not one the user named) pins the title: a plan
		// approved later must not retitle the project away from its repository's name.
		if repoName == "" && !created.TitleLocked && view.Repo != nil && view.Repo.HTMLURL != "" {
			if err := h.store.LockTitle(context.WithoutCancel(r.Context()), created.ID); err != nil {
				h.logger.Warn("builder: lock the title after naming the repository",
					zap.String("session_id", created.ID), zap.Error(err))
			}
		}
	}
	writeJSON(w, http.StatusCreated, view)

	h.audit(r.Context(), user, "builder.session.create", created.ID, created.Title,
		map[string]string{"backend_app_id": created.BackendAppID, "backend_origin": created.BackendOrigin, "template_kind": created.TemplateKind}, r.RemoteAddr)
}

// resolveGitHubTemplate finds the builder-enabled company template, downloads
// its archive and starts the rewrite to a plain tar. It writes the error
// response itself (ok=false). The returned templateTar must be closed.
func (h *BuilderHandler) resolveGitHubTemplate(ctx context.Context, w http.ResponseWriter, r *http.Request, templateID string, config []byte) (*GitHubTemplate, *templateTar, bool) {
	notFound := func() {
		h.writeError(w, http.StatusNotFound, "template not found")
	}
	if !looksLikeUUID(templateID) {
		notFound()
		return nil, nil, false
	}
	enabled, err := ListBuilderEnabledGitHubTemplates(ctx, h.pool)
	if err != nil {
		h.serverError(w, r, err)
		return nil, nil, false
	}
	var tpl *GitHubTemplate
	for i := range enabled {
		if strings.EqualFold(enabled[i].ID, templateID) {
			tpl = &enabled[i]
			break
		}
	}
	if tpl == nil {
		notFound()
		return nil, nil, false
	}

	client, err := h.githubClient(ctx)
	if err != nil {
		h.serverError(w, r, err)
		return nil, nil, false
	}
	if client == nil {
		h.logger.Warn("builder template requested but GitHub is not connected", zap.String("template_id", tpl.ID))
		h.writeError(w, http.StatusServiceUnavailable, "template repository unavailable")
		return nil, nil, false
	}
	rc, err := client.DownloadTarball(ctx, tpl.GitHubOwner, tpl.GitHubRepo, "")
	if err != nil {
		h.logger.Warn("builder template download failed", zap.String("template_id", tpl.ID), zap.Error(err))
		h.writeError(w, http.StatusBadGateway, "template repository unavailable")
		return nil, nil, false
	}
	tt, err := newTemplateTar(rc, true, true, builderConfigPath, config)
	if err != nil {
		_ = rc.Close()
		h.logger.Warn("builder template archive rejected", zap.String("template_id", tpl.ID), zap.Error(err))
		h.writeError(w, http.StatusUnprocessableEntity, "template could not be used")
		return nil, nil, false
	}
	tt.src = rc // closed with the tar producer
	return tpl, tt, true
}

// initWorkspace creates the session workspace from the template with config in
// the turn 0 commit. tt is the rewritten company template, or nil for the
// default template.
func (h *BuilderHandler) initWorkspace(ctx context.Context, sessionID string, tt *templateTar, config []byte) (sandbox.InitResult, error) {
	if tt != nil {
		return h.sandbox.Init(ctx, sessionID, sandbox.TemplateSource{Tar: tt})
	}

	// Default template: it lives in the builder image, so Orbit cannot add the
	// config to it before Init. Init it once, read the tree back, and Init again
	// from that tree plus the config, so turn 0 is one commit with one full
	// bundle (see builder_template_tar.go).
	first, err := h.sandbox.Init(ctx, sessionID, sandbox.TemplateSource{Name: builderDefaultTemplateDir})
	if err != nil {
		return sandbox.InitResult{}, err
	}
	rc, err := h.sandbox.Archive(ctx, sessionID, first.SHA)
	if err != nil {
		return sandbox.InitResult{}, err
	}
	raw, rerr := io.ReadAll(io.LimitReader(rc, maxDefaultTemplateTarBytes+1))
	_ = rc.Close()
	if rerr != nil {
		return sandbox.InitResult{}, rerr
	}
	if len(raw) > maxDefaultTemplateTarBytes {
		return sandbox.InitResult{}, errTemplateTooLarge
	}
	if err := h.sandbox.Destroy(ctx, sessionID); err != nil {
		return sandbox.InitResult{}, err
	}
	tt2, err := newTemplateTar(bytes.NewReader(raw), false, false, builderConfigPath, config)
	if err != nil {
		return sandbox.InitResult{}, err
	}
	defer tt2.Close()
	res, err := h.sandbox.Init(ctx, sessionID, sandbox.TemplateSource{Tar: tt2})
	if err != nil {
		if terr := tt2.Err(); terr != nil {
			return sandbox.InitResult{}, terr
		}
		return sandbox.InitResult{}, err
	}
	return res, nil
}

// createFailure answers a failed workspace Init: an unusable template is a
// 422, everything else (builder down, at capacity, bad credentials, timeout) a
// generic 503. The cause is logged, never returned.
func (h *BuilderHandler) createFailure(w http.ResponseWriter, r *http.Request, tt *templateTar, err error) {
	h.logger.Error("builder session init failed",
		zap.String("method", r.Method), zap.String("path", r.URL.Path), zap.Error(err))

	unusable := errors.Is(err, errTemplateUnusable)
	if tt != nil {
		if terr := tt.Err(); terr != nil && errors.Is(terr, errTemplateUnusable) {
			unusable = true
		}
	}
	var se *sandbox.Error
	if errors.As(err, &se) && (se.Status == http.StatusBadRequest || se.Status == http.StatusRequestEntityTooLarge || se.Status == http.StatusUnprocessableEntity) {
		unusable = true
	}
	if unusable {
		h.writeError(w, http.StatusUnprocessableEntity, "template could not be used")
		return
	}
	h.writeError(w, http.StatusServiceUnavailable, builderUnavailableMsg)
}

// abortNewSession undoes a half-created session: it archives the row and
// destroys the workspace, both best effort and independent of the request's
// cancellation.
func (h *BuilderHandler) abortNewSession(ctx context.Context, ownerID, sessionID string) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), builderCleanupTimeout)
	defer cancel()
	if err := h.store.ArchiveSession(cctx, ownerID, sessionID); err != nil {
		h.logger.Error("builder: archive failed session", zap.String("session_id", sessionID), zap.Error(err))
	}
	if err := h.sandbox.Destroy(cctx, sessionID); err != nil {
		h.logger.Error("builder: destroy workspace of failed session", zap.String("session_id", sessionID), zap.Error(err))
	}
}

// ListSessions handles GET /dashboard/api/builder/sessions: the caller's own,
// non-archived sessions, most recently updated first.
func (h *BuilderHandler) ListSessions(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireBuilder(w, r)
	if !ok {
		return
	}
	sessions, err := h.store.ListSessions(r.Context(), user.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	settings, err := GetBuilderSettings(r.Context(), h.pool)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	ids := make([]string, 0, len(sessions))
	for i := range sessions {
		ids = append(ids, sessions[i].ID)
	}
	usage, err := builderSessionsUsage(r.Context(), h.pool, ids)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	progress, err := h.store.MilestoneSummaries(r.Context(), ids)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	repos, err := builderSessionsRepos(r.Context(), h.pool, ids)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	out := make([]BuilderSessionListItem, 0, len(sessions))
	for i := range sessions {
		v := newBuilderSessionView(&sessions[i])
		u := usage[v.ID]
		u.Currency = settings.CostCurrency
		v.Usage = &u
		v.Repo = repos[v.ID]
		p := progress[v.ID]
		out = append(out, BuilderSessionListItem{
			BuilderSessionView: v,
			builderSessionProgress: builderSessionProgress{
				BriefVersion:    p.BriefVersion,
				MilestonesTotal: p.Total,
				MilestonesDone:  p.Done,
			},
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// builderSessionProgress is the brief progress shown on a session list row: the same three
// fields the detail route carries (builderBriefProgress), as zeros when there is no brief.
type builderSessionProgress struct {
	BriefVersion    int `json:"brief_version"`
	MilestonesTotal int `json:"milestones_total"`
	MilestonesDone  int `json:"milestones_done"`
}

// BuilderSessionListItem is one row of GET /api/builder/sessions. It is the session view plus
// the brief progress, so a list can say "milestone 2 of 4" without one request per session.
// It is a separate type from the detail body on purpose: embedding both the view and
// builderBriefProgress in one struct would make Go drop the duplicate JSON keys.
type BuilderSessionListItem struct {
	BuilderSessionView
	builderSessionProgress
}

// BuilderSessionDetail is the body of GET /api/builder/sessions/{id}.
type BuilderSessionDetail struct {
	BuilderSessionView
	builderBriefProgress
	Turns []BuilderTurnView `json:"turns"`
}

// GetSession handles GET /dashboard/api/builder/sessions/{id}: the session and
// its turns, owner only. It stays readable when the owner lost access to the
// backend app (nothing about the app is returned), so the owner can still see
// and delete it.
func (h *BuilderHandler) GetSession(w http.ResponseWriter, r *http.Request) {
	user, sess, ok := h.ownedSession(w, r, false)
	if !ok {
		return
	}
	turns, err := h.store.ListTurns(r.Context(), user.ID, sess.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			h.writeError(w, http.StatusNotFound, builderSessionNotFoundMsg)
			return
		}
		h.serverError(w, r, err)
		return
	}
	detail := BuilderSessionDetail{BuilderSessionView: newBuilderSessionView(sess), Turns: make([]BuilderTurnView, 0, len(turns))}
	if detail.Usage, err = h.sessionUsageSummary(r.Context(), sess); err != nil {
		h.serverError(w, r, err)
		return
	}
	if detail.Repo, err = h.sessionRepoView(r.Context(), sess.ID); err != nil {
		h.serverError(w, r, err)
		return
	}
	if detail.builderBriefProgress, err = h.briefProgress(r.Context(), sess.ID); err != nil {
		h.serverError(w, r, err)
		return
	}
	for i := range turns {
		detail.Turns = append(detail.Turns, newBuilderTurnView(&turns[i]))
	}
	writeJSON(w, http.StatusOK, detail)
}

type renameBuilderSessionRequest struct {
	Title string `json:"title"`
}

// RenameSession handles PATCH /dashboard/api/builder/sessions/{id}: the owner
// sets the project title. The title is then locked, so a plan's proposed title
// never replaces it. The backend app keeps its name (it is the schema key).
func (h *BuilderHandler) RenameSession(w http.ResponseWriter, r *http.Request) {
	user, sess, ok := h.ownedSession(w, r, false)
	if !ok {
		return
	}
	var req renameBuilderSessionRequest
	if !h.decodeBuilderBody(w, r, &req, builderRenameBodyLimit) {
		return
	}
	title := cleanBuilderTitle(req.Title)
	if title == "" {
		h.writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	if utf8.RuneCountInString(title) > builderMaxTitleRunes {
		h.writeError(w, http.StatusBadRequest, "title is too long")
		return
	}
	updated, err := h.store.RenameSession(r.Context(), user.ID, sess.ID, title)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			h.writeError(w, http.StatusNotFound, builderSessionNotFoundMsg)
			return
		}
		h.serverError(w, r, err)
		return
	}
	h.audit(r.Context(), user, "builder.session.rename", sess.ID, updated.Title,
		map[string]string{"previous_title": sess.Title}, r.RemoteAddr)
	writeJSON(w, http.StatusOK, newBuilderSessionView(updated))
}

// DeleteSession handles DELETE /dashboard/api/builder/sessions/{id}: archive,
// then destroy the workspace. The archive is what the user sees as deletion:
// if Destroy fails the session stays archived, the failure is logged, and the
// answer is still 204. Deleting an already archived session retries the
// Destroy, so a retry cleans a workspace left behind. Published frontend apps
// are untouched.
func (h *BuilderHandler) DeleteSession(w http.ResponseWriter, r *http.Request) {
	user, sess, ok := h.ownedSession(w, r, true)
	if !ok {
		return
	}
	if err := h.store.ArchiveSession(r.Context(), user.ID, sess.ID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			h.writeError(w, http.StatusNotFound, builderSessionNotFoundMsg)
			return
		}
		h.serverError(w, r, err)
		return
	}

	dctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), builderCleanupTimeout)
	defer cancel()
	if err := h.sandbox.Destroy(dctx, sess.ID); err != nil {
		h.logger.Error("builder: destroy workspace of archived session",
			zap.String("session_id", sess.ID), zap.Error(err))
	}
	w.WriteHeader(http.StatusNoContent)

	if sess.Status != store.SessionArchived {
		h.audit(r.Context(), user, "builder.session.delete", sess.ID, sess.Title,
			map[string]string{"backend_app_id": sess.BackendAppID}, r.RemoteAddr)
	}
}
