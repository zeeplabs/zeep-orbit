package dashboard

// builder_repo_view_test.go — T16: the repo block in the session list and
// detail (GHS-11, GHS-18).

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"
)

func (e *bhEnv) seedRepo(t *testing.T, sessionID, state, reason string, syncedAt *time.Time) {
	t.Helper()
	url := "https://github.com/acme-org/" + sessionID[:8]
	if _, err := e.pool.Exec(context.Background(), `
		INSERT INTO zeep_system.builder_repos (session_id, owner, name, html_url, state, reason, synced_at)
		VALUES ($1, 'acme-org', $2, $3, $4, $5, $6)`,
		sessionID, sessionID[:8], url, state, reason, syncedAt); err != nil {
		t.Fatal(err)
	}
}

func (e *bhEnv) seedRepoCommit(t *testing.T, sessionID string, turnSeq int, sha string) {
	t.Helper()
	if _, err := e.pool.Exec(context.Background(), `
		INSERT INTO zeep_system.builder_repo_commits (session_id, turn_seq, local_sha, remote_sha)
		VALUES ($1, $2, $3, $3)`, sessionID, turnSeq, sha); err != nil {
		t.Fatal(err)
	}
}

func TestBuilderSessionView_RepoBlockListAndDetail(t *testing.T) {
	e := newBHEnv(t)
	none := e.createOK(t, e.owner, e.appA)
	fresh := e.createOK(t, e.owner, e.appA)
	synced := e.createOK(t, e.owner, e.appA)

	at := time.Now().UTC().Truncate(time.Second)
	e.seedRepo(t, fresh.ID, "pending", "", nil)
	e.seedRepo(t, synced.ID, "failed", "rate_limited", &at)
	// Inserted out of order: the answer is the highest turn_seq.
	e.seedRepoCommit(t, synced.ID, 1, "sha1")
	e.seedRepoCommit(t, synced.ID, 3, "sha3")
	e.seedRepoCommit(t, synced.ID, 2, "sha2")

	list := decodeJSON[[]BuilderSessionView](t, e.do(t, e.h.ListSessions, e.owner, http.MethodGet, "/x", ""))
	byID := map[string]BuilderSessionView{}
	for _, v := range list {
		byID[v.ID] = v
	}
	if byID[none.ID].Repo != nil {
		t.Errorf("session without a repo: want nil, got %+v", byID[none.ID].Repo)
	}
	if r := byID[fresh.ID].Repo; r == nil || r.State != "pending" || r.SyncedAt != nil || r.SyncedTurnSeq != nil || r.Owner != "acme-org" || r.HTMLURL == "" {
		t.Errorf("fresh repo: %+v", r)
	}
	r := byID[synced.ID].Repo
	if r == nil || r.State != "failed" || r.Reason != "rate_limited" || r.SyncedAt == nil || !r.SyncedAt.Equal(at) ||
		r.SyncedTurnSeq == nil || *r.SyncedTurnSeq != 3 {
		t.Errorf("synced repo: %+v", r)
	}

	// Detail agrees with the list.
	d := decodeJSON[BuilderSessionDetail](t, e.get(t, e.owner, synced.ID))
	if d.Repo == nil || d.Repo.SyncedTurnSeq == nil || *d.Repo.SyncedTurnSeq != 3 || d.Repo.State != "failed" {
		t.Errorf("detail repo: %+v", d.Repo)
	}
	if d := decodeJSON[BuilderSessionDetail](t, e.get(t, e.owner, none.ID)); d.Repo != nil {
		t.Errorf("detail without repo: %+v", d.Repo)
	}

	// Exact JSON: null without a row, the full field set with one.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(e.get(t, e.owner, none.ID).Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if string(raw["repo"]) != "null" {
		t.Errorf(`want "repo": null, got %s`, raw["repo"])
	}
	if err := json.Unmarshal(e.get(t, e.owner, fresh.ID).Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw["repo"], &fields); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"owner", "name", "html_url", "state", "reason", "synced_at", "synced_turn_seq", "head_remote_sha"} {
		if _, ok := fields[k]; !ok {
			t.Errorf("repo block misses %q: %s", k, raw["repo"])
		}
	}
}

// The list loads every repo block with ONE query (builderSessionsRepos), however
// many sessions there are.
func TestBuilderSessionsRepos_BatchManySessions(t *testing.T) {
	e := newBHEnv(t)
	const n = 40
	ids := make([]string, 0, n)
	for i := 0; i < n; i++ {
		s := e.createOK(t, e.owner, e.appA)
		ids = append(ids, s.ID)
		if i%2 == 0 {
			e.seedRepo(t, s.ID, "synced", "", nil)
			e.seedRepoCommit(t, s.ID, i+1, "sha-"+s.ID)
		}
	}
	got, err := builderSessionsRepos(context.Background(), e.pool, ids)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != n/2 {
		t.Fatalf("want %d repo views, got %d", n/2, len(got))
	}
	for i, id := range ids {
		v, ok := got[id]
		if (i%2 == 0) != ok {
			t.Fatalf("session %d: presence %v", i, ok)
		}
		if ok && (v.SyncedTurnSeq == nil || *v.SyncedTurnSeq != i+1) {
			t.Fatalf("session %d: synced_turn_seq %v", i, v.SyncedTurnSeq)
		}
	}
	if m, err := builderSessionsRepos(context.Background(), e.pool, nil); err != nil || len(m) != 0 {
		t.Fatalf("empty input: %v %v", m, err)
	}
}

// head_remote_sha is the remote commit mirroring the CURRENT head: it is empty
// before the first mirror, while the mirror is behind the head, and set once
// synced_sha catches up. It is what the UI compares with published_sha.
func TestBuilderSessionView_HeadRemoteSHA(t *testing.T) {
	e := newBHEnv(t)
	s := e.createOK(t, e.owner, e.appA)
	e.seedRepo(t, s.ID, "pending", "", nil)

	head := func() string {
		t.Helper()
		d := decodeJSON[BuilderSessionDetail](t, e.get(t, e.owner, s.ID))
		if d.Repo == nil {
			t.Fatal("no repo block")
		}
		return d.Repo.HeadRemoteSHA
	}
	set := func(headSHA, syncedSHA, remoteSHA string) {
		t.Helper()
		if _, err := e.pool.Exec(context.Background(),
			`UPDATE zeep_system.builder_sessions SET head_sha = $2 WHERE id = $1`, s.ID, headSHA); err != nil {
			t.Fatal(err)
		}
		if _, err := e.pool.Exec(context.Background(),
			`UPDATE zeep_system.builder_repos SET synced_sha = $2, remote_sha = $3 WHERE session_id = $1`,
			s.ID, syncedSHA, remoteSHA); err != nil {
			t.Fatal(err)
		}
	}

	set("", "", "")
	if got := head(); got != "" {
		t.Errorf("never mirrored, no head: want empty, got %q", got)
	}
	set("local2", "local1", "remote1")
	if got := head(); got != "" {
		t.Errorf("mirror behind the head: want empty, got %q", got)
	}
	set("local2", "local2", "remote2")
	if got := head(); got != "remote2" {
		t.Errorf("mirror at the head: want remote2, got %q", got)
	}
	// The list route agrees with the detail.
	list := decodeJSON[[]BuilderSessionView](t, e.do(t, e.h.ListSessions, e.owner, http.MethodGet, "/x", ""))
	for _, v := range list {
		if v.ID == s.ID && (v.Repo == nil || v.Repo.HeadRemoteSHA != "remote2") {
			t.Errorf("list repo: %+v", v.Repo)
		}
	}
}
