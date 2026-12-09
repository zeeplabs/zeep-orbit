package dashboard

// builder_publish_repo.go — publish of a project that has a repository record
// (builder_repos), ai-builder-github-sync T17 and T18. Publish only publishes:
// it never creates a repository. It makes sure the work branch (orbit/work) is
// mirrored up to the session head (inline, under the project's lock), then
// moves main to the work branch head with a fast-forward (force:false), and the
// existing frontend-app pipeline creates or deploys the service from that
// repository. A project with a linked frontend app and no builder_repos row was
// published by the previous flow and keeps it (Publish, GHS-20).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/agent/store"
	"github.com/zeeplabs/zeep-orbit/internal/github"
	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

// Reasons of a 409 from the publish route when the project's repository is
// not ready to publish from. All are fixed codes.
const (
	// PublishReasonNoRepository: the project has no repository and was never
	// published, so there is nothing to publish from; create the repository
	// (POST .../repo) or download the ZIP.
	PublishReasonNoRepository = "no_repository"
	// PublishReasonSyncOff: github_sync is off, so the mirror may be behind the
	// project and publish refuses rather than publish stale code.
	PublishReasonSyncOff = "sync_off"
	// PublishReasonSyncDiverged: someone wrote to the work branch outside the
	// builder; the mirror stopped and publish does not guess.
	PublishReasonSyncDiverged = "sync_diverged"
	// PublishReasonSyncFailed: the mirror is in state failed; retry it first.
	PublishReasonSyncFailed = "sync_failed"
	// PublishReasonSyncPending: the mirror could not catch up now (GitHub slow
	// or limiting, a turn tree over the limits...); try again shortly.
	PublishReasonSyncPending = "sync_pending"
)

// maxInlineSyncPasses bounds the passes publish makes while turns keep arriving
// during the sync (none should: publish needs an idle session).
const maxInlineSyncPasses = 3

// publishRepoRefusal is a 409 with a fixed reason.
type publishRepoRefusal struct{ reason, msg string }

func (e *publishRepoRefusal) Error() string { return "builder publish: " + e.reason }

// repoRefusalForState maps a repository row and the github_sync setting to the
// refusal publish answers, or nil when publish can go on. The row must have a
// repository on GitHub.
func repoRefusalForState(row githubsync.Repo, mode string) *publishRepoRefusal {
	switch {
	case row.HTMLURL == "":
		return &publishRepoRefusal{PublishReasonNoRepository, "this project has no repository: create it first, or download the project as a ZIP"}
	case mode != builderGitHubSyncAuto || row.State == githubsync.StateOff:
		return &publishRepoRefusal{PublishReasonSyncOff, "the GitHub sync is turned off, so the repository may be behind the project: turn it on to publish, or download the project as a ZIP"}
	case row.State == githubsync.StateFailed:
		return &publishRepoRefusal{PublishReasonSyncFailed, "the repository could not be synced: retry the sync before publishing"}
	case row.State == githubsync.StateDiverged:
		return &publishRepoRefusal{PublishReasonSyncDiverged, "the repository changed outside the builder: reconcile it on GitHub before publishing"}
	}
	return nil
}

