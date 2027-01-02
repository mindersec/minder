// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rego_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"testing"
	"time"

	memfs "github.com/go-git/go-billy/v5/memfs"
	billyutil "github.com/go-git/go-billy/v5/util"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/engine/eval/rego"
	"github.com/mindersec/minder/internal/engine/options"
	"github.com/mindersec/minder/internal/providers/git/memboxfs"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	engerrors "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/flags"
)

func TestFileExistsWithExistingFile(t *testing.T) {
	t.Parallel()

	fs := memfs.New()

	// Create a file
	_, err := fs.Create("foo")
	require.NoError(t, err, "could not create file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	file.exists("foo")
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	// Matches
	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileExistsInBase(t *testing.T) {
	t.Parallel()
	fs := memfs.New()

	_, err := fs.Create("foo")
	require.NoError(t, err, "could not create file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	base_file.exists("foo")
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	// Matches
	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		BaseFs: fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileExistsWithNonExistentFile(t *testing.T) {
	t.Parallel()

	fs := memfs.New()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	file.exists("unexistent")
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "could not evaluate")
}

func TestFileReadWithContentsMatching(t *testing.T) {
	t.Parallel()

	fs := memfs.New()

	// Create a file
	f, err := fs.Create("foo")
	require.NoError(t, err, "could not create file")

	_, err = f.Write([]byte("bar"))
	require.NoError(t, err, "could not write to file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	contents := file.read("foo")
	contents == "bar"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileReadWithContentsNotMatching(t *testing.T) {
	t.Parallel()

	fs := memfs.New()

	// Create a file
	f, err := fs.Create("foo")
	require.NoError(t, err, "could not create file")

	_, err = f.Write([]byte("baz"))
	require.NoError(t, err, "could not write to file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	contents := file.read("foo")
	contents == "bar"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.ErrorIs(t, err, interfaces.ErrEvaluationFailed, "could not evaluate")
}

func TestFileLsWithUnexistentFile(t *testing.T) {
	t.Parallel()

	fs := memfs.New()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	files := file.ls("unexistent")
	is_null(files)
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileLsWithEmptyDirectory(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	err := fs.MkdirAll("foo", 0755)
	require.NoError(t, err, "could not create directory")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	files := file.ls("foo")
	count(files) == 0
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileLsWithSingleFile(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	err := fs.MkdirAll("foo", 0755)
	require.NoError(t, err, "could not create directory")

	// Create a file
	_, err = fs.Create("foo/bar")
	require.NoError(t, err, "could not create file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	files := file.ls("foo")
	count(files) == 1
	files[0] == "foo/bar"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileLsWithSingleFileDirect(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	err := fs.MkdirAll("foo", 0755)
	require.NoError(t, err, "could not create directory")

	// Create a file
	_, err = fs.Create("foo/bar")
	require.NoError(t, err, "could not create file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	files := file.ls("foo/bar")
	count(files) == 1
	files[0] == "foo/bar"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileLsWithMultipleFiles(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	err := fs.MkdirAll("foo", 0755)
	require.NoError(t, err, "could not create directory")

	// Create a files
	_, err = fs.Create("foo/bar")
	require.NoError(t, err, "could not create file")
	_, err = fs.Create("foo/baz")
	require.NoError(t, err, "could not create file")
	_, err = fs.Create("foo/bat")
	require.NoError(t, err, "could not create file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	files := file.ls("foo")
	count(files) == 3
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileLsWithSimpleSymlink(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	err := fs.MkdirAll("foo", 0755)
	require.NoError(t, err, "could not create directory")

	// Create a files
	_, err = fs.Create("foo/bar")
	require.NoError(t, err, "could not create file")
	_, err = fs.Create("foo/baz")
	require.NoError(t, err, "could not create file")
	_, err = fs.Create("foo/bat")
	require.NoError(t, err, "could not create file")

	err = fs.Symlink("foo", "beer")
	require.NoError(t, err, "could not create symlink")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	files := file.ls("beer")
	count(files) == 3
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileLsWithSymlinkToDir(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	err := fs.MkdirAll("foo", 0755)
	require.NoError(t, err, "could not create directory")

	// Create a files
	_, err = fs.Create("foo/bar")
	require.NoError(t, err, "could not create file")
	// The target is relative to the link's directory, as git stores it.
	err = fs.Symlink("bar", "foo/baz")
	require.NoError(t, err, "could not create file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	files := file.ls("foo/baz")
	count(files) == 1
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

// Git stores a symlink's target relative to the directory holding the link,
// and go-git checks it out that way, so file.ls must resolve it from there.
func TestFileLsResolvesSymlinksFromTheirDirectory(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	require.NoError(t, fs.MkdirAll("docs/sub", 0755))
	require.NoError(t, fs.MkdirAll(".github", 0755))
	// etc/passwd is inside the clone, where an escaping link must not land.
	require.NoError(t, fs.MkdirAll("etc", 0755))
	for _, f := range []string{"docs/target.md", "docs/sub/a.txt", "etc/passwd"} {
		_, err := fs.Create(f)
		require.NoError(t, err, "could not create file")
	}
	for link, target := range map[string]string{
		"docs/link.md":  "target.md",
		"docs/subdir":   "sub",
		"docs/chain.md": "link.md",
		".github/docs":  "../docs",
		"docs/outside":  "../../etc/passwd",
		"docs/absolute": "/etc/passwd",
		"docs/loop-a":   "loop-b",
		"docs/loop-b":   "loop-a",
	} {
		require.NoError(t, fs.Symlink(target, link), "could not create symlink")
	}

	tests := []struct {
		name string
		path string
		want string
	}{
		{name: "link to a file in the same directory", path: "docs/link.md", want: `["docs/target.md"]`},
		{name: "link to a directory in the same directory", path: "docs/subdir", want: `["docs/sub/a.txt"]`},
		{name: "link to a link", path: "docs/chain.md", want: `["docs/target.md"]`},
		{name: "link to a parent directory's sibling", path: ".github/docs",
			want: `["docs/absolute", "docs/chain.md", "docs/link.md", "docs/loop-a", "docs/loop-b", ` +
				`"docs/outside", "docs/sub", "docs/subdir", "docs/target.md"]`},
		{name: "link out of the repository", path: "docs/outside", want: `null`},
		{name: "link out of the repository, path with ./", path: "./docs/outside", want: `null`},
		{name: "link out of the repository, path with a leading slash", path: "/docs/outside", want: `null`},
		{name: "absolute link", path: "docs/absolute", want: `null`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e, err := rego.NewRegoEvaluator(
				&minderv1.RuleType_Definition_Eval_Rego{
					Type: rego.DenyByDefaultEvaluationType.String(),
					Def: fmt.Sprintf(`package minder

import rego.v1

default allow := false

allow if {
	file.ls(%q) == %s
}
`, tt.path, tt.want),
				},
			)
			require.NoError(t, err, "could not create evaluator")

			_, err = e.Eval(context.Background(), map[string]any{}, nil, nil, &interfaces.Ingested{
				Object: nil,
				Fs:     fs,
			})
			require.NoError(t, err, "file.ls(%q) did not return %s", tt.path, tt.want)
		})
	}
}

func TestFileBuiltinsAcceptDotPathsInGitWorktree(t *testing.T) {
	t.Parallel()

	// The git ingester hands rules go-git's worktree filesystem, which,
	// unlike a bare memfs, refuses paths with "." or ".." components. On the
	// server it wraps a LimitedFs, which has no Chroot.
	base := &memboxfs.LimitedFs{Fs: memfs.New(), MaxFiles: 100, TotalFileSize: 1 << 20}
	for f, content := range map[string]string{
		"README.md":                   "",
		"go.mod":                      "module example.com/m\n\nrequire github.com/google/uuid v1.6.0\n",
		".github/workflows/build.yml": buildWorkflow,
		".github/workflows/test.yml":  "",
	} {
		require.NoError(t, billyutil.WriteFile(base, f, []byte(content), 0o644), "could not create file")
	}
	repo, err := git.Init(memory.NewStorage(), base)
	require.NoError(t, err, "could not init repository")
	wt, err := repo.Worktree()
	require.NoError(t, err, "could not get worktree")

	tests := []struct {
		name string
		expr string
	}{
		{name: "file.ls on a directory", expr: `file.ls("./.github/workflows") == [".github/workflows/build.yml", ".github/workflows/test.yml"]`},
		{name: "file.ls on a file", expr: `file.ls("./README.md") == ["README.md"]`},
		{name: "file.ls_glob", expr: `count(file.ls_glob("./.github/workflows/*.yml")) == 2`},
		{name: "file.walk", expr: `count(file.walk("./.github")) == 2`},
		{name: "file.archive", expr: `file.archive(["./.github"]) != ""`},
		{name: "github_workflow.ls_actions", expr: `github_workflow.ls_actions("./.github/workflows") == {"actions/checkout", "actions/setup-go"}`},
		{name: "file.deps on the root", expr: `"github.com/google/uuid" in {n.name | some n in file.deps("./").node_list.nodes}`},
		{name: "file.deps on a file", expr: `"github.com/google/uuid" in {n.name | some n in file.deps("./go.mod").node_list.nodes}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			e, err := rego.NewRegoEvaluator(
				&minderv1.RuleType_Definition_Eval_Rego{
					Type: rego.DenyByDefaultEvaluationType.String(),
					Def: fmt.Sprintf(`package minder

import rego.v1

default allow := false

allow if {
	%s
}
`, tt.expr),
				},
			)
			require.NoError(t, err, "could not create evaluator")

			_, err = e.Eval(context.Background(), map[string]any{}, nil, nil, &interfaces.Ingested{
				Object: nil,
				Fs:     wt.Filesystem,
			})
			require.NoError(t, err, "%s did not hold", tt.expr)
		})
	}
}

const (
	buildWorkflow = `
on:
  workflow_call:
jobs:
  build:
    name: Verify build
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4 # v3.5.0
      - name: Extract version of Go to use
        run: echo "GOVERSION=$(sed -n 's/^go \([0-9.]*\)/\1/p' go.mod)" >> $GITHUB_ENV
      - uses: actions/setup-go@v4 # v4.0.0
        with:
          go-version-file: 'go.mod'
      - name: build
        run: make build
`

	// checkout is missing from this workflow on purpose - I (jakub) wanted
	// to test that the actions are merged together
	testWorkflow = `
on:
  workflow_call:
jobs:
  test:
    name: Unit testing
    runs-on: ubuntu-latest
    steps:
      # Install Go on the VM running the action.
      - name: Set up Go
        uses: actions/setup-go@v4
        with:
          go-version-file: 'go.mod'

      - name: Set up helm (test dependency)
        uses: azure/setup-helm@v3

      # Install gotestfmt on the VM running the action.
      - name: Set up gotestfmt
        uses: GoTestTools/gotestfmt-action@v2
        with:
          token: ${{ secrets.GITHUB_TOKEN }}

      # copy config file into place
      - name: Copy config file
        run: cp config/config.yaml.example ./config.yaml

      # Run the tests
      - name: Run tests
        run: make test
`
)

func TestListGithubActionsDirectory(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	err := fs.MkdirAll("workflows", 0755)
	require.NoError(t, err, "could not create directory")

	buildFile, err := fs.Create("workflows/build.yml")
	require.NoError(t, err, "could not create build file")
	_, err = buildFile.Write([]byte(buildWorkflow))
	require.NoError(t, err, "could not write to build file")

	testFile, err := fs.Create("workflows/test.yml")
	require.NoError(t, err, "could not create test file")
	_, err = testFile.Write([]byte(testWorkflow))
	require.NoError(t, err, "could not write to test file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	actions := github_workflow.ls_actions("workflows")
	expected_set = {"actions/checkout", "actions/setup-go", "GoTestTools/gotestfmt-action", "azure/setup-helm"}
	actions == expected_set
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestListGithubActionsFile(t *testing.T) {
	t.Parallel()

	fs := memfs.New()

	buildFile, err := fs.Create("build.yml")
	require.NoError(t, err, "could not create build file")
	_, err = buildFile.Write([]byte(buildWorkflow))
	require.NoError(t, err, "could not write to build file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	actions := github_workflow.ls_actions("build.yml")
	expected_set = {"actions/checkout", "actions/setup-go"}
	actions == expected_set
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestListYamlUsingLSGlob(t *testing.T) {
	t.Parallel()

	fs := memfs.New()

	require.NoError(t, fs.MkdirAll(".github", 0755))

	_, err := fs.Create(".github/dependabot.yaml")
	require.NoError(t, err, "could not create dependabot file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	files := file.ls_glob(".github/dependabot.y*ml")
	count(files) == 1
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestListYamlsUsingLSGlob(t *testing.T) {
	t.Parallel()

	fs := memfs.New()

	require.NoError(t, fs.MkdirAll(".github", 0755))
	require.NoError(t, fs.MkdirAll(".github/workflows", 0755))

	_, err := fs.Create(".github/workflows/security.yaml")
	require.NoError(t, err, "could not create sec workflow file")

	_, err = fs.Create(".github/workflows/build.yml")
	require.NoError(t, err, "could not create build workflow file")

	_, err = fs.Create(".github/workflows/release.yaml")
	require.NoError(t, err, "could not create release workflow file")

	// non-matching file
	_, err = fs.Create(".github/workflows/README.md")
	require.NoError(t, err, "could not create README file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	files := file.ls_glob(".github/workflows/*.y*ml")
	count(files) == 3
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestHTTPTypeWithTextFile(t *testing.T) {
	t.Parallel()

	fs := memfs.New()

	txtfile, err := fs.Create("textfile")
	require.NoError(t, err, "could not create sec workflow file")

	_, err = txtfile.Write([]byte("foo"))
	require.NoError(t, err, "could not write to file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	htype := file.http_type("textfile")
	htype == "text/plain; charset=utf-8"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestHTTPTypeWithBinaryFile(t *testing.T) {
	t.Parallel()

	fs := memfs.New()

	binfile, err := fs.Create("binfile")
	require.NoError(t, err, "could not create sec workflow file")

	// write binary file
	_, err = binfile.Write([]byte{0x00, 0x01, 0x02, 0x03})
	require.NoError(t, err, "could not write to file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	htype := file.http_type("binfile")
	htype == "application/octet-stream"
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileWalk(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	require.NoError(t, fs.MkdirAll("foo", 0755), "could not create directory")
	require.NoError(t, fs.MkdirAll("bar", 0755), "could not create directory")

	// Create a files
	_, err := fs.Create("foo/bar")
	require.NoError(t, err, "could not create file")
	_, err = fs.Create("foo/baz")
	require.NoError(t, err, "could not create file")
	_, err = fs.Create("foo/bat")
	require.NoError(t, err, "could not create file")

	_, err = fs.Create("bar/bar")
	require.NoError(t, err, "could not create file")
	_, err = fs.Create("bar/baz")
	require.NoError(t, err, "could not create file")

	_, err = fs.Create("beer")
	require.NoError(t, err, "could not create file")
	_, err = fs.Create("hmmm")
	require.NoError(t, err, "could not create file")

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `package minder

import rego.v1

default allow := false

allow if {
	files := file.walk(".")
	count(files) == 7
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	emptyPol := map[string]any{}

	_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileArchive(t *testing.T) {
	t.Parallel()
	fs := memfs.New()
	require.NoError(t, fs.MkdirAll("foo", 0755), "could not create directory")
	require.NoError(t, fs.MkdirAll("bar", 0755), "could not create directory")

	require.NoError(t, billyutil.WriteFile(fs, "foo/bar", []byte("bar"), 0644))
	require.NoError(t, billyutil.WriteFile(fs, "foo/baz", []byte("bar"), 0644))
	require.NoError(t, billyutil.WriteFile(fs, "file.txt", []byte("words"), 0644))
	require.NoError(t, billyutil.WriteFile(fs, "README", []byte("docs"), 0644))

	// N.B. This was constructed by examining the output of the tarball, and
	// and verifying by untarring the data with `cat file | tar -tzvf -`
	// This was created with `echo "$EXPECTED" | base64 --decode | xxd -i`
	expectedTarball := []byte{
		0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xff, 0xec, 0x93,
		0x4d, 0x0a, 0xc2, 0x40, 0x0c, 0x85, 0x73, 0x94, 0x9e, 0x40, 0x5f, 0x71,
		0x7e, 0xce, 0x53, 0xd1, 0x82, 0x20, 0x0c, 0x4c, 0x47, 0x14, 0x4f, 0x2f,
		0xb5, 0x06, 0xa1, 0xea, 0x46, 0x8c, 0x0e, 0xf8, 0xbe, 0x2c, 0xd2, 0x97,
		0x45, 0x5b, 0x12, 0xbe, 0x3e, 0x25, 0xb1, 0x06, 0x00, 0xa2, 0xf7, 0x82,
		0x89, 0x79, 0x7f, 0xf2, 0x1c, 0x63, 0xdb, 0x4a, 0xe3, 0xf5, 0x05, 0x96,
		0x1c, 0x86, 0xd2, 0x65, 0x01, 0x34, 0xbf, 0xcb, 0xfd, 0xe7, 0xaf, 0xa5,
		0xe3, 0xda, 0xe9, 0x53, 0x5a, 0xae, 0xbb, 0xac, 0xd1, 0x84, 0x71, 0x1f,
		0xc1, 0xb9, 0x87, 0x15, 0xdd, 0x3a, 0x80, 0x95, 0xce, 0xc6, 0x12, 0xb4,
		0x70, 0x1e, 0xd2, 0xe0, 0x43, 0xdf, 0xe7, 0xfd, 0x5f, 0xdf, 0xdf, 0xfa,
		0xf6, 0xa4, 0x6e, 0x26, 0xff, 0xcf, 0x1a, 0xab, 0xf1, 0x3f, 0xd0, 0x7f,
		0xfa, 0x4f, 0xff, 0xed, 0xfd, 0xdf, 0xed, 0xb7, 0x8b, 0x72, 0x2a, 0x9a,
		0x7f, 0xe3, 0xbf, 0x9f, 0xfb, 0x1f, 0xe8, 0xff, 0x77, 0xfc, 0x3f, 0xa6,
		0xbc, 0x19, 0x34, 0x10, 0x42, 0x08, 0xf9, 0x1b, 0x2e, 0x03, 0x00, 0xcb,
		0xb8, 0xd0, 0x3b, 0x00, 0x12, 0x00, 0x00,
	}

	featureClient := &flags.FakeClient{}
	featureClient.Data = map[string]any{"tar_gz_functions": true}
	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

tarball := file.archive(["foo", "file.txt"])
encoded := base64.encode(tarball)
expectedTar := base64.decode(input.profile.expected)
violations contains {"msg": sprintf("Expected: %s", [input.profile.expected])} if tarball != expectedTar
violations contains {"msg": sprintf("Got     : %s", [encoded])} if tarball != expectedTar
`,
		},
		options.WithFlagsClient(featureClient),
	)
	require.NoError(t, err, "could not create evaluator")

	policy := map[string]any{
		// Encode to string in Go, to force checking that Go & Rego perform the same encoding
		"expected": base64.StdEncoding.EncodeToString(expectedTarball),
	}

	_, err = e.Eval(context.Background(), policy, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     fs,
	})
	require.NoError(t, err, "could not evaluate")
}

func TestFileArchiveWorktree(t *testing.T) {
	t.Parallel()

	// Wrap a memfs in LimitedFs and go-git's worktree filesystem, matching what
	// the git ingester provides. Writing docs/package.json without MkdirAll
	// leaves the implicit docs directory with mode 0644 in memfs, and the .git
	// entry causes go-git's worktree filesystem to fail on Lstat(".git").
	base := &memboxfs.LimitedFs{Fs: memfs.New(), MaxFiles: 100, TotalFileSize: 1 << 20}
	require.NoError(t, billyutil.WriteFile(base, ".git/HEAD", []byte("ref: refs/heads/main\n"), 0o644))
	require.NoError(t, billyutil.WriteFile(base, "docs/package.json", []byte(`{"name":"demo"}`), 0o644))
	require.NoError(t, base.Symlink("docs/package.json", "package.json"))

	repo, err := git.Init(memory.NewStorage(), base)
	require.NoError(t, err, "could not init repository")
	wt, err := repo.Worktree()
	require.NoError(t, err, "could not get worktree")

	featureClient := &flags.FakeClient{}
	featureClient.Data = map[string]any{"tar_gz_functions": true}
	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.ConstraintsEvaluationType.String(),
			Def: `package minder

import rego.v1

output := base64.encode(file.archive(["."]))
violations contains {"msg": "capture"}
`,
		},
		options.WithFlagsClient(featureClient),
	)
	require.NoError(t, err, "could not create evaluator")

	res, err := e.Eval(context.Background(), map[string]any{}, nil, nil, &interfaces.Ingested{
		Object: nil,
		Fs:     wt.Filesystem,
	})
	require.ErrorContains(t, err, "capture")
	require.NotNil(t, res)

	encoded, ok := res.Output.(string)
	require.True(t, ok, "expected base64 string output")
	rawTarGz, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err, "could not decode base64 archive")

	gzReader, err := gzip.NewReader(bytes.NewReader(rawTarGz))
	require.NoError(t, err, "could not open gzip stream")
	defer gzReader.Close()

	tarReader := tar.NewReader(gzReader)
	type tarEntry struct {
		hdr  *tar.Header
		body string
	}
	entries := make(map[string]tarEntry)
	for {
		hdr, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		require.NoError(t, err, "could not read tar header")
		var body bytes.Buffer
		if hdr.Typeflag == tar.TypeReg {
			_, err = io.Copy(&body, tarReader)
			require.NoError(t, err, "could not read tar entry body")
		}
		entries[filepath.ToSlash(hdr.Name)] = tarEntry{hdr: hdr, body: body.String()}
	}

	require.NotContains(t, entries, ".git")
	require.NotContains(t, entries, ".git/HEAD")

	docsDir, ok := entries["docs"]
	require.True(t, ok, "expected docs directory in archive")
	require.Equal(t, byte(tar.TypeDir), docsDir.hdr.Typeflag)
	require.Equal(t, int64(0o755), docsDir.hdr.Mode)

	pkgFile, ok := entries["docs/package.json"]
	require.True(t, ok, "expected docs/package.json in archive")
	require.Equal(t, byte(tar.TypeReg), pkgFile.hdr.Typeflag)
	require.Equal(t, `{"name":"demo"}`, pkgFile.body)

	pkgLink, ok := entries["package.json"]
	require.True(t, ok, "expected package.json symlink in archive")
	require.Equal(t, byte(tar.TypeSymlink), pkgLink.hdr.Typeflag)
	require.Equal(t, "docs/package.json", pkgLink.hdr.Linkname)
}

func TestJQIsTrue(t *testing.T) {
	t.Parallel()

	scenario := []struct {
		name    string
		yaml    string
		matches bool
	}{
		{
			name: "match a string",
			yaml: `
on:
  pull_request_target
`,
			matches: true,
		},
		{
			name: "don't match a different string",
			yaml: `
on:
  push
`,
			matches: false,
		},
		{
			name: "match an array",
			yaml: `
on:
  - pull_request_target
`,
			matches: true,
		},
		{
			name: "don't match an array without pull_request_target",
			yaml: `
on:
  - push
`,
			matches: false,
		},
		{
			name: "match an array with multiple elements",
			yaml: `
on:
  - pull_request_target
  - push
`,
			matches: true,
		},
		{
			name: "don't match an array with multiple elements without pull_request_target",
			yaml: `
on:
  - push
  - workflow_dispatch
`,
			matches: false,
		},
		{
			name: "match an object",
			yaml: `
on:
  pull_request_target:
    types: [opened, synchronize]
`,
			matches: true,
		},
		{
			name: "don't match an object without pull_request_target",
			yaml: `
on:
  push:
    branches: [main]
`,
			matches: false,
		},
		{
			name: "match a complex object",
			yaml: `
on:
  push:
    branches: [master]
  pull_request_target:
    types: [opened, synchronize]
`,
			matches: true,
		},
		{
			name: "don't match a complex object without pull_request_target",
			yaml: `
on:
  push:
    branches: [master]
  workflow_dispatch:
    inputs:
      logLevel:
        description: 'Log level'
        required: true
        default: 'warning'
`,
			matches: false,
		},
	}

	for _, s := range scenario {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()

			const jqQuery = `.on | (type == "string" and . == "pull_request_target") or (type == "object" and has("pull_request_target")) or (type == "array" and any(.[]; . == "pull_request_target"))`

			fs := memfs.New()

			// Create a unique file name for each test
			workflowFile := fmt.Sprintf("workflow_%d.yaml", time.Now().UnixNano())
			f, err := fs.Create(workflowFile)
			require.NoError(t, err, "could not create file in memfs")

			_, err = f.Write([]byte(s.yaml))
			require.NoError(t, err, "could not write to file in memfs")
			err = f.Close()
			require.NoError(t, err, "could not close file in memfs")

			regoCode := fmt.Sprintf(`
package minder

import rego.v1

default allow := false

allow if {
	workflowstr := file.read("%s")
	parsed := parse_yaml(workflowstr)
	jq.is_true(parsed, %q)
}`, workflowFile, jqQuery)

			e, err := rego.NewRegoEvaluator(
				&minderv1.RuleType_Definition_Eval_Rego{
					Type: rego.DenyByDefaultEvaluationType.String(),
					Def:  regoCode,
				},
			)
			require.NoError(t, err, "could not create evaluator")

			emptyPol := map[string]any{}

			var evalErr *engerrors.EvaluationError
			_, err = e.Eval(context.Background(), emptyPol, nil, nil, &interfaces.Ingested{
				Object: nil,
				Fs:     fs,
			})
			if s.matches {
				require.NoError(t, err, "expected the policy to be allowed")
			} else if !errors.As(err, &evalErr) {
				t.Fatalf("expected the policy to be denied by default, got: %v", err)
			}
		})
	}
}

func TestParseYaml(t *testing.T) {
	t.Parallel()

	scenario := []struct {
		name    string
		yaml    string
		want    string
		wantErr bool
	}{
		{
			name: "simple key-value",
			yaml: "foo: bar",
			want: `{"foo": "bar"}`,
		},
		{
			name: "nested structure",
			yaml: `
foo:
  bar:
    baz: qux`,
			want: `{"foo": {"bar": {"baz": "qux"}}}`,
		},
		{
			name: "yaml with 'on' key",
			yaml: `
on: push
name: test`,
			want: `{"on": "push", "name": "test"}`,
		},
		{
			name: "complex github workflow",
			yaml: `
on:
  push:
    branches: [main]
  pull_request:
    branches: [main]`,
			want: `{"on": {"push": {"branches": ["main"]}, "pull_request": {"branches": ["main"]}}}`,
		},
		{
			name: "array values",
			yaml: `
items:
  - foo
  - bar
  - baz`,
			want: `{"items": ["foo", "bar", "baz"]}`,
		},
		{
			name: "mixed types",
			yaml: `
string: hello
number: 42
boolean: true
null_value: null
array: [1, 2, 3]`,
			want: `{"string": "hello", "number": 42, "boolean": true, "null_value": null, "array": [1, 2, 3]}`,
		},
		{
			name: "integer keys",
			yaml: `
1: one
2: two`,
			want: `{"1": "one", "2": "two"}`,
		},
		{
			name: "openapi response codes",
			yaml: `
paths:
  /pets:
    get:
      responses:
        200:
          description: ok
        default:
          description: error`,
			want: `{"paths": {"/pets": {"get": {"responses": {"200": {"description": "ok"}, "default": {"description": "error"}}}}}}`,
		},
		{
			name: "non-string keys inside a list",
			yaml: `
- 1: one
- true: yes
  ~: nothing`,
			want: `[{"1": "one"}, {"true": "yes", "null": "nothing"}]`,
		},
		{
			name: "date keys match date values",
			yaml: `
2001-12-14: day
when: 2001-12-14`,
			want: `{"2001-12-14T00:00:00Z": "day", "when": "2001-12-14T00:00:00Z"}`,
		},
		{
			name:    "invalid yaml",
			yaml:    "foo: [bar: invalid",
			want:    "",
			wantErr: true,
		},
	}

	for _, s := range scenario {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()

			regoCode := fmt.Sprintf(`
package minder

import rego.v1

default allow := false

allow if {
	parsed := parse_yaml(%q)
	expected := json.unmarshal(%q)
	parsed == expected
}`, s.yaml, s.want)

			e, err := rego.NewRegoEvaluator(
				&minderv1.RuleType_Definition_Eval_Rego{
					Type: rego.DenyByDefaultEvaluationType.String(),
					Def:  regoCode,
				},
			)
			require.NoError(t, err, "could not create evaluator")

			_, err = e.Eval(context.Background(), map[string]any{}, nil, nil, &interfaces.Ingested{})

			if s.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// Distinct keys that write the same string (1 and 1.0) are refused: otherwise
// which value is kept would depend on map iteration order. parse_yaml is then
// undefined, so a policy that only parses the document denies.
func TestParseYamlCollidingKeys(t *testing.T) {
	t.Parallel()

	for _, doc := range []string{"1: a\n1.0: b", "\"1\": a\n1: b", "outer:\n  1: a\n  1.0: b"} {
		e, err := rego.NewRegoEvaluator(
			&minderv1.RuleType_Definition_Eval_Rego{
				Type: rego.DenyByDefaultEvaluationType.String(),
				Def: fmt.Sprintf(`
package minder

import rego.v1

default allow := false

allow if {
	parse_yaml(%q)
}`, doc),
			},
		)
		require.NoError(t, err, "could not create evaluator")

		_, err = e.Eval(context.Background(), map[string]any{}, nil, nil, &interfaces.Ingested{})
		require.Error(t, err, doc)
	}
}

// parse_yaml_all returns every document of a multi-document YAML string, so
// a rule can check all the manifests in a file, not only the first.
func TestParseYamlAll(t *testing.T) {
	t.Parallel()

	scenario := []struct {
		name    string
		yaml    string
		want    string
		wantErr bool
	}{
		{
			name: "kubernetes manifests",
			yaml: `
kind: Service
metadata:
  name: web
---
kind: Deployment
spec:
  template:
    spec:
      containers:
        - name: web
          securityContext:
            privileged: true`,
			want: `[{"kind": "Service", "metadata": {"name": "web"}}, {"kind": "Deployment", "spec": {"template": {"spec": {"containers": [{"name": "web", "securityContext": {"privileged": true}}]}}}}]`,
		},
		{
			name: "single document",
			yaml: "foo: bar",
			want: `[{"foo": "bar"}]`,
		},
		{
			name: "leading separator and empty documents are skipped",
			yaml: "---\na: 1\n---\n---\nb: 2\n---\n",
			want: `[{"a": 1}, {"b": 2}]`,
		},
		{
			name: "explicit null document is kept",
			yaml: "a: 1\n--- null\n",
			want: `[{"a": 1}, null]`,
		},
		{
			name: "empty string",
			yaml: "",
			want: `[]`,
		},
		{
			name: "non-string keys in a later document",
			yaml: "a: 1\n---\n200: ok\n",
			want: `[{"a": 1}, {"200": "ok"}]`,
		},
		{
			name:    "invalid later document",
			yaml:    "a: 1\n---\nfoo: [bar: invalid\n",
			wantErr: true,
		},
	}

	for _, s := range scenario {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()

			regoCode := fmt.Sprintf(`
package minder

import rego.v1

default allow := false

allow if {
	parsed := parse_yaml_all(%q)
	expected := json.unmarshal(%q)
	parsed == expected
}`, s.yaml, s.want)

			e, err := rego.NewRegoEvaluator(
				&minderv1.RuleType_Definition_Eval_Rego{
					Type: rego.DenyByDefaultEvaluationType.String(),
					Def:  regoCode,
				},
			)
			require.NoError(t, err, "could not create evaluator")

			_, err = e.Eval(context.Background(), map[string]any{}, nil, nil, &interfaces.Ingested{})

			if s.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// parse_yaml keeps reading only the first document.
func TestParseYamlReadsFirstDocument(t *testing.T) {
	t.Parallel()

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			Def: `
package minder

import rego.v1

default allow := false

allow if {
	parse_yaml("kind: Service\n---\nkind: Deployment\n") == {"kind": "Service"}
}`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	_, err = e.Eval(context.Background(), map[string]any{}, nil, nil, &interfaces.Ingested{})
	require.NoError(t, err)
}

func TestParseToml(t *testing.T) {
	t.Parallel()

	scenario := []struct {
		name    string
		toml    string
		want    string
		wantErr bool
	}{
		{
			name: "simple key-value",
			toml: "foo = \"bar\"",
			want: `{"foo": "bar"}`,
		},
		{
			name: "nested structure",
			toml: `
[foo.bar]
baz = "qux"`,
			want: `{"foo": {"bar": {"baz": "qux"}}}`,
		},
		{
			name: "array values",
			toml: `
items = ["foo", "bar", "baz"]`,
			want: `{"items": ["foo", "bar", "baz"]}`,
		},
		{
			name: "parse array of tables",
			toml: `
[[items]]
name = "foo"
[[items]]
name = "bar"`,
			want: `{"items": [{"name": "foo"}, {"name": "bar"}]}`,
		},
	}

	for _, s := range scenario {
		t.Run(s.name, func(t *testing.T) {
			t.Parallel()

			regoCode := fmt.Sprintf(`
package minder

import rego.v1

default allow := false

allow if {
	parsed := parse_toml(%q)
	print(parsed)
	expected := json.unmarshal(%q)
	parsed == expected
}`, s.toml, s.want)

			e, err := rego.NewRegoEvaluator(
				&minderv1.RuleType_Definition_Eval_Rego{
					Type: rego.DenyByDefaultEvaluationType.String(),
					Def:  regoCode,
				},
			)

			require.NoError(t, err, "could not create evaluator")

			_, err = e.Eval(context.Background(), map[string]any{}, nil, nil, &interfaces.Ingested{})

			if s.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestExtractDeps(t *testing.T) {
	t.Parallel()

	scenario := []struct {
		name         string
		path         string
		expectedDeps []string
		expectedErr  error
	}{{
		name: "parse all",
		expectedDeps: []string{
			"example.com/othermodule",
			"example.com/thismodule",
			"example.com/thatmodule",
			"PyYAML",
		},
	}, {
		name: "parse go.mod",
		path: "foo",
		expectedDeps: []string{
			"example.com/othermodule",
			"example.com/thismodule",
			"example.com/thatmodule",
		},
	}, {
		name: "parse file",
		path: "requirements.txt",
		expectedDeps: []string{
			"PyYAML",
		},
	}, {
		name:        "parse non-existent file",
		path:        "missing",
		expectedErr: engerrors.NewErrEvaluationFailed("denied"),
	}}

	fs := memfs.New()
	require.NoError(t, fs.MkdirAll("foo", 0755), "could not create directory")
	// From https://go.dev/doc/modules/gomod-ref#example
	goMod := `
module example.com/mymodule

go 1.14

require (
    example.com/othermodule v1.2.3
    example.com/thismodule v1.2.3
    example.com/thatmodule v1.2.3
)
`

	require.NoError(t, billyutil.WriteFile(fs, "foo/go.mod", []byte(goMod), 0644))
	require.NoError(t, billyutil.WriteFile(fs, "requirements.txt", []byte("PyYAML>=5.3.1"), 0644))

	e, err := rego.NewRegoEvaluator(
		&minderv1.RuleType_Definition_Eval_Rego{
			Type: rego.DenyByDefaultEvaluationType.String(),
			// TODO: update rego for different APIs
			Def: `package minder

import rego.v1

deps := file.deps(input.profile.path)
depsSet := {x | x = deps.node_list.nodes[_].name}
expected := {x | x = input.profile.expected[_]}

default allow := false

message := sprintf("Dependencies: (got)%v || (want)%v", [depsSet, expected])

allow if {
	count(depsSet) > 0
	count(depsSet - expected) == 0
	count(expected - depsSet) == 0
}
`,
		},
	)
	require.NoError(t, err, "could not create evaluator")

	for _, tc := range scenario {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			policy := map[string]any{
				"path":     tc.path,
				"expected": tc.expectedDeps,
			}

			result, err := e.Eval(context.Background(), policy, nil, nil, &interfaces.Ingested{
				Fs: fs,
			})

			if tc.expectedErr == nil {
				t.Logf("Result: %+v", result)
				require.NoError(t, err, "could not evaluate")
			} else {
				require.EqualError(t, err, tc.expectedErr.Error())
			}
			//t.Fail()
		})
	}
}

func TestComparePullRequestDependencies(t *testing.T) {
	t.Parallel()

	const manifest = `module example.com/repository

go 1.24

require (
    example.com/unchanged v1.0.0
    %s
    %s
)
`
	base := memfs.New()
	baseManifest := fmt.Sprintf(manifest, "example.com/updated v1.0.0", "example.com/removed v1.0.0")
	require.NoError(t, billyutil.WriteFile(base, "go.mod", []byte(baseManifest), 0644))
	head := memfs.New()
	headManifest := fmt.Sprintf(manifest, "example.com/updated v1.1.0", "example.com/added v1.0.0")
	require.NoError(t, billyutil.WriteFile(head, "go.mod", []byte(headManifest), 0644))

	e, err := rego.NewRegoEvaluator(&minderv1.RuleType_Definition_Eval_Rego{
		Type: rego.DenyByDefaultEvaluationType.String(),
		Def: `package minder

import rego.v1

head_dependencies := {[dep.name, dep.version] |
    some dep in file.deps("go.mod").node_list.nodes
}

base_dependencies := {[dep.name, dep.version] |
    some dep in base_file.deps("go.mod").node_list.nodes
}

added_or_changed := head_dependencies - base_dependencies

default allow := false

allow if added_or_changed == { ["example.com/added", "1.0.0"], ["example.com/updated", "1.1.0"] }
`,
	})
	require.NoError(t, err)

	_, err = e.Eval(context.Background(), nil, nil, nil, &interfaces.Ingested{
		Fs:     head,
		BaseFs: base,
	})
	require.NoError(t, err)
}
