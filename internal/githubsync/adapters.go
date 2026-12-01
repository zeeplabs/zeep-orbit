package githubsync

// adapters.go — the two production implementations the engine needs besides
// the store: the GitHub writer and the tree reader over the builder archive.

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/zeeplabs/zeep-orbit/internal/github"
)

// ClientWriter is the Writer over a *github.Client: the existing writer methods
// come from the embedded client, BranchHead is the one the engine adds.
type ClientWriter struct{ *github.Client }

var _ Writer = ClientWriter{}

// BranchHead implements Writer.
func (w ClientWriter) BranchHead(ctx context.Context, owner, repo, branch string) (RemoteCommit, error) {
	sha, msg, exists, err := w.Client.BranchCommit(ctx, owner, repo, branch)
	if err != nil {
		return RemoteCommit{}, err
	}
	rc := RemoteCommit{Exists: exists, SHA: sha, Message: msg}
	if exists && strings.TrimSpace(msg) == github.InitPlaceholderMessage {
		// Only a commit with the placeholder's message costs the extra reads.
		rc.Placeholder, err = w.Client.IsInitPlaceholder(ctx, owner, repo, sha)
		if err != nil {
			return RemoteCommit{}, err
		}
	}
	return rc, nil
}

// ArchiveSource is the part of the builder sandbox the tree reader uses.
// agent/sandbox.Sandbox satisfies it.
type ArchiveSource interface {
	Archive(ctx context.Context, sessionID, sha string) (io.ReadCloser, error)
}

// ArchiveTreeReader reads the tree of a local commit from the builder archive.
// Paths that never leave the builder (TreeExcluded) are skipped while reading,
// so node_modules or a build output cannot fill memory; the size limits then
// apply to what is left, with the same numbers Diff uses (a tree over them is a
// *TreeLimitError, which the failure model turns into tree_too_large). Entries
// that are not regular files (symlinks, devices) are skipped: a tree file has no
// way to carry them. An unsafe path is an error.
type ArchiveTreeReader struct{ Source ArchiveSource }

var _ TreeReader = ArchiveTreeReader{}

// ReadTree implements TreeReader.
func (r ArchiveTreeReader) ReadTree(ctx context.Context, sessionID, sha string) ([]github.TreeFile, error) {
	rc, err := r.Source.Archive(ctx, sessionID, sha)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	var (
		files []github.TreeFile
		total int64
	)
	tr := tar.NewReader(rc)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return files, nil
		}
		if err != nil {
			return nil, fmt.Errorf("githubsync: read archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name, ok := cleanArchivePath(hdr.Name)
		if !ok {
			return nil, errors.New("githubsync: unsafe path in the archive")
		}
		if TreeExcluded(name) {
			continue
		}
		if hdr.Size > MaxTreeFileBytes {
			return nil, &TreeLimitError{Reason: "a file is too large"}
		}
		total += hdr.Size
		if total > MaxTreeBytes || len(files) >= MaxTreeFiles {
			return nil, &TreeLimitError{Reason: "the tree is too large"}
		}
		content, err := io.ReadAll(io.LimitReader(tr, hdr.Size))
		if err != nil {
			return nil, fmt.Errorf("githubsync: read archive entry: %w", err)
		}
		files = append(files, github.TreeFile{Path: name, Content: content, Executable: hdr.Mode&0o111 != 0})
	}
}

// cleanArchivePath normalizes an archive entry name to a repository-relative
// path with forward slashes; ok is false for anything that could leave the tree.
func cleanArchivePath(name string) (string, bool) {
	name = strings.TrimPrefix(name, "./")
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsAny(name, "\x00\\") {
		return "", false
	}
	c := path.Clean(name)
	if c == "." || c == ".." || strings.HasPrefix(c, "../") {
		return "", false
	}
	return c, true
}
