// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/go-git/go-billy/v5/memfs"
	billyutil "github.com/go-git/go-billy/v5/util"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/go-git/go-git/v5/storage/memory"
	"github.com/stretchr/testify/require"

	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// The mode of a minder.content entry must reach the remediation commit when
// the file already exists, not only when the remediation creates it. Without
// a mode in the rule type, an existing file keeps its mode.
func TestContentEntryModeInCommit(t *testing.T) {
	t.Parallel()

	const path = "scripts/run.sh"
	const newContent = "#!/bin/sh\necho new\n"
	executable, regular := "100755", "100644"
	regularFile, executableFile := filemode.Regular, filemode.Executable

	tests := []struct {
		name     string
		initial  *filemode.FileMode // nil: the file does not exist yet
		mode     *string            // the rule type's contents[].mode
		wantMode filemode.FileMode
	}{
		{name: "mode 100755 makes an existing file executable", initial: &regularFile, mode: &executable, wantMode: filemode.Executable},
		{name: "mode 100644 makes an existing executable a regular file", initial: &executableFile, mode: &regular, wantMode: filemode.Regular},
		{name: "no mode keeps an existing executable", initial: &executableFile, wantMode: filemode.Executable},
		{name: "no mode creates a regular file", wantMode: filemode.Regular},
		{name: "mode 100755 creates an executable", mode: &executable, wantMode: filemode.Executable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			mfs := memfs.New()
			repo, err := git.InitWithOptions(memory.NewStorage(), mfs, git.InitOptions{DefaultBranch: "refs/heads/main"})
			require.NoError(t, err)
			wt, err := repo.Worktree()
			require.NoError(t, err)
			commit := func(msg string) *object.Commit {
				t.Helper()
				hash, err := wt.Commit(msg, &git.CommitOptions{
					AllowEmptyCommits: true,
					Author:            &object.Signature{Name: "test", Email: "t@example.com", When: time.Now()},
				})
				require.NoError(t, err)
				c, err := repo.CommitObject(hash)
				require.NoError(t, err)
				return c
			}

			if tt.initial != nil {
				osMode, err := tt.initial.ToOSFileMode()
				require.NoError(t, err)
				require.NoError(t, billyutil.WriteFile(mfs, path, []byte("#!/bin/sh\necho old\n"), osMode))
				_, err = wt.Add(path)
				require.NoError(t, err)
			}
			commit("initial")

			entries, err := prConfigToEntries(&pb.RuleType_Definition_Remediate_PullRequestRemediation{
				Contents: []*pb.RuleType_Definition_Remediate_PullRequestRemediation_Content{
					{Path: path, Content: newContent, Mode: tt.mode},
				},
			})
			require.NoError(t, err)
			// createFsModEntries renders these from the templates.
			entries[0].Path, entries[0].Content = path, newContent

			// Write through the same view as production (pull_request.go wraps
			// the ingested filesystem with newNoFollowFs); git uses mfs directly.
			cs := fsChangeSet{fs: newNoFollowFs(mfs), entries: entries}
			var summary bytes.Buffer
			require.NoError(t, cs.writeSummary(&summary))
			var preview []struct {
				Mode string `json:"mode"`
			}
			require.NoError(t, json.Unmarshal(summary.Bytes(), &preview))
			require.Len(t, preview, 1)
			previewMode, err := filemode.New(preview[0].Mode)
			require.NoError(t, err)
			require.Equal(t, tt.wantMode, previewMode)
			require.NoError(t, cs.writeEntries())
			require.NoError(t, stageChanges(wt, entries))

			file, err := commit("remediate").File(path)
			require.NoError(t, err)
			require.Equal(t, tt.wantMode.String(), file.Mode.String(), "mode of %s in the remediation commit", path)
			content, err := file.Contents()
			require.NoError(t, err)
			require.Equal(t, newContent, content)
		})
	}
}

func TestWriteSummarySeparatesPreviews(t *testing.T) {
	t.Parallel()

	changes := fsChangeSet{entries: []*fsEntry{{Path: "obsolete.yaml", Delete: true}}}
	var out bytes.Buffer
	require.NoError(t, changes.writeSummary(&out))
	require.NoError(t, changes.writeSummary(&out))
	require.Contains(t, out.String(), "]\n[", "each dry-run preview must start on its own line")
}

func TestYQEntrySummaryPreservesExistingMode(t *testing.T) {
	t.Parallel()

	fs := memfs.New()
	const path = "script.sh"
	require.NoError(t, billyutil.WriteFile(fs, path, []byte("old"), 0755))
	entry := &fsEntry{Path: path, Content: "new", Mode: filemode.Regular.String()}
	changes := fsChangeSet{fs: newNoFollowFs(fs), entries: []*fsEntry{entry}}
	var summary bytes.Buffer
	require.NoError(t, changes.writeSummary(&summary))
	var preview []struct {
		Mode string `json:"mode"`
	}
	require.NoError(t, json.Unmarshal(summary.Bytes(), &preview))
	require.Len(t, preview, 1)
	mode, err := filemode.New(preview[0].Mode)
	require.NoError(t, err)
	require.Equal(t, filemode.Executable, mode)
	require.NoError(t, changes.writeEntries())
	info, err := fs.Stat(path)
	require.NoError(t, err)
	actual, err := filemode.NewFromOSFileMode(info.Mode())
	require.NoError(t, err)
	require.Equal(t, actual, mode)
}
