// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package diff provides the diff rule data ingest engine
package diff

import (
	"cmp"
	"context"
	"fmt"
	"reflect"
	"testing"

	"github.com/go-git/go-billy/v5/memfs"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/google/go-github/v94/github"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	pbinternal "github.com/mindersec/minder/internal/proto"
	mock_github "github.com/mindersec/minder/internal/providers/github/mock"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestGetEcosystemForFile(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		filename       string
		diffIngestCfg  *pb.DiffType
		expectedEcoSys DependencyEcosystem
	}{
		{
			name:     "Exact match",
			filename: "package-lock.json",
			diffIngestCfg: &pb.DiffType{
				Ecosystems: []*pb.DiffType_Ecosystem{
					{
						Name:    "npm",
						Depfile: "package-lock.json",
					},
				},
			},
			expectedEcoSys: DepEcosystemNPM,
		},
		{
			name:     "Wildcard match",
			filename: "/path/to/package-lock.json",
			diffIngestCfg: &pb.DiffType{
				Ecosystems: []*pb.DiffType_Ecosystem{
					{
						Name:    "npm",
						Depfile: fmt.Sprintf("%s%s", wildcard, "package-lock.json"),
					},
				},
			},
			expectedEcoSys: DepEcosystemNPM,
		},
		{
			name:     "Depfile without wildcard does not match subdirectory",
			filename: "/path/to/package-lock.json",
			diffIngestCfg: &pb.DiffType{
				Ecosystems: []*pb.DiffType_Ecosystem{
					{
						Name:    "npm",
						Depfile: "package-lock.json",
					},
				},
			},
			expectedEcoSys: DepEcosystemNPM,
		},
		{
			name:     "Wildcard not a match - wrong filename",
			filename: "/path/to/not-package-lock.json",
			diffIngestCfg: &pb.DiffType{
				Ecosystems: []*pb.DiffType_Ecosystem{
					{
						Name:    "npm",
						Depfile: fmt.Sprintf("%s/%s", wildcard, "package-lock.json"),
					},
				},
			},
			expectedEcoSys: DepEcosystemNone,
		},
		{
			name:     "No match",
			filename: "/path/to/README.md",
			diffIngestCfg: &pb.DiffType{
				Ecosystems: []*pb.DiffType_Ecosystem{
					{
						Name:    "npm",
						Depfile: fmt.Sprintf("%s%s", wildcard, "package-lock.json"),
					},
				},
			},
			expectedEcoSys: DepEcosystemNone,
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			di := &Diff{
				cfg: tt.diffIngestCfg,
			}
			result := di.getEcosystemForFile(tt.filename)

			require.NotNil(t, result)
			assert.Equal(t, tt.expectedEcoSys, result)
		})
	}
}

func Test_setDifference(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		base    []int
		updated []int
		result  []int
	}{{
		name:    "empty updated",
		base:    []int{1, 2, 3},
		updated: []int{},
		result:  []int{},
	}, {
		name:    "empty base",
		base:    []int{},
		updated: []int{1, 2, 3},
		result:  []int{1, 2, 3},
	}, {
		name:    "no difference",
		base:    []int{1, 2, 3},
		updated: []int{3, 2, 1},
		result:  []int{},
	}, {
		name:    "add and remove",
		base:    []int{1, 2},
		updated: []int{2, 3},
		result:  []int{3},
	}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := setDifference(tt.base, tt.updated, cmp.Compare)
			if !reflect.DeepEqual(got, tt.result) {
				t.Errorf("setDifference() = %v, want %v", got, tt.result)
			}
		})
	}
}

