// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v5"
	"github.com/go-git/go-billy/v5/memfs"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/mindersec/minder/internal/engine/interfaces"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	engif "github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/profiles/models"
)

const (
	workflowWithPullRequestTargetObject = `on:
  pull_request_target:
    branches:
      - main
  push:
    branches:
      - main
`
	workflowWithPullRequestTargetSeq = `on:
  - pull_request_target
  - push
`
	workflowWithPullRequestTargetDirect = `on:
  pull_request_target
`

	workflowNoPullRequestTargetObject = `on:
  push:
    branches:
      - main
`

	workflowNoPullRequestTargetSeq = `on:
  - push
`

	workflowNoPullRequestTargetDirect = `on: push
`

	workflowDispatch = `on: workflow_dispatch
`
	workflowPullRequestTargetObjectFileName   = ".github/workflows/prt_object.yaml"
	workflowPullRequestTargetSeqFileName      = ".github/workflows/prt_seq.yaml"
	workflowPullRequestTargetDirectFileName   = ".github/workflows/prt_direct.yaml"
	workflowNoPullRequestTargetObjectFileName = ".github/workflows/nprt_object.yaml"
	workflowNoPullRequestTargetSeqFileName    = ".github/workflows/nprt_seq.yaml"
	workflowNoPullRequestTargetDirectFileName = ".github/workflows/nprt_direct.yaml"
	workflowNoPullRequestTargetSpacedFileName = ".github/workflows/nprt_spaced.yml"

	readmeOutsideContent           = "readme outside workflows"
	nonMatchingFileNameOutsideTree = "README.md"
	readmeInsideContent            = "readme inside workflows"
	nonMatchingFileNameInsideTree  = ".github/workflows/README.txt"
)

type testFileContents struct {
	origContents     string
	modifiedContents string
}

