package dashboard

// builder_github_test.go — GET /api/builder/github/repo-name (GHS-01, GHS-03):
// the title suggestion, local name validation and GitHub availability.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type repoNameBody struct {
	Suggestion *string `json:"suggestion"`
	Valid      *bool   `json:"valid"`
	Available  *bool   `json:"available"`
	Reason     *string `json:"reason"`
}

func (e *bpubEnv) repoName(t *testing.T, user *DashboardUser, query string) *httptest.ResponseRecorder {
	t.Helper()
	return e.do(t, e.h.RepoName, user, http.MethodGet, "/dashboard/api/builder/github/repo-name?"+query, "")
}

func (e *bpubEnv) repoNameOK(t *testing.T, query string) repoNameBody {
	t.Helper()
	w := e.repoName(t, e.owner, query)
	if w.Code != http.StatusOK {
		t.Fatalf("repo-name %s: %d %s", query, w.Code, w.Body.String())
	}
	return decodeJSON[repoNameBody](t, w)
}

func TestSuggestRepoName(t *testing.T) {
	long := strings.Repeat("abcdefghi ", 12) // 119 chars, slug cut at maxPublishSlugLen
	cases := []struct{ name, title, want string }{
		{"plain", "Minha Loja", "minha-loja"},
		{"accents", "Gestão de Pedidos e Informações Rápidas", "gestao-de-pedidos-e-informacoes-rapidas"},
		{"uppercase accents", "ÁGUA Ñandú ÇÃO", "agua-nandu-cao"},
		{"symbols collapse", "  Meu   App!!! (v2)  ", "meu-app-v2"},
		{"empty", "", builderRepoNameFallback},
		{"blank", "   ", builderRepoNameFallback},
		{"only symbols", "!!! ???", builderRepoNameFallback},
		{"non latin", "日本語", builderRepoNameFallback},
		{"long is cut and trimmed", long, strings.Trim(strings.ReplaceAll(strings.TrimSpace(long), " ", "-")[:maxPublishSlugLen], "-")},
	}
	for _, c := range cases {
		got := suggestRepoName(c.title)
		if got != c.want {
			t.Errorf("%s: suggestRepoName(%q) = %q, want %q", c.name, c.title, got, c.want)
		}
		if len(got) > maxPublishSlugLen || validateRepoName(got) != "" {
			t.Errorf("%s: suggestion %q is not a valid name (%q)", c.name, got, validateRepoName(got))
		}
	}
}

