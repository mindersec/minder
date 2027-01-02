// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

func writeEditorScript(t *testing.T, body string) string {
	t.Helper()

	scriptPath := filepath.Join(t.TempDir(), "editor.sh")
	content := "#!/bin/sh\n" + body + "\n"
	//nolint:gosec // Executable test helper script in isolated temp dir
	require.NoError(t, os.WriteFile(scriptPath, []byte(content), 0700))
	return scriptPath
}

func runProfileEdit(
	t *testing.T,
	client *mockv1.MockProfileServiceClient,
	editorBody string,
) (string, string, string, error) {
	t.Helper()

	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", writeEditorScript(t, editorBody))

	rootCmd := app.RootCmd
	cli.ResetEntireTree(rootCmd)
	viper.Reset()
	viper.Set("project", "00000000-0000-0000-0000-000000000000")

	stdoutBuf := new(bytes.Buffer)
	stderrBuf := new(bytes.Buffer)
	rootCmd.SetOut(stdoutBuf)
	rootCmd.SetErr(stderrBuf)
	rootCmd.SetArgs([]string{"profile", "edit", "--name", "my-profile"})

	ctx := cli.WithRPCClient[minderv1.ProfileServiceClient](context.Background(), client)
	err := rootCmd.ExecuteContext(ctx)
	return tmpDir, stdoutBuf.String(), stderrBuf.String(), err
}

func sampleEditProfile() *minderv1.Profile {
	return &minderv1.Profile{
		Id:      proto.String("00000000-0000-0000-0000-000000000001"),
		Name:    "my-profile",
		Type:    "profile",
		Version: "v1",
		Context: &minderv1.Context{Provider: proto.String("github")},
		Alert:   proto.String("off"),
	}
}

//nolint:paralleltest // Mutates global viper and CLI state
func TestEditCommand(t *testing.T) {
	t.Run("rejects unexpected positional arguments", func(t *testing.T) {
		rootCmd := app.RootCmd
		cli.ResetEntireTree(rootCmd)
		viper.Reset()

		stdoutBuf := new(bytes.Buffer)
		stderrBuf := new(bytes.Buffer)
		rootCmd.SetOut(stdoutBuf)
		rootCmd.SetErr(stderrBuf)
		rootCmd.SetArgs([]string{"profile", "edit", "--name", "my-profile", "unexpected-arg"})

		err := rootCmd.Execute()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unknown command "unexpected-arg" for "minder profile edit"`)
	})

	t.Run("keeps temp file and prints path when update fails to parse", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		client := mockv1.NewMockProfileServiceClient(ctrl)
		client.EXPECT().
			GetProfileByName(gomock.Any(), gomock.Any()).
			Return(&minderv1.GetProfileByNameResponse{Profile: sampleEditProfile()}, nil)

		tmpDir, stdout, stderr, err := runProfileEdit(t, client, `printf '\nunknownField: value\n' >> "$1"`)
		require.Error(t, err)
		assert.Contains(t, err.Error(), `unknown field "unknownField"`)
		assert.Empty(t, stdout)

		matches, globErr := filepath.Glob(filepath.Join(tmpDir, "tmp-minder-profile-*.yaml"))
		require.NoError(t, globErr)
		require.Len(t, matches, 1)

		saved, readErr := os.ReadFile(matches[0])
		require.NoError(t, readErr)
		assert.Contains(t, string(saved), "unknownField: value")
		assert.Contains(t, stderr, matches[0])
	})

	t.Run("keeps temp file and prints path when server update fails", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		client := mockv1.NewMockProfileServiceClient(ctrl)
		client.EXPECT().
			GetProfileByName(gomock.Any(), gomock.Any()).
			Return(&minderv1.GetProfileByNameResponse{Profile: sampleEditProfile()}, nil)
		client.EXPECT().
			UpdateProfile(gomock.Any(), gomock.Any()).
			Return(nil, status.Error(codes.InvalidArgument, "invalid rule"))

		tmpDir, stdout, stderr, err := runProfileEdit(t, client, `printf '\n# edited comment\n' >> "$1"`)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid rule")
		assert.Empty(t, stdout)

		matches, globErr := filepath.Glob(filepath.Join(tmpDir, "tmp-minder-profile-*.yaml"))
		require.NoError(t, globErr)
		require.Len(t, matches, 1)

		saved, readErr := os.ReadFile(matches[0])
		require.NoError(t, readErr)
		assert.Contains(t, string(saved), "# edited comment")
		assert.Contains(t, stderr, matches[0])
	})

	t.Run("removes temp file when update succeeds", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		client := mockv1.NewMockProfileServiceClient(ctrl)
		prof := sampleEditProfile()
		client.EXPECT().
			GetProfileByName(gomock.Any(), gomock.Any()).
			Return(&minderv1.GetProfileByNameResponse{Profile: prof}, nil)
		client.EXPECT().
			UpdateProfile(gomock.Any(), gomock.Any()).
			Return(&minderv1.UpdateProfileResponse{Profile: prof}, nil)

		tmpDir, stdout, stderr, err := runProfileEdit(t, client, `printf '\n# edited comment\n' >> "$1"`)
		require.NoError(t, err)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, "Successfully updated profile named: my-profile")

		matches, globErr := filepath.Glob(filepath.Join(tmpDir, "tmp-minder-profile-*.yaml"))
		require.NoError(t, globErr)
		assert.Empty(t, matches)
	})

	t.Run("removes temp file when no changes are made", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		client := mockv1.NewMockProfileServiceClient(ctrl)
		client.EXPECT().
			GetProfileByName(gomock.Any(), gomock.Any()).
			Return(&minderv1.GetProfileByNameResponse{Profile: sampleEditProfile()}, nil)

		tmpDir, stdout, stderr, err := runProfileEdit(t, client, `exit 0`)
		require.NoError(t, err)
		assert.Empty(t, stdout)
		assert.Contains(t, stderr, "No changes made to the profile. Aborting update.")

		matches, globErr := filepath.Glob(filepath.Join(tmpDir, "tmp-minder-profile-*.yaml"))
		require.NoError(t, globErr)
		assert.Empty(t, matches)
	})

	t.Run("removes temp file when editor fails", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		client := mockv1.NewMockProfileServiceClient(ctrl)
		client.EXPECT().
			GetProfileByName(gomock.Any(), gomock.Any()).
			Return(&minderv1.GetProfileByNameResponse{Profile: sampleEditProfile()}, nil)

		tmpDir, stdout, _, err := runProfileEdit(t, client, `exit 1`)
		require.Error(t, err)
		assert.Empty(t, stdout)

		matches, globErr := filepath.Glob(filepath.Join(tmpDir, "tmp-minder-profile-*.yaml"))
		require.NoError(t, globErr)
		assert.Empty(t, matches)
	})
}
