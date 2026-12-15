// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request

import (
	"bytes"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-billy/v5/osfs"
	billyutil "github.com/go-git/go-billy/v5/util"
	"github.com/go-git/go-git/v5/plumbing/filemode"
)

// The fuzzers below build a random tree of files, directories and symbolic
// links, then write or delete one path through noFollowFs the way a pull
// request remediation does. Whatever the tree looks like, nothing other than
// the named path may change, and nothing outside the root may change.

var (
	fuzzNames       = []string{"a", "b", "c"}
	fuzzLinkTargets = []string{
		"a", "b", "c", "a/b", "b/c", ".", "..", "/", "/a",
		"../a", "../../c", "../outside/secret", "../../outside",
	}
)

type fuzzInput struct{ *bytes.Reader }

func (in fuzzInput) next() int {
	b, err := in.ReadByte()
	if err != nil {
		return 0
	}
	return int(b)
}

func (in fuzzInput) path() string {
	parts := make([]string, 1+in.next()%3)
	for i := range parts {
		parts[i] = fuzzNames[in.next()%len(fuzzNames)]
	}
	return strings.Join(parts, "/")
}

func FuzzNoFollowFsMemory(f *testing.F) {
	f.Add([]byte{3, 2, 0, 1, 0, 2, 1, 0, 1, 1, 0, 0, 0, 0, 0})
	f.Add([]byte{2, 0, 1, 2, 0, 0, 1, 2, 0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		fuzzWriteOne(t, data, memfs.New(), "")
	})
}

func FuzzNoFollowFsDisk(f *testing.F) {
	f.Add([]byte{3, 2, 0, 1, 0, 2, 1, 0, 1, 1, 0, 0, 0, 0, 0})
	f.Add([]byte{2, 0, 1, 2, 0, 0, 1, 2, 11, 0, 0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		base, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		// A file next to the root, which links in the tree can point at.
		outside := filepath.Join(base, "outside", "secret")
		if err := os.MkdirAll(filepath.Dir(outside), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
		root := filepath.Join(base, "root")
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		fuzzWriteOne(t, data, osfs.New(root), outside)
	})
}

func fuzzWriteOne(t *testing.T, data []byte, root billy.Filesystem, outside string) {
	t.Helper()

	in := fuzzInput{bytes.NewReader(data)}
	for i, n := 0, in.next()%10; i < n; i++ {
		p := in.path()
		switch in.next() % 3 {
		case 0:
			_ = root.MkdirAll(p, 0o755)
		case 1:
			_ = billyutil.WriteFile(root, p, []byte("orig:"+p), 0o644)
		case 2:
			_ = root.MkdirAll(path.Dir(p), 0o755)
			_ = root.Symlink(fuzzLinkTargets[in.next()%len(fuzzLinkTargets)], p)
		}
	}
	named, del := in.path(), in.next()%2 == 1

	// memfs lets MkdirAll create a directory under a regular file, which a
	// real filesystem refuses. That has nothing to do with links.
	if regularFileInPath(root, named) {
		return
	}
	linked := linkInPath(root, named)
	before := fuzzSnapshot(t, root)
	var outsideBefore []byte
	if outside != "" {
		outsideBefore, _ = os.ReadFile(outside)
	}

	fcs := &fsChangeSet{
		fs:      newNoFollowFs(root),
		entries: []*fsEntry{{Path: named, Content: "new", Mode: filemode.Regular.String(), Delete: del}},
	}
	err := fcs.writeEntries()

	if diffs := changesBesides(before, fuzzSnapshot(t, root), named, del, err); len(diffs) > 0 {
		t.Fatalf("op on %q (delete=%v, err=%v) changed other entries:\n%s",
			named, del, err, strings.Join(diffs, "\n"))
	}
	if outside != "" {
		if got, _ := os.ReadFile(outside); !bytes.Equal(got, outsideBefore) {
			t.Fatalf("op on %q changed the file outside the root: %q", named, got)
		}
	}
	if !linked && errors.Is(err, errSymlink) {
		t.Fatalf("%q has no link in its path but was refused: %v", named, err)
	}
}

// changesBesides lists every difference between the two snapshots other than
// the named path itself and the directories created to hold it. It also checks
// that a successful operation did what it was asked to.
func changesBesides(before, after map[string]string, named string, del bool, err error) []string {
	var diffs []string
	for p, v := range before {
		if p != named && after[p] != v {
			diffs = append(diffs, "changed "+p+": "+v+" -> "+after[p])
		}
	}
	for p, v := range after {
		if _, ok := before[p]; ok || p == named {
			continue
		}
		if !del && v == "dir" && strings.HasPrefix(named, p+"/") {
			continue
		}
		diffs = append(diffs, "created "+p+": "+v)
	}
	if err == nil {
		got, exists := after[named]
		if del && exists {
			diffs = append(diffs, "named path "+named+" still exists after a successful delete")
		}
		if !del && got != "file:new" {
			diffs = append(diffs, "named path "+named+" is "+got+" after a successful write")
		}
	}
	slices.Sort(diffs)
	return diffs
}

// fuzzSnapshot describes every entry under the root without following links.
func fuzzSnapshot(t *testing.T, bfs billy.Filesystem) map[string]string {
	t.Helper()

	out := map[string]string{}
	var walk func(dir string)
	walk = func(dir string) {
		infos, err := bfs.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", dir, err)
		}
		for _, info := range infos {
			p := path.Join(dir, info.Name())
			li, err := bfs.Lstat(p)
			if err != nil {
				t.Fatalf("lstat %s: %v", p, err)
			}
			switch {
			case li.Mode()&os.ModeSymlink != 0:
				target, _ := bfs.Readlink(p)
				out[p] = "link:" + target
			case li.IsDir():
				out[p] = "dir"
				walk(p)
			default:
				content, err := billyutil.ReadFile(bfs, p)
				if err != nil {
					t.Fatalf("read %s: %v", p, err)
				}
				out[p] = "file:" + string(content)
			}
		}
	}
	walk("")
	return out
}

// linkInPath reports whether any element of p, including the last, is a link.
func linkInPath(bfs billy.Filesystem, p string) bool {
	return anyElementIs(bfs, p, func(m os.FileMode) bool { return m&os.ModeSymlink != 0 }, true)
}

// regularFileInPath reports whether a parent element of p is a regular file.
func regularFileInPath(bfs billy.Filesystem, p string) bool {
	return anyElementIs(bfs, p, os.FileMode.IsRegular, false)
}

func anyElementIs(bfs billy.Filesystem, p string, match func(os.FileMode) bool, withLast bool) bool {
	elems := strings.Split(p, "/")
	if !withLast {
		elems = elems[:len(elems)-1]
	}
	current := ""
	for _, elem := range elems {
		current = path.Join(current, elem)
		info, err := bfs.Lstat(current)
		if err != nil {
			return false
		}
		if match(info.Mode()) {
			return true
		}
	}
	return false
}
