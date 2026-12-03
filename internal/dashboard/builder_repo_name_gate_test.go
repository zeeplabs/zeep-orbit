package dashboard

import (
	"net/http"
	"testing"
)

// repo-name asks GitHub whether a repository exists in the organization, so it
// is gated like the other builder routes: without a configured builder it is a
// 503 and never reaches GitHub.
func TestBuilderRepoName_BuilderNotConfiguredIs503AndAsksNothing(t *testing.T) {
	e := newBPubEnv(t, bpubGitHubSync())
	e.h = NewBuilderHandler(e.pool, BuilderHandlerConfig{Logger: nil, GitHubHTTPClient: e.gh.client()})
	before := e.gh.apiCalls()

	for _, q := range []string{"title=Loja", "name=loja"} {
		if w := e.repoName(t, e.owner, q); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: want 503, got %d: %s", q, w.Code, w.Body.String())
		}
	}
	if got := e.gh.apiCalls(); got != before {
		t.Errorf("GitHub was called %d times by an unconfigured builder", got-before)
	}
}
