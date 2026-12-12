// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	billyutil "github.com/go-git/go-billy/v5/util"
	"github.com/stretchr/testify/require"
)

// newLinkedTestFs returns a filesystem with a regular file, a link to it and
// a link to its directory:
//
//	dir/real.txt
//	dir/link.txt -> real.txt
//	dirlink      -> dir
func newLinkedTestFs(t *testing.T) billy.Filesystem {
	t.Helper()

	mfs := memfs.New()
	require.NoError(t, billyutil.WriteFile(mfs, "dir/real.txt", []byte("real"), 0o644))
	require.NoError(t, mfs.Symlink("real.txt", "dir/link.txt"))
	require.NoError(t, mfs.Symlink("dir", "dirlink"))
	return mfs
}

func TestNoFollowFs(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		op      func(billy.Filesystem) error
		wantErr error
	}{
		{
			name: "open regular file",
			op: func(bfs billy.Filesystem) error {
				f, err := bfs.Open("dir/real.txt")
				if err == nil {
					return f.Close()
				}
				return err
			},
		},
		{
			name:    "open link",
			op:      func(bfs billy.Filesystem) error { _, err := bfs.Open("dir/link.txt"); return err },
			wantErr: errSymlink,
		},
		{
			name:    "open through linked directory",
			op:      func(bfs billy.Filesystem) error { _, err := bfs.Open("dirlink/real.txt"); return err },
			wantErr: errSymlink,
		},
		{
			name: "create through linked directory",
			op: func(bfs billy.Filesystem) error {
				_, err := bfs.OpenFile("dirlink/new.txt", os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
				return err
			},
			wantErr: errSymlink,
		},
		{
			name: "chmod regular file",
			op:   func(bfs billy.Filesystem) error { return bfs.(billy.Chmod).Chmod("dir/real.txt", 0o755) },
		},
		{
			name:    "chmod link",
			op:      func(bfs billy.Filesystem) error { return bfs.(billy.Chmod).Chmod("dir/link.txt", 0o755) },
			wantErr: errSymlink,
		},
		{
			name:    "chmod through linked directory",
			op:      func(bfs billy.Filesystem) error { return bfs.(billy.Chmod).Chmod("dirlink/real.txt", 0o755) },
			wantErr: errSymlink,
		},
		{
			name:    "stat link",
			op:      func(bfs billy.Filesystem) error { _, err := bfs.Stat("dir/link.txt"); return err },
			wantErr: errSymlink,
		},
		{
			name:    "mkdir under linked directory",
			op:      func(bfs billy.Filesystem) error { return bfs.MkdirAll("dirlink/sub", 0o755) },
			wantErr: errSymlink,
		},
		{
			name:    "read linked directory",
			op:      func(bfs billy.Filesystem) error { _, err := bfs.ReadDir("dirlink"); return err },
			wantErr: errSymlink,
		},
		{
			name: "lstat link",
			op: func(bfs billy.Filesystem) error {
				info, err := bfs.Lstat("dir/link.txt")
				if err == nil && info.Mode()&os.ModeSymlink == 0 {
					return fmt.Errorf("expected Lstat to describe the link, got mode %v", info.Mode())
				}
				return err
			},
		},
		{
			name:    "lstat through linked directory",
			op:      func(bfs billy.Filesystem) error { _, err := bfs.Lstat("dirlink/real.txt"); return err },
			wantErr: errSymlink,
		},
		{
			name:    "remove through linked directory",
			op:      func(bfs billy.Filesystem) error { return bfs.Remove("dirlink/real.txt") },
			wantErr: errSymlink,
		},
		{
			name:    "create outside the root",
			op:      func(bfs billy.Filesystem) error { _, err := bfs.Create("../escape.txt"); return err },
			wantErr: billy.ErrCrossedBoundary,
		},
		{
			name:    "create a link",
			op:      func(bfs billy.Filesystem) error { return bfs.Symlink("dir", "other") },
			wantErr: billy.ErrNotSupported,
		},
		{
			// yq's create_if_needed relies on ErrNotExist coming through.
			name:    "open missing file",
			op:      func(bfs billy.Filesystem) error { _, err := bfs.Open("missing/file.txt"); return err },
			wantErr: fs.ErrNotExist,
		},
		{
			name:    "chroot into linked directory",
			op:      func(bfs billy.Filesystem) error { _, err := bfs.Chroot("dirlink"); return err },
			wantErr: errSymlink,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mfs := newLinkedTestFs(t)
			err := tt.op(newNoFollowFs(mfs))
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
			} else {
				require.NoError(t, err)
			}

			// Nothing may change behind a link.
			content, err := billyutil.ReadFile(mfs, "dir/real.txt")
			require.NoError(t, err)
			require.Equal(t, "real", string(content))
			_, err = mfs.Lstat("dir/new.txt")
			require.ErrorIs(t, err, fs.ErrNotExist)
		})
	}
}

