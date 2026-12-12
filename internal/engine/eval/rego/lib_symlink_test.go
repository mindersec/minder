// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rego

import (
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