func TestValidateRepoName(t *testing.T) {
	cases := []struct{ name, want string }{
		{"my-app", ""},
		{"My_App.v2", ""},
		{"a", ""},
		{strings.Repeat("a", maxGitHubRepoNameLen), ""},
		{"", RepoNameReasonEmpty},
		{strings.Repeat("a", maxGitHubRepoNameLen+1), RepoNameReasonTooLong},
		{"my app", RepoNameReasonInvalidCharacters},
		{" my-app", RepoNameReasonInvalidCharacters},
		{"my/app", RepoNameReasonInvalidCharacters},
		{"my@app", RepoNameReasonInvalidCharacters},
		{"aplicação", RepoNameReasonInvalidCharacters},
		{"my-app\n", RepoNameReasonInvalidCharacters},
		{".", RepoNameReasonLeadingDot},
		{"..", RepoNameReasonLeadingDot},
		{".github", RepoNameReasonLeadingDot},
		{"my-app.git", RepoNameReasonReserved},
		{"my-app.GIT", RepoNameReasonReserved},
	}
	for _, c := range cases {
		if got := validateRepoName(c.name); got != c.want {
			t.Errorf("validateRepoName(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestRepoName_TitleSuggestion(t *testing.T) {
	e := newBPubEnv(t)
	for _, c := range []struct{ title, want string }{
		{"Gestão de Pedidos", "gestao-de-pedidos"},
		{"", builderRepoNameFallback},
		{strings.Repeat("palavra ", 20), strings.Repeat("palavra-", 6) + "palavra"[:2]},
	} {
		got := e.repoNameOK(t, "title="+url.QueryEscape(c.title))
		if got.Suggestion == nil || *got.Suggestion != c.want {
			t.Errorf("title %q: suggestion = %v, want %q", c.title, got.Suggestion, c.want)
		}
		if got.Available == nil || !*got.Available {
			t.Errorf("title %q: available = %v, want true (free on GitHub)", c.title, got.Available)
		}
		if got.Valid != nil || got.Reason != nil {
			t.Errorf("title %q: a suggestion carries valid/reason: %+v", c.title, got)
		}
	}

	// The suggestion is deterministic and not changed by a taken name.
	e.gh.repos["gestao-de-pedidos"] = &bpubRepo{}
	got := e.repoNameOK(t, "title="+url.QueryEscape("Gestão de Pedidos"))
	if got.Suggestion == nil || *got.Suggestion != "gestao-de-pedidos" {
		t.Errorf("taken: suggestion = %v, want gestao-de-pedidos", got.Suggestion)
	}
	if got.Available == nil || *got.Available {
		t.Errorf("taken: available = %v, want false", got.Available)
	}
}

// Without GitHub (or without an organization) the suggestion still answers and
// only "available" is left out; no GitHub call is made.
func TestRepoName_TitleSuggestionWithoutGitHub(t *testing.T) {
	e := newBPubEnv(t, bpubNoGitHub())
	got := e.repoNameOK(t, "title="+url.QueryEscape("Minha Loja"))
	if got.Suggestion == nil || *got.Suggestion != "minha-loja" || got.Available != nil {
		t.Errorf("no github: %+v, want suggestion minha-loja and no available", got)
	}

	e = newBPubEnv(t)
	if err := UpdateGitHubInstallation(context.Background(), e.pool, 999, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	got = e.repoNameOK(t, "title="+url.QueryEscape("Minha Loja"))
	if got.Suggestion == nil || *got.Suggestion != "minha-loja" || got.Available != nil {
		t.Errorf("no org: %+v, want suggestion minha-loja and no available", got)
	}
	if n := e.gh.apiCalls(); n != 0 {
		t.Errorf("no org: %d GitHub calls, want 0", n)
	}
}

func TestRepoName_InvalidNamesMakeNoGitHubCall(t *testing.T) {
	e := newBPubEnv(t)
	for _, c := range []struct{ name, reason string }{
		{"", RepoNameReasonEmpty},
		{"my app", RepoNameReasonInvalidCharacters},
		{"my/app", RepoNameReasonInvalidCharacters},
		{".hidden", RepoNameReasonLeadingDot},
		{".", RepoNameReasonLeadingDot},
		{"..", RepoNameReasonLeadingDot},
		{strings.Repeat("a", maxGitHubRepoNameLen+1), RepoNameReasonTooLong},
		{"repo.git", RepoNameReasonReserved},
	} {
		got := e.repoNameOK(t, "name="+url.QueryEscape(c.name))
		if got.Valid == nil || *got.Valid || got.Available == nil || *got.Available || got.Reason == nil || *got.Reason != c.reason {
			t.Errorf("name %q: %+v, want valid=false available=false reason=%s", c.name, got, c.reason)
		}
	}
	if n := len(e.gh.calls); n != 0 {
		t.Errorf("invalid names caused %d GitHub calls (%v), want 0", n, e.gh.calls)
	}
}

func TestRepoName_Availability(t *testing.T) {
	e := newBPubEnv(t)
	e.gh.repos["taken-app"] = &bpubRepo{}

	got := e.repoNameOK(t, "name=taken-app")
	if got.Valid == nil || !*got.Valid || got.Available == nil || *got.Available || got.Reason == nil || *got.Reason != RepoNameReasonTaken {
		t.Errorf("taken: %+v, want valid=true available=false reason=%s", got, RepoNameReasonTaken)
	}

	got = e.repoNameOK(t, "name=free-app")
	if got.Valid == nil || !*got.Valid || got.Available == nil || !*got.Available || got.Reason == nil || *got.Reason != "" {
		t.Errorf("free: %+v, want valid=true available=true reason=\"\"", got)
	}
	if n := e.gh.callsMatching("GET /repos/acme-org/free-app"); n != 1 {
		t.Errorf("free: %d availability calls on the organization, want 1", n)
	}
}

func TestRepoName_GitHubNotConnected(t *testing.T) {
	e := newBPubEnv(t, bpubNoGitHub())
	if reason := conflictReason(t, e.repoName(t, e.owner, "name=my-app")); reason != PublishReasonGitHubNotConfigured {
		t.Errorf("no github: reason = %q, want %q", reason, PublishReasonGitHubNotConfigured)
	}
	// An invalid name is answered locally, before the 409.
	if got := e.repoNameOK(t, "name="+url.QueryEscape("my app")); got.Valid == nil || *got.Valid {
		t.Errorf("invalid name without github: %+v, want valid=false", got)
	}

	e = newBPubEnv(t)
	if err := UpdateGitHubInstallation(context.Background(), e.pool, 999, "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if reason := conflictReason(t, e.repoName(t, e.owner, "name=my-app")); reason != RepoNameReasonNotOrganization {
		t.Errorf("no org: reason = %q, want %q", reason, RepoNameReasonNotOrganization)
	}
	if n := e.gh.apiCalls(); n != 0 {
		t.Errorf("no org: %d GitHub calls, want 0", n)
	}
}

// A GitHub failure is a fixed 502; the upstream body never reaches the client.
func TestRepoName_GitHubFailureIsFixed502(t *testing.T) {
	e := newBPubEnv(t)
	e.gh.failRepoGet = true
	w := e.repoName(t, e.owner, "name=my-app")
	if w.Code != http.StatusBadGateway {
		t.Fatalf("status = %d %s, want 502", w.Code, w.Body.String())
	}
	m := decodeJSON[map[string]string](t, w)
	if m["reason"] != RepoNameReasonGitHubUnavailable || m["error"] == "" {
		t.Errorf("body = %v, want reason %s", m, RepoNameReasonGitHubUnavailable)
	}
	if strings.Contains(w.Body.String(), "internal secret text") {
		t.Errorf("GitHub body leaked to the client: %s", w.Body.String())
	}

	// The suggestion survives the same failure, just without "available".
	got := e.repoNameOK(t, "title=Minha+Loja")
	if got.Suggestion == nil || *got.Suggestion != "minha-loja" || got.Available != nil {
		t.Errorf("title during failure: %+v, want suggestion without available", got)
	}
}

func TestRepoName_BadRequestAndAuth(t *testing.T) {
	e := newBPubEnv(t)
	for _, q := range []string{"", "title=a&name=b", "title=a&title=b", "name=a&name=b", "other=1"} {
		w := e.repoName(t, e.owner, q)
		if w.Code != http.StatusBadRequest {
			t.Errorf("query %q: %d %s, want 400", q, w.Code, w.Body.String())
		}
	}
	if w := e.repoName(t, e.owner, "title="+strings.Repeat("a", maxRepoNameTitleLen+1)); w.Code != http.StatusBadRequest {
		t.Errorf("huge title: %d, want 400", w.Code)
	}
	if w := e.repoName(t, nil, "title=x"); w.Code != http.StatusUnauthorized {
		t.Errorf("anonymous: %d, want 401", w.Code)
	}
	if n := len(e.gh.calls); n != 0 {
		t.Errorf("rejected requests caused %d GitHub calls, want 0", n)
	}
}
