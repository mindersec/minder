// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package ruletypes contains logic relating to the management of rule types in
// minder
package ruletypes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/open-policy-agent/opa/v1/ast"
	"google.golang.org/grpc/codes"

	"github.com/mindersec/minder/internal/db"
	regoeval "github.com/mindersec/minder/internal/engine/eval/rego"
	"github.com/mindersec/minder/internal/logger"
	"github.com/mindersec/minder/internal/namespaces"
	"github.com/mindersec/minder/internal/remediationparams"
	"github.com/mindersec/minder/internal/util"
	"github.com/mindersec/minder/internal/util/schemaupdate"
	pb "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/flags"
)

//go:generate go run go.uber.org/mock/mockgen -package mock_$GOPACKAGE -destination=./mock/$GOFILE -source=./$GOFILE

var (
	// ErrDataSourceNotFound is returned when a data source is not found
	ErrDataSourceNotFound = errors.New("data source not found")
)

// RuleTypeService encapsulates the creation and update of rule types
// TODO: in future, other operations such as delete should be moved here
type RuleTypeService interface {
	// CreateRuleType creates rule types in the database
	// the new rule type is validated
	// if the rule type already exists - this will return an error
	// returns the pb definition of the new rule type on success
	CreateRuleType(
		ctx context.Context,
		projectID uuid.UUID,
		subscriptionID uuid.UUID,
		ruleType *pb.RuleType,
		qtx db.Querier,
	) (*pb.RuleType, error)

	// UpdateRuleType updates rule types in the database
	// the new rule type is validated, and backwards compatibility verified
	// if the rule does not already exist - this will return an error
	// returns the pb definition of the updated rule type on success
	UpdateRuleType(
		ctx context.Context,
		projectID uuid.UUID,
		subscriptionID uuid.UUID,
		ruleType *pb.RuleType,
		qtx db.Querier,
	) (*pb.RuleType, error)

	// UpsertRuleType creates the rule type if it does not exist
	// or updates it if it already exists. This is used in the subscription
	// logic.
	UpsertRuleType(
		ctx context.Context,
		projectID uuid.UUID,
		subscriptionID uuid.UUID,
		ruleType *pb.RuleType,
		qtx db.Querier,
	) error
}

type ruleTypeService struct {
	featureFlags flags.Interface
}

// NewRuleTypeService creates a new instance of RuleTypeService
func NewRuleTypeService(featureFlags flags.Interface) RuleTypeService {
	return &ruleTypeService{featureFlags: featureFlags}
}

var (
	// ErrRuleNotFound is returned by the update method if the rule does not
	// already exist
	ErrRuleNotFound = errors.New("rule type not found")
	// ErrRuleAlreadyExists is returned by the create method if the rule
	// already exists
	ErrRuleAlreadyExists = errors.New("rule type already exists")
	// ErrRuleTypeInvalid is returned by both create and update if validation
	// fails
	ErrRuleTypeInvalid = errors.New("rule type validation failed")
	// Pattern for validating rule names do not collide with UUIDs
	uuidLike = regexp.MustCompile(`^[[:alnum:]]{8}-([[:alnum:]]{4}-){3}[[:alnum:]]{12}$`)
)

