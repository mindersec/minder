// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package controlplane

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/microcosm-cc/bluemonday"
	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/engcontext"
	regoeval "github.com/mindersec/minder/internal/engine/eval/rego"
	"github.com/mindersec/minder/internal/logger"
	"github.com/mindersec/minder/internal/util"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/ruletypes"
)

const regoV0DeprecationWarning = "This rule type uses Rego V0 syntax. " +
	"Please migrate to V1 using `opa fmt --v0-v1`. " +
	"V0 support will be removed in a future release."

const maxReadableStringSize = 3 * 1 << 10 // 3kB

var errInvalidRuleType = errors.New("invalid rule type")

// ListRuleTypes is a method to list all rule types for a given context
func (s *Server) ListRuleTypes(
	ctx context.Context,
	_ *minderv1.ListRuleTypesRequest,
) (*minderv1.ListRuleTypesResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)

	err := entityCtx.ValidateProject(ctx, s.store)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "error in entity context: %v", err)
	}

	lrt, err := s.store.ListRuleTypesByProject(ctx, entityCtx.Project.ID)
	if err != nil {
		return nil, status.Errorf(codes.Unknown, "failed to get rule types: %s", err)
	}

	resp := &minderv1.ListRuleTypesResponse{}

	for idx := range lrt {
		rt := lrt[idx]
		rtpb, err := ruletypes.RuleTypePBFromDB(&rt)
		if err != nil {
			return nil, fmt.Errorf("cannot convert rule type %s to pb: %v", rt.Name, err)
		}

		resp.RuleTypes = append(resp.RuleTypes, rtpb)
	}

	// Telemetry logging
	logger.BusinessRecord(ctx).Project = entityCtx.Project.ID

	return resp, nil
}

// GetRuleTypeByName is a method to get a rule type by name
func (s *Server) GetRuleTypeByName(
	ctx context.Context,
	in *minderv1.GetRuleTypeByNameRequest,
) (*minderv1.GetRuleTypeByNameResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)

	err := entityCtx.ValidateProject(ctx, s.store)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "error in entity context: %v", err)
	}

	resp := &minderv1.GetRuleTypeByNameResponse{}

	rtdb, err := s.store.GetRuleTypeByName(ctx, db.GetRuleTypeByNameParams{
		// TODO: Add option to fetch rule types from parent projects too
		Projects: []uuid.UUID{entityCtx.Project.ID},
		Name:     in.GetName(),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, util.UserVisibleError(codes.NotFound, "rule type %s not found", in.GetName())
	} else if err != nil {
		return nil, status.Errorf(codes.Unknown, "failed to get rule type: %s", err)
	}

	rt, err := ruletypes.RuleTypePBFromDB(&rtdb)
	if err != nil {
		return nil, fmt.Errorf("cannot convert rule type %s to pb: %v", rtdb.Name, err)
	}

	resp.RuleType = rt

	// Telemetry logging
	logger.BusinessRecord(ctx).Project = rtdb.ProjectID
	logger.BusinessRecord(ctx).RuleType = logger.RuleType{Name: rtdb.Name, ID: rtdb.ID}

	return resp, nil
}

// GetRuleTypeById is a method to get a rule type by id
func (s *Server) GetRuleTypeById(
	ctx context.Context,
	in *minderv1.GetRuleTypeByIdRequest,
) (*minderv1.GetRuleTypeByIdResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)

	err := entityCtx.ValidateProject(ctx, s.store)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "error in entity context: %v", err)
	}

	resp := &minderv1.GetRuleTypeByIdResponse{}

	parsedRuleTypeID, err := uuid.Parse(in.GetId())
	if err != nil {
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid rule type ID")
	}

	rtdb, err := s.store.GetRuleTypeByID(ctx, db.GetRuleTypeByIDParams{
		Projects: []uuid.UUID{entityCtx.Project.ID},
		ID:       parsedRuleTypeID,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, util.UserVisibleError(codes.NotFound, "rule type %s not found", in.GetId())
	} else if err != nil {
		return nil, status.Errorf(codes.Unknown, "failed to get rule type: %s", err)
	}

	rt, err := ruletypes.RuleTypePBFromDB(&rtdb)
	if err != nil {
		return nil, fmt.Errorf("cannot convert rule type %s to pb: %v", rtdb.Name, err)
	}

	resp.RuleType = rt

	// Telemetry logging
	logger.BusinessRecord(ctx).Project = rtdb.ProjectID
	logger.BusinessRecord(ctx).RuleType = logger.RuleType{Name: rtdb.Name, ID: rtdb.ID}

	return resp, nil
}

