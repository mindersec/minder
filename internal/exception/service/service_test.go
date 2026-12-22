// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package service

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	mockdb "github.com/mindersec/minder/database/mock"
	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
)

func TestCreate(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	projectID := uuid.New()
	entityID := uuid.New()
	expiresAt := time.Now().Add(24 * time.Hour)

	input := Exception{
		EntityID:       entityID,
		ProfileName:    "default",
		RuleName:       "vulnerability",
		Reason:         "Accepted risk",
		ReasonProvided: true,
		ExpiresAt:      expiresAt,
	}

	expected := db.Exception{
		ID:          uuid.New(),
		ProjectID:   projectID,
		EntityID:    entityID,
		ProfileName: "default",
		RuleName:    "vulnerability",
		Reason:      "Accepted risk",
		ExpiresAt:   expiresAt,
	}

	store.EXPECT().
		GetEntityByIDAndProject(gomock.Any(), db.GetEntityByIDAndProjectParams{
			ID:        entityID,
			ProjectID: projectID,
		}).
		Return(db.EntityInstance{
			ID:        entityID,
			ProjectID: projectID,
		}, nil)

	store.EXPECT().
		CreateException(gomock.Any(), db.CreateExceptionParams{
			ProjectID:      projectID,
			EntityID:       entityID,
			ProfileName:    "default",
			RuleName:       "vulnerability",
			Reason:         "Accepted risk",
			ReasonProvided: true,
			ExpiresAt:      expiresAt,
		}).
		Return(expected, nil)

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{
			ID: projectID,
		},
	})

	got, err := svc.Create(ctx, input)

	require.NoError(t, err)
	require.Equal(t, expected.ID, got.ID)
	require.Equal(t, expected.EntityID, got.EntityID)
	require.Equal(t, expected.ProfileName, got.ProfileName)
	require.Equal(t, expected.RuleName, got.RuleName)
	require.Equal(t, expected.Reason, got.Reason)
	require.Equal(t, expected.ExpiresAt, got.ExpiresAt)
	require.Equal(t, expected.CreatedAt, got.CreatedAt)
}

func TestCreateReasonMaxLength(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	projectID := uuid.New()
	entityID := uuid.New()
	expiresAt := time.Now().Add(24 * time.Hour)
	reason := strings.Repeat("a", MaxReasonLength)

	input := Exception{
		EntityID:       entityID,
		ProfileName:    "default",
		RuleName:       "vulnerability",
		Reason:         reason,
		ReasonProvided: true,
		ExpiresAt:      expiresAt,
	}

	expected := db.Exception{
		ID:          uuid.New(),
		ProjectID:   projectID,
		EntityID:    entityID,
		ProfileName: "default",
		RuleName:    "vulnerability",
		Reason:      reason,
		ExpiresAt:   expiresAt,
	}

	store.EXPECT().
		GetEntityByIDAndProject(gomock.Any(), db.GetEntityByIDAndProjectParams{
			ID:        entityID,
			ProjectID: projectID,
		}).
		Return(db.EntityInstance{
			ID:        entityID,
			ProjectID: projectID,
		}, nil)

	store.EXPECT().
		CreateException(gomock.Any(), db.CreateExceptionParams{
			ProjectID:      projectID,
			EntityID:       entityID,
			ProfileName:    "default",
			RuleName:       "vulnerability",
			Reason:         reason,
			ReasonProvided: true,
			ExpiresAt:      expiresAt,
		}).
		Return(expected, nil)

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{
			ID: projectID,
		},
	})

	got, err := svc.Create(ctx, input)

	require.NoError(t, err)
	require.Equal(t, reason, got.Reason)
}

func TestCreateReasonTooLong(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	input := Exception{
		Reason: strings.Repeat("a", MaxReasonLength+1),
	}

	got, err := svc.Create(context.Background(), input)

	require.ErrorContains(t, err, "reason must not exceed")
	require.Nil(t, got)
}

func TestValidateExpiry(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, time.March, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name      string
		expiresAt time.Time
		wantError string
	}{
		{name: "past", expiresAt: now.Add(-time.Second), wantError: "must be in the future"},
		{name: "now", expiresAt: now, wantError: "must be in the future"},
		{name: "future", expiresAt: now.Add(time.Second)},
		{name: "maximum across a leap day", expiresAt: now.AddDate(1, 0, 0)},
		{name: "over maximum", expiresAt: now.Add(366*24*time.Hour + time.Nanosecond), wantError: "within 366 days"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := validateExpiry(now, tt.expiresAt)
			if tt.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.wantError)
				require.Equal(t, codes.InvalidArgument, status.Code(err))
			}
		})
	}
}

