package github

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// A first push that died after the placeholder commit: the next CommitTree is
// given the placeholder as the expected parent and builds on top of it with a
// non-forced ref update.
func TestCommitTree_ResumesOnTopOfAnExistingPlaceholder(t *testing.T) {
	gh := &fakeGitHub{route: happyRoute(otherSHA, 0, 0)}
	client := gh.client(t)

	sha, err := client.CommitTree(context.Background(), "acme", "my-app", "main", sampleFiles(), "First", otherSHA)
	if err != nil || sha != commitSHA {
		t.Fatalf("CommitTree() = %q, %v", sha, err)
	}
	commit := gh.first(http.MethodPost, "/git/commits")
	if parents, _ := commit.Body["parents"].([]any); len(parents) != 1 || parents[0] != otherSHA {
		t.Errorf("parents = %v, want the placeholder", commit.Body["parents"])
	}
	if patch := gh.first(http.MethodPatch, "/git/refs/heads/main"); patch == nil || patch.Body["force"] != false {
		t.Errorf("expected a non-forced ref update, got %+v", patch)
	}
	if gh.first(http.MethodPut, "/contents/") != nil {
		t.Error("the placeholder must not be created twice")
	}
}

func placeholderRoute(message string, parents int, treePaths ...string) func(recordedReq) (int, string) {
	return func(r recordedReq) (int, string) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.Path, "/git/commits/"):
			ps := "[]"
			if parents > 0 {
				ps = fmt.Sprintf(`[{"sha":%q}]`, headSHA)
			}
			return http.StatusOK, fmt.Sprintf(`{"sha":%q,"message":%q,"parents":%s,"tree":{"sha":%q}}`, otherSHA, message, ps, treeSHA)
		case r.Method == http.MethodGet && strings.Contains(r.Path, "/git/trees/"):
			entries := make([]string, len(treePaths))
			for i, p := range treePaths {
				entries[i] = fmt.Sprintf(`{"path":%q,"type":"blob"}`, p)
			}
			return http.StatusOK, `{"tree":[` + strings.Join(entries, ",") + `],"truncated":false}`
		}
		return http.StatusNotFound, `{"message":"unexpected request"}`
	}
}

func TestIsInitPlaceholder(t *testing.T) {
	cases := []struct {
		name    string
		route   func(recordedReq) (int, string)
		want    bool
		wantErr bool
	}{
		{"the writer's placeholder", placeholderRoute("Initialize repository", 0, ".orbit-init"), true, false},
		{"same message, has a parent", placeholderRoute("Initialize repository", 1, ".orbit-init"), false, false},
		{"same message, someone's README", placeholderRoute("Initialize repository", 0, "README.md"), false, false},
		{"same message, two files", placeholderRoute("Initialize repository", 0, ".orbit-init", "README.md"), false, false},
		{"another message", placeholderRoute("Add things", 0, ".orbit-init"), false, false},
		{"commit not readable", func(recordedReq) (int, string) { return http.StatusInternalServerError, "boom" }, false, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gh := &fakeGitHub{route: c.route}
			client := gh.client(t)
			got, err := client.IsInitPlaceholder(context.Background(), "acme", "my-app", otherSHA)
			if (err != nil) != c.wantErr || got != c.want {
				t.Fatalf("IsInitPlaceholder() = %v, %v; want %v (err %v)", got, err, c.want, c.wantErr)
			}
		})
	}
}
