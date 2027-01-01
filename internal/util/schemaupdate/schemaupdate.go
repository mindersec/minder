// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package schemaupdate contains utility functions to compare two schemas
// for updates
package schemaupdate

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"dario.cat/mergo"
	"github.com/barkimedes/go-deepcopy"
	"google.golang.org/protobuf/types/known/structpb"
	"k8s.io/apimachinery/pkg/util/sets"
)

// ValidateSchemaUpdate validates that the new json schema doesn't break
// profiles using this rule type
func ValidateSchemaUpdate(oldRuleSchema *structpb.Struct, newRuleSchema *structpb.Struct) error {
	oldSchemaMap := oldRuleSchema.AsMap()
	newSchemaMap := newRuleSchema.AsMap()

	return ValidateSchemaUpdateMap(oldSchemaMap, newSchemaMap)
}

// ValidateSchemaUpdateMap validates that the new json schema doesn't break
// profiles using this rule type
func ValidateSchemaUpdateMap(oldSchemaMap, newSchemaMap map[string]any) error {
	if len(newSchemaMap) == 0 {
		// If the new schema is empty (including nil), we're good
		// The rule type has removed the schema and profiles
		// won't break
		return nil
	}

	oldSchemaWasEmpty := schemaIsNilOrEmpty(oldSchemaMap)
	oldSchemaMap = schemaMapForComparison(oldSchemaMap)
	newSchemaMap = schemaMapForComparison(newSchemaMap)
	if err := validateAddedConstraints(oldSchemaMap, newSchemaMap, ""); err != nil {
		return err
	}
	if err := validateChangedRootConstraints(oldSchemaMap, newSchemaMap); err != nil {
		return err
	}

	if oldSchemaWasEmpty {
		// If old is nil and new is not, we need to verify that
		// the new definition is not introducing required fields
		if _, ok := newSchemaMap["required"]; ok {
			return fmt.Errorf("cannot add required fields to rule schema")
		}

		// If no required fields are being added, we're good
		// profiles using this rule type won't break
		return nil
	}

	oldTypeCast, err := getOrInferType(oldSchemaMap)
	if err != nil {
		return err
	}

	newTypeCast, err := getOrInferType(newSchemaMap)
	if err != nil {
		return err
	}

	if oldTypeCast != newTypeCast {
		return fmt.Errorf("cannot change type of rule schema")
	}

	if oldTypeCast != "object" && oldTypeCast != "array" {
		// the change is fine
		return nil
	}

	if oldTypeCast == "array" {
		return validateArraySchemaUpdate(oldSchemaMap, newSchemaMap)
	}

	// objects need further validation. We need to make sure that
	// the new schema is a superset of the old schema
	return validateObjectSchemaUpdate(oldSchemaMap, newSchemaMap)
}

func getOrInferType(schemaMap map[string]any) (string, error) {
	typ, ok := schemaMap["type"]
	if !ok {
		return "object", nil
	}

	typCast, ok := typ.(string)
	if !ok {
		return "", fmt.Errorf("invalid type field")
	}

	return typCast, nil
}

func validateObjectSchemaUpdate(oldSchemaMap, newSchemaMap map[string]any) error {
	if err := validateRequired(oldSchemaMap, newSchemaMap); err != nil {
		return fmt.Errorf("failed to validate required fields: %v", err)
	}

	if err := validateProperties(oldSchemaMap, newSchemaMap); err != nil {
		return fmt.Errorf("failed to validate properties: %v", err)
	}

	return nil
}

