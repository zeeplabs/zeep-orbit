package githubsync

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"testing"

	"github.com/zeeplabs/zeep-orbit/internal/github"
)

func TestBlobSHA(t *testing.T) {
	// Expected values come from `git hash-object --stdin`.
	tests := []struct {
		name    string
		content []byte
		want    string
	}{
		{"text", []byte("hello\n"), "ce013625030ba8dba906f756967f9e9ca394464a"},
		{"text without newline", []byte("hello"), "b6fc4c620b67d95f953a5c1c1230aaab5db5a1b0"},
		{"binary", []byte{0x00, 0x01, 0xff, 0xfe}, "ad2f38543fc2bba3468a77f36137c23378420463"},
		{"empty", nil, "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := blobSHA(tt.content); got != tt.want {
				t.Errorf("blobSHA = %s, want %s", got, tt.want)
			}
		})
	}
}

func tf(path, content string, exec bool) github.TreeFile {
	return github.TreeFile{Path: path, Content: []byte(content), Executable: exec}
}

func TestDiff(t *testing.T) {
	base := []github.TreeFile{
		tf("src/a.ts", "a", false),
		tf("src/b.ts", "b", false),
		tf("run.sh", "#!/bin/sh", false),
		tf("old.txt", "old", false),
	}
	tests := []struct {
		name string
		prev []github.TreeFile
		next []github.TreeFile
		want ChangeSet
	}{
		{
			name: "no change",
			prev: base, next: base,
			want: ChangeSet{},
		},
		{
			name: "add",
			prev: base,
			next: append(append([]github.TreeFile{}, base...), tf("src/c.ts", "c", false)),
			want: ChangeSet{Added: []string{"src/c.ts"}},
		},
		{
			name: "modify",
			prev: base,
			next: []github.TreeFile{tf("src/a.ts", "a2", false), base[1], base[2], base[3]},
			want: ChangeSet{Modified: []string{"src/a.ts"}},
		},
		{
			name: "delete",
			prev: base,
			next: base[:3],
			want: ChangeSet{Deleted: []string{"old.txt"}},
		},
		{
			name: "mode change only",
			prev: base,
			next: []github.TreeFile{base[0], base[1], tf("run.sh", "#!/bin/sh", true), base[3]},
			want: ChangeSet{Modified: []string{"run.sh"}},
		},
		{
			name: "add, modify and delete together, sorted",
			prev: base,
			next: []github.TreeFile{tf("z.txt", "z", false), tf("a.txt", "a", false), tf("src/a.ts", "a2", false), base[1], base[2]},
			want: ChangeSet{Added: []string{"a.txt", "z.txt"}, Modified: []string{"src/a.ts"}, Deleted: []string{"old.txt"}},
		},
		{
			name: "change only inside excluded paths",
			prev: append(append([]github.TreeFile{}, base...), tf("node_modules/x/i.js", "1", false), tf(".env", "A=1", false), tf("dist/o.js", "1", false)),
			next: append(append([]github.TreeFile{}, base...), tf("node_modules/x/i.js", "2", false), tf(".env.local", "B=2", false), tf(".orbit/s.json", "{}", false)),
			want: ChangeSet{},
		},
		{
			name: "dist deeper than the root is kept",
			prev: base,
			next: append(append([]github.TreeFile{}, base...), tf("src/dist/util.ts", "u", false)),
			want: ChangeSet{Added: []string{"src/dist/util.ts"}},
		},
		{
			name: ".env.example is kept, .env.local is not",
			prev: base,
			next: append(append([]github.TreeFile{}, base...), tf(".env.example", "A=", false), tf(".env.local", "A=secret", false)),
			want: ChangeSet{Added: []string{".env.example"}},
		},
		{
			name: "empty previous tree adds everything",
			prev: nil,
			next: base[:2],
			want: ChangeSet{Added: []string{"src/a.ts", "src/b.ts"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Diff(tt.prev, tt.next)
			if err != nil {
				t.Fatalf("Diff: %v", err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Diff = %+v, want %+v", got, tt.want)
			}
			if got.Empty() != (reflect.DeepEqual(tt.want, ChangeSet{})) {
				t.Errorf("Empty() = %v for %+v", got.Empty(), got)
			}
		})
	}
}

func TestDiffLimits(t *testing.T) {
	big := make([]byte, MaxTreeFileBytes+1)
	many := make([]github.TreeFile, MaxTreeFiles+1)
	for i := range many {
		many[i] = github.TreeFile{Path: fmt.Sprintf("f%d", i)}
	}
	var bulk []github.TreeFile
	chunk := make([]byte, MaxTreeFileBytes)
	for i := 0; i < MaxTreeBytes/MaxTreeFileBytes+1; i++ {
		bulk = append(bulk, github.TreeFile{Path: "chunk" + strconv.Itoa(i), Content: chunk})
	}
	ok := []github.TreeFile{tf("a", "a", false)}

	tests := []struct {
		name       string
		prev, next []github.TreeFile
	}{
		{"file too large on next", ok, []github.TreeFile{{Path: "big.bin", Content: big}}},
		{"file too large on prev", []github.TreeFile{{Path: "big.bin", Content: big}}, ok},
		{"too many files", ok, many},
		{"tree bytes over the limit", ok, bulk},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Diff(tt.prev, tt.next)
			var le *TreeLimitError
			if !errors.As(err, &le) {
				t.Fatalf("err = %v, want *TreeLimitError", err)
			}
		})
	}

	// An oversized file inside an excluded path never counts.
	if _, err := Diff(ok, []github.TreeFile{ok[0], {Path: "node_modules/big.bin", Content: big}}); err != nil {
		t.Errorf("excluded oversized file: %v", err)
	}
}

func TestTreeExcluded(t *testing.T) {
	for _, p := range []string{".git/config", "a/node_modules/x.js", "dist/a.js", ".orbit/s", ".env", ".ENV", ".env.local", "pkg/.env.production"} {
		if !TreeExcluded(p) {
			t.Errorf("TreeExcluded(%q) = false, want true", p)
		}
	}
	for _, p := range []string{"src/dist/a.ts", "a/.orbit/x", ".env.example", ".env.sample", "src/main.tsx"} {
		if TreeExcluded(p) {
			t.Errorf("TreeExcluded(%q) = true, want false", p)
		}
	}
}