func TestYQExactPattern(t *testing.T) {
	t.Parallel()

	const filename = ".github/config/settings.yaml"
	const expression = `.enabled = true`
	for _, tt := range []struct {
		name       string
		pattern    string
		typeName   string
		create     bool
		original   string
		expression string
		statErr    error
		readErr    error
		want       string
		wantErr    string
	}{
		{name: "create nested file", pattern: filename, create: true, want: "enabled: true\n"},
		{name: "preserve comments", pattern: filename, create: true,
			original: "# configuration\nenabled: false # keep this\nother: value\n",
			want:     "# configuration\nenabled: true # keep this\nother: value\n"},
		{name: "update without creation", pattern: filename, original: "enabled: false\n", want: "enabled: true\n"},
		{name: "missing without creation", pattern: filename, wantErr: "cannot read file"},
		{name: "permission error", pattern: filename, create: true, readErr: os.ErrPermission,
			wantErr: "cannot read file"},
		{name: "wrapped not exist", pattern: filename, create: true,
			readErr: fmt.Errorf("open: %w", os.ErrNotExist), want: "enabled: true\n"},
		{name: "wrapped stat not exist", pattern: filename, create: true,
			statErr: fmt.Errorf("stat: %w", os.ErrNotExist), want: "enabled: true\n"},
		{name: "literal metacharacters", pattern: "config/[settings].yaml", create: true, want: "enabled: true\n"},
		{name: "missing file is created by a no-op expression", pattern: filename, create: true,
			expression: ".", want: "null\n"},
		{name: "existing file the expression doesn't change is left out", pattern: filename, create: true,
			original: "enabled: true\n"},
		{name: "glob does not create", pattern: ".github/config/*.yaml", typeName: "glob", create: true},
		{name: "invalid expression does not create", pattern: filename, create: true,
			expression: ".enabled = [", wantErr: "cannot parse expression"},
		{name: "invalid YAML is not overwritten", pattern: filename, create: true,
			original: "enabled: [", wantErr: "cannot evaluate expression"},
		{name: "empty path", create: true, wantErr: "missing required field: pattern"},
		{name: "root path", pattern: ".", create: true, wantErr: "invalid exact path"},
		{name: "absolute path", pattern: "/settings.yaml", create: true, wantErr: "invalid exact path"},
		{name: "parent path", pattern: "../settings.yaml", create: true, wantErr: "invalid exact path"},
		{name: "nested parent", pattern: "config/../settings.yaml", create: true, wantErr: "invalid exact path"},
		{name: "trailing slash", pattern: "config/", create: true, wantErr: "invalid exact path"},
		{name: "windows path", pattern: `C:\settings.yaml`, create: true, wantErr: "invalid exact path"},
		{name: "windows slash path", pattern: "C:/settings.yaml", create: true, wantErr: "invalid exact path"},
		{name: "backslash parent", pattern: `..\settings.yaml`, create: true, wantErr: "invalid exact path"},
		{name: "NUL path", pattern: "settings\x00.yaml", create: true, wantErr: "invalid exact path"},
		// Expressions come from rule types but run inside the Minder server, so
		// they must not reach its environment or files outside the repository.
		// PATH is always set. The file name doesn't need to exist: without the
		// fix, load() fails with a different error (and load_xml quotes the
		// file's contents in its error, so loading a real file could match).
		{name: "env is disabled", pattern: filename, create: true,
			expression: `.leak = env(PATH)`, wantErr: "env operations have been disabled"},
		{name: "strenv is disabled", pattern: filename, create: true,
			expression: `.leak = strenv(PATH)`, wantErr: "env operations have been disabled"},
		{name: "envsubst is disabled", pattern: filename, create: true,
			expression: `.leak = ("${PATH}" | envsubst)`, wantErr: "env operations have been disabled"},
		{name: "load is disabled", pattern: filename, create: true,
			expression: `.leak = load("not-in-the-repo.yaml")`, wantErr: "file operations have been disabled"},
		{name: "load_str is disabled", pattern: filename, create: true,
			expression: `.leak = load_str("not-in-the-repo.yaml")`, wantErr: "file operations have been disabled"},
		{name: "load_props is disabled", pattern: filename, create: true,
			expression: `.leak = load_props("not-in-the-repo.yaml")`, wantErr: "file operations have been disabled"},
		{name: "load_xml is disabled", pattern: filename, create: true,
			expression: `.leak = load_xml("not-in-the-repo.yaml")`, wantErr: "file operations have been disabled"},
		{name: "load_base64 is disabled", pattern: filename, create: true,
			expression: `.leak = load_base64("not-in-the-repo.yaml")`, wantErr: "file operations have been disabled"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			fs := newTestFS(t)
			if tt.original != "" {
				withFile(tt.pattern, tt.original)(t, fs)
			}
			typeName := tt.typeName
			if typeName == "" {
				typeName = "exact"
			}
			expr := tt.expression
			if expr == "" {
				expr = expression
			}
			pattern := map[string]any{"type": typeName, "pattern": tt.pattern}
			if tt.create {
				pattern["create_if_needed"] = true
			}
			params := newModificationParams(withParams(map[string]any{
				"expression": expr,
				"patterns":   []any{pattern},
			}))
			params.bfs = fs
			if tt.readErr != nil || tt.statErr != nil {
				params.bfs = &yqReadErrorFS{Filesystem: fs, err: tt.readErr, statErr: tt.statErr}
			}
			modifier, err := newYqExecute(params)
			if tt.wantErr == "invalid exact path" || tt.pattern == "" {
				require.ErrorContains(t, err, tt.wantErr)
				require.Nil(t, modifier)
				return
			}
			require.NoError(t, err)
			actionParams := &interfaces.EvalStatusParams{Rule: &models.RuleInstance{}}
			err = modifier.createFsModEntries(context.Background(), nil, actionParams)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				if tt.readErr != nil {
					require.ErrorIs(t, err, tt.readErr)
				}
			} else {
				require.NoError(t, err)
			}
			// Preparing entries (including failures) must not change the ingest filesystem.
			files, err := fs.ReadDir(".")
			require.NoError(t, err)
			if tt.original == "" {
				require.Empty(t, files)
			} else {
				require.Equal(t, tt.original, readYQTestFile(t, fs, tt.pattern))
			}
			if tt.wantErr != "" {
				return
			}
			entries, err := modifier.modifyFs()
			require.NoError(t, err)
			if tt.want == "" {
				require.Empty(t, entries)
				return
			}
			require.Len(t, entries, 1)
			require.Equal(t, tt.pattern, entries[0].Path)
			require.Equal(t, tt.want, readYQTestFile(t, fs, tt.pattern))

			// A fresh application to the resulting file must preserve the same bytes.
			params.bfs = fs
			modifier, err = newYqExecute(params)
			require.NoError(t, err)
			require.NoError(t, modifier.createFsModEntries(context.Background(), nil, actionParams))
			_, err = modifier.modifyFs()
			require.NoError(t, err)
			require.Equal(t, tt.want, readYQTestFile(t, fs, tt.pattern))
		})
	}
}

type yqReadErrorFS struct {
	billy.Filesystem
	err     error
	statErr error
}

func (fs *yqReadErrorFS) Open(path string) (billy.File, error) {
	if fs.err != nil {
		return nil, fs.err
	}
	return fs.Filesystem.Open(path)
}