func TestNoFollowFs_RemoveLinkKeepsTarget(t *testing.T) {
	t.Parallel()

	mfs := newLinkedTestFs(t)
	require.NoError(t, newNoFollowFs(mfs).Remove("dir/link.txt"))

	_, err := mfs.Lstat("dir/link.txt")
	require.ErrorIs(t, err, fs.ErrNotExist)
	content, err := billyutil.ReadFile(mfs, "dir/real.txt")
	require.NoError(t, err)
	require.Equal(t, "real", string(content))
}

func TestNoFollowFs_ChrootStaysWrapped(t *testing.T) {
	t.Parallel()

	sub, err := newNoFollowFs(newLinkedTestFs(t)).Chroot("dir")
	require.NoError(t, err)
	_, err = sub.Open("link.txt")
	require.ErrorIs(t, err, errSymlink)
}

// recordingFs records every path that reaches the filesystem it wraps.
type recordingFs struct {
	billy.Filesystem
	paths   []string
	created []string
}

func (r *recordingFs) Create(filename string) (billy.File, error) {
	r.paths = append(r.paths, filename)
	r.created = append(r.created, filename)
	return r.Filesystem.Create(filename)
}

func (r *recordingFs) Lstat(filename string) (os.FileInfo, error) {
	r.paths = append(r.paths, filename)
	return r.Filesystem.Lstat(filename)
}

// Containment must not depend on the backend rejecting "..", as memfs and
// osfs happen to do: the path is refused before the backend sees it.
func TestNoFollowFs_RejectsPathsOutsideRoot(t *testing.T) {
	t.Parallel()

	for _, name := range []string{"../escape.txt", "dir/../../escape.txt", "/../escape.txt", ".."} {
		rec := &recordingFs{Filesystem: memfs.New()}
		_, err := newNoFollowFs(rec).Create(name)
		require.ErrorIs(t, err, billy.ErrCrossedBoundary, name)
		require.Empty(t, rec.paths, "%s reached the backend", name)
	}
}

// The backend gets the path that was checked, not the caller's spelling of it,
// so a backend that resolves ".." after a link can't reach a path the check
// never saw.
func TestNoFollowFs_PassesCheckedPathToBackend(t *testing.T) {
	t.Parallel()

	for name, want := range map[string]string{
		"a/link/../b.txt": "a/b.txt",
		"/a/b.txt":        "a/b.txt",
		"a//./b.txt":      "a/b.txt",
	} {
		rec := &recordingFs{Filesystem: memfs.New()}
		require.NoError(t, rec.MkdirAll("a/target", 0o755))
		require.NoError(t, rec.Symlink("target", "a/link"))

		f, err := newNoFollowFs(rec).Create(name)
		require.NoError(t, err, name)
		require.NoError(t, f.Close())
		require.Equal(t, []string{filepath.FromSlash(want)}, rec.created, name)
	}
}
