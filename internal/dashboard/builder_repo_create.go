package dashboard

// builder_repo_create.go — the GitHub repository of a new builder session
// (GHS-01, GHS-02, GHS-03). CreateSession calls createSessionRepo as its very
// last step, unless the project still has no name of its own and a plan to
// approve (repoWaitsForPlan); then the approval creates it. The session, the
// workspace and the initial snapshot already exist, so nothing here can fail the
// create. A problem is recorded as a
// builder_repos row in state failed with a fixed reason code; the raw GitHub
// error only goes to the server log.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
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
	// RemoteSHA is the GitHub commit Orbit last left orbit/work at, only while the
	// repository is diverged (empty otherwise, and empty when the divergence was
	// found on the very first push, before any head was recorded). It tells the user
	// which commit to put the branch back on, and the UI offers the resume only
	// when it is set.
	RemoteSHA string `json:"remote_sha"`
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
	case errors.Is(err, github.ErrRepoNotFound):
		return githubsync.ReasonRepoNotFound
	case errors.Is(err, github.ErrRateLimited):
		return githubsync.ReasonRateLimited
	case errors.Is(err, github.ErrPermission):
		return githubsync.ReasonPermission
	default:
		return githubsync.ReasonGitHubUnavailable
	}
}

// errRepoNotRecorded: the repository exists on GitHub but no row records it for the
// session. It is logged at error level with the repository name (so an operator can
// find it); nothing is deleted on GitHub.
var errRepoNotRecorded = errors.New("builder repo: repository created on GitHub but not recorded")

const (
	// repoNameSuffixTries is how many "-2", "-3"... names an automatic (not typed by the
	// user) name tries when the suggestion is taken. Each try is one GitHub read.
	repoNameSuffixTries = 5
	// repoRecordRetryDelay is the wait before the one retry of recording a created repository.
	repoRecordRetryDelay = 500 * time.Millisecond
)

// repoExister is the one GitHub read firstFreeRepoName needs.
type repoExister interface {
	RepoExists(ctx context.Context, owner, name string) (bool, error)
}

// firstFreeRepoName returns base if it is free in owner, otherwise the first free of
// "base-2" to "base-6". ok is false when all of them are taken (the returned name is
// then base). Each try is one GitHub read. The title mode of the repo-name route uses
// it too, so the name the dialog suggests is the one the server would pick.
func firstFreeRepoName(ctx context.Context, c repoExister, owner, base string) (name string, ok bool, err error) {
	name = base
	for try := 0; try <= repoNameSuffixTries; try++ {
		if try > 0 {
			name = fmt.Sprintf("%s-%d", base, try+1)
		}
		exists, err := c.RepoExists(ctx, owner, name)
		if err != nil {
			return base, false, err
		}
		if !exists {
			return name, true, nil
		}
	}
	return base, false, nil
}

// repoWaitsForPlan reports whether a new session's repository is not created at
// session creation but when its build plan is approved. The plan gives the
// project its final name and a repository cannot be renamed without changing its
// URL, so a project that still has no name of its own waits. Nothing waits when
// the user chose a project name or a repository name (both are used as typed) or
// when there is no briefing phase (no plan will rename the project).
func repoWaitsForPlan(phase string, titleLocked bool, requestedName string) bool {
	return phase == store.PhaseBriefing && !titleLocked && requestedName == ""
}

// createRepoAfterResponse starts createRepoForApprovedPlan in the background. The
// caller has already answered the request: the repository creation makes several
// GitHub calls and must not delay the approval, the build or the answer (the server
// drops a response after 15 s). It owns its context, so it outlives the request.
func (h *BuilderHandler) createRepoAfterResponse(userID, sessionID string) {
	h.bg.Add(1)
	go func() {
		defer h.bg.Done()
		defer func() {
			if r := recover(); r != nil {
				h.logger.Error("builder repo: panic creating the held-back repository",
					zap.String("session_id", sessionID), zap.Any("panic", r))
			}
		}()
		h.createRepoForApprovedPlan(context.Background(), userID, sessionID)
	}()
}

// WaitBackground blocks until every repository creation started by
// createRepoAfterResponse has finished (tests, and an orderly shutdown).
func (h *BuilderHandler) WaitBackground() { h.bg.Wait() }

// createRepoForApprovedPlan creates the repository held back by repoWaitsForPlan,
// named after the project's title as it stands now (the plan's title, or the
// user's if they renamed the project meanwhile), and then pins that title: the
// repository cannot be renamed, so a plan revised later must not move the title
// away from it. It runs under the project lock, the same one the create route
// takes, so a click on Create at the same time cannot make two repositories; a
// busy lock means that route is creating it. It does nothing when the project is
// archived, already has a repository row (a failed one included), or is linked to
// a frontend app (GHS-20). A problem is a failed row or a log line, never an
// error for the caller: the project can still get a repository from the create
// route.
func (h *BuilderHandler) createRepoForApprovedPlan(ctx context.Context, userID, sessionID string) {
	ctx = context.WithoutCancel(ctx)
	log := h.logger.With(zap.String("session_id", sessionID))
	sess, err := h.store.GetSession(ctx, userID, sessionID)
	if err != nil {
		log.Warn("builder repo: read session for the held-back repository failed", zap.Error(err))
		return
	}
	if sess.Status == store.SessionArchived || sess.FrontendAppID != nil {
		return
	}

	syncStore := githubsync.NewPGStore(h.pool)
	lock, err := syncStore.TryLock(ctx, sessionID)
	if errors.Is(err, githubsync.ErrLocked) {
		log.Info("builder repo: project busy, the repository is being created elsewhere")
		return
	}
	if err != nil {
		log.Warn("builder repo: lock the project for the held-back repository failed", zap.Error(err))
		return
	}
	defer lock.Release()

	// Looked at under the lock: the create route may have recorded one while this waited.
	if _, err := syncStore.GetRepo(ctx, sessionID); !errors.Is(err, githubsync.ErrNotFound) {
		if err != nil {
			log.Warn("builder repo: read the repository row for the held-back repository failed", zap.Error(err))
		}
		return
	}
	view, err := h.createSessionRepo(ctx, sessionID, sess.Title, "")
	if err != nil || view == nil {
		return
	}
	if view.HTMLURL != "" && !sess.TitleLocked {
		if err := h.store.LockTitle(ctx, sessionID); err != nil {
			log.Warn("builder repo: lock the title after naming the repository", zap.Error(err))
		}
	}
	if h.pokeSync != nil {
		h.pokeSync()
	}
}

