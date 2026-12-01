package dashboard

// builder_repo_view.go — T16: the repository block of the session view
// (GHS-11, GHS-18). One batched query serves any number of sessions, so the
// list route does not issue a query per session.

import (
	"context"
	"fmt"

	"github.com/zeeplabs/zeep-orbit/internal/db"
)

// builderSessionsRepos returns the repository view of each session id that has
// a builder_repos row; sessions without one are absent. synced_turn_seq is the
// highest turn_seq in builder_repo_commits for the session (nil when none).
func builderSessionsRepos(ctx context.Context, pool *db.Pool, sessionIDs []string) (map[string]*BuilderRepoView, error) {
	out := map[string]*BuilderRepoView{}
	if len(sessionIDs) == 0 {
		return out, nil
	}
	rows, err := pool.Query(ctx, `
		SELECT r.session_id::text, r.owner, r.name, r.html_url, r.state, r.reason, r.synced_at,
		       (SELECT max(c.turn_seq) FROM zeep_system.builder_repo_commits c
		         WHERE c.session_id = r.session_id),
		       CASE WHEN r.synced_sha <> '' AND r.synced_sha = s.head_sha THEN r.remote_sha ELSE '' END,
			       CASE WHEN r.state = 'diverged' THEN r.remote_sha ELSE '' END
		  FROM zeep_system.builder_repos r
		  JOIN zeep_system.builder_sessions s ON s.id = r.session_id
		 WHERE r.session_id = ANY($1::text[]::uuid[])`, sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("dashboard: sessions repos: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		v := &BuilderRepoView{}
		if err := rows.Scan(&id, &v.Owner, &v.Name, &v.HTMLURL, &v.State, &v.Reason, &v.SyncedAt, &v.SyncedTurnSeq, &v.HeadRemoteSHA, &v.RemoteSHA); err != nil {
			return nil, fmt.Errorf("dashboard: sessions repos: %w", err)
		}
		out[id] = v
	}
	return out, rows.Err()
}

// sessionRepoView returns the repository view of one session, nil when it has
// no builder_repos row.
func (h *BuilderHandler) sessionRepoView(ctx context.Context, sessionID string) (*BuilderRepoView, error) {
	byID, err := builderSessionsRepos(ctx, h.pool, []string{sessionID})
	if err != nil {
		return nil, err
	}
	return byID[sessionID], nil
}