func validateRuleTypeRequest(rt *minderv1.RuleType) error {
	if rt == nil {
		return util.UserVisibleError(codes.InvalidArgument, "rule type must be specified")
	}

	guidance := rt.GetGuidance()
	if err := validateSizeAndUTF8(guidance); err != nil {
		return util.UserVisibleError(codes.InvalidArgument, "%s", err)
	}
	if err := sanitizeMarkdown(guidance); err != nil {
		return util.UserVisibleError(codes.InvalidArgument, "%s", err)
	}
	if err := validateMarkdown(guidance); err != nil {
		return util.UserVisibleError(codes.InvalidArgument, "%s", err)
	}

	return nil
}

// CreateRuleType is a method to create a rule type
func (s *Server) CreateRuleType(
	ctx context.Context,
	crt *minderv1.CreateRuleTypeRequest,
) (*minderv1.CreateRuleTypeResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	err := entityCtx.ValidateProject(ctx, s.store)
	if err != nil {
		return nil, util.UserVisibleError(codes.InvalidArgument, "error in entity context: %v", err)
	}

	projectID := entityCtx.Project.ID

	if err := validateRuleTypeRequest(crt.GetRuleType()); err != nil {
		return nil, err
	}

	newRuleType, err := db.WithTransaction(s.store, func(qtx db.ExtendQuerier) (*minderv1.RuleType, error) {
		return s.ruleTypes.CreateRuleType(ctx, projectID, uuid.Nil, crt.GetRuleType(), qtx)
	})
	if err != nil {
		if userErr := userVisibleRuleTypeError(err); userErr != nil {
			return nil, userErr
		}
		if errors.Is(err, ruletypes.ErrRuleAlreadyExists) {
			return nil, util.UserVisibleError(codes.AlreadyExists, "rule type %s already exists", crt.RuleType.GetName())
		}
		return nil, status.Errorf(codes.Unknown, "failed to create rule type: %s", err)
	}

	return &minderv1.CreateRuleTypeResponse{
		RuleType: newRuleType,
		Warnings: regoVersionWarnings(crt.GetRuleType()),
	}, nil
}

// UpdateRuleType is a method to update a rule type
func (s *Server) UpdateRuleType(
	ctx context.Context,
	urt *minderv1.UpdateRuleTypeRequest,
) (*minderv1.UpdateRuleTypeResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)
	err := entityCtx.ValidateProject(ctx, s.store)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "error in entity context: %v", err)
	}

	projectID := entityCtx.Project.ID

	if err := validateRuleTypeRequest(urt.GetRuleType()); err != nil {
		return nil, err
	}

	updatedRuleType, err := db.WithTransaction(s.store, func(qtx db.ExtendQuerier) (*minderv1.RuleType, error) {
		return s.ruleTypes.UpdateRuleType(ctx, projectID, uuid.Nil, urt.GetRuleType(), qtx)
	})
	if err != nil {
		if userErr := userVisibleRuleTypeError(err); userErr != nil {
			return nil, userErr
		}
		if errors.Is(err, ruletypes.ErrRuleNotFound) {
			return nil, util.UserVisibleError(codes.NotFound, "rule type %s not found", urt.RuleType.GetName())
		}
		return nil, status.Errorf(codes.Unknown, "failed to update rule type: %s", err)
	}

	return &minderv1.UpdateRuleTypeResponse{
		RuleType: updatedRuleType,
		Warnings: regoVersionWarnings(urt.GetRuleType()),
	}, nil
}

// userVisibleRuleTypeError maps the errors that rule type creation and update
// report in the same way. It returns nil for any other error.
func userVisibleRuleTypeError(err error) *util.NiceStatus {
	if userErr, ok := errors.AsType[*util.NiceStatus](err); ok {
		return userErr
	}
	if errors.Is(err, ruletypes.ErrRuleTypeInvalid) {
		return util.UserVisibleError(codes.InvalidArgument, "invalid rule type definition: %s", err)
	}
	if errors.Is(err, ruletypes.ErrDataSourceNotFound) {
		return util.UserVisibleError(codes.InvalidArgument, "%s", err.Error())
	}
	return nil
}

func regoVersionWarnings(ruleType *minderv1.RuleType) []string {
	eval := ruleType.GetDef().GetEval()
	if eval.GetType() != regoeval.RegoEvalType || eval.GetRego().GetDef() == "" {
		return nil
	}

	if regoeval.DetectRegoVersion(eval.GetRego().GetDef()) != ast.RegoV0 {
		return nil
	}

	return []string{regoV0DeprecationWarning}
}

