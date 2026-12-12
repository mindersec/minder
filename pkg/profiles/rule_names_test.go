// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profiles_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	"github.com/mindersec/minder/pkg/profiles"
)

func TestComputeRuleName(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		rule *minderv1.Profile_Rule
		want string
	}{
		// a name set by the user wins
		{name: "custom name", rule: &minderv1.Profile_Rule{Name: "my-rule"}, want: "my-rule"},
		// otherwise we fall back to the rule type's display name
		{name: "no name", rule: &minderv1.Profile_Rule{}, want: "Display Name"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, tt.want, profiles.ComputeRuleName(tt.rule, "Display Name"))
		})
	}
}

func TestPopulateRuleNames(t *testing.T) {
	t.Parallel()

	// one rule without a name and one with, under different entity types
	unnamed := &minderv1.Profile_Rule{Type: "secret_scanning"}
	named := &minderv1.Profile_Rule{Type: "branch_protection", Name: "my-rule"}
	profile := &minderv1.Profile{
		Repository: []*minderv1.Profile_Rule{unnamed},
		Artifact:   []*minderv1.Profile_Rule{named},
	}

	unnamedInfo := profiles.RuleIdAndNamePair{RuleID: uuid.New(), DerivedRuleName: "Secret Scanning"}
	namedInfo := profiles.RuleIdAndNamePair{RuleID: uuid.New(), DerivedRuleName: "my-rule"}
	rules := profiles.RuleMapping{
		{RuleType: "secret_scanning"}:                        unnamedInfo,
		{RuleType: "branch_protection", RuleName: "my-rule"}: namedInfo,
	}

	profiles.PopulateRuleNames(profile, rules)

	// the profile now carries the derived names
	require.Equal(t, "Secret Scanning", unnamed.GetName())
	require.Equal(t, "my-rule", named.GetName())

	// the map is re-keyed to match, and the old empty-name key is gone
	require.Equal(t, profiles.RuleMapping{
		{RuleType: "secret_scanning", RuleName: "Secret Scanning"}: unnamedInfo,
		{RuleType: "branch_protection", RuleName: "my-rule"}:       namedInfo,
	}, rules)
}
