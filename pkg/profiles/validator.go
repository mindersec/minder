// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profiles

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/mindersec/minder/internal/db"
	"github.com/mindersec/minder/internal/engine/ingester"
	"github.com/mindersec/minder/internal/util"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/engine/selectors"
	"github.com/mindersec/minder/pkg/flags"
	"github.com/mindersec/minder/pkg/ruletypes"
)

// Validator encapsulates the logic for validating profiles
type Validator struct {
	selBld       selectors.SelectionChecker
	featureFlags flags.Interface
}

// NewValidator creates a new profile validator
func NewValidator(selBld selectors.SelectionChecker) *Validator {
	return &Validator{selBld: selBld}
}

// ValidateAndExtractRules validates a profile to ensure it is well-formed
// it also returns information about the rules in the profile
func (v *Validator) ValidateAndExtractRules(
	ctx context.Context,
	qtx db.Querier,
	projectID uuid.UUID,
	profile *minderv1.Profile,
) (RuleMapping, error) {

	// ensure that the profile has all required fields
	if err := profile.Validate(); err != nil {
		return nil, util.UserVisibleError(codes.InvalidArgument, "invalid profile: %v", err)
	}

	const dryRun = string(db.ActionTypeDryRun)
	if (profile.GetRemediate() == dryRun || profile.GetAlert() == dryRun) &&
		flags.Bool(ctx, v.featureFlags, flags.BlockDryRun) {
		return nil, util.UserVisibleError(codes.InvalidArgument,
			"this server does not accept dry_run for remediate or alert. Use on or off instead")
	}

	// ensure that the rule names follow all naming constraints
	if err := ValidateRuleNames(profile); err != nil {
		var violation *RuleValidationError
		if errors.As(err, &violation) {
			return nil, util.UserVisibleError(codes.InvalidArgument,
				"profile failed rule name validation: %s", violation)
		}
		return nil, status.Errorf(codes.Internal, "error validating rule names in profile")
	}

	// validate that the rule invocations match what the rule types expect
	if err := validateEntities(ctx, qtx, profile, projectID); err != nil {
		var violation *RuleValidationError
		if errors.As(err, &violation) {
			return nil, util.UserVisibleError(codes.InvalidArgument,
				"profile failed rule validation: %s", violation)
		}
		return nil, status.Errorf(codes.Internal, "error validating profile")
	}

	// validate that the parameters for the rules match the expected schema
	rulesInProf, err := v.validateRuleParams(ctx, qtx, profile, projectID)
	if err != nil {
		var violation *RuleValidationError
		if errors.As(err, &violation) {
			log.Printf("error validating rule: %v", violation)
			return nil, util.UserVisibleError(codes.InvalidArgument,
				"profile contained invalid rule '%s': %s", violation.RuleType, violation.Err)
		}

		log.Printf("error getting rule type: %v", err)
		return nil, status.Errorf(codes.Internal, "error creating profile")
	}

	// once validated, return the list of all rules for this profile
	return rulesInProf, nil
}

func (*Validator) validateRuleParams(
	ctx context.Context,
	qtx db.Querier,
	prof *minderv1.Profile,
	projectID uuid.UUID,
) (RuleMapping, error) {
	// We capture the rule instantiations here, so we can
	// track them in the db later.
	rulesInProfile := make(RuleMapping)

	// Allows a profile to use rules from parent projects
	projects, err := qtx.GetParentProjects(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("error getting parent projects: %w", err)
	}

	err = TraverseAllRulesForPipeline(prof, func(profileRule *minderv1.Profile_Rule) error {
		ruleType, err := qtx.GetRuleTypeByName(ctx, db.GetRuleTypeByNameParams{
			Projects: projects,
			Name:     profileRule.GetType(),
		})

		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return &RuleValidationError{
					Err:      fmt.Sprintf("cannot find rule type %s", profileRule.GetType()),
					RuleType: profileRule.GetType(),
				}
			}

			return fmt.Errorf("error getting rule type %s: %w", profileRule.GetType(), err)
		}

		ruleTypePB, err := ruletypes.RuleTypePBFromDB(&ruleType)
		if err != nil {
			return fmt.Errorf("cannot convert rule type %s to minderv1: %w", ruleType.Name, err)
		}

		ruleValidator, err := NewRuleValidator(ruleTypePB)
		if err != nil {
			return fmt.Errorf("error creating rule validator: %w", err)
		}

		if err := ruleValidator.ValidateRuleDefAgainstSchema(profileRule.Def.AsMap()); err != nil {
			return fmt.Errorf("error validating rule: %w", err)
		}

		params := profileRule.GetParams().AsMap()
		if err := ruleValidator.ValidateParamsAgainstSchema(params); err != nil {
			return fmt.Errorf("error validating rule params: %w", err)
		}

		if err := ingester.ValidateParams(ruleTypePB.GetDef().GetIngest().GetType(), params); err != nil {
			return &RuleValidationError{
				RuleType: profileRule.GetType(),
				Err:      err.Error(),
			}
		}

		key := RuleTypeAndNamePair{
			RuleType: profileRule.GetType(),
			RuleName: profileRule.GetName(),
		}

		ruleName := ComputeRuleName(profileRule, ruleTypePB.DisplayName)
		rulesInProfile[key] = RuleIdAndNamePair{
			RuleID:          ruleType.ID,
			DerivedRuleName: ruleName,
		}

		return nil
	})

	if err != nil {
		return nil, err
	}

	if err := validateDerivedRuleNames(prof, rulesInProfile); err != nil {
		return nil, err
	}

	return rulesInProfile, nil
}