func TestCreateRejectsInvalidExpiry(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		duration time.Duration
	}{
		{name: "past expiry", duration: -time.Hour},
		{name: "expiry over maximum", duration: 367 * 24 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctrl := gomock.NewController(t)
			store := mockdb.NewMockStore(ctrl)
			svc := NewService(store)
			projectID := uuid.New()
			ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
				Project: engcontext.Project{ID: projectID},
			})
			// No database calls are expected for invalid expiries.
			got, err := svc.Create(ctx, Exception{
				EntityID:  uuid.New(),
				ExpiresAt: time.Now().Add(tt.duration),
			})
			require.Nil(t, got)
			require.Equal(t, codes.InvalidArgument, status.Code(err))
		})
	}
}

func TestCreateReasonOmitted(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	projectID := uuid.New()
	entityID := uuid.New()
	expiresAt := time.Now().Add(24 * time.Hour)

	input := Exception{
		EntityID:    entityID,
		ProfileName: "default",
		RuleName:    "vulnerability",
		ExpiresAt:   expiresAt,
	}

	expected := db.Exception{
		ID:          uuid.New(),
		ProjectID:   projectID,
		EntityID:    entityID,
		ProfileName: "default",
		RuleName:    "vulnerability",
		Reason:      "Previously accepted risk",
		ExpiresAt:   expiresAt,
	}

	store.EXPECT().
		GetEntityByIDAndProject(gomock.Any(), db.GetEntityByIDAndProjectParams{
			ID:        entityID,
			ProjectID: projectID,
		}).
		Return(db.EntityInstance{
			ID:        entityID,
			ProjectID: projectID,
		}, nil)

	store.EXPECT().
		CreateException(gomock.Any(), db.CreateExceptionParams{
			ProjectID:      projectID,
			EntityID:       entityID,
			ProfileName:    "default",
			RuleName:       "vulnerability",
			Reason:         "",
			ReasonProvided: false,
			ExpiresAt:      expiresAt,
		}).
		Return(expected, nil)

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{
			ID: projectID,
		},
	})

	got, err := svc.Create(ctx, input)

	require.NoError(t, err)
	require.Equal(t, "Previously accepted risk", got.Reason)
}

func TestCreateEntityWrongProject(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	projectID := uuid.New()
	entityID := uuid.New()

	input := Exception{
		EntityID:    entityID,
		ProfileName: "default",
		RuleName:    "vulnerability",
		ExpiresAt:   time.Now().Add(24 * time.Hour),
	}

	// The entity is in another project, so the project-scoped lookup finds nothing.
	store.EXPECT().
		GetEntityByIDAndProject(gomock.Any(), db.GetEntityByIDAndProjectParams{
			ID:        entityID,
			ProjectID: projectID,
		}).
		Return(db.EntityInstance{}, sql.ErrNoRows)

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{
			ID: projectID,
		},
	})

	got, err := svc.Create(ctx, input)

	require.Nil(t, got)
	require.Equal(t, codes.NotFound, status.Code(err))
	require.ErrorContains(t, err, "not found")
}

func TestCreateEntityLookupError(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	projectID := uuid.New()
	entityID := uuid.New()

	input := Exception{
		EntityID:  entityID,
		ExpiresAt: time.Now().Add(24 * time.Hour),
	}

	store.EXPECT().
		GetEntityByIDAndProject(gomock.Any(), db.GetEntityByIDAndProjectParams{
			ID:        entityID,
			ProjectID: projectID,
		}).
		Return(db.EntityInstance{}, sql.ErrNoRows)

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{
			ID: projectID,
		},
	})

	got, err := svc.Create(ctx, input)

	require.Nil(t, got)
	require.Equal(t, codes.NotFound, status.Code(err))
	require.ErrorContains(t, err, "not found")
}

