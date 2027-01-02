// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	"github.com/mindersec/minder/internal/util"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

func TestUpdateProfile(t *testing.T) {
	t.Parallel()

	oldProfile := &minderv1.Profile{
		Id:          proto.String("239b530d-9ee6-4f15-b4f8-e3fac4a87dfb"),
		Name:        "acme-github-profile",
		DisplayName: "Sample Profile",
		Type:        "profile",
		Version:     "v1",
		Context:     &minderv1.Context{Provider: proto.String("github")},
		Alert:       proto.String("off"),
		PullRequest: []*minderv1.Profile_Rule{{Type: "pull_request_rule"}},
	}

	editorYAML, err := util.GetYamlFromProto(oldProfile)
	require.NoError(t, err)
	require.Contains(t, editorYAML, "displayName: Sample Profile")
	require.Contains(t, editorYAML, "pullRequest:")
	editedYAML := strings.Replace(editorYAML, `alert: "off"`, `alert: "on"`, 1)
	require.Contains(t, editedYAML, `alert: "on"`)

	tests := []struct {
		name         string
		updatedYAML  string
		wantErr      string
		checkProfile func(t *testing.T, profile *minderv1.Profile)
	}{
		{
			name:        "preserves camelCase fields from editor",
			updatedYAML: editedYAML,
			checkProfile: func(t *testing.T, profile *minderv1.Profile) {
				t.Helper()
				assert.Equal(t, "Sample Profile", profile.GetDisplayName())
				assert.Equal(t, "on", profile.GetAlert())
				require.Len(t, profile.GetPullRequest(), 1)
				assert.Equal(t, "pull_request_rule", profile.GetPullRequest()[0].GetType())
			},
		},
		{
			name: "allows deleting pull request rules",
			updatedYAML: `version: v1
type: profile
name: acme-github-profile
display_name: Sample Profile
context:
  provider: github
alert: on
`,
			checkProfile: func(t *testing.T, profile *minderv1.Profile) {
				t.Helper()
				assert.Equal(t, "Sample Profile", profile.GetDisplayName())
				assert.Empty(t, profile.GetPullRequest())
			},
		},
		{
			name: "rejects unknown fields",
			updatedYAML: editorYAML + `
unknownField: value
`,
			wantErr: "unknown field \"unknownField\"",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			client := mockv1.NewMockProfileServiceClient(ctrl)

			var updated *minderv1.Profile
			if tt.wantErr == "" {
				client.EXPECT().
					UpdateProfile(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, req *minderv1.UpdateProfileRequest, _ ...grpc.CallOption) (
						*minderv1.UpdateProfileResponse, error,
					) {
						updated = req.GetProfile()
						return &minderv1.UpdateProfileResponse{Profile: updated}, nil
					})
			}

			cmd := &cobra.Command{}
			cmd.SetErr(&bytes.Buffer{})
			err := updateProfile(client, oldProfile, []byte(tt.updatedYAML), cmd)

			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				assert.Nil(t, updated)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, updated)
			tt.checkProfile(t, updated)
		})
	}
}
