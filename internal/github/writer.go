package github

// writer.go — the GitHub "writer" half of the client (ai-frontend-builder T31,
// AFB-22, design §11): create an empty repository and commit a full tree to a
// branch through the Git Data API, without ever overwriting commits somebody
// else pushed.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/sync/errgroup"
)

const (
	// Limits of a single CommitTree call. They bound the number of API calls
	// (one blob each) and the memory held for the request bodies; the builder's
	// templates and generated apps are orders of magnitude below them.
	maxCommitFiles      = 5000
	maxCommitFileBytes  = 25 << 20
	maxCommitTotalBytes = 100 << 20
	maxCommitPathLen    = 1024
	maxCommitMessageLen = 10000
	blobUploadWorkers   = 4

	fileModeRegular    = "100644"
	fileModeExecutable = "100755"
)

// ErrRemoteMoved is returned by CommitTree when the remote branch is not where
// the caller expects: it holds commits the caller did not make (head differs
// from expectedParent), it was deleted, or it appeared while the caller assumed
// a first commit. Nothing is overwritten in that case. Callers surface it as
// "the repository changed outside the builder" (design §12: HTTP 409).
var ErrRemoteMoved = errors.New("github: the remote branch changed since the last known commit")

// ErrRepoNotFound is returned by CommitTree when it expected the branch of a
// published repository and the repository itself answers 404: it was deleted or
// renamed, or the installation lost access. It is not "moved".
var ErrRepoNotFound = errors.New("github: repository not found or not accessible")

// ErrPermission matches (errors.Is) a 403 that is not rate limiting: the
// installation lacks a permission (Administration, Contents) or was revoked.
// The sync engine maps it to the fixed reason "permission".
var ErrPermission = errors.New("github: the installation lacks permission")

// permissionError keeps the descriptive message of each call site and matches
// ErrPermission.
type permissionError struct{ msg string }

func (e *permissionError) Error() string { return e.msg }

func (e *permissionError) Is(target error) bool { return target == ErrPermission }

// ErrRepoExists is returned by CreateEmptyRepo when a repository with that name
// already exists in the organization.
var ErrRepoExists = errors.New("github: repository already exists")

// RepoInfo describes a repository returned by CreateEmptyRepo.
type RepoInfo struct {
	Name          string
	FullName      string
	HTMLURL       string
	CloneURL      string
	DefaultBranch string
	Private       bool
}

// TreeFile is one file of a commit. Path is repository-relative with forward
// slashes. Content is stored byte for byte (binary safe).
type TreeFile struct {
	Path       string
	Content    []byte
	Executable bool
}

var shaPattern = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)