func (s *ruleTypeService) CreateRuleType(
	ctx context.Context,
	projectID uuid.UUID,
	subscriptionID uuid.UUID,
	ruleType *pb.RuleType,
	qtx db.Querier,
) (*pb.RuleType, error) {
	// Telemetry logging
	logger.BusinessRecord(ctx).Project = projectID

	regoVersion, err := s.validateRuleTypeCommon(ctx, ruleType)
	if err != nil {
		return nil, err
	}

	if uuidLike.MatchString(ruleType.Name) {
		return nil, errors.Join(ErrRuleTypeInvalid, errors.New("rule type name must not be UUID-like"))
	}

	if err := namespaces.ValidateNamespacedNameRules(ruleType.GetName(), subscriptionID); err != nil {
		return nil, errors.Join(ErrRuleTypeInvalid, err)
	}

	ruleTypeName := ruleType.GetName()
	ruleTypeDef := ruleType.GetDef()

	projects, err := qtx.GetParentProjects(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("failed to get parent projects: %w", err)
	}

	_, err = qtx.GetRuleTypeByName(ctx, db.GetRuleTypeByNameParams{
		Projects: projects,
		Name:     ruleTypeName,
	})
	if err == nil {
		return nil, ErrRuleAlreadyExists
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("failed to get rule type: %w", err)
	}

	serializedRule, err := util.GetBytesFromProto(ruleTypeDef)
	if err != nil {
		return nil, fmt.Errorf("cannot convert rule definition to db: %w", err)
	}

	severity, err := getRuleTypeSeverity(ruleType.GetSeverity())
	if err != nil {
		return nil, err
	}

	releasePhase, err := GetDBReleaseStatusFromPBReleasePhase(ruleType.GetReleasePhase())
	if err != nil {
		return nil, err
	}

	ruleType = ruleType.WithDefaultDisplayName().WithDefaultShortFailureMessage()
	newDBRecord, err := qtx.CreateRuleType(ctx, db.CreateRuleTypeParams{
		Name:                ruleTypeName,
		DisplayName:         ruleType.GetDisplayName(),
		ShortFailureMessage: ruleType.GetShortFailureMessage(),
		ProjectID:           projectID,
		Description:         ruleType.GetDescription(),
		Definition:          serializedRule,
		Guidance:            ruleType.GetGuidance(),
		SeverityValue:       *severity,
		SubscriptionID:      uuid.NullUUID{UUID: subscriptionID, Valid: subscriptionID != uuid.Nil},
		ReleasePhase:        *releasePhase,
		RegoVersion:         regoVersion,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create rule type: %w", err)
	}

	// Data Sources reference update. Note that this step can be
	// safely performed after updating the rule, as the only thing
	// we need from the previous code is project id and rule id.
	ds := ruleTypeDef.GetEval().GetDataSources()
	if err := processDataSources(ctx, newDBRecord.ID, ds, projectID, projects, qtx); err != nil {
		return nil, fmt.Errorf("failed adding references to data sources: %w", err)
	}

	logger.BusinessRecord(ctx).RuleType = logger.RuleType{Name: newDBRecord.Name, ID: newDBRecord.ID}

	rt, err := RuleTypePBFromDB(&newDBRecord)
	if err != nil {
		return nil, fmt.Errorf("cannot convert rule type %s to pb: %w", newDBRecord.Name, err)
	}

	return rt, nil
}

func (s *ruleTypeService) UpdateRuleType(
	ctx context.Context,
	projectID uuid.UUID,
	subscriptionID uuid.UUID,
	ruleType *pb.RuleType,
	qtx db.Querier,
) (*pb.RuleType, error) {
	// Telemetry logging
	logger.BusinessRecord(ctx).Project = projectID

	regoVersion, err := s.validateRuleTypeCommon(ctx, ruleType)
	if err != nil {
		return nil, err
	}

	ruleTypeName := ruleType.GetName()
	ruleTypeDef := ruleType.GetDef()

	oldRuleType, err := qtx.GetRuleTypeByName(ctx, db.GetRuleTypeByNameParams{
		// we only need to check the project that the rule type is in
		Projects: []uuid.UUID{projectID},
		Name:     ruleTypeName,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrRuleNotFound
		}
		return nil, fmt.Errorf("failed to get rule type: %w", err)
	}

	if err = namespaces.DoesSubscriptionIDMatch(subscriptionID, oldRuleType.SubscriptionID); err != nil {
		return nil, errors.Join(ErrRuleTypeInvalid, err)
	}

	// extra validation applies when updating rules to make sure the update
	// does not break profiles which use the rule
	err = validateRuleUpdate(&oldRuleType, ruleType)
	if err != nil {
		return nil, err
	}

	serializedRule, err := util.GetBytesFromProto(ruleTypeDef)
	if err != nil {
		return nil, fmt.Errorf("cannot convert rule definition to db: %w", err)
	}

	severity, err := getRuleTypeSeverity(ruleType.GetSeverity())
	if err != nil {
		return nil, err
	}

	releasePhase, err := GetDBReleaseStatusFromPBReleasePhase(ruleType.GetReleasePhase())
	if err != nil {
		return nil, err
	}

	ruleType = ruleType.WithDefaultDisplayName().WithDefaultShortFailureMessage()
	updatedRuleType, err := qtx.UpdateRuleType(ctx, db.UpdateRuleTypeParams{
		ID:                  oldRuleType.ID,
		Description:         ruleType.GetDescription(),
		Guidance:            ruleType.GetGuidance(),
		Definition:          serializedRule,
		SeverityValue:       *severity,
		DisplayName:         ruleType.GetDisplayName(),
		ShortFailureMessage: ruleType.GetShortFailureMessage(),
		ReleasePhase:        *releasePhase,
		RegoVersion:         regoVersion,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to update rule type: %w", err)
	}

	projects, err := qtx.GetParentProjects(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("failed to get parent projects: %w", err)
	}

	// Data Sources reference update. Note that this step can be
	// safely performed after updating the rule, as the only thing
	// we need from the previous code is project id and rule id.
	ds := ruleTypeDef.GetEval().GetDataSources()
	if err := processDataSources(ctx, oldRuleType.ID, ds, projectID, projects, qtx); err != nil {
		return nil, fmt.Errorf("failed updating references to data sources: %w", err)
	}

	logger.BusinessRecord(ctx).RuleType = logger.RuleType{Name: oldRuleType.Name, ID: oldRuleType.ID}

	result, err := RuleTypePBFromDB(&updatedRuleType)
	if err != nil {
		return nil, fmt.Errorf("cannot convert rule type %s to pb: %w", oldRuleType.Name, err)
	}

	return result, nil
}

func (s *ruleTypeService) UpsertRuleType(
	ctx context.Context,
	projectID uuid.UUID,
	subscriptionID uuid.UUID,
	ruleType *pb.RuleType,
	qtx db.Querier,
) error {
	// In future, we may want to refactor the code so that we use upserts
	// instead of separate create and update methods. For now, simulate upsert
	// semantics by trying to create, then trying to update.
	_, err := s.CreateRuleType(ctx, projectID, subscriptionID, ruleType, qtx)
	if err == nil {
		// Rule successfully created, we can stop here.
		return nil
	} else if !errors.Is(err, ErrRuleAlreadyExists) {
		return fmt.Errorf("error while creating rule: %w", err)
	}

	// If we get here: rule already exists. Let's update it.
	_, err = s.UpdateRuleType(ctx, projectID, subscriptionID, ruleType, qtx)
	if err != nil {
		return fmt.Errorf("error while updating rule: %w", err)
	}
	return nil
}

// validateAndDetectRegoVersion validates the Rego definition using both
// dialects and returns the version persisted with the rule type. V0-only
// policies remain accepted until the refusal flag is enabled.
func (s *ruleTypeService) validateAndDetectRegoVersion(ctx context.Context, ruleType *pb.RuleType) (string, error) {
	def := ruleType.GetDef().GetEval().GetRego().GetDef()
	if def == "" {
		return regoeval.VersionToString(ast.RegoV0), nil
	}

	var errV0 error
	if flags.Bool(ctx, s.featureFlags, flags.RegoV1RefuseV0) {
		errV0 = errors.New(regoeval.V0MigrationMessage)
	} else {
		_, errV0 = ast.ParseModuleWithOpts("minder-ruletype-def.rego", def,
			ast.ParserOptions{RegoVersion: ast.RegoV0})
	}
	_, errV1 := ast.ParseModuleWithOpts("minder-ruletype-def.rego", def,
		ast.ParserOptions{RegoVersion: ast.RegoV1})

	switch {
	case errV0 == nil && errV1 == nil:
		return regoeval.VersionToString(ast.RegoV1), nil
	case errV0 == nil:
		return regoeval.VersionToString(ast.RegoV0), nil
	case errV1 == nil:
		return regoeval.VersionToString(ast.RegoV1), nil
	default:
		return "", fmt.Errorf("rego definition is invalid: %w", errV0)
	}
}

// ValidateRuleTypeDefinition runs static checks shared between rule type
// admission and `mindev ruletype lint`: supported eval/ingest engines, known
// provider_traits, severity, data source references, entity compatibility, and
// remediation configuration/templates.
func ValidateRuleTypeDefinition(ruleType *pb.RuleType) error {
	if err := validateSeverity(ruleType.GetSeverity()); err != nil {
		return err
	}
	if err := validateDataSourceRefs(ruleType.GetDef().GetEval().GetDataSources()); err != nil {
		return err
	}
	if err := validateEvalAndIngestTypes(ruleType); err != nil {
		return err
	}
	if err := validateProviderTraits(ruleType); err != nil {
		return err
	}
	return validateRemediation(ruleType.GetDef())
}

// validateSeverity rejects severity values outside the enum. Protobuf accepts
// any number for an enum field, so these can reach the server.
func validateSeverity(severity *pb.Severity) error {
	value := severity.GetValue()
	if _, ok := pb.Severity_Value_name[int32(value)]; !ok {
		return fmt.Errorf("invalid severity value %d, valid values are: unknown, info, low, medium, high, critical",
			value)
	}
	return nil
}

// validateDataSourceRefs rejects a data source referenced more than once. A rule
// type can only be linked to a data source once, whatever the alias.
func validateDataSourceRefs(refs []*pb.DataSourceReference) error {
	seen := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if seen[ref.GetName()] {
			return fmt.Errorf("data source %q is listed more than once", ref.GetName())
		}
		seen[ref.GetName()] = true
	}
	return nil
}

// validateRemediation validates a rule type's remediation definition against its
// target entity, static JSON payloads, and method-specific parameters.
func validateRemediation(def *pb.RuleType_Definition) error {
	rem := def.GetRemediate()
	if rem == nil {
		return nil
	}
	if err := remediationparams.ValidateEntity(rem.GetType(), pb.EntityFromString(def.GetInEntity())); err != nil {
		return fmt.Errorf("invalid remediation: %w", err)
	}
	switch rem.GetType() {
	case "rest":
		if err := remediationparams.ValidateStaticTemplateJSON(rem.GetRest().GetBody(), "body", false); err != nil {
			return fmt.Errorf("invalid rest remediation: %w", err)
		}
	case "gh_branch_protection":
		patch := rem.GetGhBranchProtection().GetPatch()
		if err := remediationparams.ValidateStaticTemplateJSON(patch, "patch", true); err != nil {
			return fmt.Errorf("invalid gh_branch_protection remediation: %w", err)
		}
	case "pull_request":
		if err := validatePullRequestRemediation(rem.GetPullRequest()); err != nil {
			return err
		}
	}
	return nil
}

func validatePullRequestRemediation(prRem *pb.RuleType_Definition_Remediate_PullRequestRemediation) error {
	if prRem == nil {
		return nil
	}
	var params map[string]any
	if prRem.GetParams() != nil {
		params = prRem.GetParams().AsMap()
	}
	if err := remediationparams.ValidatePullRequestParams(prRem.GetMethod(), params); err != nil {
		return fmt.Errorf("invalid params for pull request remediation method %q: %w", prRem.GetMethod(), err)
	}
	for i, cnt := range prRem.GetContents() {
		staticPath, isStatic, err := remediationparams.StaticTemplateText(cnt.GetPath())
		if err == nil && isStatic && !remediationparams.ValidExactTargetPath(path.Clean(staticPath)) {
			return fmt.Errorf(
				"invalid pull request content[%d] path %q: must be relative to the repository", i, cnt.GetPath())
		}
	}
	return nil
}

// validateProviderTraits validates that a rule type's declared
// provider_traits are known trait names. This checks against the static set
// of provider types Minder defines, not against providers currently
// registered in any project: gating on registration would block loading
// rule types before providers exist, and would leave rule types silently
// stale if a provider is later unregistered.
//
// This validation catches a typo in provider_traits at rule type creation
// or update time, before it's ever stored. Rule types stored before this
// validation existed, or created through a path that bypasses it, can
// still end up with an unrecognized trait name; that case is caught at
// evaluation time instead (see rtengine.RuleTypeEngine.UnknownProviderTraits
// and executor.evaluateRule), which surfaces it as an eval status error
// rather than letting the rule type silently never evaluate.
func validateProviderTraits(ruleType *pb.RuleType) error {
	for _, trait := range ruleType.GetDef().GetProviderTraits() {
		if pb.ProviderTypeFromString(trait) == pb.ProviderType_PROVIDER_TYPE_UNSPECIFIED {
			return fmt.Errorf("invalid provider_traits: unknown trait %q, valid values are: %s",
				trait, strings.Join(pb.ValidProviderTraitNames(), ", "))
		}
	}

	return nil
}

func getRuleTypeSeverity(severity *pb.Severity) (*db.Severity, error) {
	sev := severity.InitializedStringValue()
	var seval db.Severity

	if err := seval.Scan(sev); err != nil {
		// errors from the `Scan` method appear to be caused entirely by bad
		// input
		return nil, errors.Join(ErrRuleTypeInvalid, err)
	}

	return &seval, nil
}

// validateTrustyEvalType blocks creation or update of rule types that use the
// trusty evaluator when the trusty_evaluator feature flag is off.
func (s *ruleTypeService) validateTrustyEvalType(ctx context.Context, ruleType *pb.RuleType) error {
	if ruleType.GetDef().GetEval().GetType() == "trusty" {
		if !flags.Bool(ctx, s.featureFlags, flags.TrustyEvaluator) {
			return errors.New("trusty evaluator is disabled; enable the trusty_evaluator feature flag to use it")
		}
	}
	return nil
}

func validateRuleUpdate(existingRecord *db.RuleType, newRuleType *pb.RuleType) error {
	oldRuleType, err := RuleTypePBFromDB(existingRecord)
	if err != nil {
		return fmt.Errorf("cannot convert rule type %s to pb: %w", newRuleType.GetName(), err)
	}

	oldDef := oldRuleType.GetDef()
	newDef := newRuleType.GetDef()

	// In case we have profiles that use this rule type, we need to validate
	// that the incoming rule is valid against the old rule. Unlike previous
	// iterations of this code, the checks are carried out irrespective of
	// whether any profiles currently use this rule type.
	if err := schemaupdate.ValidateSchemaUpdate(oldDef.GetRuleSchema(), newDef.GetRuleSchema()); err != nil {
		return fmt.Errorf("%w: rule schema update is invalid: %w", ErrRuleTypeInvalid, err)
	}
	if err := schemaupdate.ValidateSchemaUpdate(oldDef.GetParamSchema(), newDef.GetParamSchema()); err != nil {
		return fmt.Errorf("%w: parameter schema update is invalid: %w", ErrRuleTypeInvalid, err)
	}

	return nil
}

func processDataSources(
	ctx context.Context,
	ruleID uuid.UUID,
	ds []*pb.DataSourceReference,
	projectID uuid.UUID,
	projectHierarchy []uuid.UUID,
	qtx db.Querier,
) error {
	// We first verify that the data sources required are
	// available within the project hierarchy.
	datasources, err := getAvailableDataSources(ctx, ds, projectHierarchy, qtx)
	if err != nil {
		// We already have enough context. Let's not over-wrap the error.
		return err
	}

	// Then, we proceed to delete any data source reference we
	// have for the old definition of the rule type.
	deleteArgs := db.DeleteRuleTypeDataSourceParams{
		Ruleid:    ruleID,
		Projectid: projectID,
	}
	if err := qtx.DeleteRuleTypeDataSource(ctx, deleteArgs); err != nil {
		return fmt.Errorf("error deleting references to data source: %w", err)
	}

	// Finally, we add references to the required data source.
	for _, datasource := range datasources {
		insertArgs := db.AddRuleTypeDataSourceReferenceParams{
			Ruletypeid:   ruleID,
			Datasourceid: datasource.ID,
			Projectid:    projectID,
		}
		if _, err := qtx.AddRuleTypeDataSourceReference(ctx, insertArgs); err != nil {
			return fmt.Errorf("error adding references to data source: %w", err)
		}
	}

	return nil
}

func getAvailableDataSources(
	ctx context.Context,
	requiredDataSources []*pb.DataSourceReference,
	projects []uuid.UUID,
	qtx db.Querier,
) ([]db.DataSource, error) {
	datasources := make([]db.DataSource, 0)

	for _, datasource := range requiredDataSources {
		qarg := db.GetDataSourceByNameParams{
			Name:     datasource.Name,
			Projects: projects,
		}
		dbDataSource, err := qtx.GetDataSourceByName(ctx, qarg)
		if err != nil && errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: %s", ErrDataSourceNotFound, datasource.Name)
		}
		if err != nil {
			return nil, fmt.Errorf("failed getting data sources: %w", err)
		}

		datasources = append(datasources, dbDataSource)
	}

	return datasources, nil
}

