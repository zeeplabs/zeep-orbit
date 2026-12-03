package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// The GitHub sync metrics are registered in the default registry the /metrics
// route serves (ai-builder-github-sync T20).
func TestMetricsEndpointExposesGitHubSync(t *testing.T) {
	rec := httptest.NewRecorder()
	promhttp.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body, _ := io.ReadAll(rec.Result().Body)
	for _, name := range []string{
		"builder_github_sync_total{result=\"synced\"}",
		"builder_github_sync_pending",
		"builder_github_sync_duration_seconds_count",
		"builder_github_write_requests_total",
	} {
		if !strings.Contains(string(body), name) {
			t.Errorf("/metrics lacks %s", name)
		}
	}
}
