package github

import (
	"context"
	"net/http"
	"testing"

	"github.com/prometheus/client_golang/prometheus"
)

// counterValue reads writeRequestsTotal through a registry, as /metrics does.
func counterValue(t *testing.T) float64 {
	t.Helper()
	reg := prometheus.NewRegistry()
	reg.MustRegister(Collectors()...)
	mfs, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, mf := range mfs {
		if mf.GetName() == "builder_github_write_requests_total" {
			return mf.GetMetric()[0].GetCounter().GetValue()
		}
	}
	t.Fatal("write counter not registered")
	return 0
}

// Only requests that change something count, whether they succeed or not.
func TestWriteRequestsTotal_CountsOnlyWrites(t *testing.T) {
	client := newTestClient(t, func(req *http.Request) (*http.Response, error) {
		if req.Method == http.MethodPost {
			return mockJSONResponse(http.StatusInternalServerError, `{}`), nil
		}
		return mockJSONResponse(http.StatusOK, `{}`), nil
	})
	ctx := context.Background()
	before := counterValue(t)

	for _, m := range []string{http.MethodGet, http.MethodHead} {
		if _, _, err := client.doAuthenticated(ctx, m, "https://api.github.com/x", nil); err != nil {
			t.Fatal(err)
		}
	}
	if got := counterValue(t) - before; got != 0 {
		t.Fatalf("reads moved the write counter by %v", got)
	}

	for _, m := range []string{http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete} {
		if _, _, err := client.doAuthenticated(ctx, m, "https://api.github.com/x", []byte(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	if got := counterValue(t) - before; got != 4 {
		t.Fatalf("write counter moved by %v, want 4 (a failed POST counts too)", got)
	}
}
