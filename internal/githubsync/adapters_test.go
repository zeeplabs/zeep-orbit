package githubsync_test

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"sort"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/githubsync"
)

type tarEntry struct {
	name     string
	typeflag byte
	body     string
	mode     int64
	size     int64 // overrides len(body) for the header when set (no body written)
}

type tarSource struct {
	entries []tarEntry
	err     error
}

func (s tarSource) Archive(context.Context, string, string) (io.ReadCloser, error) {
	if s.err != nil {
		return nil, s.err
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range s.entries {
		flag := e.typeflag
		if flag == 0 {
			flag = tar.TypeReg
		}
		size := int64(len(e.body))
		if e.size > 0 {
			size = e.size
		}
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{Name: e.name, Typeflag: flag, Mode: mode, Size: size}
		if flag != tar.TypeReg {
			hdr.Size = 0
			hdr.Linkname = "target"
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if flag == tar.TypeReg {
			if e.size > 0 {
				// Header only: the reader stops at the size check before reading.
				break
			}
			if _, err := tw.Write([]byte(e.body)); err != nil {
				return nil, err
			}
		}
	}
	_ = tw.Flush()
	return io.NopCloser(bytes.NewReader(buf.Bytes())), nil
}

func TestArchiveTreeReader_ReadsRegularFilesAndSkipsWhatNeverLeaves(t *testing.T) {
	src := tarSource{entries: []tarEntry{
		{name: "./", typeflag: tar.TypeDir},
		{name: "package.json", body: `{"name":"app"}`},
		{name: "scripts/build.sh", body: "#!/bin/sh\n", mode: 0o755},
		{name: "node_modules/react/index.js", body: "x"},
		{name: ".git/HEAD", body: "ref"},
		{name: "dist/index.html", body: "<html>"},
		{name: ".env", body: "SECRET=1"},
		{name: ".env.example", body: "SECRET="},
		{name: "link", typeflag: tar.TypeSymlink},
	}}
	files, err := githubsync.ArchiveTreeReader{Source: src}.ReadTree(context.Background(), "s", "sha")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	exec := map[string]bool{}
	for _, f := range files {
		names = append(names, f.Path)
		exec[f.Path] = f.Executable
	}
	sort.Strings(names)
	want := []string{".env.example", "package.json", "scripts/build.sh"}
	if len(names) != len(want) || names[0] != want[0] || names[1] != want[1] || names[2] != want[2] {
		t.Fatalf("files = %v, want %v", names, want)
	}
	if !exec["scripts/build.sh"] || exec["package.json"] {
		t.Errorf("executable bits = %v", exec)
	}
}

func TestArchiveTreeReader_LimitsAreTreeLimitErrors(t *testing.T) {
	big := tarSource{entries: []tarEntry{{name: "huge.bin", size: githubsync.MaxTreeFileBytes + 1}}}
	_, err := githubsync.ArchiveTreeReader{Source: big}.ReadTree(context.Background(), "s", "sha")
	var tle *githubsync.TreeLimitError
	if !errors.As(err, &tle) {
		t.Fatalf("err = %v, want *TreeLimitError", err)
	}

	var many []tarEntry
	for i := 0; i <= githubsync.MaxTreeFiles; i++ {
		many = append(many, tarEntry{name: "f/" + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26)) + ".txt", body: "x"})
	}
	_, err = githubsync.ArchiveTreeReader{Source: tarSource{entries: many}}.ReadTree(context.Background(), "s", "sha")
	if !errors.As(err, &tle) {
		t.Fatalf("err = %v, want *TreeLimitError for too many files", err)
	}
}

func TestArchiveTreeReader_RejectsUnsafePathsAndPropagatesSourceErrors(t *testing.T) {
	for _, name := range []string{"../etc/passwd", "/abs/path", "a\\b"} {
		src := tarSource{entries: []tarEntry{{name: name, body: "x"}}}
		if _, err := (githubsync.ArchiveTreeReader{Source: src}).ReadTree(context.Background(), "s", "sha"); err == nil {
			t.Errorf("%q must be rejected", name)
		}
	}
	boom := errors.New("builder down")
	if _, err := (githubsync.ArchiveTreeReader{Source: tarSource{err: boom}}).ReadTree(context.Background(), "s", "sha"); !errors.Is(err, boom) {
		t.Errorf("err = %v, want the source error", err)
	}
}
