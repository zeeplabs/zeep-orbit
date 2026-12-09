package dashboard

// builder_repo_actions.go — the two repository actions of a builder project
// (ai-builder-github-sync T15, GHS-11, GHS-13):
//
//	POST /api/builder/sessions/{id}/repo       create the repository of a project
//	                                           that has none, or recreate it after
//	                                           a failed creation
//	POST /api/builder/sessions/{id}/repo/sync  retry a failed sync (poke otherwise)
//
// Both need the same things as the automatic path: github_sync "auto" and the
// GitHub App connected to an organization. A project published by the previous
// flow (linked frontend app) is refused (GHS-20): its repository holds tree
// snapshots, not the mirror's history. Refusals are 409 with a fixed English
// message and a reason code the UI localizes; raw GitHub errors only go to the
// log.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

// Reason codes of the repository actions. The GitHub-side ones reuse
// githubsync.Reason* and the publish/repo-name codes.
const (
	// RepoActionReasonAlreadyPublished: the project was published by the previous
	// flow and keeps its own repository (GHS-20).
	RepoActionReasonAlreadyPublished = "already_published"
	// RepoActionReasonRepoExists: the project already has a repository.
	RepoActionReasonRepoExists = "repo_exists"
	// RepoActionReasonNoRepository: the project has no repository to retry.
	RepoActionReasonNoRepository = "no_repository"
	// RepoActionReasonRepoNotCreated: the repository was never created on
	// GitHub; create it instead of retrying a sync.
	RepoActionReasonRepoNotCreated = "repo_not_created"
	// RepoActionReasonDiverged: the remote moved; retrying would not write.
	RepoActionReasonDiverged = "diverged"
	// RepoActionReasonBusy: another replica or publish holds the project's lock.
	RepoActionReasonBusy = "sync_in_progress"
)

const (
	builderRepoActionBodyLimit = 4 << 10
	// A repository creation makes two GitHub calls (exists check and create); its
	// own timeout, detached from the request so a closing browser tab cannot
	// leave a repository on GitHub with no row.
	builderRepoActionTimeout = 45 * time.Second
)

type createRepoRequest struct {
	// Name is the repository name; empty uses the suggestion from the title.
	Name string `json:"name"`
}

func (h *BuilderHandler) writeRepoConflict(w http.ResponseWriter, reason, msg string) {
	writeJSON(w, http.StatusConflict, map[string]string{"error": msg, "reason": reason})
}

// repoSyncRefusal returns the reason and message when the sync cannot act on
// this installation (setting off, GitHub not connected, no organization), or
// "" when it can. It reads settings and configuration only; no GitHub call.
func (h *BuilderHandler) repoSyncRefusal(ctx context.Context) (reason, msg string, err error) {
	mode, err := h.githubSyncMode(ctx)
	if err != nil {
		return "", "", err
	}
	if mode != builderGitHubSyncAuto {
		return GitHubStatusReasonSyncOff, "the GitHub sync is turned off", nil
	}
	cfg, err := GetGitHubConfig(ctx, h.pool)
	if err != nil {
		return "", "", err
	}
	switch {
	case cfg == nil || cfg.InstallationID == nil:
		return PublishReasonGitHubNotConfigured, "GitHub is not connected", nil
	case cfg.OrgLogin == "":
		return RepoNameReasonNotOrganization, "the connected GitHub installation has no organization", nil
	}
	return "", "", nil
}

