// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package remediationparams_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/remediationparams"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestValidateEntity(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		remediationType string
		entity          pb.Entity
		wantErr         error
		wantErrContains string
	}{
		// rest works with any entity
		{name: "rest on repository", remediationType: "rest", entity: pb.Entity_ENTITY_REPOSITORIES},
		{name: "rest on pull request", remediationType: "rest", entity: pb.Entity_ENTITY_PULL_REQUESTS},
		{name: "rest on artifact", remediationType: "rest", entity: pb.Entity_ENTITY_ARTIFACTS},
		{name: "rest on release", remediationType: "rest", entity: pb.Entity_ENTITY_RELEASE},
		{name: "rest on build", remediationType: "rest", entity: pb.Entity_ENTITY_BUILD},

		// pull_request, issue and gh_branch_protection need a repository
		{name: "pull_request on repository", remediationType: "pull_request", entity: pb.Entity_ENTITY_REPOSITORIES},
		{
			name:            "pull_request on pull request",
			remediationType: "pull_request",
			entity:          pb.Entity_ENTITY_PULL_REQUESTS,
			wantErr:         remediationparams.ErrUnsupportedEntity,
			wantErrContains: "pull_request remediation only supports repository entities, got pull_request",
		},
		{
			name:            "pull_request on artifact",
			remediationType: "pull_request",
			entity:          pb.Entity_ENTITY_ARTIFACTS,
			wantErr:         remediationparams.ErrUnsupportedEntity,
			wantErrContains: "pull_request remediation only supports repository entities, got artifact",
		},
		{name: "issue on repository", remediationType: "issue", entity: pb.Entity_ENTITY_REPOSITORIES},
		{
			name:            "issue on pull request",
			remediationType: "issue",
			entity:          pb.Entity_ENTITY_PULL_REQUESTS,
			wantErr:         remediationparams.ErrUnsupportedEntity,
			wantErrContains: "issue remediation only supports repository entities, got pull_request",
		},
		{
			name:            "issue on artifact",
			remediationType: "issue",
			entity:          pb.Entity_ENTITY_ARTIFACTS,
			wantErr:         remediationparams.ErrUnsupportedEntity,
			wantErrContains: "issue remediation only supports repository entities, got artifact",
		},
		{
			name:            "gh_branch_protection on repository",
			remediationType: "gh_branch_protection",
			entity:          pb.Entity_ENTITY_REPOSITORIES,
		},
		{
			name:            "gh_branch_protection on pull request",
			remediationType: "gh_branch_protection",
			entity:          pb.Entity_ENTITY_PULL_REQUESTS,
			wantErr:         remediationparams.ErrUnsupportedEntity,
			wantErrContains: "gh_branch_protection remediation only supports repository entities, got pull_request",
		},
		{
			name:            "gh_branch_protection on artifact",
			remediationType: "gh_branch_protection",
			entity:          pb.Entity_ENTITY_ARTIFACTS,
			wantErr:         remediationparams.ErrUnsupportedEntity,
			wantErrContains: "gh_branch_protection remediation only supports repository entities, got artifact",
		},

		// pull_request_comment needs a pull request
		{
			name:            "pull_request_comment on pull request",
			remediationType: "pull_request_comment",
			entity:          pb.Entity_ENTITY_PULL_REQUESTS,
		},
		{
			name:            "pull_request_comment on repository",
			remediationType: "pull_request_comment",
			entity:          pb.Entity_ENTITY_REPOSITORIES,
			wantErr:         remediationparams.ErrUnsupportedEntity,
			wantErrContains: "pull_request_comment remediation only supports pull_request entities, got repository",
		},
		{
			name:            "pull_request_comment on artifact",
			remediationType: "pull_request_comment",
			entity:          pb.Entity_ENTITY_ARTIFACTS,
			wantErr:         remediationparams.ErrUnsupportedEntity,
			wantErrContains: "pull_request_comment remediation only supports pull_request entities, got artifact",
		},

		// no remediation, or a type other validators reject, is not checked here
		{name: "no remediation", remediationType: "", entity: pb.Entity_ENTITY_ARTIFACTS},
		{name: "unknown remediation type", remediationType: "carrier_pigeon", entity: pb.Entity_ENTITY_ARTIFACTS},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := remediationparams.ValidateEntity(tt.remediationType, tt.entity)
			if tt.wantErr == nil {
				require.NoError(t, err)
				return
			}
			require.ErrorIs(t, err, tt.wantErr)
			require.ErrorContains(t, err, tt.wantErrContains)
		})
	}
}