func Test_getScalibrTypeDiff(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name             string
		baseFiles        map[string]string
		updatedFiles     map[string]string
		expectedPackages []*pbinternal.PrDependencies_ContextualDependency
	}{{
		name: "no matching files",
		updatedFiles: map[string]string{
			"README.md": "words",
			"code.py":   "print('hello')",
			"main.go":   "package main",
		},
		expectedPackages: []*pbinternal.PrDependencies_ContextualDependency{},
	}, {
		name: "python diff",
		baseFiles: map[string]string{
			"requirements.txt": "requests==2.25.1\npandas==1.2.3\n",
		},
		updatedFiles: map[string]string{
			"requirements.txt": "pydantic>=1.7.1\nrequests==2.33.1\npandas==1.2.3\n",
		},
		expectedPackages: []*pbinternal.PrDependencies_ContextualDependency{
			{
				Dep: &pbinternal.Dependency{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "pydantic",
					Version:   "1.7.1",
				},
				File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
					Name: "requirements.txt",
				},
			}, {
				Dep: &pbinternal.Dependency{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
					Name:      "requests",
					Version:   "2.33.1",
				},
				File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
					Name: "requirements.txt",
				},
			},
		},
	}, {
		name: "npm diff",
		baseFiles: map[string]string{
			"package.json": `{"name":"foo","version":"0.1.0","dependencies":{
				"express":"4.17.1",
				"value-equal":"1.0.1"
			}}`,
			"package-lock.json": `{"name":"foo","version":"0.1.0","lockfileVersion":2,"packages":{
				"node_modules/express":{"version":"4.17.1"},
				"node_modules/value-equal":{"version":"1.0.1"}
			}}`,
		},
		updatedFiles: map[string]string{
			"package.json": `{"name":"foo","version":"0.1.0","dependencies":{
				"@babel/core":"7.12.1",
				"express":"4.17.3",
				"value-equal":"1.0.1"
			}}`,
			"package-lock.json": `{"name":"foo","version":"0.1.0","lockfileVersion":2,"packages":{
				"node_modules/@babel/core":{"version":"7.12.1"},
				"node_modules/express":{"version":"4.17.3"},
				"node_modules/value-equal":{"version":"1.0.1"}
			}}`,
		},
		expectedPackages: []*pbinternal.PrDependencies_ContextualDependency{
			{
				Dep: &pbinternal.Dependency{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "@babel/core",
					Version:   "7.12.1",
				},
				File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
					Name: "package-lock.json",
				},
			}, {
				Dep: &pbinternal.Dependency{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
					Name:      "express",
					Version:   "4.17.3",
				},
				File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
					Name: "package-lock.json",
				},
			},
		},
	}, {
		name: "go diff",
		baseFiles: map[string]string{
			"go.mod": "module test\ngo 1.23.1\nrequire (\n" +
				"github.com/gorilla/mux v1.8.0\n" +
				"github.com/x/mod v0.21.0 // indirect\n" +
				")",
		},
		updatedFiles: map[string]string{
			"go.mod": "module test\ngo 1.23.1\nrequire (\n" +
				"github.com/coreos/go-semver v0.3.1 // indirect\n" +
				"github.com/gorilla/mux v1.9.1\n" +
				"github.com/x/mod v0.21.0 // indirect\n" +
				")",
		},
		expectedPackages: []*pbinternal.PrDependencies_ContextualDependency{
			{
				Dep: &pbinternal.Dependency{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
					Name:      "github.com/coreos/go-semver",
					Version:   "0.3.1",
				},
				File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
					Name: "go.mod",
				},
			}, {
				Dep: &pbinternal.Dependency{
					Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_GO,
					Name:      "github.com/gorilla/mux",
					Version:   "1.9.1",
				},
				File: &pbinternal.PrDependencies_ContextualDependency_FilePatch{
					Name: "go.mod",
				},
			},
		},
	}}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			t.Cleanup(func() { ctrl.Finish() })
			ghClient := mock_github.NewMockGitHub(ctrl)

			differ, err := NewDiffIngester(&pb.DiffType{Type: pb.DiffTypeNewDeps}, ghClient)
			if err != nil {
				t.Fatalf("NewDiffIngester() error = %v", err)
			}

			req := &pbinternal.PullRequest{
				Url:            "https://api.github.com/repos/evan-testing-minder/docs-test/pulls/2",
				CommitSha:      "5fab4eb53bdfdd879b841564ed9e8064de271cd2",
				Number:         2,
				RepoOwner:      "evan-testing-minder",
				RepoName:       "docs-test",
				AuthorId:       1234,
				Action:         "opened",
				BaseCloneUrl:   "https://github.com/evan-testing-minder/docs-test.git",
				TargetCloneUrl: "https://github.com/evankanderson/docs-test.git",
				BaseRef:        "main",
				TargetRef:      "fix-some-deps",
			}

			ghClient.EXPECT().Clone(gomock.Any(), req.BaseCloneUrl, req.BaseRef).Return(fakeClone(tt.baseFiles))
			ghClient.EXPECT().Clone(gomock.Any(), req.TargetCloneUrl, req.TargetRef).Return(fakeClone(tt.updatedFiles))

			result, err := differ.Ingest(context.Background(), req, nil)
			if err != nil {
				t.Fatalf("Ingest() error = %v", err)
			}

			packages, ok := result.Object.(*pbinternal.PrDependencies)
			if !ok {
				t.Fatalf("unexpected object type: %T", result.Object)
			}

			assert.Equal(t, tt.expectedPackages, packages.Deps)
		})
	}
}

