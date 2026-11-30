// Package githubsync mirrors a builder project to its GitHub repository. This
// file holds the pure tree logic: what leaves the builder, how a blob is
// hashed, and what changed between two trees.
package githubsync

import (
	"crypto/sha1" //nolint:gosec // git object ids are SHA-1; this is not a security use
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/zeeplabs/zeep-orbit/internal/github"
)

// Limits of a tree that may leave the builder. They sit under the GitHub
// writer's own limits so the failure is a clear one, not a GitHub error. The
// publish path and the sync engine share them.
const (
	MaxTreeFiles     = 4000
	MaxTreeBytes     = 80 << 20
	MaxTreeFileBytes = 20 << 20
)

// TreeLimitError reports a tree over the limits above. The text is for logs.
type TreeLimitError struct{ Reason string }

func (e *TreeLimitError) Error() string { return "github sync: " + e.Reason }

// TreeExcluded reports whether an archive path never leaves the builder:
// version control data and installed dependencies at any depth, the build
// output (dist) and the builder's own bookkeeping (.orbit) at the project root,
// and environment files, which may hold a secret the agent or the user wrote
// (.env, .env.local, .env.production...; the .env.example family stays).
// A source folder that happens to be named dist deeper in the tree is kept.
func TreeExcluded(name string) bool {
	segs := strings.Split(name, "/")
	for i, seg := range segs {
		switch seg {
		case ".git", "node_modules":
			return true
		case "dist", ".orbit":
			if i == 0 {
				return true
			}
		}
	}
	return IsEnvFile(segs[len(segs)-1])
}

// IsEnvFile reports whether a file name is a dotenv file that can hold values,
// as opposed to a committed template of one. The match ignores case: ".ENV"
// or ".Env.local" can hold the same secrets and would otherwise be published.
func IsEnvFile(base string) bool {
	base = strings.ToLower(base)
	if base != ".env" && !strings.HasPrefix(base, ".env.") {
		return false
	}
	switch strings.TrimPrefix(base, ".env.") {
	case "example", "sample", "template", "defaults":
		return false
	}
	return true
}

// blobSHA is the git blob object id of content: sha1("blob <len>\0" + content),
// what `git hash-object` prints.
func blobSHA(content []byte) string {
	h := sha1.New() //nolint:gosec // see import
	h.Write([]byte("blob " + strconv.Itoa(len(content)) + "\x00"))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

// ChangeSet is the paths that differ between two trees, each list sorted.
type ChangeSet struct {
	Added    []string
	Modified []string // content or executable bit changed
	Deleted  []string
}

// Empty reports whether nothing changed.
func (c ChangeSet) Empty() bool {
	return len(c.Added) == 0 && len(c.Modified) == 0 && len(c.Deleted) == 0
}

type treeEntry struct {
	blob string
	exec bool
}

// indexTree drops the excluded paths, enforces the size limits and indexes
// the rest by path with the blob hash and mode.
func indexTree(files []github.TreeFile) (map[string]treeEntry, error) {
	out := make(map[string]treeEntry, len(files))
	var total int64
	for _, f := range files {
		if TreeExcluded(f.Path) {
			continue
		}
		size := int64(len(f.Content))
		if size > MaxTreeFileBytes {
			return nil, &TreeLimitError{Reason: "a file is too large"}
		}
		total += size
		if total > MaxTreeBytes || len(out) >= MaxTreeFiles {
			return nil, &TreeLimitError{Reason: "the tree is too large"}
		}
		out[f.Path] = treeEntry{blob: blobSHA(f.Content), exec: f.Executable}
	}
	return out, nil
}

// Diff returns what changed from prev to next. The exclusion rules and size
// limits apply to both sides, so a change only inside an excluded path is an
// empty change set; a tree over the limits is a *TreeLimitError.
func Diff(prev, next []github.TreeFile) (ChangeSet, error) {
	p, err := indexTree(prev)
	if err != nil {
		return ChangeSet{}, fmt.Errorf("previous tree: %w", err)
	}
	n, err := indexTree(next)
	if err != nil {
		return ChangeSet{}, fmt.Errorf("next tree: %w", err)
	}
	var cs ChangeSet
	for path, ne := range n {
		pe, ok := p[path]
		switch {
		case !ok:
			cs.Added = append(cs.Added, path)
		case pe != ne:
			cs.Modified = append(cs.Modified, path)
		}
	}
	for path := range p {
		if _, ok := n[path]; !ok {
			cs.Deleted = append(cs.Deleted, path)
		}
	}
	sort.Strings(cs.Added)
	sort.Strings(cs.Modified)
	sort.Strings(cs.Deleted)
	return cs, nil
}