func (fs *yqReadErrorFS) Stat(path string) (os.FileInfo, error) {
	if fs.statErr != nil {
		return nil, fs.statErr
	}
	return fs.Filesystem.Stat(path)
}

func readYQTestFile(t *testing.T, fs billy.Filesystem, path string) string {
	t.Helper()
	file, err := fs.Open(path)
	require.NoError(t, err)
	defer file.Close()
	content, err := io.ReadAll(file)
	require.NoError(t, err)
	return string(content)
}

type testFileMap map[string]testFileContents

type fsConstructorOpt func(*testing.T, billy.Filesystem)

func newTestFS(t *testing.T, opts ...fsConstructorOpt) billy.Filesystem {
	t.Helper()
	fs := memfs.New()
	for _, opt := range opts {
		opt(t, fs)
	}
	return fs
}

func withFile(path, contents string) fsConstructorOpt {
	return func(t *testing.T, fs billy.Filesystem) {
		t.Helper()
		dir := filepath.Dir(path)
		if dir != "." {
			err := fs.MkdirAll(dir, 0755)
			if err != nil {
				t.Fatalf("failed to create directory %s: %v", dir, err)
			}
		}

		f, err := fs.Create(path)
		if err != nil {
			t.Fatalf("failed to create file %s: %v", path, err)
		}
		defer f.Close()

		_, err = f.Write([]byte(contents))
		if err != nil {
			t.Fatalf("failed to write to file %s: %v", path, err)
		}
	}
}

type modificationConstructorOpt func(*modificationConstructorParams)

func newModificationParams(opts ...modificationConstructorOpt) *modificationConstructorParams {
	params := &modificationConstructorParams{}
	for _, opt := range opts {
		opt(params)
	}
	return params
}

func withParams(m map[string]any) modificationConstructorOpt {
	return func(p *modificationConstructorParams) {
		s, err := structpb.NewStruct(m)
		if err != nil {
			panic(fmt.Sprintf("failed to create struct from map: %v", err))
		}
		p.prCfg = &minderv1.RuleType_Definition_Remediate_PullRequestRemediation{
			Params: s,
		}
	}
}

func testFSFromFiles(t *testing.T, testFiles testFileMap) billy.Filesystem {
	t.Helper()
	opts := make([]fsConstructorOpt, 0, len(testFiles))
	for path, contents := range testFiles {
		opts = append(opts, withFile(path, contents.origContents))
	}
	return newTestFS(t, opts...)
}

func checkExpectedEntries(t *testing.T, testFiles testFileMap, expectedPaths []string, entries []*fsEntry) {
	t.Helper()

	expected := make(map[string]struct{}, len(expectedPaths))
	for _, path := range expectedPaths {
		expected[path] = struct{}{}
	}

	require.Len(t, entries, len(expectedPaths))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		normalizedPath := filepath.ToSlash(entry.Path)
		_, ok := expected[normalizedPath]
		require.True(t, ok, "unexpected entry %s", normalizedPath)
		_, duplicate := seen[normalizedPath]
		require.False(t, duplicate, "duplicate entry %s", normalizedPath)
		seen[normalizedPath] = struct{}{}

		file := testFiles[normalizedPath]
		if file.modifiedContents != "" {
			require.Equal(t, file.modifiedContents, entry.Content)
		}
	}
}

func tooManyEvalOutputFiles() map[string]any {
	files := make([]any, maxEvalOutputFiles+1)
	for i := range files {
		files[i] = fmt.Sprintf("file-%d.yaml", i)
	}
	return map[string]any{"files": files}
}

func evalOutputPattern(pattern string) map[string]any {
	return map[string]any{
		"expression": `.on = "workflow_dispatch"`,
		"patterns": []any{
			map[string]any{
				"pattern": pattern,
				"type":    string(patternTypeEvalOutput),
			},
		},
	}
}

