package dashboard

// builder_github.go — GitHub side of the AI Frontend Builder's repository sync
// (ai-builder-github-sync). RepoName is the name step of the project wizard
// (GHS-01, GHS-03): a deterministic suggestion from the project title, and the
// validity/availability check of a name the user typed.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/github"
)

const (
	// maxGitHubRepoNameLen is GitHub's own limit on a repository name.
	maxGitHubRepoNameLen = 100

	// builderRepoNameFallback is the suggestion when the title has no letter or
	// digit left after slugging.
	builderRepoNameFallback = "orbit-project"

	// maxRepoNameTitleLen bounds the ?title= query (a session title is far
	// shorter); the slug is cut to maxPublishSlugLen anyway.
	maxRepoNameTitleLen = 1000

	repoNameCheckTimeout = 15 * time.Second
)

// Fixed reason codes of the repo-name route. The UI localizes by code.
const (
	RepoNameReasonEmpty             = "empty"
	RepoNameReasonTooLong           = "too_long"
	RepoNameReasonInvalidCharacters = "invalid_characters"
	RepoNameReasonLeadingDot        = "leading_dot"
	RepoNameReasonReserved          = "reserved_name"
	RepoNameReasonTaken             = "name_taken"
	// RepoNameReasonNotOrganization is a 409 reason, next to
	// PublishReasonGitHubNotConfigured.
	RepoNameReasonNotOrganization = "not_organization"
	// 502 reasons: GitHub could not be asked.
	RepoNameReasonGitHubRateLimited = "github_rate_limited"
	RepoNameReasonGitHubUnavailable = "github_unavailable"
)

// repoNameResponse is the body of GET /api/builder/github/repo-name. Exactly
// one of the two shapes is used: Suggestion (+ Available) for ?title=, or
// Valid/Available/Reason for ?name=.
type repoNameResponse struct {
	Suggestion *string `json:"suggestion,omitempty"`
	Valid      *bool   `json:"valid,omitempty"`
	// Available is false for an invalid name and for a taken one. For a
	// suggestion it is omitted when GitHub could not be asked.
	Available *bool `json:"available,omitempty"`
	// Reason is empty for a valid, available name.
	Reason *string `json:"reason,omitempty"`
}

// accentFolder maps the accented Latin letters of the supported locales
// (pt-BR, es, en) to ASCII before slugging; slugify alone would drop them
// ("informação" would become "informao").
var accentFolder = strings.NewReplacer(
	"á", "a", "à", "a", "â", "a", "ã", "a", "ä", "a", "å", "a",
	"ç", "c",
	"é", "e", "è", "e", "ê", "e", "ë", "e",
	"í", "i", "ì", "i", "î", "i", "ï", "i",
	"ñ", "n",
	"ó", "o", "ò", "o", "ô", "o", "õ", "o", "ö", "o",
	"ú", "u", "ù", "u", "û", "u", "ü", "u",
	"ý", "y", "ÿ", "y",
	"ß", "ss",
)

// suggestRepoName is the deterministic repository name for a project title:
// the same slug rules as BuilderHandler.freeSlug (maxPublishSlugLen, trimmed
// hyphens) with accents folded, and a generic name when nothing is left. It
// does not look at the database or GitHub.
func suggestRepoName(title string) string {
	base := slugify(accentFolder.Replace(strings.ToLower(title)))
	if len(base) > maxPublishSlugLen {
		base = strings.Trim(base[:maxPublishSlugLen], "-")
	}
	if base == "" {
		return builderRepoNameFallback
	}
	return base
}

// validateRepoName applies GitHub's naming rules locally and returns the
// reason code of the first rule broken, or "" for a valid name. Nothing here
// talks to GitHub. Stricter than GitHub on purpose: a leading dot is rejected
// (design: hidden repositories are not useful for a project) as is a ".git"
// suffix, which GitHub strips.
func validateRepoName(name string) string {
	switch {
	case name == "":
		return RepoNameReasonEmpty
	case len(name) > maxGitHubRepoNameLen:
		return RepoNameReasonTooLong
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return RepoNameReasonInvalidCharacters
		}
	}
	switch {
	case name[0] == '.':
		return RepoNameReasonLeadingDot
	case strings.HasSuffix(strings.ToLower(name), ".git"):
		return RepoNameReasonReserved
	}
	return ""
}

// repoOwnerClient resolves the GitHub organization and client the sync writes
// to. ok=false means the response was already written (409 when GitHub is not
// connected or the installation has no organization, 500 otherwise).
func (h *BuilderHandler) repoOwnerClient(ctx context.Context, w http.ResponseWriter, r *http.Request) (owner string, client *github.Client, ok bool) {
	ghCfg, err := GetGitHubConfig(ctx, h.pool)
	if err != nil {
		h.serverError(w, r, err)
		return "", nil, false
	}
	if ghCfg == nil || ghCfg.InstallationID == nil {
		h.writePublishConflict(w, PublishReasonGitHubNotConfigured, "GitHub is not connected")
		return "", nil, false
	}
	if ghCfg.OrgLogin == "" {
		h.writePublishConflict(w, RepoNameReasonNotOrganization, "the connected GitHub installation has no organization")
		return "", nil, false
	}
	client, err = h.githubClient(ctx)
	if err != nil || client == nil {
		if err == nil {
			err = errors.New("github client unavailable")
		}
		h.serverError(w, r, err)
		return "", nil, false
	}
	return ghCfg.OrgLogin, client, true
}

