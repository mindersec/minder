// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package alert_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/mindersec/minder/internal/engine/actions/alert"
	"github.com/mindersec/minder/internal/engine/actions/alert/noop"
	"github.com/mindersec/minder/internal/engine/actions/alert/pull_request_comment"
	"github.com/mindersec/minder/internal/engine/actions/alert/security_advisory"
	engif "github.com/mindersec/minder/internal/engine/interfaces"
	"github.com/mindersec/minder/internal/providers/credentials"
	"github.com/mindersec/minder/internal/providers/testproviders"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/profiles/models"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
	mockprovifv1 "github.com/mindersec/minder/pkg/providers/v1/mock"
)

func gitOnlyProvider(_ *gomock.Controller) provifv1.Provider {
	return testproviders.NewGitProvider(credentials.NewEmptyCredential())
}

func gitHubProvider(ctrl *gomock.Controller) provifv1.Provider {
	return mockprovifv1.NewMockGitHub(ctrl)
}

func reviewPublisherProvider(ctrl *gomock.Controller) provifv1.Provider {
	return mockprovifv1.NewMockReviewPublisher(ctrl)
}

func TestNewRuleAlert(t *testing.T) {
	t.Parallel()

	saCfg := &pb.RuleType_Definition_Alert_AlertTypeSA{Severity: pb.Severity_VALUE_HIGH.String()}
	prCommentCfg := &pb.RuleType_Definition_Alert_AlertTypePRComment{ReviewMessage: "Please fix this"}

	tests := []struct {
		name     string
		alertCfg *pb.RuleType_Definition_Alert
		provider func(*gomock.Controller) provifv1.Provider
		// wantType is the type of the built alert; unused when an error is expected
		wantType engif.Action
		// wantState is the on/off state the built alert reports for an "on" setting
		wantState       models.ActionOpt
		wantErrContains string
		wantUnsupported bool
	}{
		{
			name:      "rule type without an alert falls back to noop",
			alertCfg:  nil,
			provider:  gitHubProvider,
			wantType:  &noop.Alert{},
			wantState: models.ActionOptOff,
		},
		{
			name:            "security advisory without its configuration is rejected",
			alertCfg:        &pb.RuleType_Definition_Alert{Type: security_advisory.AlertType},
			provider:        gitHubProvider,
			wantErrContains: "alert engine missing security-advisory configuration",
		},
		{
			name: "security advisory on non-GitHub provider reports unsupported provider",
			alertCfg: &pb.RuleType_Definition_Alert{
				Type:             security_advisory.AlertType,
				SecurityAdvisory: saCfg,
			},
			provider:        gitOnlyProvider,
			wantErrContains: "provider is not a GitHub provider",
			wantUnsupported: true,
		},
		{
			name: "security advisory on GitHub provider builds a security advisory alert",
			alertCfg: &pb.RuleType_Definition_Alert{
				Type:             security_advisory.AlertType,
				SecurityAdvisory: saCfg,
			},
			provider:  gitHubProvider,
			wantType:  &security_advisory.Alert{},
			wantState: models.ActionOptOn,
		},
		{
			name:     "pull request comment without its configuration is rejected",
			alertCfg: &pb.RuleType_Definition_Alert{Type: pull_request_comment.AlertType},
			provider: reviewPublisherProvider,
			// The message calls this "pull_request_review", so only match the stable part.
			wantErrContains: "alert engine missing",
		},
		{
			name: "pull request comment on provider that cannot publish reviews reports unsupported provider",
			alertCfg: &pb.RuleType_Definition_Alert{
				Type:               pull_request_comment.AlertType,
				PullRequestComment: prCommentCfg,
			},
			provider:        gitOnlyProvider,
			wantErrContains: "provider does not support publishing pull request reviews",
			wantUnsupported: true,
		},
		{
			name: "pull request comment on review publisher builds a pull request comment alert",
			alertCfg: &pb.RuleType_Definition_Alert{
				Type:               pull_request_comment.AlertType,
				PullRequestComment: prCommentCfg,
			},
			provider:  reviewPublisherProvider,
			wantType:  &pull_request_comment.Alert{},
			wantState: models.ActionOptOn,
		},
		{
			name:            "unknown alert type is rejected",
			alertCfg:        &pb.RuleType_Definition_Alert{Type: "carrier_pigeon"},
			provider:        gitHubProvider,
			wantErrContains: "unknown alert type: carrier_pigeon",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// No expectations: building an alert must not call the provider.
			ctrl := gomock.NewController(t)

			ruleType := &pb.RuleType{
				Name:                "rule_type_1",
				ShortFailureMessage: "This is a failure message",
				Def:                 &pb.RuleType_Definition{Alert: tt.alertCfg},
			}

			result, err := alert.NewRuleAlert(
				context.Background(), ruleType, tt.provider(ctrl), models.ActionOptOn)
			if tt.wantErrContains != "" {
				require.ErrorContains(t, err, tt.wantErrContains)
				if tt.wantUnsupported {
					require.ErrorIs(t, err, engif.ErrActionUnsupportedByProvider)
				} else {
					require.NotErrorIs(t, err, engif.ErrActionUnsupportedByProvider)
				}
				require.Nil(t, result)
				return
			}

			require.NoError(t, err)
			require.IsType(t, tt.wantType, result)
			require.Equal(t, alert.ActionType, result.Class())
			require.Equal(t, tt.wantState, result.GetOnOffState())
		})
	}
}