func TestIngestFileForFullDiff(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		patch     string
		wantLines []*pbinternal.PrContents_File_Line
	}{
		{
			name: "multi-line hunk with context and removals",
			patch: "@@ -10,4 +12,5 @@ func example() {\n" +
				" keep1\n" +
				"-old\n" +
				"+added1\n" +
				"+added2\n" +
				" keep2\n",
			wantLines: []*pbinternal.PrContents_File_Line{
				{LineNumber: 13, Content: "added1"},
				{LineNumber: 14, Content: "added2"},
			},
		},
		{
			name: "new single-line file omits new line count",
			patch: "@@ -0,0 +1 @@\n" +
				"+only line\n",
			wantLines: []*pbinternal.PrContents_File_Line{
				{LineNumber: 1, Content: "only line"},
			},
		},
		{
			name: "single-line edit hunk omits both counts",
			patch: "@@ -10 +12 @@\n" +
				"-old line\n" +
				"+new line\n",
			wantLines: []*pbinternal.PrContents_File_Line{
				{LineNumber: 12, Content: "new line"},
			},
		},
		{
			name: "multi-line removal to single-line hunk omits new count",
			patch: "@@ -5,3 +8 @@\n" +
				"-line1\n" +
				"-line2\n" +
				"-line3\n" +
				"+replacement\n",
			wantLines: []*pbinternal.PrContents_File_Line{
				{LineNumber: 8, Content: "replacement"},
			},
		},
		{
			name: "multi-hunk patch with single-line second hunk",
			patch: "@@ -1,2 +1,3 @@\n" +
				" first\n" +
				"+inserted\n" +
				" second\n" +
				"@@ -30 +32 @@\n" +
				"-before\n" +
				"+after\n",
			wantLines: []*pbinternal.PrContents_File_Line{
				{LineNumber: 2, Content: "inserted"},
				{LineNumber: 32, Content: "after"},
			},
		},
		{
			name: "no-newline marker does not shift subsequent line numbers",
			patch: "@@ -1 +1,2 @@\n" +
				"-first\n" +
				"\\ No newline at end of file\n" +
				"+first\n" +
				"+second\n",
			wantLines: []*pbinternal.PrContents_File_Line{
				{LineNumber: 1, Content: "first"},
				{LineNumber: 2, Content: "second"},
			},
		},
		{
			name: "added and context lines containing hunk syntax are not treated as headers",
			patch: "@@ -5,2 +5,3 @@\n" +
				" // context @@ -1,2 +99,1 @@\n" +
				"+// added @@ -1,2 +88,1 @@\n" +
				"+after\n",
			wantLines: []*pbinternal.PrContents_File_Line{
				{LineNumber: 6, Content: "// added @@ -1,2 +88,1 @@"},
				{LineNumber: 7, Content: "after"},
			},
		},
		{
			name: "diff file headers before first hunk are ignored",
			patch: "--- a/file.txt\n" +
				"+++ b/file.txt\n" +
				"@@ -1 +1 @@\n" +
				"-old\n" +
				"+new\n",
			wantLines: []*pbinternal.PrContents_File_Line{
				{LineNumber: 1, Content: "new"},
			},
		},
		{
			name: "deleted-only hunk produces no added lines",
			patch: "@@ -1 +0,0 @@\n" +
				"-removed\n",
			wantLines: nil,
		},
		{
			name:      "empty patch produces no added lines",
			patch:     "",
			wantLines: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, err := ingestFileForFullDiff("file.txt", tt.patch, "https://example.com/patch")
			require.NoError(t, err)
			require.Equal(t, &pbinternal.PrContents_File{
				Name:         "file.txt",
				FilePatchUrl: "https://example.com/patch",
				PatchLines:   tt.wantLines,
			}, got)
		})
	}
}