// loadRepoRow returns the project's repository row, or nil without one.
func loadRepoRow(ctx context.Context, st *githubsync.PGStore, sessionID string) (*githubsync.Repo, error) {
	row, err := st.GetRepo(ctx, sessionID)
	if errors.Is(err, githubsync.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// syncInline mirrors the session up to its head and returns the repository row
// as it is afterwards. The caller holds the project's lock. A refusal means the
// mirror could not catch up (nothing was published); an error is internal.
func (h *BuilderHandler) syncInline(ctx context.Context, client *github.Client, syncStore *githubsync.PGStore, sess *store.Session) (githubsync.Repo, *publishRepoRefusal, error) {
	eng := githubsync.NewEngine(syncStore, githubsync.NewPGTurnSource(syncStore),
		githubsync.ArchiveTreeReader{Source: h.sandbox}, githubsync.ClientWriter{Client: client}).
		WithLogf(func(format string, args ...any) {
			// The engine's lines carry the session id and fixed codes; an error
			// text from the client holds at most a redacted piece of a response.
			h.logger.Warn(strings.TrimSpace(fmt.Sprintf(format, args...)))
		})
	pending := &publishRepoRefusal{PublishReasonSyncPending, "the repository could not be brought up to date right now: try again shortly"}

	synced := false
	for i := 0; i < maxInlineSyncPasses && !synced; i++ {
		started := time.Now()
		res, err := eng.Sync(ctx, sess.ID)
		githubsync.ObserveInline(res, err, time.Since(started))
		if err != nil {
			return githubsync.Repo{}, nil, err
		}
		switch res.Outcome {
		case githubsync.OutcomeSynced:
			synced = true
		case githubsync.OutcomePending:
			// Turns arrived while syncing: another pass.
		case githubsync.OutcomeDiverged:
			return githubsync.Repo{}, repoRefusalForState(githubsync.Repo{HTMLURL: "-", State: githubsync.StateDiverged}, builderGitHubSyncAuto), nil
		case githubsync.OutcomeFailed:
			return githubsync.Repo{}, repoRefusalForState(githubsync.Repo{HTMLURL: "-", State: githubsync.StateFailed}, builderGitHubSyncAuto), nil
		default:
			// Retry, rate limited or skipped: not now.
			return githubsync.Repo{}, pending, nil
		}
	}
	if !synced {
		return githubsync.Repo{}, pending, nil
	}
	row, err := syncStore.GetRepo(ctx, sess.ID)
	if err != nil {
		return githubsync.Repo{}, nil, err
	}
	if row.SyncedSHA != sess.HeadSHA || row.RemoteSHA == "" {
		return githubsync.Repo{}, pending, nil
	}
	return row, nil, nil
}

// moveMain fast-forwards main to target (the remote head of the work branch)
// with force:false. firstPublish: main is where Orbit left it, which is a
// commit the mirror recorded (the initial commit, or the target of a previous
// attempt whose later steps failed). Otherwise main must still be at
// expected, the commit of the last publish. ErrRemoteMoved when it is not, and
// nothing is overwritten. A main already at target is left alone.
func (h *BuilderHandler) moveMain(ctx context.Context, client *github.Client, syncStore *githubsync.PGStore, row githubsync.Repo, sess *store.Session, firstPublish bool) error {
	target := row.RemoteSHA
	head, _, exists, err := client.BranchCommit(ctx, row.Owner, row.Name, builderPublishBranch)
	if err != nil {
		return err
	}
	if !exists {
		// A missing ref answers the same for a deleted branch and a deleted
		// repository: a deleted repository is not "changed outside the builder".
		found, err := client.RepoExists(ctx, row.Owner, row.Name)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%s/%s: %w", row.Owner, row.Name, github.ErrRepoNotFound)
		}
		return github.ErrRemoteMoved
	}
	if strings.EqualFold(head, target) {
		return nil
	}
	expected := sess.PublishedSHA
	if firstPublish || expected == "" {
		recorded, err := syncStore.ListCommits(ctx, sess.ID)
		if err != nil {
			return err
		}
		expected = ""
		for _, c := range recorded {
			if strings.EqualFold(c.RemoteSHA, head) {
				expected = head
				break
			}
		}
		if expected == "" {
			return github.ErrRemoteMoved
		}
	}
	return client.FastForwardRef(ctx, row.Owner, row.Name, builderPublishBranch, target, expected)
}

// publishFromRepo is the publish of a project with a builder_repos row: first
// publish (app == nil) or republish (app != nil). The caller holds the lock,
// has checked access and the deploy preconditions, and passes the fresh row.
func (h *BuilderHandler) publishFromRepo(ctx context.Context, w http.ResponseWriter, r *http.Request, user *DashboardUser,
	sess *store.Session, app *FrontendApp, row githubsync.Repo, client *github.Client, tpl *GitHubTemplate, subdomain string) {
	syncStore := githubsync.NewPGStore(h.pool)

	mode, err := h.githubSyncMode(ctx)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	if ref := repoRefusalForState(row, mode); ref != nil {
		h.writePublishConflict(w, ref.reason, ref.msg)
		return
	}
	synced, ref, err := h.syncInline(ctx, client, syncStore, sess)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	if ref != nil {
		h.writePublishConflict(w, ref.reason, ref.msg)
		return
	}
	row = synced

	republish := app != nil
	h.publishEvent(ctx, sess.ID, "publish_started", map[string]any{"republish": republish})
	if err := h.moveMain(ctx, client, syncStore, row, sess, !republish); err != nil {
		h.publishPushFailure(w, r, sess, err)
		return
	}
	sha := row.RemoteSHA

	if republish {
		if err := h.store.RecordPublish(ctx, user.ID, sess.ID, nil, sha); err != nil {
			// main moved but the next republish would be refused as "moved":
			// surface it instead of pretending all is well.
			h.publishFailure(w, r, sess, "internal", err)
			return
		}
		h.publishEvent(ctx, sess.ID, "publish_succeeded", map[string]any{"republish": true, "sha": sha})
		h.audit(r.Context(), user, "builder.session.publish", sess.ID, sess.Title,
			map[string]any{"frontend_app_id": app.ID, "republish": true}, r.RemoteAddr)
		writeJSON(w, http.StatusOK, BuilderPublishResult{FrontendApp: app, PublishedSHA: sha, Republish: true})
		return
	}

	// First publish: a frontend app linked to the project repository, then the
	// deploy key, then the Render service, so the service's first build sees
	// the published code (main already moved). Nothing here creates or archives
	// the repository: it is the project's, and its history stays.
	slug, err := h.freeSlug(ctx, sess.Title)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	abandon := func(createdAppID string) {
		if createdAppID == "" {
			return
		}
		if _, aerr := h.pool.Exec(ctx,
			`UPDATE zeep_system.frontend_apps SET archived_at = now() WHERE id = $1 AND archived_at IS NULL`, createdAppID); aerr != nil {
			h.logger.Warn("builder publish: archive frontend app of an unfinished first publish",
				zap.String("frontend_app_id", createdAppID), zap.Error(aerr))
		}
	}
	if tpl.ID == "" {
		if tpl, err = ensureBuilderDefaultTemplate(ctx, h.pool); err != nil {
			h.publishFailure(w, r, sess, "internal", err)
			return
		}
	}
	created, err := CreateFrontendApp(ctx, h.pool, FrontendAppInput{
		Name:          sess.Title,
		Slug:          slug,
		TemplateID:    tpl.ID,
		GithubRepoURL: row.HTMLURL,
		Status:        "ready",
		CreatedBy:     user.Email,
		OwnerID:       user.ID,
		BackendAppID:  sess.BackendAppID,
	})
	if err != nil {
		h.publishFailure(w, r, sess, "internal", err)
		return
	}
	if _, merr := AddAppMember(ctx, h.pool, AppRef{FrontendAppID: created.ID}, user.ID, AppRoleAdmin); merr != nil && !errors.Is(merr, ErrAlreadyMember) {
		h.logger.Warn("builder publish: add owner as frontend app admin", zap.String("frontend_app_id", created.ID), zap.Error(merr))
	}
	if err := h.store.RecordPublish(ctx, user.ID, sess.ID, &created.ID, sha); err != nil {
		abandon(created.ID)
		h.publishFailure(w, r, sess, "internal", err)
		return
	}

	fa := &FrontendAppsHandler{pool: h.pool, httpClient: h.githubHTTP, newDeployProvider: h.deployFactory}
	if cerr := CreateSyncCredential(ctx, h.pool, created.ID); cerr == nil {
		fa.setupSync(ctx, client, created)
	} else {
		h.logger.Warn("builder publish: create sync credential", zap.String("frontend_app_id", created.ID), zap.Error(cerr))
	}
	fa.attemptDeploy(ctx, created, tpl, subdomain)

	final, _, err := GetFrontendApp(ctx, h.pool, created.ID, user)
	if err != nil {
		final = created
	}
	h.publishEvent(ctx, sess.ID, "publish_succeeded", map[string]any{"republish": false, "sha": sha})
	h.audit(r.Context(), user, "builder.session.publish", sess.ID, sess.Title,
		map[string]any{"frontend_app_id": created.ID, "republish": false}, r.RemoteAddr)
	writeJSON(w, http.StatusCreated, BuilderPublishResult{FrontendApp: final, PublishedSHA: sha, Republish: false})
}
