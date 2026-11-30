package dashboard

// builder_repo_create.go — the GitHub repository of a new builder session
// (GHS-01, GHS-02, GHS-03). CreateSession calls createSessionRepo as its very
// last step: the session, the workspace and the initial snapshot already
// exist, so nothing here can fail the create. A problem is recorded as a
// builder_repos row in state failed with a fixed reason code; the raw GitHub
// error only goes to the server log.

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/github"
	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

const (
	// ReasonRepoNameTaken is the reason of a failed row whose repository name
	// was taken on GitHub (checked before, or answered by the create call).
	ReasonRepoNameTaken = "repo_name_taken"

	// builderGitHubSyncAuto is builder_settings.github_sync when the repository
	// is created and mirrored automatically.
	builderGitHubSyncAuto = "auto"

	// repoCreateTimeout bounds the GitHub calls of the creation (exists check +
	// create); its own context so a slow template/init does not eat it.
	repoCreateTimeout = 30 * time.Second
)

// BuilderRepoView is the repository of a session as the session view shows it
// (create, list and detail). The session JSON carries `"repo": null` when the
// session has no builder_repos row.
type BuilderRepoView struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
	// HTMLURL is empty while no repository exists on GitHub (a failed
	// creation).
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
	// Reason is a fixed code (githubsync.Reason* / ReasonRepoNameTaken), empty
	// when there is none.
	Reason string `json:"reason"`
	// SyncedAt is when the last turn was mirrored; null before the first push.
	SyncedAt *time.Time `json:"synced_at"`
	// SyncedTurnSeq is the turn_seq of the last mirrored turn
	// (builder_repo_commits); null when no turn was mirrored yet.
	SyncedTurnSeq *int `json:"synced_turn_seq"`
	// HeadRemoteSHA is the GitHub commit that mirrors the session's current
	// head (builder_repos.remote_sha while synced_sha = head_sha); empty when
	// the mirror is behind. The UI compares it with published_sha, which is a
	// GitHub sha, never with head_sha, which is local.
	HeadRemoteSHA string `json:"head_remote_sha"`
}

// githubSyncMode reads builder_settings.github_sync; no settings row means the
// column default, "off": a superadmin turns the sync on.
func (h *BuilderHandler) githubSyncMode(ctx context.Context) (string, error) {
	var mode string
	err := h.pool.QueryRow(ctx,
		`SELECT github_sync FROM zeep_system.builder_settings WHERE id = 1`).Scan(&mode)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return builderDefaultGitHubSync, nil
		}
		return "", err
	}
	return mode, nil
}

// repoFailureReason maps a GitHub error to a fixed reason code.
func repoFailureReason(err error) string {
	switch {
	case errors.Is(err, github.ErrRepoExists):
		return ReasonRepoNameTaken
	case errors.Is(err, github.ErrRateLimited):
		return githubsync.ReasonRateLimited
	case errors.Is(err, github.ErrPermission):
		return githubsync.ReasonPermission
	default:
		return githubsync.ReasonGitHubUnavailable
	}
}

// createSessionRepo creates the private empty repository of a just-created
// session and records it. It returns nil when the session is not eligible
// (GitHub not connected, the installation has no organization, github_sync is
// not "auto") or when nothing could be recorded; otherwise the row as stored.
// It never fails the caller.
func (h *BuilderHandler) createSessionRepo(ctx context.Context, sessionID, title, requestedName string) *BuilderRepoView {
	ctx, cancel := context.WithTimeout(ctx, repoCreateTimeout)
	defer cancel()
	log := h.logger.With(zap.String("session_id", sessionID))

	cfg, err := GetGitHubConfig(ctx, h.pool)
	if err != nil {
		log.Warn("builder repo: read github config failed", zap.Error(err))
		return nil
	}
	if cfg == nil || cfg.InstallationID == nil || cfg.OrgLogin == "" {
		return nil
	}
	mode, err := h.githubSyncMode(ctx)
	if err != nil {
		log.Warn("builder repo: read github_sync setting failed", zap.Error(err))
		return nil
	}
	if mode != builderGitHubSyncAuto {
		return nil
	}

	owner := cfg.OrgLogin
	name := requestedName
	if name == "" {
		name = suggestRepoName(title)
	}
	syncStore := githubsync.NewPGStore(h.pool)

	// fail records the row as failed with a fixed reason; the session stays
	// usable either way.
	fail := func(reason string) *BuilderRepoView {
		created, err := syncStore.CreateRepoWithState(ctx, sessionID, owner, name, "", githubsync.StateFailed, reason)
		if err != nil {
			log.Warn("builder repo: record failed row failed", zap.Error(err))
			return nil
		}
		if !created {
			// A row already exists and was left untouched; do not report it as ours.
			log.Warn("builder repo: row already exists, failed row not recorded")
			return nil
		}
		return &BuilderRepoView{Owner: owner, Name: name, State: githubsync.StateFailed, Reason: reason}
	}

	client, err := h.githubClient(ctx)
	if err != nil || client == nil {
		log.Warn("builder repo: github client unavailable", zap.Error(err))
		return fail(githubsync.ReasonGitHubUnavailable)
	}

	// The name may have been taken since the dialog checked it. Look first so a
	// taken name creates nothing; the create call still answers 422 if it is
	// taken between the two calls.
	exists, err := client.RepoExists(ctx, owner, name)
	if err != nil {
		log.Warn("builder repo: availability check failed", zap.String("repo", name), zap.Error(err))
		return fail(repoFailureReason(err))
	}
	if exists {
		return fail(ReasonRepoNameTaken)
	}

	info, err := client.CreateEmptyRepo(ctx, owner, name, true)
	if err != nil {
		log.Warn("builder repo: create failed", zap.String("repo", name), zap.Error(err))
		return fail(repoFailureReason(err))
	}
	if info.DefaultBranch != "" && info.DefaultBranch != "main" {
		// The sync and publish flow assume main. Ask GitHub to make it the
		// default; best effort, because GitHub may refuse while the branch does
		// not exist yet (an empty repository). A refusal is logged and the
		// creation goes on.
		if err := client.SetDefaultBranch(ctx, owner, info.Name, "main"); err != nil {
			log.Warn("builder repo: default branch is not main and could not be changed",
				zap.String("repo", info.Name), zap.String("default_branch", info.DefaultBranch), zap.Error(err))
		}
	}

	if _, err := syncStore.CreateRepo(ctx, sessionID, owner, info.Name, info.HTMLURL); err != nil {
		// The repository exists on GitHub but is not recorded; the project
		// can get one later through the create/retry route.
		log.Error("builder repo: repository created but row not stored",
			zap.String("repo", info.Name), zap.Error(err))
		return nil
	}
	return &BuilderRepoView{Owner: owner, Name: info.Name, HTMLURL: info.HTMLURL, State: githubsync.StatePending}
}
