// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package memboxfs provides a billy.Fs-compatible filesystem implementation
// which limits the maxiumum size of the in-memory filesystem.
package memboxfs

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	billy "github.com/go-git/go-billy/v5"
)

// LimitedFs provides a size-limited billy.Filesystem.  This is a struct, there's
// no constructor here. Note that LimitedFs is not thread-safe.
type LimitedFs struct {
	Fs            billy.Filesystem
	MaxFiles      int64
	TotalFileSize int64

	currentFiles int64
	currentSize  int64
}

// ErrNotImplemented is returned when a method is not implemented.
var ErrNotImplemented = fmt.Errorf("not implemented")

// ErrTooBig is returned when a file is too big.
var ErrTooBig = fmt.Errorf("file too big")

// ErrTooManyFiles is returned when there are too many files.
var ErrTooManyFiles = fmt.Errorf("too many files")

var _ billy.Filesystem = (*LimitedFs)(nil)

// reserveFiles counts count new filesystem entries against MaxFiles, which is
// the maximum number of entries allowed. Callers must release the reservation
// (subtract count from currentFiles) if creating the entries fails.
func (f *LimitedFs) reserveFiles(name string, count int64) error {
	if count <= 0 {
		return nil
	}
	if f.currentFiles >= f.MaxFiles || count > f.MaxFiles-f.currentFiles {
		return fmt.Errorf("%w: %s", ErrTooManyFiles, name)
	}
	f.currentFiles += count
	return nil
}

// reserveFile counts a single new filesystem entry against MaxFiles.
func (f *LimitedFs) reserveFile(name string) error {
	return f.reserveFiles(name, 1)
}

// missingDirs counts how many directory segments in filename do not exist yet
// on f.Fs. An existing non-directory returns ENOTDIR so backing filesystems
// such as memfs cannot create entries past it uncharged.
func (f *LimitedFs) missingDirs(filename string) (int64, error) {
	cleaned := filepath.Clean(filepath.FromSlash(filename))
	if cleaned == "." || cleaned == string(filepath.Separator) {
		return 0, nil
	}

	vol := filepath.VolumeName(cleaned)
	trimmed := strings.TrimLeft(strings.TrimPrefix(cleaned, vol), string(filepath.Separator))
	if trimmed == "" {
		return 0, nil
	}

	cur := ""
	if filepath.IsAbs(cleaned) {
		cur = vol + string(filepath.Separator)
	}

	var missing int64
	for _, part := range strings.Split(trimmed, string(filepath.Separator)) {
		if cur == "" {
			cur = part
		} else {
			cur = filepath.Join(cur, part)
		}
		if missing > 0 {
			missing++
			continue
		}
		info, err := f.Fs.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return 0, &fs.PathError{Op: "mkdir", Path: cur, Err: syscall.ENOTDIR}
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return 0, err
		}
		missing++
	}
	return missing, nil
}

// Chroot implements billy.Filesystem.
func (*LimitedFs) Chroot(_ string) (billy.Filesystem, error) {
	return nil, ErrNotImplemented
}

// Create implements billy.Filesystem.
func (f *LimitedFs) Create(filename string) (billy.File, error) {
	if err := f.reserveFile(filename); err != nil {
		return nil, err
	}
	file, err := f.Fs.Create(filename)
	if err != nil {
		f.currentFiles--
		return nil, err
	}
	return &fileWrapper{f: file, fs: f}, nil
}

// Join implements billy.Filesystem.
func (f *LimitedFs) Join(elem ...string) string {
	return f.Fs.Join(elem...)
}

// Lstat implements billy.Filesystem.
func (f *LimitedFs) Lstat(filename string) (fs.FileInfo, error) {
	return f.Fs.Lstat(filename)
}

// MkdirAll implements billy.Filesystem.
func (f *LimitedFs) MkdirAll(filename string, perm fs.FileMode) error {
	missing, err := f.missingDirs(filename)
	if err != nil {
		return err
	}
	if err := f.reserveFiles(filename, missing); err != nil {
		return err
	}
	if err := f.Fs.MkdirAll(filename, perm); err != nil {
		f.currentFiles -= missing
		return err
	}
	return nil
}

// Open implements billy.Filesystem.
func (f *LimitedFs) Open(filename string) (billy.File, error) {
	return f.Fs.Open(filename)
}