func validateProperties(oldSchemaMap, newSchemaMap map[string]any) error {
	oldProperties, hasOldProperties := oldSchemaMap["properties"]
	newProperties, hasNewProperties := newSchemaMap["properties"]

	if !hasNewProperties && !hasOldProperties {
		// Neither schema declares properties, so none can have been removed
		return nil
	}

	if !hasNewProperties || !hasOldProperties {
		return fmt.Errorf("cannot remove properties from object type rule schema")
	}

	oldPropertiesMap, ok := oldProperties.(map[string]any)
	if !ok {
		return fmt.Errorf("invalid old properties field")
	}
	newPropertiesMap, ok := newProperties.(map[string]any)
	if !ok {
		return fmt.Errorf("invalid new properties field")
	}

	// copy new schema to avoid modifying the original
	mergedSchema, err := copySchema(newPropertiesMap)
	if err != nil {
		return fmt.Errorf("failed to copy new schema: %v", err)
	}

	// Merge the old schema into the new schema.
	// The merged schema should equal the new schema if the old schema
	// is a subset of the new schema
	err = mergo.Merge(&mergedSchema, &oldPropertiesMap, mergo.WithOverride, mergo.WithSliceDeepCopy)
	if err != nil {
		return fmt.Errorf("failed to merge old and new schema: %v", err)
	}

	// The new schema should be a superset of the old schema
	// if it's not, we may break profiles using this rule type
	// The mergedSchema is the new schema with the old schema merged in
	// so we can compare it to the new schema directly
	if !reflect.DeepEqual(mergedSchema, newPropertiesMap) {
		return fmt.Errorf("cannot remove properties from rule schema")
	}

	return nil
}

func validateChangedRootConstraints(oldSchema, newSchema map[string]any) error {
	for _, keyword := range slices.Sorted(maps.Keys(oldSchema)) {
		switch keyword {
		case "type", "required", "properties", "items":
			// These keywords have their own compatibility checks.
			continue
		}
		if newValue, exists := newSchema[keyword]; exists && !reflect.DeepEqual(oldSchema[keyword], newValue) {
			return fmt.Errorf("changed constraint %q at /", keyword)
		}
	}
	return nil
}

// Compare only existing properties. New optional properties may have constraints.
func validateAddedPropertyConstraints(oldProperties, newProperties map[string]any, path string) error {
	for _, name := range slices.Sorted(maps.Keys(newProperties)) {
		oldProperty, exists := oldProperties[name]
		if !exists {
			continue
		}
		escaped := strings.ReplaceAll(strings.ReplaceAll(name, "~", "~0"), "/", "~1")
		if err := validateAddedConstraints(oldProperty, newProperties[name], path+"/"+escaped); err != nil {
			return err
		}
	}
	return nil
}