func TestGetFullTypeDiff(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	ghClient := mock_github.NewMockGitHub(ctrl)

	differ, err := NewDiffIngester(&pb.DiffType{Type: pb.DiffTypeFull}, ghClient)
	require.NoError(t, err)

	pr := &pbinternal.PullRequest{
		Number:    7,
		RepoOwner: "org",
		RepoName:  "repo",
	}

	ghClient.EXPECT().
		ListFiles(gomock.Any(), "org", "repo", 7, prFilesPerPage, 0).
		Return([]*github.CommitFile{
			{
				Filename: new("one_line.txt"),
				RawURL:   new("https://example.com/raw/one_line.txt"),
				Patch:    new("@@ -0,0 +1 @@\n+hello\n"),
			},
		}, &github.Response{NextPage: 2}, nil)

	ghClient.EXPECT().
		ListFiles(gomock.Any(), "org", "repo", 7, prFilesPerPage, 2).
		Return([]*github.CommitFile{
			{
				Filename: new("two_lines.txt"),
				RawURL:   new("https://example.com/raw/two_lines.txt"),
				Patch:    new("@@ -1 +1,2 @@\n-a\n\\ No newline at end of file\n+a\n+b\n"),
			},
		}, &github.Response{NextPage: 0}, nil)

	res, err := differ.Ingest(context.Background(), pr, nil)
	require.NoError(t, err)

	contents, ok := res.Object.(*pbinternal.PrContents)
	require.True(t, ok, "unexpected object type: %T", res.Object)
	require.Equal(t, pr, contents.Pr)
	require.Equal(t, []*pbinternal.PrContents_File{
		{
			Name:         "one_line.txt",
			FilePatchUrl: "https://example.com/raw/one_line.txt",
			PatchLines: []*pbinternal.PrContents_File_Line{
				{LineNumber: 1, Content: "hello"},
			},
		},
		{
			Name:         "two_lines.txt",
			FilePatchUrl: "https://example.com/raw/two_lines.txt",
			PatchLines: []*pbinternal.PrContents_File_Line{
				{LineNumber: 1, Content: "a"},
				{LineNumber: 2, Content: "b"},
			},
		},
	}, contents.Files)
}

// Returns a fake git.Repository which contains the specified files as a worktree
func fakeClone(files map[string]string) (*git.Repository, error) {
	fakeFs := memfs.New()
	repo, err := git.Init(memory.NewStorage(), fakeFs)
	if err != nil {
		return nil, err
	}
	// worktree, err := repo.Worktree()
	// if err != nil {
	// 	return nil, err
	// }

	for filename, content := range files {
		file, err := fakeFs.Create(filename)
		if err != nil {
			return nil, err
		}
		_, err = file.Write([]byte(content))
		if err != nil {
			return nil, err
		}
	}
	return repo, nil
}

func TestGetDepTypeDiffUsesContentsURL(t *testing.T) {
	t.Parallel()

	const contentsURL = "https://api.github.com/repos/o/r/contents/package-lock.json?ref=abc"
	ghClient := mock_github.NewMockGitHub(gomock.NewController(t))
	ghClient.EXPECT().
		ListFiles(gomock.Any(), "o", "r", 1, gomock.Any(), gomock.Any()).
		Return([]*github.CommitFile{{
			Filename:    new("package-lock.json"),
			Patch:       new("@@ -1,0 +1,3 @@\n+    \"node_modules/mongodb\": {\n+      \"version\": \"0.5.0\",\n+    },"),
			RawURL:      new("https://github.com/o/r/raw/abc/package-lock.json"),
			ContentsURL: new(contentsURL),
		}}, &github.Response{}, nil)

	differ, err := NewDiffIngester(&pb.DiffType{
		Type:       pb.DiffTypeDep,
		Ecosystems: []*pb.DiffType_Ecosystem{{Name: "npm", Depfile: "package-lock.json"}},
	}, ghClient)
	require.NoError(t, err)

	result, err := differ.Ingest(context.Background(),
		&pbinternal.PullRequest{RepoOwner: "o", RepoName: "r", Number: 1}, nil)
	require.NoError(t, err)

	deps, ok := result.Object.(*pbinternal.PrDependencies)
	require.True(t, ok)
	require.NotEmpty(t, deps.Deps)
	assert.Equal(t, contentsURL, deps.Deps[0].File.PatchUrl)
}
