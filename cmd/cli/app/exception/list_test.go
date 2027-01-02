// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package exception

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mindersec/minder/cmd/cli/app"
	"github.com/mindersec/minder/internal/util/cli"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	mockv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1/mock"
)

//nolint:paralleltest // Cannot run in parallel because it swaps global Viper/Stdout state and terminal width
func TestListCommand(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	expiresAt := timestamppb.New(time.Date(2027, 1, 16, 0, 0, 0, 0, time.UTC))
	setupSuccessWithExpiry := func(t *testing.T, ctrl *gomock.Controller, expiry *timestamppb.Timestamp) context.Context {
		t.Helper()

		client := mockv1.NewMockExceptionServiceClient(ctrl)
		response := &minderv1.ListExceptionsResponse{
			Exceptions: []*minderv1.Exception{
				{
					Id: "exception-123",
					Entity: &minderv1.EntityInstance{
						Id:   "entity-123",
						Name: "example/repository",
					},
					ExpiresAt:   expiry,
					ProfileName: "security",
					RuleName:    "dependency-vulnerability",
					Reason:      "Remediation planned for the next release",
				},
			},
		}

		client.EXPECT().
			ListExceptions(gomock.Any(), gomock.Cond(func(req *minderv1.ListExceptionsRequest) bool {
				return req.GetContext().GetProject() == "project-123"
			})).
			Return(response, nil).
			Times(1)

		return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
	}
	setupSuccess := func(t *testing.T, ctrl *gomock.Controller) context.Context {
		t.Helper()
		return setupSuccessWithExpiry(t, ctrl, expiresAt)
	}

	setupWithoutReason := func(t *testing.T, ctrl *gomock.Controller) context.Context {
		t.Helper()

		client := mockv1.NewMockExceptionServiceClient(ctrl)
		response := &minderv1.ListExceptionsResponse{
			Exceptions: []*minderv1.Exception{
				{
					Id: "exception-123",
					Entity: &minderv1.EntityInstance{
						Id:   "entity-123",
						Name: "example/repository",
					},
					ExpiresAt:   expiresAt,
					ProfileName: "security",
					RuleName:    "dependency-vulnerability",
					Reason:      "",
				},
			},
		}

		client.EXPECT().
			ListExceptions(
				gomock.Any(),
				gomock.Cond(func(req *minderv1.ListExceptionsRequest) bool {
					return req.GetContext().GetProject() == "project-123"
				}),
			).
			Return(response, nil).
			Times(1)

		return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
	}

	tests := []cli.CmdTestCase{
		{
			Name:               "table output with relative expiry",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.Table},
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()
				// Leave half an hour of headroom so the two largest units stay stable while the CLI runs.
				expiry := timestamppb.New(time.Now().Add(6*24*time.Hour + 3*time.Hour + 30*time.Minute))
				return setupSuccessWithExpiry(t, ctrl, expiry)
			},
			GoldenFileName: "list_relative.table",
		},
		{
			Name:               "table output with absolute expiry",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.Table, "--absolute-time"},
			SkipDefaultProject: true,
			MockSetup:          setupSuccess,
			GoldenFileName:     "list_populated.table",
		},
		{
			Name:               "table output without a reason",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.Table, "--absolute-time"},
			SkipDefaultProject: true,
			MockSetup:          setupWithoutReason,
			GoldenFileName:     "list_without_reason.table",
		},
		{
			Name:               "table output empty",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.Table},
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				client := mockv1.NewMockExceptionServiceClient(ctrl)
				client.EXPECT().
					ListExceptions(
						gomock.Any(),
						gomock.Cond(func(req *minderv1.ListExceptionsRequest) bool {
							return req.GetContext().GetProject() == "project-123"
						}),
					).
					Return(&minderv1.ListExceptionsResponse{}, nil).
					Times(1)

				return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
			},
			GoldenFileName: "list_empty.table",
		},
		{
			Name:               "json output",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.JSON},
			SkipDefaultProject: true,
			MockSetup:          setupSuccess,
			GoldenFileName:     "list_populated.json",
		},
		{
			Name:               "yaml output",
			Args:               []string{"exception", "list", "-j", "project-123", "-o", app.YAML},
			SkipDefaultProject: true,
			MockSetup:          setupSuccess,
			GoldenFileName:     "list_populated.yaml",
		},
		{
			Name:               "grpc error handling",
			Args:               []string{"exception", "list", "-j", "project-123"},
			SkipDefaultProject: true,
			MockSetup: func(t *testing.T, ctrl *gomock.Controller) context.Context {
				t.Helper()

				client := mockv1.NewMockExceptionServiceClient(ctrl)
				client.EXPECT().
					ListExceptions(
						gomock.Any(),
						gomock.Cond(func(req *minderv1.ListExceptionsRequest) bool {
							return req.GetContext().GetProject() == "project-123"
						}),
					).
					Return(nil, status.Error(codes.Internal, "server error")).
					Times(1)

				return cli.WithRPCClient[minderv1.ExceptionServiceClient](context.Background(), client)
			},
			ExpectedError: "server error",
		},
		{
			Name:               "invalid output format",
			Args:               []string{"exception", "list", "-o", "invalid_format"},
			SkipDefaultProject: true,
			ExpectedError:      "invalid argument",
		},
		{
			Name:               "rejects unexpected positional arguments",
			Args:               []string{"exception", "list", "unexpected-arg"},
			SkipDefaultProject: true,
			ExpectedError:      `unknown command "unexpected-arg" for "minder exception list"`,
		},
	}

	cli.RunCmdTests(t, tests, ExceptionCmd)
}

