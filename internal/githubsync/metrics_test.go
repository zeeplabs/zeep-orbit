package githubsync_test

// metrics_test.go — the sync metrics and its structured logs (T20), against a
// real Postgres with the fakes of runner_test.go. The collectors are process
// globals, so every assertion is a delta.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/zeeplabs/zeep-orbit/internal/github"
	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

// lockedBuf is a log sink safe for the runner's goroutines.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func syncCount(result string) float64 {
	c, err := metricCounter(result)
	if err != nil {
		return 0
	}
	return c
}

// metricCounter reads builder_github_sync_total{result} through the registry
// the server registers the collectors in, so the test sees what /metrics shows.
func metricCounter(result string) (float64, error) {
	reg := prometheus.NewRegistry()
	reg.MustRegister(githubsync.Collectors()...)
	mfs, err := reg.Gather()
	if err != nil {
		return 0, err
	}
	for _, mf := range mfs {
		if mf.GetName() != "builder_github_sync_total" {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "result" && l.GetValue() == result {
					return m.GetCounter().GetValue(), nil
				}
			}
		}
	}
	return 0, errors.New("series not found")
}

func histogramCount(t *testing.T) uint64 {
	t.Helper()
	reg := prometheus.NewRegistry()
	reg.MustRegister(githubsync.Collectors()...)
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() == "builder_github_sync_duration_seconds" {
			return mf.GetMetric()[0].GetHistogram().GetSampleCount()
		}
	}
	t.Fatal("duration histogram not registered")
	return 0
}

// All four metrics are exposed under their documented names, with every result
// label present from the start.
func TestMetrics_AreExposed(t *testing.T) {
	reg := prometheus.NewRegistry()
	reg.MustRegister(githubsync.Collectors()...)
	reg.MustRegister(github.Collectors()...)
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]int{}
	for _, mf := range mfs {
		have[mf.GetName()] = len(mf.GetMetric())
	}
	for _, name := range []string{"builder_github_sync_pending", "builder_github_write_requests_total"} {
		if have[name] != 1 {
			t.Errorf("metric %s missing from the registry", name)
		}
	}
	if have["builder_github_sync_total"] < 8 {
		t.Errorf("sync_total has %d series, want every result pre-created", have["builder_github_sync_total"])
	}
	if _, ok := have["builder_github_sync_duration_seconds"]; !ok {
		t.Error("duration histogram missing")
	}
}

// A synced pass moves sync_total{synced}, the histogram and the gauge, and logs
// one line with the session id, the turn seq, the outcome and the attempt.
func TestMetrics_MoveOnASyncedPass(t *testing.T) {
	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingAuto)
	id := e.built(t, "t0", "t1", "t2")
	logs := &lockedBuf{}
	beforeSynced, beforeCount := syncCount("synced"), histogramCount(t)

	r, err := githubsync.NewRunner(githubsync.RunnerConfig{
		Store: e.st,
		Engine: func(context.Context) (*githubsync.Engine, error) {
			return githubsync.NewEngine(e.st, githubsync.NewPGTurnSource(e.st), rTrees{}, newRRemote()).
				WithLogf(func(string, ...any) {}), nil
		},
		PollInterval:    20 * time.Millisecond,
		ObserveInterval: time.Millisecond,
		Logger:          slog.New(slog.NewTextHandler(logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	stop := start(r)
	defer stop()
	e.eventually(t, "the session to sync", func() bool { return e.repo(t, id).State == githubsync.StateSynced })
	e.eventually(t, "the pass to be counted", func() bool { return syncCount("synced") > beforeSynced })

	if histogramCount(t) <= beforeCount {
		t.Error("the duration histogram did not move")
	}
	line := ""
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, "pass done") && strings.Contains(l, id) && strings.Contains(l, "outcome=synced") {
			line = l
		}
	}
	for _, want := range []string{"session_id=" + id, "turn_seq=2", "outcome=synced", "attempt=0", "pushed=3"} {
		if !strings.Contains(line, want) {
			t.Errorf("log line %q lacks %q", line, want)
		}
	}
}

// A failing pass is counted as retry and logged with the attempt and the fixed
// reason. The real GitHub client talks to a server that answers every call with
// a 500 whose body carries the installation token: no log line (runner or
// engine) may carry the token, the Authorization header or the body.
func TestMetrics_FailureLogsNeverCarryTheTokenOrTheBody(t *testing.T) {
	const token = "ghs_FAKE_installation_token_0123456789"
	const bodyMarker = "RESPONSE-BODY-MARKER"
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	hostile := &http.Client{Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
		respond := func(code int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		}
		if strings.HasSuffix(req.URL.Path, "/access_tokens") {
			return respond(http.StatusCreated, fmt.Sprintf(`{"token":%q,"expires_at":%q}`, token, time.Now().Add(time.Hour).Format(time.RFC3339)))
		}
		return respond(http.StatusInternalServerError, fmt.Sprintf(`{"message":"%s %s Bearer %s"}`, bodyMarker, token, token))
	})}
	client := github.NewClient(github.AppConfig{AppID: "1", InstallationID: "2", PrivateKeyPEM: keyPEM, HTTPClient: hostile})

	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingAuto)
	id := e.built(t, "t0", "t1")
	logs := &lockedBuf{}
	beforeRetry := syncCount("retry")

	r, err := githubsync.NewRunner(githubsync.RunnerConfig{
		Store: e.st,
		Engine: func(context.Context) (*githubsync.Engine, error) {
			return githubsync.NewEngine(e.st, githubsync.NewPGTurnSource(e.st), rTrees{}, githubsync.ClientWriter{Client: client}).
				WithLogf(func(f string, a ...any) { fmt.Fprintf(logs, f+"\n", a...) }), nil
		},
		PollInterval: 20 * time.Millisecond,
		Logger:       slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatal(err)
	}
	stop := start(r)
	e.eventually(t, "the failure to be counted", func() bool { return syncCount("retry") > beforeRetry })
	stop()

	out := logs.String()
	for _, secret := range []string{token, bodyMarker, "Bearer"} {
		if strings.Contains(out, secret) {
			t.Fatalf("a log line carries %q:\n%s", secret, out)
		}
	}
	if !strings.Contains(out, "mirror failed") {
		t.Errorf("the engine did not log the failure (the test would prove nothing):\n%s", out)
	}
	if !strings.Contains(out, "outcome=retry") || !strings.Contains(out, "reason=github_unavailable") ||
		!strings.Contains(out, "attempt=1") || !strings.Contains(out, "turn_seq=0") {
		t.Errorf("the attempt log lacks outcome, reason, attempt or turn_seq:\n%s", out)
	}
	if got := e.repo(t, id).Reason; strings.Contains(got, token) || strings.Contains(got, bodyMarker) {
		t.Errorf("stored reason carries secret text: %q", got)
	}
}