// CreateEmptyRepo creates an empty repository (no auto-init: no README, no
// commits) named name under the organization owner via POST /orgs/{org}/repos.
// The installation must have the Administration permission; a user (non-org)
// account is not supported by this endpoint. ErrRepoExists when the name is
// taken.
func (c *Client) CreateEmptyRepo(ctx context.Context, owner, name string, private bool) (RepoInfo, error) {
	if err := validRepoRef(owner, name, ""); err != nil {
		return RepoInfo{}, err
	}
	reqBody, err := json.Marshal(map[string]any{"name": name, "private": private, "auto_init": false})
	if err != nil {
		return RepoInfo{}, fmt.Errorf("github: marshal create-repo request body: %w", err)
	}
	endpoint := fmt.Sprintf("%s/orgs/%s/repos", githubAPIBaseURL, url.PathEscape(owner))
	resp, body, err := c.doAuthenticated(ctx, http.MethodPost, endpoint, reqBody)
	if err != nil {
		return RepoInfo{}, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusCreated:
		var parsed struct {
			Name          string `json:"name"`
			FullName      string `json:"full_name"`
			HTMLURL       string `json:"html_url"`
			CloneURL      string `json:"clone_url"`
			DefaultBranch string `json:"default_branch"`
			Private       bool   `json:"private"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil {
			return RepoInfo{}, fmt.Errorf("github: parse create-repo response: %w", err)
		}
		if parsed.FullName == "" || parsed.HTMLURL == "" {
			return RepoInfo{}, errors.New("github: create-repo response is missing full_name or html_url")
		}
		return RepoInfo{
			Name: parsed.Name, FullName: parsed.FullName, HTMLURL: parsed.HTMLURL,
			CloneURL: parsed.CloneURL, DefaultBranch: parsed.DefaultBranch, Private: parsed.Private,
		}, nil
	case http.StatusUnprocessableEntity:
		if strings.Contains(strings.ToLower(string(body)), "already exists") {
			return RepoInfo{}, fmt.Errorf("%w: %s/%s", ErrRepoExists, owner, name)
		}
		return RepoInfo{}, fmt.Errorf("github: cannot create repository %q (422): the name is invalid or not allowed", name)
	case http.StatusNotFound:
		return RepoInfo{}, fmt.Errorf("github: organization %q not found or not accessible to the installation", owner)
	case http.StatusForbidden, http.StatusTooManyRequests:
		if rlErr := rateLimitErrorFromResponse(resp); rlErr != nil {
			return RepoInfo{}, rlErr
		}
		if resp.StatusCode == http.StatusForbidden {
			return RepoInfo{}, &permissionError{msg: fmt.Sprintf("github: the installation lacks permission to create repositories in %q (needs Administration)", owner)}
		}
		return RepoInfo{}, unexpectedStatusError(resp, body)
	default:
		return RepoInfo{}, unexpectedStatusError(resp, body)
	}
}

// CommitTree writes files as the complete tree of one new commit on branch of
// owner/repo and returns the commit sha. The tree is built from scratch (no
// base_tree): a file that is absent from files is absent from the commit.
//
// expectedParent is the commit the caller last published ("" for the first
// commit of an empty repository). The new commit's parent is expectedParent and
// the branch ref is moved with force:false, so GitHub itself refuses anything
// that is not a fast-forward. If the remote head is not expectedParent (checked
// before any write, and enforced again by the ref update to close the race),
// CommitTree returns ErrRemoteMoved and has not moved the ref. A blob/tree/
// commit failure aborts before the ref is touched; the unreferenced objects it
// leaves behind are garbage-collected by GitHub.
//
// [Incerto, verify against live GitHub] The Git Data API rejects blob creation
// on a repository with no commits at all ("Git Repository is empty", 409). In
// that case, for a first commit, CommitTree first creates a placeholder commit
// through the Contents API and builds the real commit on top of it, so history
// then has two commits (the placeholder's file is not in the final tree).
func (c *Client) CommitTree(ctx context.Context, owner, repo, branch string, files []TreeFile, message, expectedParent string) (string, error) {
	if err := validRepoRef(owner, repo, branch); err != nil {
		return "", err
	}
	if branch == "" {
		return "", errors.New("github: branch is required")
	}
	if expectedParent != "" && !shaPattern.MatchString(expectedParent) {
		return "", errors.New("github: expectedParent must be a 40-character commit sha or empty")
	}
	message = strings.TrimSpace(message)
	if message == "" || len(message) > maxCommitMessageLen {
		return "", errors.New("github: commit message is required and must be under 10000 bytes")
	}
	if err := validateTreeFiles(files); err != nil {
		return "", err
	}

	head, exists, err := c.branchHead(ctx, owner, repo, branch)
	if err != nil {
		return "", err
	}
	switch {
	case exists && (expectedParent == "" || !strings.EqualFold(head, expectedParent)):
		return "", ErrRemoteMoved
	case !exists && expectedParent != "":
		// The ref lookup answers 404 for a missing branch and for a missing
		// repository alike: tell them apart before blaming an outside push.
		found, rerr := c.RepoExists(ctx, owner, repo)
		if rerr != nil {
			return "", rerr
		}
		if !found {
			return "", fmt.Errorf("%w: %s/%s", ErrRepoNotFound, owner, repo)
		}
		return "", ErrRemoteMoved
	}

	sha, err := c.commitOnTop(ctx, owner, repo, branch, files, message, expectedParent, exists)
	if errors.Is(err, errEmptyRepository) && !exists && expectedParent == "" {
		boot, berr := c.bootstrapEmptyRepo(ctx, owner, repo, branch)
		if berr != nil {
			return "", berr
		}
		return c.commitOnTop(ctx, owner, repo, branch, files, message, boot, true)
	}
	return sha, err
}

// errEmptyRepository marks GitHub's 409 "Git Repository is empty".
var errEmptyRepository = errors.New("github: repository is empty")

func validateTreeFiles(files []TreeFile) error {
	if len(files) == 0 {
		return errors.New("github: at least one file is required")
	}
	if len(files) > maxCommitFiles {
		return fmt.Errorf("github: too many files (%d, limit %d)", len(files), maxCommitFiles)
	}
	seen := make(map[string]bool, len(files))
	var total int64
	for _, f := range files {
		if err := validateTreePath(f.Path); err != nil {
			return err
		}
		if seen[f.Path] {
			return fmt.Errorf("github: duplicate file path %q", f.Path)
		}
		seen[f.Path] = true
		if len(f.Content) > maxCommitFileBytes {
			return fmt.Errorf("github: file %q is too large (limit %d bytes)", f.Path, maxCommitFileBytes)
		}
		total += int64(len(f.Content))
		if total > maxCommitTotalBytes {
			return fmt.Errorf("github: files are too large in total (limit %d bytes)", maxCommitTotalBytes)
		}
	}
	return nil
}

func validateTreePath(p string) error {
	if p == "" || len(p) > maxCommitPathLen || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") {
		return fmt.Errorf("github: invalid file path %q", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.EqualFold(seg, ".git") {
			return fmt.Errorf("github: invalid file path %q", p)
		}
	}
	return nil
}

// refPath is the escaped "heads/<branch>" fragment used by the git/ref(s) endpoints.
func refPath(branch string) string {
	segs := strings.Split(branch, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return "heads/" + strings.Join(segs, "/")
}

func gitAPI(owner, repo, tail string) string {
	return fmt.Sprintf("%s/repos/%s/%s/git/%s", githubAPIBaseURL, url.PathEscape(owner), url.PathEscape(repo), tail)
}

// branchHead returns the commit sha branch points to. exists=false when the
// branch (or the whole repository, for an empty one) has no such ref.
func (c *Client) branchHead(ctx context.Context, owner, repo, branch string) (sha string, exists bool, err error) {
	resp, body, err := c.doAuthenticated(ctx, http.MethodGet, gitAPI(owner, repo, "ref/"+refPath(branch)), nil)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		var parsed struct {
			Object struct {
				SHA string `json:"sha"`
			} `json:"object"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil || parsed.Object.SHA == "" {
			return "", false, errors.New("github: unexpected ref response")
		}
		return parsed.Object.SHA, true, nil
	case http.StatusNotFound, http.StatusConflict: // 409: empty repository
		return "", false, nil
	default:
		return "", false, apiStatusError(resp, body)
	}
}

// RepoExists reports whether the repository answers GET /repos/{owner}/{repo}:
// 200 is true, 404 is false. Rate limiting maps to ErrRateLimited and any other
// status (403 without rate-limit headers, 5xx) to an error without the response
// body.
func (c *Client) RepoExists(ctx context.Context, owner, repo string) (bool, error) {
	u := fmt.Sprintf("%s/repos/%s/%s", githubAPIBaseURL, url.PathEscape(owner), url.PathEscape(repo))
	resp, body, err := c.doAuthenticated(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, apiStatusError(resp, body)
	}
}

// apiStatusError maps a non-success response to a RateLimitError when GitHub is
// rate limiting, and to a generic status error otherwise. The response body is
// never put in the error text: it can echo repository or path details and these
// errors end up in logs and HTTP responses.
func apiStatusError(resp *http.Response, _ []byte) error {
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		if rlErr := rateLimitErrorFromResponse(resp); rlErr != nil {
			return rlErr
		}
		if resp.StatusCode == http.StatusForbidden {
			return &permissionError{msg: "github: the installation lacks permission for this repository (403)"}
		}
	}
	return fmt.Errorf("github: unexpected response status %d", resp.StatusCode)
}