// DeleteRuleType is a method to delete a rule type
func (s *Server) DeleteRuleType(
	ctx context.Context,
	in *minderv1.DeleteRuleTypeRequest,
) (*minderv1.DeleteRuleTypeResponse, error) {
	entityCtx := engcontext.EntityFromContext(ctx)

	err := entityCtx.ValidateProject(ctx, s.store)
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "error in entity context: %v", err)
	}

	oldRule, err := db.WithTransaction(s.store, func(qtx db.ExtendQuerier) (*db.RuleType, error) {
		var rtdb db.RuleType
		// first read rule type, so we can get provider
		parsedRuleTypeID, err := uuid.Parse(in.GetId())
		if err != nil {
			rtdb, err = qtx.GetRuleTypeByName(ctx, db.GetRuleTypeByNameParams{
				Projects: []uuid.UUID{entityCtx.Project.ID},
				Name:     in.GetId(),
			})
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil, util.UserVisibleError(codes.NotFound, "rule type %s not found", in.GetId())
				}
				return nil, status.Errorf(codes.Unknown, "failed to get rule type: %s", err)
			}
		} else {
			rtdb, err = qtx.GetRuleTypeByID(ctx, db.GetRuleTypeByIDParams{
				Projects: []uuid.UUID{entityCtx.Project.ID},
				ID:       parsedRuleTypeID,
			})
			if err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil, util.UserVisibleError(codes.NotFound, "rule type %s not found", in.GetId())
				}
				return nil, status.Errorf(codes.Unknown, "failed to get rule type: %s", err)
			}
			if rtdb.ProjectID != entityCtx.Project.ID {
				return nil, util.UserVisibleError(codes.InvalidArgument,
					"rule type %s does not belong to project %s", rtdb.ID, entityCtx.Project.ID)
			}
		}

		// TEMPORARY HACK: Since we do not need to support the deletion of bundle
		// rule types yet, reject them in the API
		// TODO: Move this deletion logic to RuleTypeService
		if rtdb.SubscriptionID.Valid {
			return nil, status.Errorf(codes.InvalidArgument, "cannot delete rule type from bundle")
		}

		profiles, err := qtx.ListProfilesInstantiatingRuleType(ctx, rtdb.ID)
		// We have profiles that use this rule type, so we can't delete it
		if err == nil {
			if len(profiles) > 0 {
				return nil, util.UserVisibleError(codes.FailedPrecondition,
					"cannot delete: rule type %s is used by profiles %s", in.GetId(), strings.Join(profiles, ", "))
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			// If we failed for another reason, return an error
			return nil, status.Errorf(codes.Unknown, "failed to get profiles: %s", err)
		}

		// If there are no profiles instantiating this rule type, we can delete it
		err = qtx.DeleteRuleType(ctx, rtdb.ID)
		if err != nil {
			// The rule got deleted in parallel?
			if errors.Is(err, sql.ErrNoRows) {
				return nil, util.UserVisibleError(codes.NotFound, "rule type %s not found", in.GetId())
			}
			return nil, status.Errorf(codes.Unknown, "failed to delete rule type: %s", err)
		}
		return &rtdb, nil
	})
	if err != nil {
		return nil, err
	}

	// Telemetry logging
	logger.BusinessRecord(ctx).Project = oldRule.ProjectID
	logger.BusinessRecord(ctx).RuleType = logger.RuleType{Name: oldRule.Name, ID: oldRule.ID}

	return &minderv1.DeleteRuleTypeResponse{}, nil
}

var (
	allowedPlainChars = []string{"'", "\""}
	allowedEncodings  = []string{"&#39;", "&#34;"}
)

func validateSizeAndUTF8(s string) error {
	// As of the time of this writing, Minder profiles and rules
	// have a guidance that's less the maximum allowed size for
	// human-readable strings.
	if len(s) > maxReadableStringSize {
		return errors.New("too long")
	}

	if !utf8.ValidString(s) {
		return errors.New("not valid utf-8")
	}

	return nil
}

func sanitizeMarkdown(md string) error {
	p := bluemonday.StrictPolicy()

	// The following two for loops remove characters that we want
	// to allow from both the source string and the sanitized
	// version, so that we can compare the two to verify that no
	// other HTML content is there.
	sanitized := p.Sanitize(md)
	for _, c := range allowedEncodings {
		sanitized = strings.ReplaceAll(sanitized, c, "")
	}
	for _, c := range allowedPlainChars {
		md = strings.ReplaceAll(md, c, "")
	}

	if sanitized != md {
		return fmt.Errorf("%w: value contains html", errInvalidRuleType)
	}

	return nil
}

func validateMarkdown(md string) error {
	// The following lines validate that `md` is valid, parseable
	// markdown. Be mindful that any UTF-8 string is valid
	// markdown, so this is redundant at the moment. Should we
	// accept byte slices in place of strings, this check would
	// become much more relevant.
	gm := goldmark.New(
		// GitHub Flavored Markdown
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
		),
		goldmark.WithRendererOptions(
			html.WithHardWraps(),
			html.WithXHTML(),
		),
	)
	if err := gm.Convert([]byte(md), &bytes.Buffer{}); err != nil {
		return fmt.Errorf(
			"%w: %s",
			errInvalidRuleType,
			err,
		)
	}

	return nil
}