func validateDerivedRuleNames(profile *minderv1.Profile, rulesInProfile RuleMapping) error {
	for _, group := range profileEntityRuleGroups(profile) {
		if err := validateDerivedRuleNamesForEntity(group.entity, group.rules, rulesInProfile); err != nil {
			return err
		}
	}
	return nil
}

func validateDerivedRuleNamesForEntity(
	entity minderv1.Entity,
	rules []*minderv1.Profile_Rule,
	rulesInProfile RuleMapping,
) error {
	// Match rule_instances' unique index on (profile_id, entity_type, lower(name))
	// after ComputeRuleName fills in each unnamed rule's rule-type display name.
	seenNames := make(map[string]string, len(rules))
	for _, rule := range rules {
		key := RuleTypeAndNamePair{
			RuleType: rule.GetType(),
			RuleName: rule.GetName(),
		}
		derivedName := rulesInProfile[key].DerivedRuleName
		lowercaseName := strings.ToLower(derivedName)
		ruleType := rule.GetType()
		if existingType, ok := seenNames[lowercaseName]; ok {
			if strings.EqualFold(existingType, ruleType) {
				return &RuleValidationError{
					Err: fmt.Sprintf(
						"rule name '%s' conflicts with existing rule name in entity '%s', assign unique names to rules",
						derivedName, entity.ToString()),
					RuleType: ruleType,
				}
			}
			return &RuleValidationError{
				Err: fmt.Sprintf(
					"rule name '%s' conflicts with rule name of type '%s' in entity '%s', assign unique names to rules",
					derivedName, existingType, entity.ToString()),
				RuleType: ruleType,
			}
		}
		seenNames[lowercaseName] = ruleType
	}
	return nil
}

// ValidateRuleNames validates that rule names within each entity section follow naming and uniqueness rules.
func ValidateRuleNames(profile *minderv1.Profile) error {
	for _, group := range profileEntityRuleGroups(profile) {
		if err := validateRuleNamesForEntity(group.entity, group.rules); err != nil {
			return err
		}
	}

	return nil
}

// validateRuleNamesForEntity validates that the rules in the profile have unique names and types.
// Default Rule Name: For rules with no name, rule type is assumed to be the rule name.
// Validation rules:
// 1. Rule name can't match other rule types (excluding default rule name)
// 2. Rule name can't be empty if there are multiple rules with no name and same type
// 3. Non-empty rule name can't match any other rule name (including default rule name)
func validateRuleNamesForEntity(entity minderv1.Entity, rules []*minderv1.Profile_Rule) error {
	ruleNameToType := make(map[string]string)

	// Populate all rule types and unnamed rules before validating named rules so
	// conflict detection is independent of rule ordering and casing.
	typesSet := sets.New[string]()
	emptyNameTypesSet := sets.New[string]()

	for _, rule := range rules {
		ruleType := rule.GetType()
		typesSet.Insert(strings.ToLower(ruleType))

		if rule.GetName() == "" {
			if err := validateRuleWithEmptyName(ruleType, entity, emptyNameTypesSet); err != nil {
				return err
			}
		}
	}

	for _, rule := range rules {
		ruleName := rule.GetName()
		if ruleName == "" {
			continue
		}

		ruleType := rule.GetType()
		lowercaseName := strings.ToLower(ruleName)
		if typesSet.Has(lowercaseName) && lowercaseName != strings.ToLower(ruleType) {
			return &RuleValidationError{
				Err: fmt.Sprintf("rule name '%s' conflicts with a rule type in entity '%s', rule name cannot match other rule types",
					ruleName, entity.ToString()),
				RuleType: ruleType,
			}
		}

		if err := validateRuleWithNonEmptyName(rule, entity, ruleNameToType, emptyNameTypesSet); err != nil {
			return err
		}
	}
	return nil
}