// commitOnTop uploads the blobs, builds the tree and commit with parent (empty
// for a root commit) and moves or creates the branch ref without force.
func (c *Client) commitOnTop(ctx context.Context, owner, repo, branch string, files []TreeFile, message, parent string, branchExists bool) (string, error) {
	blobs, err := c.createBlobs(ctx, owner, repo, files)
	if err != nil {
		return "", err
	}

	type entry struct {
		Path string `json:"path"`
		Mode string `json:"mode"`
		Type string `json:"type"`
		SHA  string `json:"sha"`
	}
	entries := make([]entry, len(files))
	for i, f := range files {
		mode := fileModeRegular
		if f.Executable {
			mode = fileModeExecutable
		}
		entries[i] = entry{Path: f.Path, Mode: mode, Type: "blob", SHA: blobs[i]}
	}
	treeSHA, err := c.postSHA(ctx, gitAPI(owner, repo, "trees"), map[string]any{"tree": entries}, "create tree")
	if err != nil {
		return "", err
	}

	parents := []string{}
	if parent != "" {
		parents = append(parents, parent)
	}
	commitSHA, err := c.postSHA(ctx, gitAPI(owner, repo, "commits"),
		map[string]any{"message": message, "tree": treeSHA, "parents": parents}, "create commit")
	if err != nil {
		return "", err
	}

	if branchExists {
		return commitSHA, c.updateRef(ctx, owner, repo, branch, commitSHA)
	}
	return commitSHA, c.createRef(ctx, owner, repo, branch, commitSHA)
}

