// SPDX-FileCopyrightText: Copyright 2024 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package trusty

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/rs/zerolog"
	trustytypes "github.com/stacklok/trusty-sdk-go/pkg/v2/types"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/engine/eval/pr_actions"
	"github.com/mindersec/minder/internal/engine/eval/templates"
	pbinternal "github.com/mindersec/minder/internal/proto"
	mock_github "github.com/mindersec/minder/internal/providers/github/mock"
	evalerrors "github.com/mindersec/minder/pkg/engine/errors"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/flags"
	provifv1 "github.com/mindersec/minder/pkg/providers/v1"
)

func TestBuildEvalResult(t *testing.T) {
	t.Parallel()
	sg := float64(6.4)

	for _, tc := range []struct {
		name        string
		sut         *summaryPrHandler
		expectedNil bool
		evalErr     bool
	}{
		{"normal", &summaryPrHandler{}, true, false},
		{"malicious-package", &summaryPrHandler{
			trackedAlternatives: []dependencyAlternatives{
				{
					Dependency: &pbinternal.Dependency{
						Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
						Name:      "requests",
						Version:   "0.0.1",
					},
					trustyReply: &trustyReport{
						PackageName:  "requests",
						PackageType:  pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI.AsString(),
						Score:        &sg,
						IsArchived:   false,
						IsDeprecated: false,
						Malicious: &malicious{
							Summary: "malicuous",
						},
					},
				},
			},
		}, false, true},
		{"low-scored-package", &summaryPrHandler{
			trackedAlternatives: []dependencyAlternatives{
				{
					Dependency: &pbinternal.Dependency{
						Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
						Name:      "requests",
						Version:   "0.0.1",
					},
					trustyReply: &trustyReport{
						PackageName: "requests",
						PackageType: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI.AsString(),
						Score:       &sg,
					},
				},
			},
		}, false, true},
		{"malicious-and-low-score", &summaryPrHandler{
			trackedAlternatives: []dependencyAlternatives{
				{
					Dependency: &pbinternal.Dependency{
						Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
						Name:      "python-oauth",
						Version:   "0.0.1",
					},
					trustyReply: &trustyReport{
						PackageName: "requests",
						PackageType: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI.AsString(),
						Score:       &sg,
					},
				},
				{
					Dependency: &pbinternal.Dependency{
						Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI,
						Name:      "requestts",
						Version:   "0.0.1",
					},
					trustyReply: &trustyReport{
						PackageName:  "requests",
						PackageType:  pbinternal.DepEcosystem_DEP_ECOSYSTEM_PYPI.AsString(),
						Score:        &sg,
						IsArchived:   false,
						IsDeprecated: false,
						Malicious: &malicious{
							Summary: "malicuous",
						},
					},
				},
			},
		}, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res := buildEvalResult(tc.sut)
			if tc.expectedNil {
				require.Nil(t, res)
				return
			}
			require.Equal(t, tc.evalErr, fmt.Sprintf("%T", res) == "*errors.EvaluationError", fmt.Sprintf("%T", res))
		})
	}
}

func TestParseRuleConfig(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		sut     map[string]any
		mustErr bool
	}{
		{
			"normal", map[string]any{
				"action":           pr_actions.ActionSummary,
				"ecosystem_config": []ecosystemConfig{},
			}, false,
		},
		{
			"unsupported-action", map[string]any{
				"action":           pr_actions.Action("a"),
				"ecosystem_config": []ecosystemConfig{},
			}, true,
		},
		{
			"invalid-config", map[string]any{
				"ecosystem_config": []string{
					"hey",
				},
			}, true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			res, err := parseRuleConfig(tc.sut)
			if tc.mustErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, res)
		})
	}
}

func TestReadPullRequestDependencies(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		sut     *interfaces.Ingested
		mustErr bool
	}{
		{name: "normal", sut: &interfaces.Ingested{Object: &pbinternal.PrDependencies{}}, mustErr: false},
		{name: "invalid-object", sut: &interfaces.Ingested{Object: context.Background()}, mustErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			deps, err := readPullRequestDependencies(tc.sut)
			if tc.mustErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, deps)
		})
	}
}

func TestNewTrustyEvaluator(t *testing.T) {
	ghProvider := mock_github.NewMockGitHub(nil)
	t.Parallel()
	for _, tc := range []struct {
		name    string
		prv     provifv1.GitHub
		mustErr bool
	}{
		{"normal", ghProvider, false},
		{"no-provider", nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, err := NewTrustyEvaluator(context.Background(), tc.prv)
			if tc.mustErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, c)
		})
	}
}