func TestNewYqExecuteValidatesConfig(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		params  *modificationConstructorParams
		wantErr string
	}{
		{
			name: "valid glob",
			params: newModificationParams(withParams(map[string]any{
				"patterns": []any{
					map[string]any{
						"pattern": ".github/workflows/*.yml",
						"type":    "glob",
					},
				},
			})),
		},
		{
			name:   "valid eval_output",
			params: newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`))),
		},
		{
			name:    "missing patterns is rejected",
			params:  newModificationParams(withParams(map[string]any{})),
			wantErr: "yq modification requires at least one valid pattern",
		},
		{
			name: "empty patterns list is rejected",
			params: newModificationParams(withParams(map[string]any{
				"patterns": []any{},
			})),
			wantErr: "yq modification requires at least one valid pattern",
		},
		{
			name: "unsupported type",
			params: newModificationParams(withParams(map[string]any{
				"patterns": []any{
					map[string]any{
						"pattern": ".github/workflows/*.yml",
						"type":    "eval_ouput",
					},
				},
			})),
			wantErr: `patterns[0] unsupported type "eval_ouput" (supported: "glob", "eval_output", "exact")`,
		},
		{
			name: "missing type",
			params: newModificationParams(withParams(map[string]any{
				"patterns": []any{
					map[string]any{
						"pattern": ".github/workflows/*.yml",
					},
				},
			})),
			wantErr: "patterns[0] missing required field: type",
		},
		{
			name: "missing pattern",
			params: newModificationParams(withParams(map[string]any{
				"patterns": []any{
					map[string]any{
						"type": "glob",
					},
				},
			})),
			wantErr: "patterns[0] missing required field: pattern",
		},
		{
			name: "invalid eval_output template",
			params: newModificationParams(withParams(map[string]any{
				"patterns": []any{
					map[string]any{
						"pattern": "{{ toJson .EvalResultOutput.files",
						"type":    "eval_output",
					},
				},
			})),
			wantErr: "patterns[0] invalid eval_output template",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := newYqExecute(tt.params)
			if tt.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}

func TestYQExecute(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name         string
		yqParams     func(*testing.T) *modificationConstructorParams
		evalParams   map[string]any
		evalOutput   any
		testFiles    map[string]testFileContents
		fs           func(*testing.T, testFileMap) billy.Filesystem
		checkEntries func(*testing.T, testFileMap, []*fsEntry)
		createErr    string
	}{
		{
			name: "TestYQExecute",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()

				return newModificationParams(withParams(map[string]any{
					"expression": `
.on |= (
  select(type == "!!map") | with_entries(select(.key != "pull_request_target"))
) |
.on |= (
  select(type == "!!seq") | map(select(. != "pull_request_target"))
) |
(.on | select(. == "pull_request_target")) = "workflow_dispatch" |
(.on |= (select(length > 0) // "workflow_dispatch"))
`,
					"patterns": []any{
						map[string]any{
							"pattern": ".github/workflows/*.yml",
							"type":    "glob",
						},
						map[string]any{
							"pattern": ".github/workflows/*.yaml",
							"type":    "glob",
						},
					},
				}))
			},
			testFiles: testFileMap{
				workflowPullRequestTargetObjectFileName: {
					origContents:     workflowWithPullRequestTargetObject,
					modifiedContents: workflowNoPullRequestTargetObject,
				},
				workflowPullRequestTargetSeqFileName: {
					origContents:     workflowWithPullRequestTargetSeq,
					modifiedContents: workflowNoPullRequestTargetSeq,
				},
				workflowPullRequestTargetDirectFileName: {
					origContents:     workflowWithPullRequestTargetDirect,
					modifiedContents: workflowDispatch,
				},
				workflowNoPullRequestTargetObjectFileName: {
					origContents:     workflowNoPullRequestTargetObject,
					modifiedContents: workflowNoPullRequestTargetObject,
				},
				workflowNoPullRequestTargetSeqFileName: {
					origContents:     workflowNoPullRequestTargetSeq,
					modifiedContents: workflowNoPullRequestTargetSeq,
				},
				workflowNoPullRequestTargetDirectFileName: {
					origContents:     workflowNoPullRequestTargetDirect,
					modifiedContents: workflowNoPullRequestTargetDirect,
				},
				workflowNoPullRequestTargetSpacedFileName: {
					// yq would drop the blank line and re-indent the list
					origContents: "on:\n  push:\n    branches: [ main ]\n\njobs: {}\n",
				},
				nonMatchingFileNameInsideTree: {
					origContents:     readmeInsideContent,
					modifiedContents: readmeInsideContent,
				},
				nonMatchingFileNameOutsideTree: {
					origContents:     readmeOutsideContent,
					modifiedContents: readmeOutsideContent,
				},
			},
			fs: func(t *testing.T, testFiles testFileMap) billy.Filesystem {
				t.Helper()
				opts := make([]fsConstructorOpt, 0, len(testFiles))
				for path, contents := range testFiles {
					opts = append(opts, withFile(path, contents.origContents))
				}
				return newTestFS(t, opts...)
			},
			checkEntries: func(t *testing.T, testFiles testFileMap, entries []*fsEntry) {
				t.Helper()

				// only the three files that use pull_request_target are changed
				require.Len(t, entries, 3)
				testFilesCopy := maps.Clone(testFiles)
				for _, entry := range entries {
					normalizedPath := filepath.ToSlash(entry.Path)
					if normalizedPath == nonMatchingFileNameOutsideTree || normalizedPath == nonMatchingFileNameInsideTree {
						t.Errorf("matched file %s that shouldn't be matched", normalizedPath)
					}
					file, ok := testFilesCopy[normalizedPath]
					require.True(t, ok)
					delete(testFilesCopy, normalizedPath) // remove the entry from the map to make sure we catch duplicates
					if file.modifiedContents != "" {
						require.Equal(t, file.modifiedContents, entry.Content)
					}
				}
			},
		},
		{
			name: "TestTemplatedExpression",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()

				return newModificationParams(withParams(map[string]any{
					"expression": `
.updates += [
{{- $last := len (slice .EvalResultOutput.Ecosystems 1) -}}
{{- $schedule := .Params.schedule -}}
{{- range $index, $item := .EvalResultOutput.Ecosystems -}}
{"package-ecosystem": "{{ $item.name }}",
	{{- if index $item "directory" }} "directory": "{{ $item.directory }}", {{- end }}
	"schedule": {"interval": "{{ $schedule }}"}}
	{{- /* YQ is sensitive to trailing commas, so use last to omit them */ -}}
	{{- if lt $index $last }},{{ end }}
{{- end -}}
]
`,
					"patterns": []any{
						map[string]any{
							"pattern": ".github/dependabot.yml",
							"type":    "glob",
						},
						map[string]any{
							"pattern": ".github/dependabot.yaml",
							"type":    "glob",
						},
					},
				}))
			},
			evalParams: map[string]any{
				"schedule": "weekly",
			},
			evalOutput: map[string]any{
				"Ecosystems": []any{
					map[string]any{"name": "gomod", "directory": "/go"},
					map[string]any{"name": "github-actions"},
				},
			},
			testFiles: testFileMap{
				".github/dependabot.yml": {
					origContents: `# Dependabot configuration file
version: 2
updates:
  - package-ecosystem: "npm"
    directory: "/docs"
  - package-ecosystem: npm
    directory: /frontend
    schedule:
      interval: weekly
`,
					modifiedContents: `# Dependabot configuration file
version: 2
updates:
  - package-ecosystem: "npm"
    directory: "/docs"
  - package-ecosystem: npm
    directory: /frontend
    schedule:
      interval: weekly
  - package-ecosystem: gomod
    directory: /go
    schedule:
      interval: weekly
  - package-ecosystem: github-actions
    schedule:
      interval: weekly
`,
				},
			},
			fs: func(t *testing.T, testFiles testFileMap) billy.Filesystem {
				t.Helper()
				opts := make([]fsConstructorOpt, 0, len(testFiles))
				for path, contents := range testFiles {
					opts = append(opts, withFile(path, contents.origContents))
				}
				return newTestFS(t, opts...)
			},
			checkEntries: func(t *testing.T, testFiles testFileMap, entries []*fsEntry) {
				t.Helper()

				// two non-matching files
				require.Len(t, entries, len(testFiles))
				testFilesCopy := maps.Clone(testFiles)
				for _, entry := range entries {
					normalizedPath := filepath.ToSlash(entry.Path)
					file, ok := testFilesCopy[normalizedPath]
					require.True(t, ok)
					delete(testFilesCopy, normalizedPath) // remove the entry from the map to make sure we catch duplicates
					if file.modifiedContents != "" {
						require.Equal(t, file.modifiedContents, entry.Content)
					}
				}
			},
		},
		{
			name: "No matching files",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()

				return newModificationParams(withParams(map[string]any{
					"expression": `
(.on |= (select(length > 0) // "workflow_dispatch"))
`,
					"patterns": []any{
						map[string]any{
							"pattern": ".github/workflows/*.yml",
							"type":    "glob",
						},
						map[string]any{
							"pattern": ".github/workflows/*.yaml",
							"type":    "glob",
						},
					},
				}))
			},
			testFiles: testFileMap{
				nonMatchingFileNameInsideTree: {
					origContents:     readmeInsideContent,
					modifiedContents: readmeInsideContent,
				},
				nonMatchingFileNameOutsideTree: {
					origContents:     readmeOutsideContent,
					modifiedContents: readmeOutsideContent,
				},
			},
			fs: func(t *testing.T, testFiles testFileMap) billy.Filesystem {
				t.Helper()
				opts := make([]fsConstructorOpt, 0, len(testFiles))
				for path, contents := range testFiles {
					opts = append(opts, withFile(path, contents.origContents))
				}
				return newTestFS(t, opts...)
			},
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
		},
		{
			name: "EvalOutputSelectsFiles",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{
					workflowPullRequestTargetObjectFileName,
					workflowPullRequestTargetDirectFileName,
				},
			},
			testFiles: testFileMap{
				workflowPullRequestTargetObjectFileName: {
					origContents:     workflowWithPullRequestTargetObject,
					modifiedContents: workflowDispatch,
				},
				workflowPullRequestTargetDirectFileName: {
					origContents:     workflowWithPullRequestTargetDirect,
					modifiedContents: workflowDispatch,
				},
				workflowPullRequestTargetSeqFileName: {
					origContents:     workflowWithPullRequestTargetSeq,
					modifiedContents: workflowWithPullRequestTargetSeq,
				},
			},
			fs: testFSFromFiles,
			checkEntries: func(t *testing.T, testFiles testFileMap, entries []*fsEntry) {
				t.Helper()
				checkExpectedEntries(t, testFiles, []string{
					workflowPullRequestTargetObjectFileName,
					workflowPullRequestTargetDirectFileName,
				}, entries)
			},
		},
		{
			name: "EvalOutputDeduplicatesWithGlob",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(map[string]any{
					"expression": `.on = "workflow_dispatch"`,
					"patterns": []any{
						map[string]any{
							"pattern": workflowPullRequestTargetObjectFileName,
							"type":    "glob",
						},
						map[string]any{
							"pattern": `{{ toJson .EvalResultOutput.files }}`,
							"type":    string(patternTypeEvalOutput),
						},
					},
				}))
			},
			evalOutput: map[string]any{
				"files": []any{
					workflowPullRequestTargetObjectFileName,
					workflowPullRequestTargetSeqFileName,
				},
			},
			testFiles: testFileMap{
				workflowPullRequestTargetObjectFileName: {
					origContents:     workflowWithPullRequestTargetObject,
					modifiedContents: workflowDispatch,
				},
				workflowPullRequestTargetSeqFileName: {
					origContents:     workflowWithPullRequestTargetSeq,
					modifiedContents: workflowDispatch,
				},
			},
			fs: testFSFromFiles,
			checkEntries: func(t *testing.T, testFiles testFileMap, entries []*fsEntry) {
				t.Helper()
				checkExpectedEntries(t, testFiles, []string{
					workflowPullRequestTargetObjectFileName,
					workflowPullRequestTargetSeqFileName,
				}, entries)
			},
		},
		{
			name: "EvalOutputNormalizesAndDeduplicatesPaths",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{
					"./" + workflowPullRequestTargetObjectFileName,
					workflowPullRequestTargetObjectFileName,
				},
			},
			testFiles: testFileMap{
				workflowPullRequestTargetObjectFileName: {
					origContents:     workflowWithPullRequestTargetObject,
					modifiedContents: workflowDispatch,
				},
			},
			fs: testFSFromFiles,
			checkEntries: func(t *testing.T, testFiles testFileMap, entries []*fsEntry) {
				t.Helper()
				checkExpectedEntries(t, testFiles, []string{
					workflowPullRequestTargetObjectFileName,
				}, entries)
			},
		},
		{
			name: "EvalOutputTopLevelArray",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput }}`)))
			},
			evalOutput: []any{workflowPullRequestTargetObjectFileName},
			testFiles: testFileMap{
				workflowPullRequestTargetObjectFileName: {
					origContents:     workflowWithPullRequestTargetObject,
					modifiedContents: workflowDispatch,
				},
			},
			fs: testFSFromFiles,
			checkEntries: func(t *testing.T, testFiles testFileMap, entries []*fsEntry) {
				t.Helper()
				checkExpectedEntries(t, testFiles, []string{
					workflowPullRequestTargetObjectFileName,
				}, entries)
			},
		},
		{
			name: "EvalOutputFromParams",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .Params.files }}`)))
			},
			evalParams: map[string]any{
				"files": []any{workflowPullRequestTargetObjectFileName},
			},
			testFiles: testFileMap{
				workflowPullRequestTargetObjectFileName: {
					origContents:     workflowWithPullRequestTargetObject,
					modifiedContents: workflowDispatch,
				},
			},
			fs: testFSFromFiles,
			checkEntries: func(t *testing.T, testFiles testFileMap, entries []*fsEntry) {
				t.Helper()
				checkExpectedEntries(t, testFiles, []string{
					workflowPullRequestTargetObjectFileName,
				}, entries)
			},
		},
		{
			name: "EvalOutputEmptyList",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{},
			},
			testFiles: testFileMap{
				workflowPullRequestTargetObjectFileName: {
					origContents:     workflowWithPullRequestTargetObject,
					modifiedContents: workflowWithPullRequestTargetObject,
				},
			},
			fs: testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
		},
		{
			name: "EvalOutputTemplateExpansionError",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.missing }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{workflowPullRequestTargetObjectFileName},
			},
			testFiles: testFileMap{},
			fs:        testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "cannot expand eval_output pattern template",
		},
		{
			name: "EvalOutputNotAnArray",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{workflowPullRequestTargetObjectFileName},
			},
			testFiles: testFileMap{},
			fs:        testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "must render a JSON array",
		},
		{
			name: "EvalOutputNull",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput }}`)))
			},
			testFiles: testFileMap{},
			fs:        testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "must render a JSON array",
		},
		{
			name: "EvalOutputNonStringEntry",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{1},
			},
			testFiles: testFileMap{},
			fs:        testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "cannot parse eval_output pattern as a JSON array",
		},
		{
			name: "EvalOutputEmptyPath",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{""},
			},
			testFiles: testFileMap{},
			fs:        testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "target path cannot be empty",
		},
		{
			name: "EvalOutputPathTraversal",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{"../outside.yaml"},
			},
			testFiles: testFileMap{},
			fs:        testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "must stay within the repository root",
		},
		{
			name: "EvalOutputAbsolutePath",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{"/etc/passwd"},
			},
			testFiles: testFileMap{},
			fs:        testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "must be relative to the repository root",
		},
		{
			name: "EvalOutputPathTooLong",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{strings.Repeat("a", PathBytesLimit+1) + ".yaml"},
			},
			testFiles: testFileMap{},
			fs:        testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "exceeds 200 bytes",
		},
		{
			name: "EvalOutputTooManyFiles",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: tooManyEvalOutputFiles(),
			testFiles:  testFileMap{},
			fs:         testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "maximum is",
		},
		{
			name: "EvalOutputMissingFile",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{"missing.yaml"},
			},
			testFiles: testFileMap{},
			fs:        testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "cannot execute yq on missing.yaml: cannot read file missing.yaml",
		},
		{
			name: "EvalOutputDirectory",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()
				return newModificationParams(withParams(evalOutputPattern(`{{ toJson .EvalResultOutput.files }}`)))
			},
			evalOutput: map[string]any{
				"files": []any{".github/workflows"},
			},
			testFiles: testFileMap{
				workflowPullRequestTargetObjectFileName: {
					origContents:     workflowWithPullRequestTargetObject,
					modifiedContents: workflowWithPullRequestTargetObject,
				},
			},
			fs: testFSFromFiles,
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "is a directory",
		},
		{
			name: "Bad expression",
			yqParams: func(t *testing.T) *modificationConstructorParams {
				t.Helper()

				return newModificationParams(withParams(map[string]any{
					"expression": `
(.on |= if oops then spoo)
`,
					"patterns": []any{
						map[string]any{
							"pattern": ".github/workflows/*.yml",
							"type":    "glob",
						},
						map[string]any{
							"pattern": ".github/workflows/*.yaml",
							"type":    "glob",
						},
					},
				}))
			},
			testFiles: testFileMap{
				workflowPullRequestTargetObjectFileName: {
					origContents:     workflowWithPullRequestTargetObject,
					modifiedContents: workflowNoPullRequestTargetObject,
				},
			},
			fs: func(t *testing.T, testFiles testFileMap) billy.Filesystem {
				t.Helper()
				opts := make([]fsConstructorOpt, 0, len(testFiles))
				for path, contents := range testFiles {
					opts = append(opts, withFile(path, contents.origContents))
				}
				return newTestFS(t, opts...)
			},
			checkEntries: func(t *testing.T, _ testFileMap, entries []*fsEntry) {
				t.Helper()
				require.Len(t, entries, 0)
			},
			createErr: "cannot execute yq on .github/workflows/prt_object.yaml: cannot parse expression",
		},
	}

	for _, scenario := range scenarios {
		t.Run(scenario.name, func(t *testing.T) {
			t.Parallel()

			params := scenario.yqParams(t)
			fs := scenario.fs(t, scenario.testFiles)
			params.bfs = fs

			yqe, err := newYqExecute(params)
			require.NoError(t, err)
			require.NotNil(t, yqe)

			ifParams := interfaces.EvalStatusParams{
				Rule: &models.RuleInstance{
					Params: scenario.evalParams,
				},
			}
			if scenario.evalOutput != nil {
				ifParams.SetEvalResult(&engif.EvaluationResult{
					Output: scenario.evalOutput,
				})
			}

			err = yqe.createFsModEntries(context.Background(), nil, &ifParams)
			if scenario.createErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), scenario.createErr)
			} else {
				require.NoError(t, err)
			}

			entries, err := yqe.modifyFs()
			require.NoError(t, err)
			scenario.checkEntries(t, scenario.testFiles, entries)

		})
	}
}