func validateRuleWithEmptyName(
	ruleType string,
	entity minderv1.Entity,
	emptyNameTypesSet sets.Set[string],
) error {
	lowercaseType := strings.ToLower(ruleType)
	if emptyNameTypesSet.Has(lowercaseType) {
		return &RuleValidationError{
			Err: fmt.Sprintf(
				"multiple rules with empty name and same type in entity '%s', add unique names to rules", entity.ToString()),
			RuleType: ruleType,
		}
	}
	emptyNameTypesSet.Insert(lowercaseType)
	return nil
}

func validateRuleWithNonEmptyName(
	rule *minderv1.Profile_Rule, entity minderv1.Entity,
	ruleNameToType map[string]string, emptyNameTypesSet sets.Set[string],
) error {
	ruleName := rule.GetName()
	// use the lower case name since we need to validate case-insensitive uniqueness
	lowercaseName := strings.ToLower(ruleName)
	ruleType := rule.GetType()
	if existingType, ok := ruleNameToType[lowercaseName]; ok {
		if strings.EqualFold(existingType, ruleType) {
			return &RuleValidationError{
				Err: fmt.Sprintf("multiple rules of same type with same name '%s' in entity '%s', assign unique names to rules",
					ruleName, entity.ToString()),
				RuleType: ruleType,
			}
		}
		return &RuleValidationError{
			Err: fmt.Sprintf("rule name '%s' conflicts with rule name of type '%s' in entity '%s', assign unique names to rules",
				ruleName, existingType, entity.ToString()),
			RuleType: ruleType,
		}

	}

	lowercaseType := strings.ToLower(ruleType)
	if lowercaseName == lowercaseType && emptyNameTypesSet.Has(lowercaseType) {
		return &RuleValidationError{
			Err: fmt.Sprintf(
				"rule name '%s' conflicts with default rule name of unnamed rule in entity '%s', assign unique names to rules",
				ruleName, entity.ToString()),
			RuleType: ruleType,
		}
	}

	ruleNameToType[lowercaseName] = ruleType
	return nil
}

func validateEntities(
	ctx context.Context,
	qtx db.Querier,
	profile *minderv1.Profile,
	projectID uuid.UUID,
) error {
	projects, err := qtx.GetParentProjects(ctx, projectID)
	if err != nil {
		return fmt.Errorf("error getting parent projects: %w", err)
	}

	// validate that the entities in the profile match the entities in the project
	err = TraverseRuleTypesForEntities(profile, func(entity minderv1.Entity, rule *minderv1.Profile_Rule) error {
		ruleType, err := qtx.GetRuleTypeByName(ctx, db.GetRuleTypeByNameParams{
			Projects: projects,
			Name:     rule.GetType(),
		})

		if err != nil {
			// This is checked elsewhere. We probably want to converge and
			// do a single check, but that would require a wider refactor.
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}

			return fmt.Errorf("error getting rule type %s: %w", rule.GetType(), err)
		}

		ruleTypePB, err := ruletypes.RuleTypePBFromDB(&ruleType)
		if err != nil {
			return fmt.Errorf("cannot convert rule type %s to minderv1: %w", ruleType.Name, err)
		}

		if ruleTypePB.Def.InEntity != entity.ToString() {
			return &RuleValidationError{
				Err: fmt.Sprintf("rule type %s expects entity %s, but was given entity %s",
					ruleTypePB.Name, ruleTypePB.Def.InEntity, entity.ToString()),
				RuleType: ruleTypePB.Name,
			}
		}

		return nil
	})
	if err != nil {
		return err
	}

	return nil
}

// ValidateSelection validates the selectors in a profile
func (v *Validator) ValidateSelection(
	selection []*minderv1.Profile_Selector,
) error {
	for _, sel := range selection {
		if err := v.selBld.CheckSelector(sel); err != nil {
			return handleSelectorError(err)
		}
	}

	return nil
}

func handleSelectorError(err error) error {
	if errors.Is(err, selectors.ErrUnsupported) {
		return util.UserVisibleError(codes.InvalidArgument, "unsupported entity type: %v", err)
	} else if errors.Is(err, selectors.ErrSelectorCheck) {
		return handleErrSelectorCheck(err)
	}

	// fallback, just return the error as-is
	return err
}

func handleErrSelectorCheck(err error) error {
	var selParseErr *selectors.ParseError
	var selCheckErr *selectors.CheckError

	if errors.As(err, &selParseErr) {
		msg := "No error message found"
		if len(selParseErr.Errors) > 0 {
			msg = selParseErr.Errors[0].Msg
		}
		return util.UserVisibleError(codes.InvalidArgument, "selector failed to parse: %s", msg)
	} else if errors.As(err, &selCheckErr) {
		msg := "No error message found"
		if len(selCheckErr.Errors) > 0 {
			msg = selCheckErr.Errors[0].Msg
		}
		return util.UserVisibleError(codes.InvalidArgument, "selector is invalid: %s", msg)
	}

	return err
}
