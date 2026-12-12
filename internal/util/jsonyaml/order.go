// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package jsonyaml

import (
	"bytes"
	"cmp"
	"encoding/json"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
)

// FieldOrder specifies preferred key ordering for a mapping node and optional
// nested ordering rules for specific child keys. Keys in First appear first in
// the listed order, unlisted keys follow alphabetically, and keys in Last appear
// last in the listed order. Using "*" in Children applies a rule to every entry
// of a dynamic map.
type FieldOrder struct {
	First    []string
	Last     []string
	Children map[string]*FieldOrder
}

// OrderedObject wraps a decoded JSON/YAML value with a FieldOrder so that both
// yaml.Encoder and json.Encoder emit keys in the requested order without ever
// omitting unlisted fields.
type OrderedObject struct {
	Value any
	Order *FieldOrder
}

// MarshalYAML implements yaml.Marshaler, encoding Value as a YAML node tree
// with mapping keys reordered according to Order.
func (o OrderedObject) MarshalYAML() (any, error) {
	var node yaml.Node
	if err := node.Encode(o.Value); err != nil {
		return nil, err
	}
	reorderNode(&node, o.Order)
	return &node, nil
}

// MarshalJSON implements json.Marshaler, encoding Value as JSON with object
// members reordered according to Order.
func (o OrderedObject) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	if err := marshalOrderedJSON(&buf, o.Value, o.Order); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// ConvertJSONToOrderedYAML converts JSON to YAML using the provided field
// ordering. If order is nil, keys are sorted alphabetically.
func ConvertJSONToOrderedYAML(content json.RawMessage, order *FieldOrder) (string, error) {
	var data any
	if err := json.Unmarshal(content, &data); err != nil {
		return "", err
	}

	var w strings.Builder
	enc := yaml.NewEncoder(&w)
	enc.SetIndent(2)
	if err := enc.Encode(&OrderedObject{Value: data, Order: order}); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}

	return w.String(), nil
}