func validateAddedConstraints(oldValue, newValue any, path string) error {
	oldSchema, oldIsObject := oldValue.(map[string]any)
	newSchema, newIsObject := newValue.(map[string]any)
	// A true schema has no constraints.
	if !newIsObject || (!oldIsObject && oldValue != true) {
		return nil
	}

	for _, keyword := range slices.Sorted(maps.Keys(newSchema)) {
		// The root type and required fields have their own compatibility checks.
		if path == "" && (keyword == "type" || keyword == "required") {
			continue
		}
		if keyword == "properties" {
			oldProperties, _ := oldSchema[keyword].(map[string]any)
			newProperties, _ := newSchema[keyword].(map[string]any)
			if err := validateAddedPropertyConstraints(oldProperties, newProperties, path+"/properties"); err != nil {
				return err
			}
			continue
		}

		oldChild, exists := oldSchema[keyword]
		if !exists {
			if path == "" {
				return fmt.Errorf("added constraint %q at /", keyword)
			}
			return fmt.Errorf("added constraint %q at %s", keyword, path)
		}
		if keyword == "items" || keyword == "prefixItems" {
			if err := validateAddedItemConstraints(oldChild, newSchema[keyword], path+"/"+keyword); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateAddedItemConstraints(oldValue, newValue any, path string) error {
	oldItems, oldIsList := oldValue.([]any)
	newItems, newIsList := newValue.([]any)
	if oldIsList && newIsList {
		for i := range min(len(oldItems), len(newItems)) {
			if err := validateAddedConstraints(oldItems[i], newItems[i], path+"/"+strconv.Itoa(i)); err != nil {
				return err
			}
		}
		return nil
	}
	return validateAddedConstraints(oldValue, newValue, path)
}

func propertiesForComparison(properties map[string]any) map[string]any {
	result := make(map[string]any, len(properties))
	for name, schema := range properties {
		result[name] = schemaForComparison(schema)
	}
	return result
}

// Ignore metadata only at schema nodes. Property names and literal values
// such as const and enum entries must still participate in the comparison.
func schemaMapForComparison(schema map[string]any) map[string]any {
	result := make(map[string]any, len(schema))
	for key, child := range schema {
		switch key {
		case "$schema", "$id", "$comment", "title", "description", "default", "deprecated", "readOnly", "writeOnly", "examples":
			continue
		case "properties", "patternProperties", "dependentSchemas", "dependencies", "$defs", "definitions":
			if entries, ok := child.(map[string]any); ok {
				child = propertiesForComparison(entries)
			}
		case "items", "prefixItems", "additionalItems", "additionalProperties", "unevaluatedItems",
			"unevaluatedProperties", "contains", "propertyNames", "allOf", "anyOf", "oneOf", "not", "if", "then", "else":
			child = schemaForComparison(child)
		}
		result[key] = child
	}
	return result
}

func schemaForComparison(value any) any {
	switch schema := value.(type) {
	case map[string]any:
		return schemaMapForComparison(schema)
	case []any:
		result := make([]any, len(schema))
		for i, child := range schema {
			result[i] = schemaForComparison(child)
		}
		return result
	default:
		return value
	}
}

func validateRequired(oldSchemaMap, newSchemaMap map[string]any) error {
	// If the new schema has required fields, we need to make sure
	// that the old schema has those fields as well
	oldRequired, hasOldRequired := oldSchemaMap["required"]
	newRequired, hasNewRequired := newSchemaMap["required"]

	// If we don't have required fields in either schema, we're good
	if !hasNewRequired && !hasOldRequired {
		// If we don't have required fields in either schema, we're good
		// profiles using this rule type won't break
		return nil
	}

	// If the new schema doesn't have required fields, but the old schema does,
	// we're good
	if !hasNewRequired && hasOldRequired {
		// If we don't have required fields in the new schema but do
		// in the old schema, we're good.
		// profiles using this rule type won't break
		return nil
	}

	// If the new schema has required fields, but the old schema doesn't,
	// we may break profiles using this rule type
	if hasNewRequired && !hasOldRequired {
		// If we have required fields in the new schema but not the old
		// schema, we may break profiles using this rule type
		return fmt.Errorf("cannot add required fields to rule schema")
	}

	oldRequiredSlice, ok := oldRequired.([]interface{})
	if !ok {
		return fmt.Errorf("invalid old required field")
	}

	newRequiredSlice, ok := newRequired.([]interface{})
	if !ok {
		return fmt.Errorf("invalid new required field")
	}

	// We need to make sure that the old required fields are
	// a superset of the new required fields
	if !requiredIsSuperset(oldRequiredSlice, newRequiredSlice) {
		return fmt.Errorf("cannot add required fields to rule schema")
	}

	return nil
}

func requiredIsSuperset(oldRequired, newRequired []interface{}) bool {
	oldSet := sets.New(oldRequired...)
	newSet := sets.New(newRequired...)

	return oldSet.IsSuperset(newSet)
}

func schemaIsNilOrEmpty(schema map[string]any) bool {
	if schema == nil {
		return true
	}

	return len(schema) == 0
}

func validateArraySchemaUpdate(oldSchemaMap, newSchemaMap map[string]any) error {
	if err := validateItems(oldSchemaMap, newSchemaMap); err != nil {
		return fmt.Errorf("failed to validate items: %v", err)
	}

	return nil
}

func validateItems(oldSchemaMap, newSchemaMap map[string]any) error {
	oldItems, hasOldItems := oldSchemaMap["items"]
	newItems, hasNewItems := newSchemaMap["items"]

	if !hasNewItems && !hasOldItems {
		// Neither schema declares items, so none can have changed
		return nil
	}

	if !hasNewItems || !hasOldItems {
		return fmt.Errorf("cannot remove items from rule schema")
	}

	oldItemsMap, ok := oldItems.(map[string]any)
	if !ok {
		return fmt.Errorf("invalid old items field")
	}

	newItemsMap, ok := newItems.(map[string]any)
	if !ok {
		return fmt.Errorf("invalid new items field")
	}

	// Changes to existing item constraints can break profiles using this rule type.
	if !reflect.DeepEqual(newItemsMap, oldItemsMap) {
		return fmt.Errorf("cannot change items type of rule schema")
	}

	return nil
}
func copySchema(s map[string]any) (map[string]any, error) {
	dst, err := deepcopy.Anything(s)
	if err != nil {
		return nil, fmt.Errorf("failed to deepcopy: %v", err)
	}

	castedDst, ok := dst.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("failed to cast schema to map")
	}
	return castedDst, nil
}