// OpenFile implements billy.Filesystem.
func (f *LimitedFs) OpenFile(filename string, flag int, perm fs.FileMode) (billy.File, error) {
	creating := flag&os.O_CREATE != 0
	if creating {
		if err := f.reserveFile(filename); err != nil {
			return nil, err
		}
	}
	file, err := f.Fs.OpenFile(filename, flag, perm)
	if err != nil {
		if creating {
			f.currentFiles--
		}
		return nil, err
	}
	return &fileWrapper{f: file, fs: f}, nil
}

// ReadDir implements billy.Filesystem.
func (f *LimitedFs) ReadDir(path string) ([]fs.FileInfo, error) {
	return f.Fs.ReadDir(path)
}

// Readlink implements billy.Filesystem.
func (f *LimitedFs) Readlink(link string) (string, error) {
	return f.Fs.Readlink(link)
}

// Remove implements billy.Filesystem.
func (f *LimitedFs) Remove(filename string) error {
	// TODO: should we decrement currentFiles here?  It's not clear if the underlying
	// fs will reclaim memory on Remove, so we are conservative.
	return f.Fs.Remove(filename)
}

// Rename implements billy.Filesystem.
func (f *LimitedFs) Rename(oldpath string, newpath string) error {
	return f.Fs.Rename(oldpath, newpath)
}

// Root implements billy.Filesystem.
func (f *LimitedFs) Root() string {
	return f.Fs.Root()
}

// Stat implements billy.Filesystem.
func (f *LimitedFs) Stat(filename string) (fs.FileInfo, error) {
	return f.Fs.Stat(filename)
}

// Symlink implements billy.Filesystem.
func (f *LimitedFs) Symlink(target string, link string) error {
	if err := f.reserveFile(link); err != nil {
		return err
	}
	if err := f.Fs.Symlink(target, link); err != nil {
		f.currentFiles--
		return err
	}
	return nil
}

// TempFile implements billy.Filesystem.
func (f *LimitedFs) TempFile(dir string, prefix string) (billy.File, error) {
	if err := f.reserveFile(dir + "/" + prefix); err != nil {
		return nil, err
	}
	file, err := f.Fs.TempFile(dir, prefix)
	if err != nil {
		f.currentFiles--
		return nil, err
	}
	return &fileWrapper{f: file, fs: f}, nil
}

type fileWrapper struct {
	f billy.File

	fs *LimitedFs
}

var _ billy.File = (*fileWrapper)(nil)

// Close implements billy.File.
func (f *fileWrapper) Close() error {
	return f.f.Close()
}

// Lock implements billy.File.
func (f *fileWrapper) Lock() error {
	return f.f.Lock()
}

// Name implements billy.File.
func (f *fileWrapper) Name() string {
	return f.f.Name()
}

// Read implements billy.File.
func (f *fileWrapper) Read(p []byte) (n int, err error) {
	return f.f.Read(p)
}

// ReadAt implements billy.File.
func (f *fileWrapper) ReadAt(p []byte, off int64) (n int, err error) {
	return f.f.ReadAt(p, off)
}

// Seek implements billy.File.
func (f *fileWrapper) Seek(offset int64, whence int) (int64, error) {
	return f.f.Seek(offset, whence)
}

// Truncate implements billy.File.
func (f *fileWrapper) Truncate(size int64) error {
	existingSize, err := f.fileSize()
	if err != nil {
		return err
	}

	growth := size - existingSize
	if growth+f.fs.currentSize > f.fs.TotalFileSize {
		return fmt.Errorf("%w: %s", ErrTooBig, f.Name())
	}

	f.fs.currentSize += growth
	return f.f.Truncate(size)
}

// Unlock implements billy.File.
func (f *fileWrapper) Unlock() error {
	return f.f.Unlock()
}

// Write implements billy.File.
func (f *fileWrapper) Write(p []byte) (n int, err error) {
	size, err := f.fileSize()
	if err != nil {
		return 0, err
	}
	offset, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return 0, err
	}

	growth := offset + int64(len(p)) - size
	if growth < 0 {
		growth = 0
	}
	if growth+f.fs.currentSize > f.fs.TotalFileSize {
		return 0, fmt.Errorf("%w: %s", ErrTooBig, f.Name())
	}

	f.fs.currentSize += growth
	return f.f.Write(p)
}

func (f *fileWrapper) fileSize() (int64, error) {
	fi, err := f.fs.Stat(f.Name())
	if err != nil {
		return 0, err
	}

	return fi.Size(), nil
}