var (
	profileRuleOrder = &FieldOrder{
		First: []string{"type", "name", "params"},
		Last:  []string{"def"},
	}

	profileSelectorOrder = &FieldOrder{
		First: []string{"id", "entity", "selector", "description"},
	}

	// ProfileFieldOrder defines canonical YAML field ordering for Minder Profiles.
	ProfileFieldOrder = &FieldOrder{
		First: []string{
			"version",
			"type",
			"name",
			"context",
			"id",
			"display_name", "displayName",
			"labels",
			"alert",
			"remediate",
			"selection",
		},
		Last: []string{
			"repository",
			"build_environment", "buildEnvironment",
			"artifact",
			"pull_request", "pullRequest",
			"release",
			"pipeline_run", "pipelineRun",
			"task_run", "taskRun",
			"build",
		},
		Children: map[string]*FieldOrder{
			"selection":         profileSelectorOrder,
			"repository":        profileRuleOrder,
			"build_environment": profileRuleOrder,
			"buildEnvironment":  profileRuleOrder,
			"artifact":          profileRuleOrder,
			"pull_request":      profileRuleOrder,
			"pullRequest":       profileRuleOrder,
			"release":           profileRuleOrder,
			"pipeline_run":      profileRuleOrder,
			"pipelineRun":       profileRuleOrder,
			"task_run":          profileRuleOrder,
			"taskRun":           profileRuleOrder,
			"build":             profileRuleOrder,
		},
	}

	restIngestOrder = &FieldOrder{
		First: []string{"endpoint", "method", "parse", "headers", "body", "fallback"},
	}

	regoEvalOrder = &FieldOrder{
		First: []string{"type"},
		Last:  []string{"def"},
	}

	restRemediateOrder = &FieldOrder{
		First: []string{"method", "endpoint", "body"},
	}

	prRemediateOrder = &FieldOrder{
		First: []string{"title", "body"},
	}

	ruleTypeDefOrder = &FieldOrder{
		First: []string{
			"provider_traits", "providerTraits",
			"in_entity", "inEntity",
			"param_schema", "paramSchema",
			"rule_schema", "ruleSchema",
			"ingest",
			"eval",
			"remediate",
			"alert",
		},
		Children: map[string]*FieldOrder{
			"ingest": {
				First: []string{"type"},
				Children: map[string]*FieldOrder{
					"rest": restIngestOrder,
				},
			},
			"eval": {
				First: []string{"type", "data_sources", "dataSources"},
				Children: map[string]*FieldOrder{
					"rego": regoEvalOrder,
				},
			},
			"remediate": {
				First: []string{"type"},
				Children: map[string]*FieldOrder{
					"rest":         restRemediateOrder,
					"pull_request": prRemediateOrder,
					"pullRequest":  prRemediateOrder,
				},
			},
			"alert": {
				First: []string{"type"},
			},
		},
	}

	// RuleTypeFieldOrder defines canonical YAML field ordering for Minder RuleTypes.
	RuleTypeFieldOrder = &FieldOrder{
		First: []string{
			"version",
			"type",
			"name",
			"context",
			"id",
			"display_name", "displayName",
			"release_phase", "releasePhase",
			"short_failure_message", "shortFailureMessage",
			"severity",
			"description",
			"guidance",
		},
		Last: []string{"def"},
		Children: map[string]*FieldOrder{
			"def": ruleTypeDefOrder,
		},
	}

	restDataSourceDefOrder = &FieldOrder{
		First: []string{"endpoint", "method", "parse", "headers"},
		Last:  []string{"input_schema", "inputSchema", "fallback"},
	}

	// DataSourceFieldOrder defines canonical YAML field ordering for Minder DataSources.
	DataSourceFieldOrder = &FieldOrder{
		First: []string{
			"version",
			"type",
			"name",
			"context",
			"id",
		},
		Last: []string{"rest", "structured"},
		Children: map[string]*FieldOrder{
			"rest": {
				Children: map[string]*FieldOrder{
					"def": {
						Children: map[string]*FieldOrder{
							"*": restDataSourceDefOrder,
						},
					},
				},
			},
			"structured": {
				Children: map[string]*FieldOrder{
					"def": {
						Children: map[string]*FieldOrder{
							"*": {First: []string{"path"}},
						},
					},
				},
			},
		},
	}

	profileResponseOrder = &FieldOrder{
		Children: map[string]*FieldOrder{
			"profile": ProfileFieldOrder,
		},
	}

	profilesResponseOrder = &FieldOrder{
		Children: map[string]*FieldOrder{
			"profiles": ProfileFieldOrder,
		},
	}

	ruleTypeResponseOrder = &FieldOrder{
		Children: map[string]*FieldOrder{
			"ruleType":  RuleTypeFieldOrder,
			"rule_type": RuleTypeFieldOrder,
		},
	}

	ruleTypesResponseOrder = &FieldOrder{
		Children: map[string]*FieldOrder{
			"ruleTypes":  RuleTypeFieldOrder,
			"rule_types": RuleTypeFieldOrder,
		},
	}

	dataSourceResponseOrder = &FieldOrder{
		Children: map[string]*FieldOrder{
			"dataSource":  DataSourceFieldOrder,
			"data_source": DataSourceFieldOrder,
		},
	}

	dataSourcesResponseOrder = &FieldOrder{
		Children: map[string]*FieldOrder{
			"dataSources":  DataSourceFieldOrder,
			"data_sources": DataSourceFieldOrder,
		},
	}

	protoFieldOrders = map[string]*FieldOrder{
		"minder.v1.Profile":                     ProfileFieldOrder,
		"minder.v1.CreateProfileResponse":       profileResponseOrder,
		"minder.v1.UpdateProfileResponse":       profileResponseOrder,
		"minder.v1.GetProfileByIdResponse":      profileResponseOrder,
		"minder.v1.GetProfileByNameResponse":    profileResponseOrder,
		"minder.v1.ListProfilesResponse":        profilesResponseOrder,
		"minder.v1.RuleType":                    RuleTypeFieldOrder,
		"minder.v1.CreateRuleTypeResponse":      ruleTypeResponseOrder,
		"minder.v1.UpdateRuleTypeResponse":      ruleTypeResponseOrder,
		"minder.v1.GetRuleTypeByIdResponse":     ruleTypeResponseOrder,
		"minder.v1.GetRuleTypeByNameResponse":   ruleTypeResponseOrder,
		"minder.v1.ListRuleTypesResponse":       ruleTypesResponseOrder,
		"minder.v1.DataSource":                  DataSourceFieldOrder,
		"minder.v1.CreateDataSourceResponse":    dataSourceResponseOrder,
		"minder.v1.UpdateDataSourceResponse":    dataSourceResponseOrder,
		"minder.v1.GetDataSourceByIdResponse":   dataSourceResponseOrder,
		"minder.v1.GetDataSourceByNameResponse": dataSourceResponseOrder,
		"minder.v1.ListDataSourcesResponse":     dataSourcesResponseOrder,
	}
)

