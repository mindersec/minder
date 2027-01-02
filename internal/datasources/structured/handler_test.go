// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package structured

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/stretchr/testify/require"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
)

func writeFSFile(t *testing.T, fs billy.Filesystem, path string, data []byte) {
	t.Helper()
	require.NoError(t, fs.MkdirAll(filepath.Dir(path), os.FileMode(0o755)))
	f, err := fs.Create(path)
	require.NoError(t, err)
	_, err = f.Write(data)
	require.NoError(t, err)
	require.NoError(t, f.Close())
}

func TestOpenFirstAlternative(t *testing.T) {
	t.Parallel()

	genFS := func(t *testing.T) billy.Filesystem {
		t.Helper()
		fs := memfs.New()
		writeFSFile(t, fs, "./test1.json", []byte("hello"))
		writeFSFile(t, fs, "/dir/test2.json", []byte("hello"))
		writeFSFile(t, fs, "dir2/test3.json", []byte("hello"))
		return fs
	}
	for _, tc := range []struct {
		name         string
		createFS     func(t *testing.T) billy.Filesystem
		mainPath     string
		alternatives []string
		expectedFile string
		mustErr      bool
	}{
		{
			name:         "mainpath",
			createFS:     genFS,
			mainPath:     "./test1.json",
			alternatives: []string{"dir/test2.json", "dir2/test.json"},
			expectedFile: "test1.json",
			mustErr:      false,
		},
		{
			name: "dir-must-be-ignored",
			createFS: func(t *testing.T) billy.Filesystem {
				t.Helper()
				fs := memfs.New()
				writeFSFile(t, fs, "./file.json", []byte("hello"))
				require.NoError(t, fs.MkdirAll("./dir", os.FileMode(0o755)))
				return fs
			},
			mainPath:     "./dir",
			alternatives: []string{"file.json"},
			expectedFile: "file.json",
			mustErr:      false,
		},
		{
			name:         "first-alternative",
			createFS:     genFS,
			mainPath:     "./non-existent",
			alternatives: []string{"dir/test2.json", "dir2/test.json"},
			expectedFile: "dir/test2.json",
			mustErr:      false,
		},
		{
			name:         "second-alternative",
			createFS:     genFS,
			mainPath:     "./non-existent2",
			alternatives: []string{"./non-existent", "dir2/test3.json"},
			expectedFile: "dir2/test3.json",
			mustErr:      false,
		},
		{
			name:         "no-main",
			createFS:     genFS,
			mainPath:     "",
			alternatives: []string{"dir2/test3.json"},
			expectedFile: "dir2/test3.json",
			mustErr:      false,
		},
		{
			name:         "no-valid-files",
			createFS:     genFS,
			mainPath:     "non-existing",
			alternatives: []string{"also-non-existing.txt"},
			expectedFile: "",
			mustErr:      true,
		},
		{
			name:         "no-inputs",
			createFS:     genFS,
			mainPath:     "",
			alternatives: []string{},
			expectedFile: "",
			mustErr:      true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fs := tc.createFS(t)
			f, err := openFirstAlternative(fs, tc.mainPath, tc.alternatives)
			if tc.mustErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.expectedFile, f.Name())
		})
	}
}

func TestParseFileAlternatives(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		main    string
		mustErr bool
	}{
		{"fn-success", "test1.json", false},
		{"fn-fails", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fs := memfs.New()
			writeFSFile(t, fs, "./test1.json", []byte("{ \"a\": \"b\"}"))
			res, err := parseFileAlternatives(fs, tc.main, []string{})
			if tc.mustErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, res)
		})
	}
}

func TestNew(t *testing.T) {
	t.Parallel()
	h, err := newHandlerFromDef(&minderv1.StructDataSource_Def{
		Path: &minderv1.StructDataSource_Def_Path{
			FileName: "test.txt",
		},
	})
	require.NoError(t, err)
	require.NotNil(t, h)

	_, err = newHandlerFromDef(nil)
	require.Error(t, err)
}

func TestCall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		ingest  func(t *testing.T) *interfaces.Ingested
		def     *minderv1.StructDataSource_Def
		mustErr bool
	}{
		{
			"success",
			func(t *testing.T) *interfaces.Ingested {
				t.Helper()
				fs := memfs.New()
				writeFSFile(t, fs, "./test1.json", []byte("{ \"a\": \"b\"}"))

				return &interfaces.Ingested{Fs: fs}
			},
			&minderv1.StructDataSource_Def{
				Path: &minderv1.StructDataSource_Def_Path{
					FileName: "test1.json",
				},
			},
			false,
		},
		{
			"no-datasource-context",
			func(t *testing.T) *interfaces.Ingested {
				t.Helper()
				return nil
			},
			&minderv1.StructDataSource_Def{},
			true,
		},
		{"ctx-no-fs",
			func(t *testing.T) *interfaces.Ingested {
				t.Helper()
				return &interfaces.Ingested{}
			},
			&minderv1.StructDataSource_Def{},
			true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ingest := tc.ingest(t)
			handler, err := newHandlerFromDef(tc.def)
			require.NoError(t, err)
			_, err = handler.Call(context.Background(), ingest, []string{})
			if tc.mustErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

// TOML text must decode as TOML, whether the extension says so or the file
// has none, never as the plain string YAML would make of it.
func TestParseFileTOML(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"config.toml", "config"} {
		fs := memfs.New()
		f, err := fs.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte("name = \"foo\"\nversion = \"1.0\"\n"))
		require.NoError(t, err)
		require.NoError(t, f.Close())

		for i := 0; i < 50; i++ {
			f, err := fs.Open(name)
			require.NoError(t, err)
			res, err := parseFile(f)
			require.NoError(t, err)
			require.Equal(t, map[string]any{"name": "foo", "version": "1.0"}, res, "%s iteration %d", name, i)
			require.NoError(t, f.Close())
		}
	}
}

type trackingFS struct {
	billy.Filesystem
	opened atomic.Int32
	closed atomic.Int32
}

func (fs *trackingFS) Open(filename string) (billy.File, error) {
	f, err := fs.Filesystem.Open(filename)
	if err != nil {
		return nil, err
	}
	fs.opened.Add(1)
	return &trackingFile{File: f, closed: &fs.closed}, nil
}

type trackingFile struct {
	billy.File
	closed *atomic.Int32
}

func (f *trackingFile) Close() error {
	f.closed.Add(1)
	return f.File.Close()
}

func TestParseFileAlternativesClosesOpenedFile(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		content string
		wantErr bool
	}{
		{
			name:    "valid json closes file",
			content: `{"key": "value"}`,
			wantErr: false,
		},
		{
			name:    "unparseable file still closes file",
			content: "[unclosed",
			wantErr: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			base := memfs.New()
			writeFSFile(t, base, "config.json", []byte(tc.content))
			tfs := &trackingFS{Filesystem: base}

			handler, err := newHandlerFromDef(&minderv1.StructDataSource_Def{
				Path: &minderv1.StructDataSource_Def_Path{
					FileName: "config.json",
				},
			})
			require.NoError(t, err)

			_, err = handler.Call(context.Background(), &interfaces.Ingested{Fs: tfs}, nil)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.Equal(t, int32(1), tfs.opened.Load())
			require.Equal(t, int32(1), tfs.closed.Load())
		})
	}
}