// writeRepoNameGitHubError answers a failed availability check with a fixed
// body; the real error only goes to the log.
func (h *BuilderHandler) writeRepoNameGitHubError(w http.ResponseWriter, r *http.Request, err error) {
	h.logger.Warn("builder repo-name: github availability check failed",
		zap.String("path", r.URL.Path), zap.Error(err))
	reason, msg := RepoNameReasonGitHubUnavailable, "could not check the repository name on GitHub"
	if errors.Is(err, github.ErrRateLimited) {
		reason, msg = RepoNameReasonGitHubRateLimited, "GitHub is rate limiting requests, try again shortly"
	}
	writeJSON(w, http.StatusBadGateway, map[string]string{"error": msg, "reason": reason})
}

// RepoName handles GET /api/builder/github/repo-name (GHS-01, GHS-03).
//
//	?title=X  -> {"suggestion": "<slug>", "available": bool}
//	?name=X   -> {"valid": bool, "available": bool, "reason": "<code>"}
//
// The suggestion is deterministic (suggestRepoName) and needs no GitHub call;
// "available" is included when GitHub can be asked and left out when it cannot
// (not connected, not an organization, GitHub error), so the UI still gets its
// suggestion. A name is validated locally first and an invalid one never
// reaches GitHub. For ?name=, GitHub not connected is a 409 (reason
// github_not_configured or not_organization, as publish reports it) and a
// GitHub failure a 502 with a fixed reason. Exactly one of title and name.
func (h *BuilderHandler) RepoName(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.requireBuilder(w, r); !ok {
		return
	}
	q := r.URL.Query()
	title, hasTitle := q["title"]
	name, hasName := q["name"]
	if hasTitle == hasName || len(q["title"]) > 1 || len(q["name"]) > 1 {
		h.writeError(w, http.StatusBadRequest, "provide exactly one of title or name")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), repoNameCheckTimeout)
	defer cancel()

	if hasTitle {
		if len(title[0]) > maxRepoNameTitleLen {
			h.writeError(w, http.StatusBadRequest, "title too long")
			return
		}
		suggestion := suggestRepoName(title[0])
		resp := repoNameResponse{Suggestion: &suggestion}
		// Best effort: a missing or failing GitHub only drops "available". When the slug is
		// taken the suggestion is the first free numbered variant, the name the server would
		// pick for this title, so the dialog does not open on a name that cannot be used.
		if cfg, err := GetGitHubConfig(ctx, h.pool); err == nil && cfg != nil && cfg.InstallationID != nil && cfg.OrgLogin != "" {
			if client, err := h.githubClient(ctx); err == nil && client != nil {
				free, ok, err := firstFreeRepoName(ctx, client, cfg.OrgLogin, suggestion)
				if err != nil {
					h.logger.Warn("builder repo-name: github availability check failed", zap.Error(err))
				} else {
					suggestion = free
					resp.Suggestion = &suggestion
					resp.Available = &ok
				}
			}
		}
		writeJSON(w, http.StatusOK, resp)
		return
	}

	valid, available := false, false
	reason := validateRepoName(name[0])
	if reason != "" {
		writeJSON(w, http.StatusOK, repoNameResponse{Valid: &valid, Available: &available, Reason: &reason})
		return
	}
	valid = true
	owner, client, ok := h.repoOwnerClient(ctx, w, r)
	if !ok {
		return
	}
	exists, err := client.RepoExists(ctx, owner, name[0])
	if err != nil {
		h.writeRepoNameGitHubError(w, r, err)
		return
	}
	if exists {
		reason = RepoNameReasonTaken
	} else {
		available = true
	}
	writeJSON(w, http.StatusOK, repoNameResponse{Valid: &valid, Available: &available, Reason: &reason})
}

// Reason codes of GET /api/builder/github/status. "ok" is the only one with
// eligible=true; the others reuse the codes publish and repo-name report.
const (
	GitHubStatusReasonOK                  = "ok"
	GitHubStatusReasonGitHubNotConfigured = PublishReasonGitHubNotConfigured
	GitHubStatusReasonNotOrganization     = RepoNameReasonNotOrganization
	GitHubStatusReasonSyncOff             = "sync_off"
)

// githubStatusResponse is the body of GET /api/builder/github/status. It holds
// no credential, key or installation id: Org is the public organization login.
type githubStatusResponse struct {
	Eligible         bool   `json:"eligible"`
	Reason           string `json:"reason"`
	Org              string `json:"org"`
	DeployConfigured bool   `json:"deploy_configured"`
	CanConfigure     bool   `json:"can_configure"`
}

// GitHubStatus handles GET /api/builder/github/status (GHS-07, GHS-19): whether
// a new builder session would be mirrored to GitHub, for any authenticated
// user. Reasons, checked in order: github_not_configured (no installation),
// not_organization (installation without an organization), sync_off (setting
// github_sync is off), else ok. can_configure is true for a superadmin, who
// can fix every reason. Database reads only; GitHub is not called.
func (h *BuilderHandler) GitHubStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireUser(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	ghCfg, err := GetGitHubConfig(ctx, h.pool)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	deployCfg, err := GetDeployProviderConfig(ctx, h.pool)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	settings, err := GetBuilderSettings(ctx, h.pool)
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	resp := githubStatusResponse{
		Reason:           GitHubStatusReasonOK,
		DeployConfigured: deployCfg != nil,
		CanConfigure:     HasPlatformPermission(user.Role, ActionManageIntegrations),
	}
	switch {
	case ghCfg == nil || ghCfg.InstallationID == nil:
		resp.Reason = GitHubStatusReasonGitHubNotConfigured
	case ghCfg.OrgLogin == "":
		resp.Reason = GitHubStatusReasonNotOrganization
	default:
		resp.Org = ghCfg.OrgLogin
		if settings.GitHubSync == BuilderGitHubSyncOff {
			resp.Reason = GitHubStatusReasonSyncOff
		}
	}
	resp.Eligible = resp.Reason == GitHubStatusReasonOK
	writeJSON(w, http.StatusOK, resp)
}
