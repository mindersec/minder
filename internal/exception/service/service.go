// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package service contains the business logic for exceptions.
package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	"github.com/mindersec/minder/internal/util"
)

// MaxReasonLength is the maximum number of characters allowed in an exception reason.
const MaxReasonLength = 500

// maxExpiryDays allows twelve calendar months even when the period includes a leap day.
const maxExpiryDays = 366

//go:generate go run go.uber.org/mock/mockgen -package mock_$GOPACKAGE -destination=./mock/$GOFILE -source=./$GOFILE

// Exception represents an exception.
type Exception struct {
	ID             uuid.UUID
	EntityID       uuid.UUID
	ProfileName    string
	RuleName       string
	Reason         string
	ReasonProvided bool
	ExpiresAt      time.Time
	CreatedAt      time.Time
}

// Service encapsulates logic related to exceptions.
type Service interface {
	Create(ctx context.Context, exception Exception) (*Exception, error)
	List(ctx context.Context, projectID uuid.UUID) ([]Exception, error)
	Delete(ctx context.Context, id uuid.UUID, projectID uuid.UUID) error
}

// Ensure that service implements Service.
var _ Service = (*exceptionService)(nil)

type exceptionService struct {
	store db.Store
}

// NewService creates a new exception service.
func NewService(store db.Store) Service {
	return &exceptionService{
		store: store,
	}
}

// Create creates an exception.
func (s *exceptionService) Create(
	ctx context.Context,
	exception Exception,
) (*Exception, error) {
	if utf8.RuneCountInString(exception.Reason) > MaxReasonLength {
		return nil, fmt.Errorf("reason must not exceed %d characters", MaxReasonLength)
	}
	if err := validateExpiry(time.Now(), exception.ExpiresAt); err != nil {
		return nil, err
	}
	entityCtx := engcontext.EntityFromContext(ctx)
	projectID := entityCtx.Project.ID

	// Verify that the entity belongs to the project.
	_, err := s.store.GetEntityByIDAndProject(ctx, db.GetEntityByIDAndProjectParams{
		ID:        exception.EntityID,
		ProjectID: projectID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, util.UserVisibleError(codes.NotFound, "entity %s not found", exception.EntityID)
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get entity: %w", err)
	}
	created, err := s.store.CreateException(ctx, db.CreateExceptionParams{
		ProjectID:      projectID,
		EntityID:       exception.EntityID,
		ProfileName:    exception.ProfileName,
		RuleName:       exception.RuleName,
		Reason:         exception.Reason,
		ReasonProvided: exception.ReasonProvided,
		ExpiresAt:      exception.ExpiresAt,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create exception: %w", err)
	}

	return &Exception{
		ID:          created.ID,
		EntityID:    created.EntityID,
		ProfileName: created.ProfileName,
		RuleName:    created.RuleName,
		Reason:      created.Reason,
		ExpiresAt:   created.ExpiresAt,
		CreatedAt:   created.CreatedAt,
	}, nil
}

func validateExpiry(now, expiresAt time.Time) error {
	if !expiresAt.After(now) {
		return util.UserVisibleError(codes.InvalidArgument, "exception expiry must be in the future")
	}
	if expiresAt.After(now.Add(maxExpiryDays * 24 * time.Hour)) {
		return util.UserVisibleError(codes.InvalidArgument, "exception expiry must be within %d days", maxExpiryDays)
	}
	return nil
}

// List lists active exceptions for a project.
func (s *exceptionService) List(
	ctx context.Context,
	projectID uuid.UUID,
) ([]Exception, error) {
	exceptions, err := s.store.ListExceptions(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("failed to list exceptions: %w", err)
	}

	result := make([]Exception, 0, len(exceptions))
	for _, exception := range exceptions {
		result = append(result, Exception{
			ID:          exception.ID,
			EntityID:    exception.EntityID,
			ProfileName: exception.ProfileName,
			RuleName:    exception.RuleName,
			Reason:      exception.Reason,
			ExpiresAt:   exception.ExpiresAt,
			CreatedAt:   exception.CreatedAt,
		})
	}

	return result, nil
}

// Delete deletes an exception from a project.
func (s *exceptionService) Delete(
	ctx context.Context,
	id uuid.UUID,
	projectID uuid.UUID,
) error {
	rowsAffected, err := s.store.DeleteException(ctx, db.DeleteExceptionParams{
		ID:        id,
		ProjectID: projectID,
	})
	if err != nil {
		return fmt.Errorf("failed to delete exception: %w", err)
	}
	if rowsAffected == 0 {
		return util.UserVisibleError(codes.NotFound, "exception with id %s not found in project %s", id, projectID)
	}

	return nil
}
