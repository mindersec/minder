// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rego

import (
	"path/filepath"
	"testing"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/rego"
	"github.com/stretchr/testify/require"
)

// A symlink loop stops after maxSymlinkHops with an error, rather than
// following the links forever. The builtin is called directly so the test
// checks that error, not one from evaluating a policy.
func TestFileLsSymlinkLoop(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	require.NoError(t, fs.MkdirAll("docs", 0755))
	require.NoError(t, fs.Symlink("loop-b", "docs/loop-a"))
	require.NoError(t, fs.Symlink("loop-a", "docs/loop-b"))

	_, err := fsLs(fs)(rego.BuiltinContext{}, ast.StringTerm("docs/loop-a"))
	require.ErrorContains(t, err, "too many levels of symbolic links")
}

// file.walk follows a symlink given as its start path, as file.ls does.
func TestFileWalkSymlinkedRoot(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	require.NoError(t, fs.MkdirAll("shared/nested", 0755))
	for _, name := range []string{"shared/a.yml", "shared/nested/b.yml"} {
		f, err := fs.Create(name)
		require.NoError(t, err)
		require.NoError(t, f.Close())
	}
	require.NoError(t, fs.MkdirAll(".github", 0755))
	require.NoError(t, fs.Symlink("../shared", ".github/workflows"))
	require.NoError(t, fs.Symlink("shared/a.yml", "a.yml"))
	require.NoError(t, fs.Symlink("../outside", "escape"))

	files := func(paths ...string) *ast.Term {
		terms := make([]*ast.Term, len(paths))
		for i, p := range paths {
			terms[i] = ast.StringTerm(filepath.FromSlash(p))
		}
		return ast.ArrayTerm(terms...)
	}
	tests := []struct {
		path string
		want *ast.Term
	}{
		{".github/workflows", files("shared/a.yml", "shared/nested/b.yml")},
		{"a.yml", files("shared/a.yml")},
		{"escape", ast.NullTerm()},
	}
	for _, tt := range tests {
		got, err := fsWalk(fs)(rego.BuiltinContext{}, ast.StringTerm(tt.path))
		require.NoError(t, err, tt.path)
		require.Equal(t, tt.want.String(), got.String(), tt.path)
	}
}