func TestYQMixedExactTargets(t *testing.T) {
	t.Parallel()
	for _, existing := range []bool{false, true} {
		for _, exactFirst := range []bool{false, true} {
			t.Run(fmt.Sprintf("existing=%t/exactFirst=%t", existing, exactFirst), func(t *testing.T) {
				t.Parallel()
				fs := newTestFS(t)
				if existing {
					withFile("settings.yaml", "count: 0\n")(t, fs)
				}
				exact := map[string]any{"type": "exact", "pattern": "settings.yaml", "create_if_needed": true}
				evaluated := map[string]any{"type": "eval_output", "pattern": `["settings.yaml"]`}
				patterns := []any{evaluated, exact}
				if exactFirst {
					patterns = []any{exact, evaluated}
				}
				patterns = append(patterns, map[string]any{"type": "glob", "pattern": "*.yaml"})
				params := newModificationParams(withParams(map[string]any{
					"expression": `.count = ((.count // 0) + 1)`, "patterns": patterns,
				}))
				params.bfs = fs
				modifier, err := newYqExecute(params)
				require.NoError(t, err)
				require.NoError(t, modifier.createFsModEntries(context.Background(), nil,
					&interfaces.EvalStatusParams{Rule: &models.RuleInstance{}}))
				entries, err := modifier.modifyFs()
				require.NoError(t, err)
				require.Len(t, entries, 1)
				require.Equal(t, "count: 1\n", readYQTestFile(t, fs, "settings.yaml"))
			})
		}
	}
}