func TestClassifyDependency(t *testing.T) {
	t.Parallel()
	mkfloat := func(f float64) *float64 { return &f }

	ctx := context.Background()
	logger := zerolog.Ctx(ctx).With().Logger()
	dep := &pbinternal.PrDependencies_ContextualDependency{
		Dep: &pbinternal.Dependency{
			Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			Name:      "test",
			Version:   "v0.0.1",
		},
	}
	for _, tc := range []struct {
		name       string
		score      *trustyReport
		config     *config
		mustFilter bool
		expected   *dependencyAlternatives
	}{
		{
			name: "normal-good-score",
			score: &trustyReport{
				PackageName: "test",
				PackageType: "npm",
				Score:       mkfloat(6.4),
			},
			config: defaultConfig(),
			expected: &dependencyAlternatives{
				Reasons: []RuleViolationReason{},
			},
			mustFilter: false,
		},
		{
			name: "normal-malicious",
			score: &trustyReport{
				PackageName:  "test",
				PackageType:  "npm",
				Score:        mkfloat(8.0),
				IsArchived:   false,
				IsDeprecated: false,
				Malicious: &malicious{
					Summary: "it is malicious",
					Details: "some details",
				},
			},
			config: defaultConfig(),
			expected: &dependencyAlternatives{
				Reasons:     []RuleViolationReason{TRUSTY_MALICIOUS_PKG},
				trustyReply: &trustyReport{},
			},
			mustFilter: true,
		},
		{
			name: "normal-lowactivity",
			score: &trustyReport{
				PackageName:   "test",
				PackageType:   "npm",
				Score:         mkfloat(8.0),
				ActivityScore: float64(3.0),
			},
			config: defaultConfig(),
			expected: &dependencyAlternatives{
				Reasons:     []RuleViolationReason{TRUSTY_LOW_ACTIVITY},
				trustyReply: &trustyReport{},
			},
			mustFilter: true,
		},
		{
			name: "normal-low-provenance",
			score: &trustyReport{
				PackageName:     "test",
				PackageType:     "npm",
				Score:           mkfloat(8.0),
				ProvenanceScore: float64(3.0),
			},
			config: defaultConfig(),
			expected: &dependencyAlternatives{
				Reasons:     []RuleViolationReason{TRUSTY_LOW_PROVENANCE},
				trustyReply: &trustyReport{},
			},
			mustFilter: true,
		},
		{
			name: "nil-activity",
			score: &trustyReport{
				PackageName:     "test",
				PackageType:     "npm",
				Score:           mkfloat(8.0),
				ProvenanceScore: float64(0.0),
			},
			config: defaultConfig(),
			expected: &dependencyAlternatives{
				Reasons: []RuleViolationReason{},
			},
			mustFilter: false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			handler := summaryPrHandler{}
			classifyDependency(
				ctx, &logger, tc.score, tc.config, &handler, dep,
			)
			if !tc.mustFilter {
				require.Len(t, handler.trackedAlternatives, 0)
				return
			}
			require.Len(t, handler.trackedAlternatives, 1)
			require.Equal(
				t, tc.expected.Reasons,
				handler.trackedAlternatives[0].Reasons,
				handler.trackedAlternatives[0].Reasons,
			)
		})
	}
}

func TestMakeScoreComponents(t *testing.T) {
	t.Parallel()
	typ := trustytypes.ProvenanceTypeVerified
	for _, tc := range []struct {
		name     string
		sut      trustytypes.SummaryDescription
		expected []scoreComponent
	}{
		{
			name: "no-description",
			sut:  trustytypes.SummaryDescription{},
		},
		{
			name: "normal-response",
			sut: trustytypes.SummaryDescription{
				Activity:       1.0,
				ActivityUser:   2.0,
				ActivityRepo:   3.0,
				ProvenanceType: &typ,
			},
			expected: []scoreComponent{
				{Label: "Package activity", Value: 1.0},
				{Label: "User activity", Value: 2.0},
				{Label: "Repository activity", Value: 3.0},
				{Label: "Provenance", Value: "verified_provenance_match"},
			},
		},
		{
			name: "typosquatting-low",
			sut: trustytypes.SummaryDescription{
				TypoSquatting: 10.0,
			},
			expected: []scoreComponent{},
		},
		{
			name: "typosquatting-high",
			sut: trustytypes.SummaryDescription{
				TypoSquatting: 1,
			},
			expected: []scoreComponent{
				{Label: "Typosquatting", Value: "⚠️ Dependency may be trying to impersonate a well known package"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			scoreMatrix := makeScoreComponents(tc.sut)
			require.Len(t, scoreMatrix, len(tc.expected))
			if len(tc.expected) == 0 {
				return
			}
			for i := range tc.expected {
				require.True(t, slices.Contains(scoreMatrix, tc.expected[i]))
			}
		})
	}
}

func TestEvaluationDetailRendering(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		msg     string
		msgArgs []any
		tmpl    string
		args    any
		error   string
		details string
	}{
		// trusty template
		{
			name: "trusty template with both malicious and low-scoring packages",
			msg:  "this is the message",
			tmpl: templates.TrustyTemplate,
			args: map[string]any{
				"maliciousPackages":  []string{"package1", "package2"},
				"lowScoringPackages": []string{"package2", "package3"},
			},
			error:   "evaluation failure: this is the message",
			details: "Malicious packages:\n* package1\n* package2\nPackages with a low Trusty score:\n* package2\n* package3",
		},
		{
			name: "trusty template with only malicious packages",
			msg:  "this is the message",
			tmpl: templates.TrustyTemplate,
			args: map[string]any{
				"maliciousPackages":  []string{"package1", "package2"},
				"lowScoringPackages": []string{},
			},
			error:   "evaluation failure: this is the message",
			details: "Malicious packages:\n* package1\n* package2",
		},
		{
			name: "trusty template with only low-scoring packages",
			msg:  "this is the message",
			tmpl: templates.TrustyTemplate,
			args: map[string]any{
				"maliciousPackages":  []string{},
				"lowScoringPackages": []string{"package2", "package3"},
			},
			error:   "evaluation failure: this is the message",
			details: "Packages with a low Trusty score:\n* package2\n* package3",
		},
	}

	for _, tt := range tests {

		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := evalerrors.NewDetailedErrEvaluationFailed(
				tt.tmpl,
				tt.args,
				tt.msg,
				tt.msgArgs...,
			)

			require.Equal(t, tt.error, err.Error())
			evalErr, ok := err.(*evalerrors.EvaluationError)
			require.True(t, ok)
			require.Equal(t, tt.details, evalErr.Details())
		})
	}
}