// validateRuleTypeCommon runs the validation checks shared by both
// CreateRuleType and UpdateRuleType, returning the detected rego version.
func (s *ruleTypeService) validateRuleTypeCommon(ctx context.Context, ruleType *pb.RuleType) (string, error) {
	if err := ruleType.Validate(); err != nil {
		return "", errors.Join(ErrRuleTypeInvalid, err)
	}

	if err := ValidateRuleTypeDefinition(ruleType); err != nil {
		return "", errors.Join(ErrRuleTypeInvalid, util.UserVisibleError(codes.InvalidArgument, "%s", err))
	}

	regoVersion, err := s.validateAndDetectRegoVersion(ctx, ruleType)
	if err != nil {
		return "", errors.Join(ErrRuleTypeInvalid, err)
	}

	if err := s.validateTrustyEvalType(ctx, ruleType); err != nil {
		return "", errors.Join(ErrRuleTypeInvalid, err)
	}

	return regoVersion, nil
}

// validateEvalAndIngestTypes enforces that the rule type uses an eval/ingest
// type the engine factories actually support. This runs server-side rather
// than in the shared pb validators: the API package is vendored by clients
// (e.g. the CLI), and older clients must keep being able to parse rule types
// using types introduced after their release.
//
// The lists below must be kept in sync with the factory switches in
// internal/engine/eval/eval.go and internal/engine/ingester/ingester.go.
func validateEvalAndIngestTypes(ruleType *pb.RuleType) error {
	evalType := ruleType.Def.GetEval().GetType()
	switch evalType {
	case "rego", "jq", "vulncheck", "trusty", "homoglyphs":
	default:
		return fmt.Errorf("unsupported eval type: %s", evalType)
	}

	ingestType := ruleType.Def.GetIngest().GetType()
	switch ingestType {
	case pb.IngestTypeRest, pb.IngestTypeDiff, "builtin", "artifact", "git", "deps":
	default:
		return fmt.Errorf("unsupported ingest type: %s", ingestType)
	}

	return nil
}