func TestYQEmptyFile(t *testing.T) {
	t.Parallel()

	t.Run("glob updates zero-byte file alongside non-empty file and includes both in dry-run summary", func(t *testing.T) {
		t.Parallel()

		fs := newTestFS(t,
			withFile(".github/settings.yml", ""),
			withFile(".github/other.yml", "enabled: false\n"),
		)
		params := newModificationParams(withParams(map[string]any{
			"expression": ".enabled = true",
			"patterns": []any{
				map[string]any{
					"pattern": ".github/*.yml",
					"type":    "glob",
				},
			},
		}))
		params.bfs = fs

		modifier, err := newYqExecute(params)
		require.NoError(t, err)
		require.NoError(t, modifier.createFsModEntries(
			context.Background(), nil, &interfaces.EvalStatusParams{Rule: &models.RuleInstance{}},
		))

		var summary bytes.Buffer
		require.NoError(t, modifier.writeSummary(&summary))
		require.Contains(t, summary.String(), ".github/settings.yml")
		require.Contains(t, summary.String(), ".github/other.yml")

		entries, err := modifier.modifyFs()
		require.NoError(t, err)
		require.Len(t, entries, 2)
		require.Equal(t, "enabled: true\n", readYQTestFile(t, fs, ".github/settings.yml"))
		require.Equal(t, "enabled: true\n", readYQTestFile(t, fs, ".github/other.yml"))
	})

	for _, tt := range []struct {
		name       string
		content    string
		expression string
		want       string
	}{
		{
			name:       "exact target updates zero-byte file",
			content:    "",
			expression: ".enabled = true",
			want:       "enabled: true\n",
		},
		{
			name:       "no-op identity expression leaves zero-byte file out",
			content:    "",
			expression: ".",
		},
		{
			name:       "no-op delete expression leaves zero-byte file out",
			content:    "",
			expression: "del(.missing)",
		},
		{
			name:       "non-matching select leaves zero-byte file out",
			content:    "",
			expression: "select(.enabled == false) | .enabled = true",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			const target = ".github/settings.yml"
			fs := newTestFS(t, withFile(target, tt.content))
			params := newModificationParams(withParams(map[string]any{
				"expression": tt.expression,
				"patterns": []any{
					map[string]any{
						"pattern": target,
						"type":    "exact",
					},
				},
			}))
			params.bfs = fs

			modifier, err := newYqExecute(params)
			require.NoError(t, err)
			require.NoError(t, modifier.createFsModEntries(
				context.Background(), nil, &interfaces.EvalStatusParams{Rule: &models.RuleInstance{}},
			))

			entries, err := modifier.modifyFs()
			require.NoError(t, err)
			if tt.want == "" {
				require.Empty(t, entries)
				require.Equal(t, tt.content, readYQTestFile(t, fs, target))
				return
			}
			require.Len(t, entries, 1)
			require.Equal(t, target, entries[0].Path)
			require.Equal(t, tt.want, readYQTestFile(t, fs, target))
		})
	}
}
