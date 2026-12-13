// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package ruletest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/protobom/protobom/pkg/sbom"
	"go.starlark.net/starlark"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/mindersec/minder/internal/datasources"
	"github.com/mindersec/minder/internal/engine/eval/rego"
	"github.com/mindersec/minder/internal/engine/ingester/deps"
	eoptions "github.com/mindersec/minder/internal/engine/options"
	pbinternal "github.com/mindersec/minder/internal/proto"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	v1datasources "github.com/mindersec/minder/pkg/datasources/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/engine/v1/rtengine"
	"github.com/mindersec/minder/pkg/fileconvert"
	tkv1 "github.com/mindersec/minder/pkg/testkit/v1"
)

//nolint:gocyclo // Mostly one error check per decoded Starlark argument.
func (tr *testCaseRunner) builtinEval(
	_ *starlark.Thread, _ *starlark.Builtin, args starlark.Tuple, kwargs []starlark.Tuple,
) (starlark.Value, error) {
	var ruleName string
	var entityDict *starlark.Dict
	var profileDict *starlark.Dict
	var paramsDict *starlark.Dict
	var mockHttpDict *starlark.Dict
	var mockFSDict *starlark.Dict
	var datasourcesList *starlark.List
	var providerTraitsPresentList *starlark.List
	var ingestedDict *starlark.Dict

	err := starlark.UnpackArgs("eval", args, kwargs,
		"rule", &ruleName, "entity?", &entityDict,
		"profile?", &profileDict, "params?", &paramsDict, "mock_http?", &mockHttpDict,
		"mock_fs?", &mockFSDict, "data_sources?", &datasourcesList,
		"provider_traits_present?", &providerTraitsPresentList,
		"ingested?", &ingestedDict)
	if err != nil {
		return nil, err
	}

	if ingestedDict != nil && mockFSDict != nil {
		return nil, fmt.Errorf("ingested and mock_fs are mutually exclusive")
	}

	// A nil list (the argument was not passed) means the default: every
	// trait is present. An explicit (possibly empty) list means only the
	// listed traits are present.
	presentTraits, err := parseProviderTraitsList(providerTraitsPresentList)
	if err != nil {
		return nil, fmt.Errorf("invalid provider_traits_present argument: %w", err)
	}

	mockFSMap, err := parseMockFSDict(mockFSDict)
	if err != nil {
		return nil, err
	}

	var ingestedData map[string]any
	if ingestedDict != nil {
		ingestedData, err = dictToGoMap(ingestedDict)
		if err != nil {
			return nil, fmt.Errorf("invalid ingested argument: %w", err)
		}
	}

	rt, err := tr.lookupRuleType(ruleName)
	if err != nil {
		return nil, err
	}

	if ingestedData != nil {
		ingestedData, err = validateIngestedData(rt, ingestedData)
		if err != nil {
			return nil, err
		}
	}

	profileMap, err := dictToGoMap(profileDict)
	if err != nil {
		return nil, fmt.Errorf("invalid profile argument: %w", err)
	}

	paramsMap := make(map[string]any)
	if paramsDict != nil {
		paramsMap, err = dictToGoMap(paramsDict)
		if err != nil {
			return nil, fmt.Errorf("invalid params argument: %w", err)
		}
	}

	entityMap, err := dictToGoMap(entityDict)
	if err != nil {
		return nil, fmt.Errorf("invalid entity argument: %w", err)
	}

	entityProto, err := mapToProto(rt.Def.InEntity, entityMap)
	if err != nil {
		return nil, fmt.Errorf("failed to convert entity map to proto: %w", err)
	}

	mockHandler, err := buildMockHTTPHandler(mockHttpDict)
	if err != nil {
		return nil, fmt.Errorf("invalid mock_http configuration: %w", err)
	}

	ctx := context.Background()

	tkOpts := []tkv1.Option{tkv1.WithHandlerFunc(mockHandler.ServeHTTP)}
	if mockFSDict != nil {
		tkOpts = append(tkOpts, tkv1.WithGitFiles(mockFSMap))
	}
	if providerTraitsPresentList != nil {
		tkOpts = append(tkOpts, tkv1.WithCanImplement(func(trait minderv1.ProviderType) bool {
			return slices.Contains(presentTraits, trait)
		}))
	}
	tk := tkv1.NewTestKit(tkOpts...)

	dsRegistry, err := buildDataSourceRegistry(datasourcesList, tk, tr.baseDir)
	if err != nil {
		return nil, fmt.Errorf("invalid data_sources argument: %w", err)
	}

	rte, err := rtengine.NewRuleTypeEngine(ctx, rt, tk,
		eoptions.WithDataSources(dsRegistry),
		rego.WithPrintHook(func(msg string) {
			tr.output = append(tr.output, msg)
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize rule type engine: %w", err)
	}

	// An unknown provider_traits entry is a bug in the rule type under
	// test (a typo, or a trait renamed since the rule type was written),
	// not something a test author can work around with
	// provider_traits_present. Fail the eval() call outright instead of
	// reporting a "skip" result, so it can't be mistaken for the rule
	// type simply not applying to this test's provider traits.
	if unknown := rte.UnknownProviderTraits(); len(unknown) > 0 {
		return nil, fmt.Errorf("rule %q declares unknown provider trait(s) %s, valid values are: %s",
			ruleName, strings.Join(unknown, ", "), strings.Join(minderv1.ValidProviderTraitNames(), ", "))
	}

	if !rte.SupportedByProvider() {
		return unsupportedTraitResult(), nil
	}

	if ingestedData != nil {
		rte.WithCustomIngester(&staticIngester{data: ingestedData})
	} else if tk.ShouldOverrideIngest() {
		rte.WithCustomIngester(tk)
	}

	res, err := rte.Eval(ctx, entityProto, profileMap, paramsMap, &stubResultSink{})

	// Record that this rule was evaluated, for coverage tracking.
	tr.usedRules[ruleName] = struct{}{}

	out, err := formatEvalResult(res, err)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// unsupportedTraitResult builds the eval() result for a rule type that was
// not evaluated because the test provider does not implement one of its
// required provider_traits.
//
// This intentionally diverges from the production executor, which produces
// no eval status row at all for this case (see executor.evaluateRule) —
// zero footprint, not even a skip. A Starlark test still needs eval() to
// return *something* observable so a test author can assert on it, so the
// harness reports it as a "skip" result rather than reproducing the
// executor's silent no-op.
func unsupportedTraitResult() *starlark.Dict {
	result := starlark.NewDict(2)
	_ = result.SetKey(starlark.String("status"), starlark.String("skip"))
	_ = result.SetKey(starlark.String("message"),
		starlark.String("rule type requires a provider trait not present in this test"))
	return result
}

type stubResultSink struct{}

func (*stubResultSink) SetIngestResult(*interfaces.Ingested) {}

func formatEvalResult(res *interfaces.EvaluationResult, evalErr error) (*starlark.Dict, error) {
	result := starlark.NewDict(3)
	// Detail is only present for some failures, but set the field in the result regardless.
	status, msg, details := "", "", ""

	switch {
	case evalErr == nil:
		status = "pass"
	case errors.Is(evalErr, interfaces.ErrEvaluationFailed):
		status = "fail"
		msg = evalErr.Error()
		// Don't combine error and d, as they are shown in different places
		if d, ok := errors.AsType[interfaces.EvalError](evalErr); ok {
			details = d.Details()
		}
	case errors.Is(evalErr, interfaces.ErrEvaluationSkipped):
		status = "skip"
		msg = evalErr.Error()
	default:
		status = "error"
		msg = evalErr.Error()
	}

	_ = result.SetKey(starlark.String("status"), starlark.String(status))
	_ = result.SetKey(starlark.String("message"), starlark.String(msg))
	_ = result.SetKey(starlark.String("details"), starlark.String(details))

	if res != nil && res.Output != nil {
		slVal, err := goToStarlarkValue(res.Output)
		if err != nil {
			return nil, fmt.Errorf("cannot convert rule output: %w", err)
		}
		_ = result.SetKey(starlark.String("output"), slVal)
	}

	return result, nil
}

func parseMockFSDict(mockFSDict *starlark.Dict) (map[string]string, error) {
	mockFSMap := make(map[string]string)
	if mockFSDict != nil {
		for _, item := range mockFSDict.Items() {
			k, v := item[0], item[1]
			ks, ok1 := k.(starlark.String)
			vs, ok2 := v.(starlark.String)
			if !ok1 || !ok2 {
				return nil, fmt.Errorf("mock_fs keys and values must be strings")
			}
			mockFSMap[string(ks)] = string(vs)
		}
	}
	return mockFSMap, nil
}

// parseProviderTraitsList converts a Starlark list of provider trait names
// (e.g. "github"), using the same short trait names as a rule type's
// provider_traits field, into their protobuf enum values, for use with
// tkv1.WithCanImplement. A nil list returns a nil slice.
func parseProviderTraitsList(list *starlark.List) ([]minderv1.ProviderType, error) {
	if list == nil {
		return nil, nil
	}

	traits := make([]minderv1.ProviderType, 0, list.Len())
	for val := range list.Elements() {
		s, ok := val.(starlark.String)
		if !ok {
			return nil, fmt.Errorf("provider_traits_present must be a list of strings")
		}
		trait := minderv1.ProviderTypeFromString(string(s))
		if trait == minderv1.ProviderType_PROVIDER_TYPE_UNSPECIFIED {
			return nil, fmt.Errorf("unknown provider trait %q, valid values are: %s",
				string(s), strings.Join(minderv1.ValidProviderTraitNames(), ", "))
		}
		traits = append(traits, trait)
	}
	return traits, nil
}

func buildDataSourceRegistry(
	datasourcesList *starlark.List, tk *tkv1.TestKit, baseDir string,
) (*v1datasources.DataSourceRegistry, error) {
	registry := v1datasources.NewDataSourceRegistry()
	if datasourcesList == nil {
		return registry, nil
	}

	for val := range datasourcesList.Elements() {
		pathStr, ok := val.(starlark.String)
		if !ok {
			return nil, fmt.Errorf("data_sources must be a list of strings")
		}

		path := string(pathStr)
		if !filepath.IsAbs(path) {
			path = filepath.Join(baseDir, path)
		}

		ds, err := loadDataSource(path)
		if err != nil {
			return nil, fmt.Errorf("failed to load data source %q: %w", path, err)
		}

		// Build the datasource, passing the TestKit as the HTTP RoundTripper
		builtDS, err := datasources.BuildFromProtobuf(ds, tk, v1datasources.WithTestOnlyTransport(tk))
		if err != nil {
			return nil, fmt.Errorf("failed to build data source %q: %w", path, err)
		}

		if err := registry.RegisterDataSource(ds.GetName(), builtDS); err != nil {
			return nil, fmt.Errorf("failed to register data source %q: %w", ds.GetName(), err)
		}
	}

	return registry, nil
}

func loadDataSource(path string) (*minderv1.DataSource, error) {
	decoder, closer := fileconvert.DecoderForFile(nil, path)
	if decoder == nil {
		return nil, fmt.Errorf("error opening file: %s", path)
	}
	defer func() {
		_ = closer.Close()
	}()
	return fileconvert.ReadResourceTyped[*minderv1.DataSource](decoder)
}

func (tr *testCaseRunner) lookupRuleType(ruleName string) (*minderv1.RuleType, error) {
	if tr.ruleTypes != nil {
		if ruleType := tr.ruleTypes[ruleName]; ruleType != nil {
			return ruleType, nil
		}
	}
	return nil, fmt.Errorf("rule %q not found; make sure the rule type YAML is in the same directory as the test file", ruleName)
}

//nolint:gocyclo // this is a simple switch over many entity types
func mapToProto(entityType string, entityMap map[string]any) (proto.Message, error) {
	b, err := json.Marshal(entityMap)
	if err != nil {
		return nil, err
	}

	unmarshaller := protojson.UnmarshalOptions{DiscardUnknown: true}
	entEnum := minderv1.EntityFromString(entityType)

	var msg proto.Message

	switch entEnum {
	case minderv1.Entity_ENTITY_REPOSITORIES:
		msg = &minderv1.Repository{}
	case minderv1.Entity_ENTITY_ARTIFACTS:
		msg = &minderv1.Artifact{}
	case minderv1.Entity_ENTITY_RELEASE:
		msg = &minderv1.Release{}
	case minderv1.Entity_ENTITY_PIPELINE_RUN:
		msg = &minderv1.PipelineRun{}
	case minderv1.Entity_ENTITY_TASK_RUN:
		msg = &minderv1.TaskRun{}
	case minderv1.Entity_ENTITY_BUILD:
		msg = &minderv1.Build{}
	case minderv1.Entity_ENTITY_PULL_REQUESTS:
		msg = &pbinternal.PullRequest{}
	case minderv1.Entity_ENTITY_UNSPECIFIED,
		minderv1.Entity_ENTITY_BUILD_ENVIRONMENTS:
		fallthrough
	default:
		return nil, fmt.Errorf("unsupported entity type for mapping to proto: %s", entityType)
	}

	if err := unmarshaller.Unmarshal(b, msg); err != nil {
		return nil, err
	}

	return msg, nil
}

// staticIngester is an [interfaces.Ingester] that returns a fixed pre-computed
// ingested object, bypassing the rule type's normal ingestion pipeline. It is
// used by the eval() built-in when the caller supplies an ingested= argument.
type staticIngester struct {
	data map[string]any
}

func (s *staticIngester) Ingest(_ context.Context, _ protoreflect.ProtoMessage, _ map[string]any) (*interfaces.Ingested, error) {
	return &interfaces.Ingested{Object: s.data}, nil
}

func (*staticIngester) GetType() string { return "static" }

func (*staticIngester) GetConfig() protoreflect.ProtoMessage { return nil }

// validateIngestedData validates and normalizes caller-supplied ingested= data
// against the rule type's ingester schema. For deps rules, it enforces that
// only node_list is present and round-trips it through protojson into
// *sbom.NodeList with unknown fields rejected.
func validateIngestedData(rt *minderv1.RuleType, data map[string]any) (map[string]any, error) {
	if data == nil {
		return nil, nil
	}
	if rt.GetDef().GetIngest().GetType() != deps.DepsRuleDataIngestType {
		return data, nil
	}

	out := make(map[string]any, len(data))
	for k, v := range data {
		if k != "node_list" {
			return nil, fmt.Errorf("invalid ingested data for deps rule: unknown field %q (expected \"node_list\")", k)
		}
		nodeList, err := parseDepsNodeList(v)
		if err != nil {
			return nil, err
		}
		out["node_list"] = nodeList
	}
	return out, nil
}

func parseDepsNodeList(raw any) (*sbom.NodeList, error) {
	if raw == nil {
		return nil, fmt.Errorf("invalid ingested node_list: must be an object, got null")
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal ingested node_list: %w", err)
	}
	nodeList := &sbom.NodeList{}
	unmarshaller := protojson.UnmarshalOptions{DiscardUnknown: false}
	if err := unmarshaller.Unmarshal(b, nodeList); err != nil {
		return nil, fmt.Errorf("invalid ingested node_list for deps rule: %w", err)
	}
	return nodeList, nil
}