func TestCreateEntityLookupUnexpectedError(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	projectID := uuid.New()
	entityID := uuid.New()
	dbErr := errors.New("database connection failed")

	input := Exception{
		EntityID:  entityID,
		ExpiresAt: time.Now().Add(24 * time.Hour),
	}

	store.EXPECT().
		GetEntityByIDAndProject(gomock.Any(), db.GetEntityByIDAndProjectParams{
			ID:        entityID,
			ProjectID: projectID,
		}).
		Return(db.EntityInstance{}, dbErr)

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{
			ID: projectID,
		},
	})

	got, err := svc.Create(ctx, input)

	require.ErrorIs(t, err, dbErr)
	require.Nil(t, got)
	require.Equal(t, codes.Unknown, status.Code(err))
}

func TestCreateError(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	projectID := uuid.New()
	entityID := uuid.New()
	expiresAt := time.Now().Add(24 * time.Hour)
	dbErr := errors.New("database error")

	input := Exception{
		EntityID:       entityID,
		ProfileName:    "default",
		RuleName:       "vulnerability",
		Reason:         "Accepted risk",
		ReasonProvided: true,
		ExpiresAt:      expiresAt,
	}

	store.EXPECT().
		GetEntityByIDAndProject(gomock.Any(), db.GetEntityByIDAndProjectParams{
			ID:        entityID,
			ProjectID: projectID,
		}).
		Return(db.EntityInstance{
			ID:        entityID,
			ProjectID: projectID,
		}, nil)

	store.EXPECT().
		CreateException(gomock.Any(), gomock.Any()).
		Return(db.Exception{}, dbErr)

	ctx := engcontext.WithEntityContext(context.Background(), &engcontext.EntityContext{
		Project: engcontext.Project{
			ID: projectID,
		},
	})

	got, err := svc.Create(ctx, input)

	require.ErrorIs(t, err, dbErr)
	require.Nil(t, got)
}

func TestList(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	projectID := uuid.New()
	expected := []db.Exception{
		{
			ID:          uuid.New(),
			ProjectID:   projectID,
			EntityID:    uuid.New(),
			ProfileName: "default",
			RuleName:    "vulnerability",
			Reason:      "Accepted risk",
			ExpiresAt:   time.Now().Add(24 * time.Hour),
		},
	}

	store.EXPECT().
		ListExceptions(gomock.Any(), projectID).
		Return(expected, nil)

	got, err := svc.List(context.Background(), projectID)

	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, expected[0].ID, got[0].ID)
	require.Equal(t, expected[0].EntityID, got[0].EntityID)
	require.Equal(t, expected[0].ProfileName, got[0].ProfileName)
	require.Equal(t, expected[0].RuleName, got[0].RuleName)
	require.Equal(t, expected[0].Reason, got[0].Reason)
	require.Equal(t, expected[0].ExpiresAt, got[0].ExpiresAt)
	require.Equal(t, expected[0].CreatedAt, got[0].CreatedAt)
}

func TestListError(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	dbErr := errors.New("database error")
	projectID := uuid.New()

	store.EXPECT().
		ListExceptions(gomock.Any(), projectID).
		Return(nil, dbErr)

	got, err := svc.List(context.Background(), projectID)

	require.ErrorIs(t, err, dbErr)
	require.Nil(t, got)
}

func TestDelete(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	id := uuid.New()
	projectID := uuid.New()

	store.EXPECT().
		DeleteException(gomock.Any(), db.DeleteExceptionParams{
			ID:        id,
			ProjectID: projectID,
		}).
		Return(int64(1), nil)

	err := svc.Delete(context.Background(), id, projectID)

	require.NoError(t, err)
}

func TestDeleteError(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	dbErr := errors.New("database error")
	id := uuid.New()
	projectID := uuid.New()

	store.EXPECT().
		DeleteException(gomock.Any(), db.DeleteExceptionParams{
			ID:        id,
			ProjectID: projectID,
		}).
		Return(int64(0), dbErr)

	err := svc.Delete(context.Background(), id, projectID)

	require.ErrorIs(t, err, dbErr)
}

func TestDeleteNotFound(t *testing.T) {
	t.Parallel()
	ctrl := gomock.NewController(t)
	store := mockdb.NewMockStore(ctrl)
	svc := NewService(store)

	id := uuid.New()
	projectID := uuid.New()

	store.EXPECT().
		DeleteException(gomock.Any(), db.DeleteExceptionParams{
			ID:        id,
			ProjectID: projectID,
		}).
		Return(int64(0), nil)

	err := svc.Delete(context.Background(), id, projectID)

	require.Error(t, err)
	require.Equal(t, codes.NotFound, status.Code(err))
}