// OrderForProto returns the canonical FieldOrder for the given protobuf message
// full name, or nil if the message should use default alphabetical ordering.
func OrderForProto(fullName string) *FieldOrder {
	return protoFieldOrders[fullName]
}

func keyRank(key string, order *FieldOrder) (int, int) {
	if order == nil {
		return 1, 0
	}
	if i := slices.Index(order.First, key); i >= 0 {
		return 0, i
	}
	if i := slices.Index(order.Last, key); i >= 0 {
		return 2, i
	}
	return 1, 0
}

func compareKeys(a, b string, order *FieldOrder) int {
	ba, ia := keyRank(a, order)
	bb, ib := keyRank(b, order)
	if c := cmp.Compare(ba, bb); c != 0 {
		return c
	}
	if c := cmp.Compare(ia, ib); c != 0 {
		return c
	}
	return strings.Compare(a, b)
}

func childOrder(order *FieldOrder, key string) *FieldOrder {
	if order == nil || len(order.Children) == 0 {
		return nil
	}
	if child, ok := order.Children[key]; ok {
		return child
	}
	return order.Children["*"]
}

func reorderNode(node *yaml.Node, order *FieldOrder) {
	if node == nil || order == nil {
		return
	}
	switch node.Kind {
	case yaml.DocumentNode, yaml.SequenceNode:
		for _, child := range node.Content {
			reorderNode(child, order)
		}
	case yaml.MappingNode:
		n := len(node.Content) / 2
		pairs := make([][2]*yaml.Node, n)
		for i := range n {
			pairs[i] = [2]*yaml.Node{node.Content[2*i], node.Content[2*i+1]}
		}
		slices.SortStableFunc(pairs, func(a, b [2]*yaml.Node) int {
			return compareKeys(a[0].Value, b[0].Value, order)
		})
		for i, pair := range pairs {
			node.Content[2*i] = pair[0]
			node.Content[2*i+1] = pair[1]
			reorderNode(pair[1], childOrder(order, pair[0].Value))
		}
	case yaml.ScalarNode, yaml.AliasNode:
	}
}

func marshalOrderedJSON(buf *bytes.Buffer, val any, order *FieldOrder) error {
	if order == nil {
		return writeRawJSON(buf, val)
	}

	switch v := val.(type) {
	case map[string]any:
		return marshalOrderedJSONMap(buf, v, order)
	case []any:
		return marshalOrderedJSONSlice(buf, v, order)
	default:
		return writeRawJSON(buf, val)
	}
}

func writeRawJSON(buf *bytes.Buffer, val any) error {
	b, err := json.Marshal(val)
	if err != nil {
		return err
	}
	buf.Write(b)
	return nil
}

func marshalOrderedJSONMap(buf *bytes.Buffer, m map[string]any, order *FieldOrder) error {
	if m == nil {
		buf.WriteString("null")
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		return compareKeys(a, b, order)
	})
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := writeRawJSON(buf, k); err != nil {
			return err
		}
		buf.WriteByte(':')
		if err := marshalOrderedJSON(buf, m[k], childOrder(order, k)); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

func marshalOrderedJSONSlice(buf *bytes.Buffer, s []any, order *FieldOrder) error {
	if s == nil {
		buf.WriteString("null")
		return nil
	}
	buf.WriteByte('[')
	for i, elem := range s {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := marshalOrderedJSON(buf, elem, order); err != nil {
			return err
		}
	}
	buf.WriteByte(']')
	return nil
}