// createBlobs uploads every file as a base64 blob and returns the shas in the
// order of files. The first blob goes alone so that the empty-repository case
// fails once, not once per worker; the rest run with limited concurrency and
// the first failure cancels the others.
func (c *Client) createBlobs(ctx context.Context, owner, repo string, files []TreeFile) ([]string, error) {
	shas := make([]string, len(files))
	first, err := c.createBlob(ctx, owner, repo, files[0].Content)
	if err != nil {
		return nil, err
	}
	shas[0] = first

	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(blobUploadWorkers)
	for i := 1; i < len(files); i++ {
		i := i
		g.Go(func() error {
			sha, err := c.createBlob(gctx, owner, repo, files[i].Content)
			if err != nil {
				return err
			}
			shas[i] = sha
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return shas, nil
}

func (c *Client) createBlob(ctx context.Context, owner, repo string, content []byte) (string, error) {
	reqBody, err := json.Marshal(map[string]string{
		"content":  base64.StdEncoding.EncodeToString(content),
		"encoding": "base64",
	})
	if err != nil {
		return "", fmt.Errorf("github: marshal blob request body: %w", err)
	}
	resp, body, err := c.doAuthenticated(ctx, http.MethodPost, gitAPI(owner, repo, "blobs"), reqBody)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusCreated {
		var parsed struct {
			SHA string `json:"sha"`
		}
		if err := json.Unmarshal(body, &parsed); err != nil || parsed.SHA == "" {
			return "", errors.New("github: create blob: unexpected response")
		}
		return parsed.SHA, nil
	}
	if resp.StatusCode == http.StatusConflict && strings.Contains(strings.ToLower(string(body)), "empty") {
		return "", errEmptyRepository
	}
	return "", fmt.Errorf("github: create blob: %w", apiStatusError(resp, body))
}

// postSHA POSTs payload and returns the "sha" of the 201 response.
func (c *Client) postSHA(ctx context.Context, endpoint string, payload any, what string) (string, error) {
	reqBody, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("github: marshal %s request body: %w", what, err)
	}
	resp, body, err := c.doAuthenticated(ctx, http.MethodPost, endpoint, reqBody)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("github: %s: %w", what, apiStatusError(resp, body))
	}
	var parsed struct {
		SHA string `json:"sha"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.SHA == "" {
		return "", fmt.Errorf("github: %s: unexpected response", what)
	}
	return parsed.SHA, nil
}

// updateRef fast-forwards the branch to sha with force:false. GitHub answers
// 422 when sha is not a descendant of the current head (someone pushed after
// our head check), which maps to ErrRemoteMoved.
func (c *Client) updateRef(ctx context.Context, owner, repo, branch, sha string) error {
	reqBody, err := json.Marshal(map[string]any{"sha": sha, "force": false})
	if err != nil {
		return fmt.Errorf("github: marshal update-ref request body: %w", err)
	}
	resp, body, err := c.doAuthenticated(ctx, http.MethodPatch, gitAPI(owner, repo, "refs/"+refPath(branch)), reqBody)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusUnprocessableEntity:
		// "Update is not a fast forward".
		return ErrRemoteMoved
	case http.StatusNotFound:
		// "Reference does not exist" and a vanished repository answer alike:
		// tell them apart before blaming an outside push.
		if err := c.requireRepo(ctx, owner, repo); err != nil {
			return err
		}
		return ErrRemoteMoved
	default:
		return fmt.Errorf("github: update ref: %w", apiStatusError(resp, body))
	}
}

// createRef creates refs/heads/<branch> pointing at sha. 422 "Reference already
// exists" means the branch appeared after our check: ErrRemoteMoved.
func (c *Client) createRef(ctx context.Context, owner, repo, branch, sha string) error {
	reqBody, err := json.Marshal(map[string]string{"ref": "refs/" + refPathRaw(branch), "sha": sha})
	if err != nil {
		return fmt.Errorf("github: marshal create-ref request body: %w", err)
	}
	resp, body, err := c.doAuthenticated(ctx, http.MethodPost, gitAPI(owner, repo, "refs"), reqBody)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	switch resp.StatusCode {
	case http.StatusCreated:
		return nil
	case http.StatusUnprocessableEntity:
		if strings.Contains(strings.ToLower(string(body)), "already exists") {
			return ErrRemoteMoved
		}
		return fmt.Errorf("github: create ref: %w", unexpectedStatusError(resp, body))
	default:
		return fmt.Errorf("github: create ref: %w", apiStatusError(resp, body))
	}
}

// refPathRaw is "heads/<branch>" unescaped, for JSON bodies.
func refPathRaw(branch string) string { return "heads/" + branch }

// The placeholder commit CommitTree makes on an empty repository (the Git Data
// API refuses blobs there). IsInitPlaceholder recognizes it by all three marks.
const (
	InitPlaceholderMessage = "Initialize repository"
	InitPlaceholderPath    = ".orbit-init"
)

// IsInitPlaceholder reports whether commit is the placeholder CommitTree made
// on an empty repository: the message is InitPlaceholderMessage, the commit has
// no parent and its tree holds exactly one file, InitPlaceholderPath. All three
// must hold, so a commit somebody else made is never mistaken for it. The sync
// engine uses it to resume a first push that died between the placeholder and
// the real commit.
func (c *Client) IsInitPlaceholder(ctx context.Context, owner, repo, commit string) (bool, error) {
	if err := validRepoRef(owner, repo, ""); err != nil {
		return false, err
	}
	if !shaPattern.MatchString(commit) {
		return false, errors.New("github: commit must be a 40-character sha")
	}
	resp, body, err := c.doAuthenticated(ctx, http.MethodGet, gitAPI(owner, repo, "commits/"+url.PathEscape(commit)), nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("github: read commit: %w", apiStatusError(resp, body))
	}
	var parsedCommit struct {
		Message string            `json:"message"`
		Parents []json.RawMessage `json:"parents"`
		Tree    struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := json.Unmarshal(body, &parsedCommit); err != nil || parsedCommit.Tree.SHA == "" {
		return false, errors.New("github: read commit: unexpected response")
	}
	if strings.TrimSpace(parsedCommit.Message) != InitPlaceholderMessage || len(parsedCommit.Parents) != 0 {
		return false, nil
	}

	resp2, body2, err := c.doAuthenticated(ctx, http.MethodGet, gitAPI(owner, repo, "trees/"+url.PathEscape(parsedCommit.Tree.SHA)), nil)
	if err != nil {
		return false, err
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		return false, fmt.Errorf("github: read tree: %w", apiStatusError(resp2, body2))
	}
	var parsedTree struct {
		Tree []struct {
			Path string `json:"path"`
			Type string `json:"type"`
		} `json:"tree"`
		Truncated bool `json:"truncated"`
	}
	if err := json.Unmarshal(body2, &parsedTree); err != nil {
		return false, errors.New("github: read tree: unexpected response")
	}
	return !parsedTree.Truncated && len(parsedTree.Tree) == 1 &&
		parsedTree.Tree[0].Path == InitPlaceholderPath && parsedTree.Tree[0].Type == "blob", nil
}

// bootstrapEmptyRepo creates the first commit of an empty repository through
// the Contents API (the only write GitHub accepts on a repository without
// commits) and returns its sha.
func (c *Client) bootstrapEmptyRepo(ctx context.Context, owner, repo, branch string) (string, error) {
	reqBody, err := json.Marshal(map[string]string{
		"message": InitPlaceholderMessage,
		"content": base64.StdEncoding.EncodeToString([]byte("initialized\n")),
		"branch":  branch,
	})
	if err != nil {
		return "", fmt.Errorf("github: marshal bootstrap request body: %w", err)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/contents/%s", githubAPIBaseURL, url.PathEscape(owner), url.PathEscape(repo), InitPlaceholderPath)
	resp, body, err := c.doAuthenticated(ctx, http.MethodPut, endpoint, reqBody)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		return "", fmt.Errorf("github: initialize empty repository: %w", apiStatusError(resp, body))
	}
	var parsed struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.Commit.SHA == "" {
		return "", errors.New("github: initialize empty repository: unexpected response")
	}
	return parsed.Commit.SHA, nil
}

// ChangeSet is the difference CommitIncremental applies on top of the remote
// head. Upserts holds added and modified files (full content, binary safe);
// Deleted holds repository-relative paths that must disappear.
type ChangeSet struct {
	Upserts []TreeFile
	Deleted []string
}

// CommitIncremental commits changes on top of expectedHead on branch of
// owner/repo and returns the commit sha. Unlike CommitTree it builds the tree
// from base_tree (the tree of expectedHead): only added or modified files are
// uploaded as blobs, and deleted paths go into the tree request with sha:null.
//
// The commit's parent is expectedHead and its message ends with the trailer
// "Orbit-Commit: <localSHA>", which lets a later run map remote commits back to
// the local ones. The branch ref is moved with force:false. If the remote head
// is not expectedHead (checked before any write, and enforced again by the ref
// update to close the race) it returns ErrRemoteMoved and has not moved the
// ref; if the repository answers 404, ErrRepoNotFound.
func (c *Client) CommitIncremental(ctx context.Context, owner, repo, branch string, changes ChangeSet, message, localSHA, expectedHead string) (string, error) {
	if err := validRepoRef(owner, repo, branch); err != nil {
		return "", err
	}
	if branch == "" {
		return "", errors.New("github: branch is required")
	}
	if !shaPattern.MatchString(expectedHead) {
		return "", errors.New("github: expectedHead must be a 40-character commit sha")
	}
	if strings.TrimSpace(localSHA) == "" || strings.ContainsAny(localSHA, "\r\n") {
		return "", errors.New("github: localSHA is required and must be a single line")
	}
	message = strings.TrimSpace(message)
	if message == "" {
		return "", errors.New("github: commit message is required")
	}
	message += "\n\nOrbit-Commit: " + strings.TrimSpace(localSHA)
	if len(message) > maxCommitMessageLen {
		return "", errors.New("github: commit message is required and must be under 10000 bytes")
	}
	if err := validateChangeSet(changes); err != nil {
		return "", err
	}

	head, exists, err := c.branchHead(ctx, owner, repo, branch)
	if err != nil {
		return "", err
	}
	if !exists {
		// The ref lookup answers 404 for a missing branch and for a missing
		// repository alike: tell them apart before blaming an outside push.
		if err := c.requireRepo(ctx, owner, repo); err != nil {
			return "", err
		}
		return "", ErrRemoteMoved
	}
	if !strings.EqualFold(head, expectedHead) {
		return "", ErrRemoteMoved
	}

	var blobs []string
	if len(changes.Upserts) > 0 {
		blobs, err = c.createBlobs(ctx, owner, repo, changes.Upserts)
		if err != nil {
			return "", c.mapRepoNotFound(ctx, owner, repo, err)
		}
	}

	type entry struct {
		Path string  `json:"path"`
		Mode string  `json:"mode"`
		Type string  `json:"type"`
		SHA  *string `json:"sha"` // nil marshals as null: delete the path
	}
	entries := make([]entry, 0, len(changes.Upserts)+len(changes.Deleted))
	for i, f := range changes.Upserts {
		mode := fileModeRegular
		if f.Executable {
			mode = fileModeExecutable
		}
		entries = append(entries, entry{Path: f.Path, Mode: mode, Type: "blob", SHA: &blobs[i]})
	}
	for _, p := range changes.Deleted {
		entries = append(entries, entry{Path: p, Mode: fileModeRegular, Type: "blob", SHA: nil})
	}

	baseTree, err := c.commitTreeSHA(ctx, owner, repo, expectedHead)
	if err != nil {
		return "", c.mapRepoNotFound(ctx, owner, repo, err)
	}
	treeSHA, err := c.postSHA(ctx, gitAPI(owner, repo, "trees"), map[string]any{"base_tree": baseTree, "tree": entries}, "create tree")
	if err != nil {
		return "", c.mapRepoNotFound(ctx, owner, repo, err)
	}
	commitSHA, err := c.postSHA(ctx, gitAPI(owner, repo, "commits"),
		map[string]any{"message": message, "tree": treeSHA, "parents": []string{expectedHead}}, "create commit")
	if err != nil {
		return "", c.mapRepoNotFound(ctx, owner, repo, err)
	}
	if err := c.updateRef(ctx, owner, repo, branch, commitSHA); err != nil {
		return "", err
	}
	return commitSHA, nil
}

// validateChangeSet applies the CommitTree limits to the upserts and checks the
// deleted paths. An empty change set is rejected: there is nothing to commit.
func validateChangeSet(changes ChangeSet) error {
	if len(changes.Upserts)+len(changes.Deleted) == 0 {
		return errors.New("github: the change set is empty")
	}
	if len(changes.Upserts)+len(changes.Deleted) > maxCommitFiles {
		return fmt.Errorf("github: too many changed files (%d, limit %d)", len(changes.Upserts)+len(changes.Deleted), maxCommitFiles)
	}
	seen := make(map[string]bool, len(changes.Upserts)+len(changes.Deleted))
	var total int64
	for _, f := range changes.Upserts {
		if err := validateTreePath(f.Path); err != nil {
			return err
		}
		if seen[f.Path] {
			return fmt.Errorf("github: duplicate file path %q", f.Path)
		}
		seen[f.Path] = true
		if len(f.Content) > maxCommitFileBytes {
			return fmt.Errorf("github: file %q is too large (limit %d bytes)", f.Path, maxCommitFileBytes)
		}
		total += int64(len(f.Content))
		if total > maxCommitTotalBytes {
			return fmt.Errorf("github: files are too large in total (limit %d bytes)", maxCommitTotalBytes)
		}
	}
	for _, p := range changes.Deleted {
		if err := validateTreePath(p); err != nil {
			return err
		}
		if seen[p] {
			return fmt.Errorf("github: path %q is both changed and deleted", p)
		}
		seen[p] = true
	}
	return nil
}

// commitTreeSHA returns the tree sha of a commit (GET git/commits/{sha}).
func (c *Client) commitTreeSHA(ctx context.Context, owner, repo, commit string) (string, error) {
	resp, body, err := c.doAuthenticated(ctx, http.MethodGet, gitAPI(owner, repo, "commits/"+url.PathEscape(commit)), nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github: read commit: %w", apiStatusError(resp, body))
	}
	var parsed struct {
		Tree struct {
			SHA string `json:"sha"`
		} `json:"tree"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || parsed.Tree.SHA == "" {
		return "", errors.New("github: read commit: unexpected response")
	}
	return parsed.Tree.SHA, nil
}

// requireRepo returns ErrRepoNotFound when the repository answers 404.
func (c *Client) requireRepo(ctx context.Context, owner, repo string) error {
	found, err := c.RepoExists(ctx, owner, repo)
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("%w: %s/%s", ErrRepoNotFound, owner, repo)
	}
	return nil
}

// mapRepoNotFound turns a 404 from a write step into ErrRepoNotFound after
// confirming the repository really is gone; any other error is returned as is.
func (c *Client) mapRepoNotFound(ctx context.Context, owner, repo string, err error) error {
	if err == nil || !strings.Contains(err.Error(), "status 404") {
		return err
	}
	if rerr := c.requireRepo(ctx, owner, repo); rerr != nil {
		return rerr
	}
	return err
}

// FastForwardRef moves branch of owner/repo to sha with force:false, after
// checking that its current head is expectedCurrent. expectedCurrent "" means
// the branch must not exist yet and the ref is created. ErrRemoteMoved when the
// head is not expectedCurrent, when the branch appeared or vanished, or when
// GitHub refuses the update as a non-fast-forward (422): it never forces.
// ErrRepoNotFound when the repository answers 404.
func (c *Client) FastForwardRef(ctx context.Context, owner, repo, branch, sha, expectedCurrent string) error {
	if err := validRepoRef(owner, repo, branch); err != nil {
		return err
	}
	if branch == "" {
		return errors.New("github: branch is required")
	}
	if !shaPattern.MatchString(sha) {
		return errors.New("github: sha must be a 40-character commit sha")
	}
	if expectedCurrent != "" && !shaPattern.MatchString(expectedCurrent) {
		return errors.New("github: expectedCurrent must be a 40-character commit sha or empty")
	}

	head, exists, err := c.branchHead(ctx, owner, repo, branch)
	if err != nil {
		return err
	}
	switch {
	case exists && (expectedCurrent == "" || !strings.EqualFold(head, expectedCurrent)):
		return ErrRemoteMoved
	case !exists:
		if err := c.requireRepo(ctx, owner, repo); err != nil {
			return err
		}
		if expectedCurrent != "" {
			return ErrRemoteMoved
		}
		return c.createRef(ctx, owner, repo, branch, sha)
	}
	if err := c.updateRef(ctx, owner, repo, branch, sha); err != nil {
		return err
	}
	return nil
}

// BranchCommit returns the commit branch of owner/repo points to and its
// message (the GitHub sync engine reads the Orbit-Commit trailer from it).
// exists=false when the branch, or the whole repository for an empty one, has
// no such ref. A 404 on the commit itself is an error: a ref without a
// readable commit is not something the caller can act on.
func (c *Client) BranchCommit(ctx context.Context, owner, repo, branch string) (sha, message string, exists bool, err error) {
	if err := validRepoRef(owner, repo, branch); err != nil {
		return "", "", false, err
	}
	if branch == "" {
		return "", "", false, errors.New("github: branch is required")
	}
	sha, exists, err = c.branchHead(ctx, owner, repo, branch)
	if err != nil || !exists {
		return "", "", false, err
	}
	resp, body, err := c.doAuthenticated(ctx, http.MethodGet, gitAPI(owner, repo, "commits/"+url.PathEscape(sha)), nil)
	if err != nil {
		return "", "", false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", "", false, fmt.Errorf("github: read commit: %w", apiStatusError(resp, body))
	}
	var parsed struct {
		Message string `json:"message"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", "", false, errors.New("github: read commit: unexpected response")
	}
	return sha, parsed.Message, true, nil
}

// SetDefaultBranch makes branch the default branch of owner/repo
// (PATCH /repos/{owner}/{repo}). GitHub may refuse it while the branch does not
// exist yet (an empty repository): that is an error, not a silent success, so
// the caller decides whether it matters.
func (c *Client) SetDefaultBranch(ctx context.Context, owner, repo, branch string) error {
	if err := validRepoRef(owner, repo, branch); err != nil {
		return err
	}
	if branch == "" {
		return errors.New("github: branch is required")
	}
	reqBody, err := json.Marshal(map[string]string{"default_branch": branch})
	if err != nil {
		return fmt.Errorf("github: marshal default-branch request body: %w", err)
	}
	u := fmt.Sprintf("%s/repos/%s/%s", githubAPIBaseURL, url.PathEscape(owner), url.PathEscape(repo))
	resp, body, err := c.doAuthenticated(ctx, http.MethodPatch, u, reqBody)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s/%s", ErrRepoNotFound, owner, repo)
	default:
		return fmt.Errorf("github: set default branch: %w", apiStatusError(resp, body))
	}
}