type rtFunc func(*http.Request) (*http.Response, error)

func (f rtFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A repository that stays behind for more than the window is a warning, once;
// the gauge counts it, and it clears when the repository catches up.
func TestMetrics_PendingGaugeAndStuckWarning(t *testing.T) {
	e := newEnv(t)
	e.runnerSetting(t, githubsync.SettingAuto)
	id := e.built(t, "t0", "t1")
	logs := &lockedBuf{}
	var mu sync.Mutex
	var skew time.Duration // moved forward to fake the passing of time
	now := func() time.Time { mu.Lock(); defer mu.Unlock(); return time.Now().Add(skew) }

	// GitHub is "not configured" (nil engine): nothing is mirrored, so the
	// repository stays behind.
	r, err := githubsync.NewRunner(githubsync.RunnerConfig{
		Store:            e.st,
		Engine:           func(context.Context) (*githubsync.Engine, error) { return nil, nil },
		PollInterval:     10 * time.Millisecond,
		ObserveInterval:  time.Millisecond,
		PendingWarnAfter: 15 * time.Minute,
		Now:              now,
		Logger:           slog.New(slog.NewTextHandler(logs, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	stop := start(r)
	defer stop()

	e.eventually(t, "the gauge to count the behind repository", func() bool {
		return pendingValue(t) >= 1
	})
	// The gauge is a process global, so it may already be up from an earlier
	// test: give the runner time to see this session before time "passes".
	time.Sleep(300 * time.Millisecond)
	if strings.Contains(logs.String(), "behind for too long") {
		t.Fatal("warned before the window passed")
	}
	mu.Lock()
	skew = 16 * time.Minute
	mu.Unlock()
	defer func() {
		if t.Failed() {
			t.Logf("logs:\n%s", logs.String())
		}
	}()
	e.eventually(t, "the stuck warning", func() bool {
		return strings.Contains(logs.String(), "behind for too long") && strings.Contains(logs.String(), id)
	})
	time.Sleep(100 * time.Millisecond)
	n := 0
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, "behind for too long") && strings.Contains(l, "session_id="+id) {
			n++
		}
	}
	if n != 1 {
		t.Errorf("warned %d times for one episode, want 1", n)
	}
}

// pendingValue reads builder_github_sync_pending through a registry.
func pendingValue(t *testing.T) float64 {
	t.Helper()
	reg := prometheus.NewRegistry()
	reg.MustRegister(githubsync.Collectors()...)
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() == "builder_github_sync_pending" {
			return mf.GetMetric()[0].GetGauge().GetValue()
		}
	}
	t.Fatal("pending gauge not registered")
	return 0
}