func TestGetDependencyScore(t *testing.T) {
	t.Parallel()
	dep := &pbinternal.PrDependencies_ContextualDependency{
		Dep: &pbinternal.Dependency{
			Ecosystem: pbinternal.DepEcosystem_DEP_ECOSYSTEM_NPM,
			Name:      "left-pad",
			Version:   "1.3.0",
		},
	}

	goroutineDone := make(chan struct{}, 4)
	signal := func() { goroutineDone <- struct{}{} }

	client := &mockTrustyClient{
		summaryFn: func(_ context.Context, _ *trustytypes.Dependency) (*trustytypes.PackageSummaryAnnotation, error) {
			defer signal()
			return nil, fmt.Errorf("summary failed")
		},
		packageMetadataFn: func(ctx context.Context, _ *trustytypes.Dependency) (*trustytypes.TrustyPackageData, error) {
			defer signal()
			<-ctx.Done()
			return nil, ctx.Err()
		},
		alternativesFn: func(ctx context.Context, _ *trustytypes.Dependency) (*trustytypes.PackageAlternatives, error) {
			defer signal()
			<-ctx.Done()
			return nil, ctx.Err()
		},
		provenanceFn: func(ctx context.Context, _ *trustytypes.Dependency) (*trustytypes.Provenance, error) {
			defer signal()
			<-ctx.Done()
			return nil, ctx.Err()
		},
	}
	_, err := getDependencyScore(context.Background(), client, dep)

	// Simulate a long-lived process: keep the test alive until all goroutines finish,
	for i := 0; i < 4; i++ {
		<-goroutineDone
	}

	require.ErrorContains(t, err, "summary failed")
}

func defaultConfig() *config {
	return &config{
		Action:          defaultAction,
		EcosystemConfig: defaultEcosystemConfig,
	}
}

type mockTrustyClient struct {
	summaryFn         func(context.Context, *trustytypes.Dependency) (*trustytypes.PackageSummaryAnnotation, error)
	packageMetadataFn func(context.Context, *trustytypes.Dependency) (*trustytypes.TrustyPackageData, error)
	alternativesFn    func(context.Context, *trustytypes.Dependency) (*trustytypes.PackageAlternatives, error)
	provenanceFn      func(context.Context, *trustytypes.Dependency) (*trustytypes.Provenance, error)
}

func (m *mockTrustyClient) Summary(ctx context.Context, d *trustytypes.Dependency) (*trustytypes.PackageSummaryAnnotation, error) {
	return m.summaryFn(ctx, d)
}
func (m *mockTrustyClient) PackageMetadata(ctx context.Context, d *trustytypes.Dependency) (*trustytypes.TrustyPackageData, error) {
	return m.packageMetadataFn(ctx, d)
}
func (m *mockTrustyClient) Alternatives(ctx context.Context, d *trustytypes.Dependency) (*trustytypes.PackageAlternatives, error) {
	return m.alternativesFn(ctx, d)
}
func (m *mockTrustyClient) Provenance(ctx context.Context, d *trustytypes.Dependency) (*trustytypes.Provenance, error) {
	return m.provenanceFn(ctx, d)
}

func TestEvalFeatureFlag(t *testing.T) {
	t.Parallel()

	ingested := &interfaces.Ingested{Object: &pbinternal.PrDependencies{}}

	t.Run("disabled by default", func(t *testing.T) {
		t.Parallel()
		e := &Evaluator{}
		_, err := e.Eval(context.Background(), nil, nil, nil, ingested)
		require.ErrorContains(t, err, "unsupported rule type engine: trusty evaluator is disabled")
	})

	t.Run("enabled via flag", func(t *testing.T) {
		t.Parallel()
		e := &Evaluator{}
		require.NoError(t, e.SetFlagsClient(&flags.FakeClient{
			Data: map[string]any{string(flags.TrustyEvaluator): true},
		}))
		res, err := e.Eval(context.Background(), nil, nil, nil, ingested)
		require.NoError(t, err)
		require.NotNil(t, res)
	})
}
