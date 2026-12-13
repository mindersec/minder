// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-billy/v5"
)

// errSymlink is returned when a path would be resolved through a symbolic link.
var errSymlink = errors.New("path traverses a symbolic link")

// noFollowFs is the view of the ingested worktree that modifications work on.
// It never resolves a symbolic link: any operation whose path goes through a
// link, including a link as the last element, fails with errSymlink, and paths
// that leave the root fail with billy.ErrCrossedBoundary. Lstat, Readlink,
// Remove and Rename act on a link itself and only check the parent elements.
//
// Following a link would read or write a file other than the one the
// modification names, and git would then stage the unchanged link instead of
// the edit. On a filesystem backed by a real directory, a link can also point
// outside the checkout.
type noFollowFs struct {
	billy.Filesystem
}

var _ billy.Filesystem = (*noFollowFs)(nil)
var _ billy.Chmod = (*noFollowFs)(nil)

func newNoFollowFs(bfs billy.Filesystem) billy.Filesystem {
	if nf, ok := bfs.(*noFollowFs); ok {
		return nf
	}
	return &noFollowFs{Filesystem: bfs}
}

// checkPath fails if name leaves the root or resolves a symbolic link. The
// last element is only checked when followLast is true. It returns the
// cleaned path it checked, which callers pass on to the wrapped filesystem so
// that the check and the operation always see the same path.
func (nf *noFollowFs) checkPath(op, name string, followLast bool) (string, error) {
	cleaned := filepath.Clean(strings.TrimLeft(filepath.FromSlash(name), string(filepath.Separator)))
	if cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", &fs.PathError{Op: op, Path: name, Err: billy.ErrCrossedBoundary}
	}
	if cleaned == "." {
		// The root itself: keep the caller's spelling, since some calls give
		// "" a meaning of its own (TempFile uses it for the default directory).
		return name, nil
	}

	elems := strings.Split(cleaned, string(filepath.Separator))
	if !followLast {
		elems = elems[:len(elems)-1]
	}

	// Walk down from the root, so that no Lstat below goes through an
	// element that has not been checked yet.
	current := ""
	for _, elem := range elems {
		current = filepath.Join(current, elem)
		info, err := nf.Filesystem.Lstat(current)
		if err != nil {
			// A missing element can't be a link, and nothing below it exists.
			// Other errors are left for the operation itself to report.
			return cleaned, nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", &fs.PathError{Op: op, Path: name, Err: fmt.Errorf("%w: %s", errSymlink, filepath.ToSlash(current))}
		}
	}
	return cleaned, nil
}

// Create implements billy.Basic.
func (nf *noFollowFs) Create(filename string) (billy.File, error) {
	cleaned, err := nf.checkPath("open", filename, true)
	if err != nil {
		return nil, err
	}
	return nf.Filesystem.Create(cleaned)
}

// Open implements billy.Basic.
func (nf *noFollowFs) Open(filename string) (billy.File, error) {
	cleaned, err := nf.checkPath("open", filename, true)
	if err != nil {
		return nil, err
	}
	return nf.Filesystem.Open(cleaned)
}

// OpenFile implements billy.Basic.
func (nf *noFollowFs) OpenFile(filename string, flag int, perm os.FileMode) (billy.File, error) {
	cleaned, err := nf.checkPath("open", filename, true)
	if err != nil {
		return nil, err
	}
	return nf.Filesystem.OpenFile(cleaned, flag, perm)
}

// Chmod implements billy.Chmod. Like OpenFile, it never resolves a link:
// chmod follows a link to its target, so the last element is checked too.
func (nf *noFollowFs) Chmod(name string, mode os.FileMode) error {
	cleaned, err := nf.checkPath("chmod", name, true)
	if err != nil {
		return err
	}
	ch, ok := nf.Filesystem.(billy.Chmod)
	if !ok {
		return &fs.PathError{Op: "chmod", Path: name, Err: billy.ErrNotSupported}
	}
	return ch.Chmod(cleaned, mode)
}

// Stat implements billy.Basic.
func (nf *noFollowFs) Stat(filename string) (os.FileInfo, error) {
	cleaned, err := nf.checkPath("stat", filename, true)
	if err != nil {
		return nil, err
	}
	return nf.Filesystem.Stat(cleaned)
}

// Rename implements billy.Basic.
func (nf *noFollowFs) Rename(oldpath, newpath string) error {
	cleanedOld, err := nf.checkPath("rename", oldpath, false)
	if err != nil {
		return err
	}
	cleanedNew, err := nf.checkPath("rename", newpath, false)
	if err != nil {
		return err
	}
	return nf.Filesystem.Rename(cleanedOld, cleanedNew)
}

// Remove implements billy.Basic. Removing a link removes the link itself.
func (nf *noFollowFs) Remove(filename string) error {
	cleaned, err := nf.checkPath("remove", filename, false)
	if err != nil {
		return err
	}
	return nf.Filesystem.Remove(cleaned)
}

// TempFile implements billy.TempFile.
func (nf *noFollowFs) TempFile(dir, prefix string) (billy.File, error) {
	cleaned, err := nf.checkPath("open", dir, true)
	if err != nil {
		return nil, err
	}
	return nf.Filesystem.TempFile(cleaned, prefix)
}

// ReadDir implements billy.Dir.
func (nf *noFollowFs) ReadDir(path string) ([]os.FileInfo, error) {
	cleaned, err := nf.checkPath("readdir", path, true)
	if err != nil {
		return nil, err
	}
	return nf.Filesystem.ReadDir(cleaned)
}

// MkdirAll implements billy.Dir.
func (nf *noFollowFs) MkdirAll(filename string, perm os.FileMode) error {
	cleaned, err := nf.checkPath("mkdir", filename, true)
	if err != nil {
		return err
	}
	return nf.Filesystem.MkdirAll(cleaned, perm)
}

// Lstat implements billy.Symlink.
func (nf *noFollowFs) Lstat(filename string) (os.FileInfo, error) {
	cleaned, err := nf.checkPath("lstat", filename, false)
	if err != nil {
		return nil, err
	}
	return nf.Filesystem.Lstat(cleaned)
}

// Symlink implements billy.Symlink. Modifications never create links.
func (*noFollowFs) Symlink(_, link string) error {
	return &fs.PathError{Op: "symlink", Path: link, Err: billy.ErrNotSupported}
}

// Readlink implements billy.Symlink.
func (nf *noFollowFs) Readlink(link string) (string, error) {
	cleaned, err := nf.checkPath("readlink", link, false)
	if err != nil {
		return "", err
	}
	return nf.Filesystem.Readlink(cleaned)
}

// Chroot implements billy.Chroot.
func (nf *noFollowFs) Chroot(path string) (billy.Filesystem, error) {
	cleaned, err := nf.checkPath("chroot", path, true)
	if err != nil {
		return nil, err
	}
	sub, err := nf.Filesystem.Chroot(cleaned)
	if err != nil {
		return nil, err
	}
	return newNoFollowFs(sub), nil
}
