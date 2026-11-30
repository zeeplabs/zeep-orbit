package dashboard

// builder_github_runner.go — the GitHub sync runner of the AI builder
// (ai-builder-github-sync T10). It lives in the BuilderRuntime: it starts and
// stops with the turn worker, so with the builder off (BUILDER_URL empty) there
// is no runner and the process behaves as before. Whether anything is mirrored
// is decided on every pass: builder_settings.github_sync must be "auto" and the
// GitHub App must be connected to an organization.

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"sync"

	"github.com/zeeplabs/zeep-orbit/internal/github"
	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

// githubSyncClientCache keeps one GitHub client per App configuration, so the
// installation token it caches survives between passes (a new client every
// 3 seconds would mint a token every time).
type githubSyncClientCache struct {
	mu                sync.Mutex
	appID, install    string
	privateKey        string
	client            *github.Client
	httpClientForTest *http.Client
}

func (c *githubSyncClientCache) get(cfg *GitHubAppConfig) *github.Client {
	install := strconv.FormatInt(*cfg.InstallationID, 10)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.client != nil && c.appID == cfg.AppID && c.install == install && c.privateKey == cfg.PrivateKey {
		return c.client
	}
	c.appID, c.install, c.privateKey = cfg.AppID, install, cfg.PrivateKey
	c.client = github.NewClient(github.AppConfig{
		AppID:          cfg.AppID,
		InstallationID: install,
		PrivateKeyPEM:  []byte(cfg.PrivateKey),
		HTTPClient:     c.httpClientForTest,
	})
	return c.client
}

// newSyncRunner builds the runner over the runtime's pool and sandbox.
func (rt *BuilderRuntime) newSyncRunner() (*githubsync.Runner, error) {
	return githubsync.NewRunner(githubsync.RunnerConfig{
		Store:  githubsync.NewPGStore(rt.pool),
		Engine: rt.syncEngine,
		Logger: rt.log,
	})
}

// syncEngine is githubsync.RunnerConfig.Engine: an engine over the current
// GitHub configuration, or nil when GitHub is not connected to an organization.
func (rt *BuilderRuntime) syncEngine(ctx context.Context) (*githubsync.Engine, error) {
	cfg, err := GetGitHubConfig(ctx, rt.pool)
	if err != nil {
		return nil, err
	}
	if cfg == nil || cfg.InstallationID == nil || cfg.OrgLogin == "" {
		return nil, nil
	}
	store := githubsync.NewPGStore(rt.pool)
	eng := githubsync.NewEngine(store, githubsync.NewPGTurnSource(store),
		githubsync.ArchiveTreeReader{Source: rt.sandbox},
		githubsync.ClientWriter{Client: rt.ghClients.get(cfg)})
	// The engine's own log lines go through the runtime logger. They carry the
	// session id and fixed codes; the client never puts a response body in an
	// error.
	return eng.WithLogf(func(format string, args ...any) {
		rt.log.Warn(fmt.Sprintf(format, args...))
	}), nil
}