// CreateRepo handles POST /api/builder/sessions/{id}/repo {"name": "..."}.
// 201 with the repository view (state pending; the runner backfills every turn
// of the project in order). 400 for an invalid name, 409 with a reason when the
// project cannot get a repository, 409 repo_name_taken or 502 with a reason when
// GitHub refused. A failed creation is recorded as a failed row, so a later
// call replaces it; so does a repository whose first push was found diverged (no
// recorded head), which gets a new repository while the old one is left untouched
// on GitHub. Without a name, a failed creation retries the name it recorded and
// anything else takes the suggestion from the title, numbered if it is taken. 500
// when the repository was created on GitHub but no row could record it.
func (h *BuilderHandler) CreateRepo(w http.ResponseWriter, r *http.Request) {
	user, sess, ok := h.ownedSession(w, r, false)
	if !ok {
		return
	}
	var req createRepoRequest
	if r.ContentLength != 0 {
		r.Body = http.MaxBytesReader(w, r.Body, builderRepoActionBodyLimit)
		if err := decodeOptionalJSON(r.Body, &req); err != nil {
			h.writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name != "" {
		if reason := validateRepoName(req.Name); reason != "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid repository name", "reason": reason})
			return
		}
	}

	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), builderRepoActionTimeout)
	defer cancel()

	// The project's lock serializes this with the runner, publish and a second
	// click; it is held until the row is recorded.
	syncStore := githubsync.NewPGStore(h.pool)
	lock, err := syncStore.TryLock(ctx, sess.ID)
	if errors.Is(err, githubsync.ErrLocked) {
		h.writeRepoConflict(w, RepoActionReasonBusy, "the project is being synced, try again shortly")
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	defer lock.Release()

	existing, err := h.sessionRepoView(ctx, sess.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	// A row can be replaced in three cases, none with a mirror to lose: a creation that
	// failed before any repository existed, a repository whose very first push was found
	// diverged (no recorded head, so RetryDiverged can never accept it), and a repository
	// that was deleted on GitHub (failed, repo_not_found; GitHub is asked again below).
	failedCreation := existing != nil && existing.State == githubsync.StateFailed && existing.HTMLURL == ""
	divergedFirstPush := existing != nil && existing.State == githubsync.StateDiverged && existing.RemoteSHA == ""
	goneRepo := existing != nil && existing.State == githubsync.StateFailed && existing.HTMLURL != "" && existing.Reason == githubsync.ReasonRepoNotFound
	switch {
	case existing != nil && !failedCreation && !divergedFirstPush && !goneRepo:
		h.writeRepoConflict(w, RepoActionReasonRepoExists, "the project already has a repository")
		return
	case sess.FrontendAppID != nil || sess.PublishedSHA != "":
		h.writeRepoConflict(w, RepoActionReasonAlreadyPublished, "the project was published before the GitHub sync and keeps its own repository")
		return
	}
	reason, msg, err := h.repoSyncRefusal(ctx)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	if reason != "" {
		h.writeRepoConflict(w, reason, msg)
		return
	}

	// No name typed: a failed creation retries the name it recorded (the user chose it,
	// or it came from the title and GitHub was unreachable), except when that name was
	// the one taken. Otherwise the suggestion from the title, with a numbered variant if
	// it is taken.
	name := req.Name
	if name == "" && failedCreation && existing.Reason != ReasonRepoNameTaken && validateRepoName(existing.Name) == "" {
		name = existing.Name
	}

	if goneRepo {
		// A 404 can also be a repository the App lost access to: look again before
		// dropping the row, and leave the project as it is if the repository answers.
		client, err := h.githubClient(ctx)
		if err != nil || client == nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not reach GitHub", "reason": githubsync.ReasonGitHubUnavailable})
			return
		}
		exists, err := client.RepoExists(ctx, existing.Owner, existing.Name)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not reach GitHub", "reason": repoFailureReason(err)})
			return
		}
		if exists {
			h.writeRepoConflict(w, RepoActionReasonRepoExists, "the project already has a repository")
			return
		}
	}

	switch {
	case goneRepo:
		// The repository is gone: Orbit's row and turn records go, nothing is written on GitHub.
		removed, err := syncStore.DeleteGoneRepo(ctx, sess.ID)
		if err != nil {
			h.serverError(w, r, err)
			return
		}
		if !removed {
			h.writeRepoConflict(w, RepoActionReasonRepoExists, "the project already has a repository")
			return
		}
		h.logger.Info("builder repo: deleted repository replaced by a new one",
			zap.String("session_id", sess.ID), zap.String("old_repo", existing.Owner+"/"+existing.Name))
	case failedCreation:
		// No repository exists on GitHub: drop the row so the new attempt is recorded.
		if _, err := syncStore.DeleteUncreated(ctx, sess.ID); err != nil {
			h.serverError(w, r, err)
			return
		}
	case divergedFirstPush:
		// Only the row goes. The repository on GitHub, and whatever was pushed to it
		// outside Orbit, stays exactly as it is; its name stays taken.
		removed, err := syncStore.DeleteDivergedFirstPush(ctx, sess.ID)
		if err != nil {
			h.serverError(w, r, err)
			return
		}
		if !removed {
			h.writeRepoConflict(w, RepoActionReasonRepoExists, "the project already has a repository")
			return
		}
		h.logger.Info("builder repo: diverged first push replaced by a new repository, the old one is left untouched on GitHub",
			zap.String("session_id", sess.ID), zap.String("old_repo", existing.Owner+"/"+existing.Name))
	}
	view, err := h.createSessionRepo(ctx, sess.ID, sess.Title, name)
	switch {
	case errors.Is(err, errRepoNotRecorded):
		h.writeError(w, http.StatusInternalServerError, "the repository was created on GitHub but could not be recorded, contact an administrator")
		return
	case view == nil:
		h.logger.Warn("builder repo: create route recorded nothing", zap.String("session_id", sess.ID))
		h.writeError(w, http.StatusInternalServerError, "could not create the repository")
		return
	case view.State == githubsync.StateFailed && view.Reason == ReasonRepoNameTaken:
		h.writeRepoConflict(w, ReasonRepoNameTaken, "the repository name is already taken")
		return
	case view.State == githubsync.StateFailed:
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not create the repository on GitHub", "reason": view.Reason})
		return
	}
	if h.pokeSync != nil {
		h.pokeSync()
	}
	writeJSON(w, http.StatusCreated, view)
	h.audit(r.Context(), user, "builder.session.repo.create", sess.ID, sess.Title,
		map[string]string{"repo": view.Owner + "/" + view.Name}, r.RemoteAddr)
}