// createSessionRepo creates the private empty repository of a just-created
// session and records it. It returns nil when the session is not eligible
// (GitHub not connected, the installation has no organization, github_sync is
// not "auto") or when nothing could be recorded; otherwise the row as stored.
// requestedName is a name the user chose (kept as is: taken means repo_name_taken);
// empty means the suggestion from the title, which tries numbered variants when it
// is taken. The error is only errRepoNotRecorded (the repository exists on GitHub
// but no row was stored). It never fails the caller.
func (h *BuilderHandler) createSessionRepo(ctx context.Context, sessionID, title, requestedName string) (*BuilderRepoView, error) {
	ctx, cancel := context.WithTimeout(ctx, repoCreateTimeout)
	defer cancel()
	log := h.logger.With(zap.String("session_id", sessionID))

	cfg, err := GetGitHubConfig(ctx, h.pool)
	if err != nil {
		log.Warn("builder repo: read github config failed", zap.Error(err))
		return nil, nil
	}
	if cfg == nil || cfg.InstallationID == nil || cfg.OrgLogin == "" {
		return nil, nil
	}
	mode, err := h.githubSyncMode(ctx)
	if err != nil {
		log.Warn("builder repo: read github_sync setting failed", zap.Error(err))
		return nil, nil
	}
	if mode != builderGitHubSyncAuto {
		return nil, nil
	}

	owner := cfg.OrgLogin
	explicit := requestedName != ""
	name := requestedName
	if !explicit {
		name = suggestRepoName(title)
	}
	syncStore := githubsync.NewPGStore(h.pool)

	// fail records the row as failed with a fixed reason; the session stays
	// usable either way.
	fail := func(reason string) (*BuilderRepoView, error) {
		created, err := syncStore.CreateRepoWithState(ctx, sessionID, owner, name, "", githubsync.StateFailed, reason)
		if err != nil {
			log.Warn("builder repo: record failed row failed", zap.Error(err))
			return nil, nil
		}
		if !created {
			// A row already exists and was left untouched; do not report it as ours.
			log.Warn("builder repo: row already exists, failed row not recorded")
			return nil, nil
		}
		return &BuilderRepoView{Owner: owner, Name: name, State: githubsync.StateFailed, Reason: reason}, nil
	}

	client, err := h.githubClient(ctx)
	if err != nil || client == nil {
		log.Warn("builder repo: github client unavailable", zap.Error(err))
		return fail(githubsync.ReasonGitHubUnavailable)
	}

	// The name may have been taken since the dialog checked it. Look first so a
	// taken name creates nothing; the create call still answers 422 if it is
	// taken between the two calls. A name nobody typed (the suggestion from the
	// title) moves on to "-2", "-3"... instead of failing: two projects with the
	// same title are normal.
	if explicit {
		exists, err := client.RepoExists(ctx, owner, name)
		if err != nil {
			log.Warn("builder repo: availability check failed", zap.String("repo", name), zap.Error(err))
			return fail(repoFailureReason(err))
		}
		if exists {
			return fail(ReasonRepoNameTaken)
		}
	} else {
		free, ok, err := firstFreeRepoName(ctx, client, owner, name)
		if err != nil {
			log.Warn("builder repo: availability check failed", zap.String("repo", name), zap.Error(err))
			return fail(repoFailureReason(err))
		}
		if !ok {
			return fail(ReasonRepoNameTaken)
		}
		name = free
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

	// The repository exists now: recording it is the one step that must not be lost.
	// One retry for a transient database error; after that it is logged for an operator.
	var created bool
	retried := false
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			retried = true
			time.Sleep(repoRecordRetryDelay)
		}
		if created, err = syncStore.CreateRepo(ctx, sessionID, owner, info.Name, info.HTMLURL); err == nil {
			break
		}
	}
	// The first insert may have committed although its answer was lost (the connection
	// dropped after COMMIT): the retry then finds the row and inserts nothing. A row
	// that records this very repository is a success, not a failure.
	if err == nil && !created && retried {
		if row, gerr := syncStore.GetRepo(ctx, sessionID); gerr == nil && row.Owner == owner && row.Name == info.Name && row.HTMLURL == info.HTMLURL {
			created = true
		}
	}
	switch {
	case err != nil:
		// The repository exists on GitHub but is not recorded; nothing is deleted
		// there. The project can get a repository through the create route, which
		// will find this name taken and use the next free one.
		log.Error("builder repo: repository created but row not stored, it exists on GitHub without a project",
			zap.String("repo", owner+"/"+info.Name), zap.Error(err))
		return nil, errRepoNotRecorded
	case !created:
		// A row appeared between the check and the insert (a second writer): the
		// repository just created belongs to nobody.
		log.Error("builder repo: a row already exists, the repository created now is not recorded",
			zap.String("repo", owner+"/"+info.Name))
		return nil, errRepoNotRecorded
	}
	return &BuilderRepoView{Owner: owner, Name: info.Name, HTMLURL: info.HTMLURL, State: githubsync.StatePending}, nil
}