func TestRelativeExpiry(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, time.March, 31, 12, 0, 0, 0, time.UTC)
	local := time.FixedZone("IST", 5*3600+30*60)
	tests := []struct {
		name      string
		start     time.Time
		expiresAt time.Time
		want      string
	}{
		{name: "expired", start: now, expiresAt: now.Add(-time.Second), want: "expired"},
		{name: "now", start: now, expiresAt: now, want: "expired"},
		{name: "subsecond", start: now, expiresAt: now.Add(time.Millisecond), want: "less than a second"},
		{name: "seconds", start: now, expiresAt: now.Add(30 * time.Second), want: "30 seconds"},
		{name: "minutes and seconds", start: now, expiresAt: now.Add(90 * time.Second), want: "1 minute, 30 seconds"},
		{name: "hours and minutes", start: now, expiresAt: now.Add(150 * time.Minute), want: "2 hours, 30 minutes"},
		{name: "days and hours", start: now, expiresAt: now.Add(51 * time.Hour), want: "2 days, 3 hours"},
		{name: "weeks and days", start: now, expiresAt: now.Add(16 * 24 * time.Hour), want: "2 weeks, 2 days"},
		{
			name:      "month end",
			start:     now,
			expiresAt: time.Date(2026, time.April, 30, 12, 0, 0, 0, time.UTC),
			want:      "1 month",
		},
		{
			name:      "before month end",
			start:     now,
			expiresAt: time.Date(2026, time.April, 30, 11, 0, 0, 0, time.UTC),
			want:      "4 weeks, 1 day",
		},
		{
			name:      "month and weeks",
			start:     now,
			expiresAt: time.Date(2026, time.May, 21, 12, 0, 0, 0, time.UTC),
			want:      "1 month, 3 weeks",
		},
		{
			name:      "two months",
			start:     now,
			expiresAt: time.Date(2026, time.May, 31, 12, 0, 0, 0, time.UTC),
			want:      "2 months",
		},
		{
			name:      "leap year month end",
			start:     time.Date(2028, time.January, 31, 12, 0, 0, 0, time.UTC),
			expiresAt: time.Date(2028, time.February, 29, 12, 0, 0, 0, time.UTC),
			want:      "1 month",
		},
		{
			name:      "month end in local time",
			start:     time.Date(2026, time.March, 31, 1, 0, 0, 0, local),
			expiresAt: time.Date(2026, time.April, 30, 1, 0, 0, 0, local).UTC(),
			want:      "1 month",
		},
		{
			name:      "year rollover",
			start:     time.Date(2026, time.November, 30, 12, 0, 0, 0, time.UTC),
			expiresAt: time.Date(2027, time.January, 30, 12, 0, 0, 0, time.UTC),
			want:      "2 months",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, relativeExpiry(tt.start, tt.expiresAt))
		})
	}
}
