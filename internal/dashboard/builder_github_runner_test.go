package dashboard

import (
	"context"
	"testing"
	"time"
)

// The sync engine exists only while GitHub is connected to an organization, and
// the GitHub client (with its installation token) is reused between passes.
func TestBuilderRuntime_SyncEngineFollowsTheGitHubConfiguration(t *testing.T) {
	rt := newTestBuilderRuntime(t)
	ctx := context.Background()
	if _, err := rt.pool.Exec(ctx, `TRUNCATE zeep_system.github_app_config`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = rt.pool.Exec(context.Background(), `TRUNCATE zeep_system.github_app_config`) })

	if eng, err := rt.syncEngine(ctx); err != nil || eng != nil {
		t.Fatalf("no GitHub configuration: engine = %v, err = %v, want nil, nil", eng, err)
	}

	seedInstalledGitHubConfig(t, rt.pool, genTestKeyPEM(t))
	eng, err := rt.syncEngine(ctx)
	if err != nil || eng == nil {
		t.Fatalf("configured GitHub: engine = %v, err = %v", eng, err)
	}
	first := rt.ghClients.client
	if first == nil {
		t.Fatal("the GitHub client was not cached")
	}
	if _, err := rt.syncEngine(ctx); err != nil || rt.ghClients.client != first {
		t.Error("the GitHub client must be reused while the configuration is unchanged")
	}

	// A personal-account installation (no organization) cannot create or mirror
	// repositories: no engine.
	if err := UpdateGitHubInstallation(ctx, rt.pool, 999, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if eng, err := rt.syncEngine(ctx); err != nil || eng != nil {
		t.Fatalf("no organization: engine = %v, err = %v, want nil, nil", eng, err)
	}

	// A changed installation builds a new client.
	if err := UpdateGitHubInstallation(ctx, rt.pool, 1000, "acme-org", time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.syncEngine(ctx); err != nil || rt.ghClients.client == first {
		t.Error("a changed installation must build a new client")
	}
}

// The runner starts and stops with the runtime, and stopping returns promptly.
func TestBuilderRuntime_StartStopRunsTheSyncRunner(t *testing.T) {
	rt := newTestBuilderRuntime(t)
	if rt.syncRunner == nil {
		t.Fatal("the runtime has no sync runner")
	}
	rt.Start(context.Background())
	stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := rt.Stop(stopCtx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}
