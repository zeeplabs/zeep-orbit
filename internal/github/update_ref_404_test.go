package github

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
)

// A 404 on the ref update is either a missing ref (the branch moved: someone
// deleted it) or a vanished repository. The second one is ErrRepoNotFound, not
// a divergence that the user would be told to resolve.
func TestUpdateRef404TellsAMissingRepositoryFromAMissingRef(t *testing.T) {
	cases := []struct {
		name       string
		repoStatus int
		want       error
	}{
		{"repository gone", http.StatusNotFound, ErrRepoNotFound},
		{"repository there, ref gone", http.StatusOK, ErrRemoteMoved},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			base := happyRoute(headSHA, http.StatusNotFound, 0)
			gh := &fakeGitHub{route: func(r recordedReq) (int, string) {
				if r.Method == http.MethodGet && strings.HasSuffix(r.Path, "/repos/acme/my-app") {
					return c.repoStatus, `{"id":1}`
				}
				return base(r)
			}}
			client := gh.client(t)

			_, err := client.CommitTree(context.Background(), "acme", "my-app", "main", sampleFiles(), "Next", headSHA)
			if !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}
}