// errGitHubClientUnavailable: the GitHub App is not usable right now.
var errGitHubClientUnavailable = errors.New("builder repo: github client unavailable")

// retryDiverged runs githubsync.RetryDiverged with the installation client.
func (h *BuilderHandler) retryDiverged(ctx context.Context, st *githubsync.PGStore, sessionID string) error {
	client, err := h.githubClient(ctx)
	if err != nil {
		return err
	}
	if client == nil {
		return errGitHubClientUnavailable
	}
	return githubsync.RetryDiverged(ctx, st, githubsync.ClientWriter{Client: client}, sessionID)
}

// RetryRepoSync handles POST /api/builder/sessions/{id}/repo/sync. A failed
// repository goes back to pending with its attempts reset; a pending or synced
// one is only poked. 202 with the repository view. A diverged repository stays a
// 409 and nothing is written unless the user put orbit/work back where Orbit
// left it (the head matches the recorded remote sha): then it goes back to
// pending. Never a force: the route only reads GitHub.
func (h *BuilderHandler) RetryRepoSync(w http.ResponseWriter, r *http.Request) {
	user, sess, ok := h.ownedSession(w, r, false)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), builderRepoActionTimeout)
	defer cancel()

	syncStore := githubsync.NewPGStore(h.pool)
	repo, err := syncStore.GetRepo(ctx, sess.ID)
	if errors.Is(err, githubsync.ErrNotFound) {
		h.writeRepoConflict(w, RepoActionReasonNoRepository, "the project has no repository")
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	reason, msg, err := h.repoSyncRefusal(ctx)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	if reason != "" {
		h.writeRepoConflict(w, reason, msg)
		return
	}

	switch repo.State {
	case githubsync.StateDiverged:
		// The way out: if the user put orbit/work back where Orbit left it, the
		// mirror continues. Otherwise nothing is written. Reading GitHub needs
		// the project's lock, like every other writer of this row.
		lock, err := syncStore.TryLock(ctx, sess.ID)
		if errors.Is(err, githubsync.ErrLocked) {
			h.writeRepoConflict(w, RepoActionReasonBusy, "the project is being synced, try again shortly")
			return
		}
		if err != nil {
			h.serverError(w, r, err)
			return
		}
		err = h.retryDiverged(ctx, syncStore, sess.ID)
		lock.Release()
		switch {
		case err == nil, errors.Is(err, githubsync.ErrRetryNotDiverged):
			// Back to pending, or not diverged any more: nothing else to do.
		case errors.Is(err, githubsync.ErrRetryDiverged):
			h.writeRepoConflict(w, RepoActionReasonDiverged, "the repository changed on GitHub; reconcile it there before syncing again")
			return
		case errors.Is(err, errGitHubClientUnavailable):
			h.logger.Warn("builder repo: github client unavailable for the diverged retry", zap.String("session_id", sess.ID))
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not read the repository on GitHub", "reason": githubsync.ReasonGitHubUnavailable})
			return
		default:
			h.logger.Warn("builder repo: diverged retry could not read GitHub", zap.String("session_id", sess.ID), zap.Error(err))
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": "could not read the repository on GitHub", "reason": repoFailureReason(err)})
			return
		}
	case githubsync.StateOff:
		// A row parked by the setting: the check above passed, so the runner
		// resumes it by itself; poke it.
	case githubsync.StateFailed:
		if repo.HTMLURL == "" {
			h.writeRepoConflict(w, RepoActionReasonRepoNotCreated, "the repository was not created on GitHub, create it instead")
			return
		}
		lock, err := syncStore.TryLock(ctx, sess.ID)
		if errors.Is(err, githubsync.ErrLocked) {
			h.writeRepoConflict(w, RepoActionReasonBusy, "the project is being synced, try again shortly")
			return
		}
		if err != nil {
			h.serverError(w, r, err)
			return
		}
		err = githubsync.RetryManual(ctx, syncStore, sess.ID)
		lock.Release()
		switch {
		case err == nil, errors.Is(err, githubsync.ErrRetryNotFailed):
			// Reset, or not failed any more (the runner moved it): nothing to do.
		case errors.Is(err, githubsync.ErrRetryDiverged):
			h.writeRepoConflict(w, RepoActionReasonDiverged, "the repository changed on GitHub; reconcile it there before syncing again")
			return
		default:
			h.serverError(w, r, err)
			return
		}
	}
	if h.pokeSync != nil {
		h.pokeSync()
	}
	view, err := h.sessionRepoView(ctx, sess.ID)
	if err != nil || view == nil {
		if err == nil {
			err = githubsync.ErrNotFound
		}
		h.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, view)
	h.audit(r.Context(), user, "builder.session.repo.sync", sess.ID, sess.Title,
		map[string]string{"state": repo.State}, r.RemoteAddr)
}
