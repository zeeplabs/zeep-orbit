package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func commitRoute(refHead, message string) func(recordedReq) (int, string) {
	return func(r recordedReq) (int, string) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.Path, "/git/ref/"):
			if refHead == "" {
				return http.StatusNotFound, `{"message":"Not Found"}`
			}
			return http.StatusOK, fmt.Sprintf(`{"object":{"sha":%q}}`, refHead)
		case r.Method == http.MethodGet && strings.Contains(r.Path, "/git/commits/"+refHead):
			return http.StatusOK, fmt.Sprintf(`{"message":%q,"tree":{"sha":%q}}`, message, treeSHA)
		}
		return http.StatusNotFound, `{"message":"unexpected request"}`
	}
}

func TestBranchCommit_ReturnsShaAndMessage(t *testing.T) {
	msg := "turn 3\n\nOrbit-Commit: " + commitSHA
	gh := &fakeGitHub{route: commitRoute(headSHA, msg)}
	sha, got, exists, err := gh.client(t).BranchCommit(context.Background(), "acme", "app", "orbit/work")
	if err != nil || !exists || sha != headSHA || got != msg {
		t.Fatalf("BranchCommit() = %q, %q, %v, %v", sha, got, exists, err)
	}
	if !strings.Contains(gh.first(http.MethodGet, "/git/ref/").Path, "heads/orbit/work") {
		t.Errorf("ref path = %q", gh.first(http.MethodGet, "/git/ref/").Path)
	}
}

func TestBranchCommit_AbsentBranchIsNotAnError(t *testing.T) {
	gh := &fakeGitHub{route: commitRoute("", "")}
	_, _, exists, err := gh.client(t).BranchCommit(context.Background(), "acme", "app", "main")
	if err != nil || exists {
		t.Fatalf("BranchCommit() exists=%v err=%v, want false, nil", exists, err)
	}
	if gh.count(http.MethodGet, "/git/commits/") != 0 {
		t.Error("no commit read expected for an absent branch")
	}
}

func TestBranchCommit_CommitReadFailureIsAnError(t *testing.T) {
	gh := &fakeGitHub{route: func(r recordedReq) (int, string) {
		if strings.Contains(r.Path, "/git/ref/") {
			return http.StatusOK, fmt.Sprintf(`{"object":{"sha":%q}}`, headSHA)
		}
		return http.StatusInternalServerError, `{"message":"secret details"}`
	}}
	_, _, _, err := gh.client(t).BranchCommit(context.Background(), "acme", "app", "main")
	if err == nil || strings.Contains(err.Error(), "secret details") {
		t.Fatalf("err = %v, want an error without the response body", err)
	}
}

func TestBranchCommit_RejectsInvalidInput(t *testing.T) {
	gh := &fakeGitHub{route: commitRoute("", "")}
	if _, _, _, err := gh.client(t).BranchCommit(context.Background(), "acme", "app", ""); err == nil {
		t.Error("empty branch must be rejected")
	}
	if _, _, _, err := gh.client(t).BranchCommit(context.Background(), "", "app", "main"); err == nil {
		t.Error("empty owner must be rejected")
	}
	if gh.count(http.MethodGet, "") != 0 {
		t.Error("invalid input must not reach GitHub")
	}
}

func TestSetDefaultBranch(t *testing.T) {
	gh := &fakeGitHub{route: func(r recordedReq) (int, string) { return http.StatusOK, `{}` }}
	if err := gh.client(t).SetDefaultBranch(context.Background(), "acme", "app", "main"); err != nil {
		t.Fatalf("SetDefaultBranch() = %v", err)
	}
	req := gh.first(http.MethodPatch, "/repos/acme/app")
	if req == nil || req.Body["default_branch"] != "main" {
		t.Fatalf("request = %+v", req)
	}
}

func TestSetDefaultBranch_ErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		check  func(error) bool
	}{
		{http.StatusNotFound, func(e error) bool { return errors.Is(e, ErrRepoNotFound) }},
		{http.StatusForbidden, func(e error) bool { return errors.Is(e, ErrPermission) }},
		{http.StatusUnprocessableEntity, func(e error) bool { return e != nil && !strings.Contains(e.Error(), "empty repository") }},
	}
	for _, c := range cases {
		gh := &fakeGitHub{route: func(r recordedReq) (int, string) {
			return c.status, `{"message":"Cannot update default branch for an empty repository"}`
		}}
		if err := gh.client(t).SetDefaultBranch(context.Background(), "acme", "app", "main"); !c.check(err) {
			t.Errorf("status %d: err = %v", c.status, err)
		}
	}
}
