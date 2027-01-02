// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletype

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

func TestDeleteRuleTypesSortsFailures(t *testing.T) {
	t.Parallel()

	ctrl := gomock.NewController(t)
	client := mockv1.NewMockRuleTypeServiceClient(ctrl)

	failures := map[string]error{
		"in_use":      status.Error(codes.FailedPrecondition, "cannot delete: rule type in_use is used by profiles p1, p2"),
		"bundled":     status.Error(codes.InvalidArgument, "cannot delete rule type from bundle"),
		"denied":      status.Error(codes.PermissionDenied, "user is not authorized"),
		"gone":        status.Error(codes.NotFound, "rule type gone not found"),
		"unreachable": status.Error(codes.Unavailable, "connection refused"),
	}
	client.EXPECT().
		DeleteRuleType(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, in *minderv1.DeleteRuleTypeRequest, _ ...grpc.CallOption) (*minderv1.DeleteRuleTypeResponse, error) {
			if err, ok := failures[in.GetId()]; ok {
				return nil, err
			}
			return &minderv1.DeleteRuleTypeResponse{}, nil
		}).
		Times(6)

	var toDelete []*minderv1.RuleType
	for _, name := range []string{"ok", "in_use", "bundled", "denied", "gone", "unreachable"} {
		id := name
		toDelete = append(toDelete, &minderv1.RuleType{Id: &id, Name: name})
	}

	deleted, referenced, failed := deleteRuleTypes(context.Background(), client, toDelete, "project")

	assert.Equal(t, []string{"ok"}, deleted)
	assert.Equal(t, []ruleTypeBlock{{Name: "in_use", Profiles: []string{"p1", "p2"}}}, referenced)
	assert.Equal(t, []failedRuleType{
		{Name: "bundled", Reason: "cannot delete rule type from bundle"},
		{Name: "denied", Reason: "user is not authorized"},
		{Name: "gone", Reason: "rule type gone not found"},
		{Name: "unreachable", Reason: "connection refused"},
	}, failed)
}
