// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package remediationparams contains validation for remediation settings,
// such as method-specific pull request remediation parameters and the
// entities each remediation type supports. It is shared between rule type
// validation and remediation execution so both reject the same invalid
// configurations.
package remediationparams

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
	"text/template/parse"

	textutil "github.com/mindersec/minder/internal/util"
)

const (
	// MethodContent replaces file contents with templates.
	MethodContent = "minder.content"
	// MethodReplaceTagsWithSHA replaces action tags with SHA digests.
	MethodReplaceTagsWithSHA = "minder.actions.replace_tags_with_sha"
	// MethodYQEvaluate evaluates a yq expression on selected files.
	MethodYQEvaluate = "minder.yq.evaluate"
	// MethodDelete deletes files matching glob patterns.
	MethodDelete = "minder.delete"
)

// PatternType is the type of a file selector in a pull request remediation.
type PatternType string

const (
	// PatternTypeExact selects a literal file path.
	PatternTypeExact PatternType = "exact"
	// PatternTypeGlob selects files using a glob pattern.
	PatternTypeGlob PatternType = "glob"
	// PatternTypeEvalOutput selects files from rendered evaluation output.
	PatternTypeEvalOutput PatternType = "eval_output"
)

// Pattern selects files for a pull request remediation.
type Pattern struct {
	Pattern        string `json:"pattern"`
	Type           string `json:"type"`
	CreateIfNeeded bool   `json:"create_if_needed"`
}

// ValidExactTargetPath reports whether path is a valid exact remediation
// target: repository-relative, using forward slashes, and containing no
// empty, ".", "..", backslash, colon, or NUL components.
func ValidExactTargetPath(path string) bool {
	return fs.ValidPath(path) && path != "." && !strings.ContainsAny(path, "\\:\x00")
}

// ValidGlobPattern checks that a remediation glob pattern uses valid
// filepath.Match syntax and stays within the repository root without empty
// values, ".", leading "/", or ".." traversal segments.
func ValidGlobPattern(pattern string) error {
	if pattern == "" || pattern == "." || strings.HasPrefix(pattern, "/") ||
		slices.Contains(strings.Split(pattern, "/"), "..") {
		return fmt.Errorf("invalid glob %q: must be relative to the repository", pattern)
	}
	if _, err := filepath.Match(pattern, ""); err != nil {
		return fmt.Errorf("invalid glob %q: %w", pattern, err)
	}
	return nil
}

// StaticTemplateText parses raw as a Go text template with the remediator
// template functions. If raw contains only literal text (and optional template
// comments), it returns the static text and true.
func StaticTemplateText(raw string) (string, bool, error) {
	tmpl, err := template.New("").Funcs(textutil.TemplateFuncs).Parse(raw)
	if err != nil {
		return "", false, err
	}
	if tmpl.Tree == nil {
		return "", true, nil
	}
	var b strings.Builder
	for _, node := range tmpl.Root.Nodes {
		switch n := node.(type) {
		case *parse.TextNode:
			b.Write(n.Text)
		case *parse.CommentNode:
			continue
		default:
			return "", false, nil
		}
	}
	return b.String(), true, nil
}

// ValidateStaticTemplateJSON validates a templated JSON field. If it contains
// template actions, only template syntax is checked; otherwise the static text
// from its parsed nodes must decode as valid JSON (and as a JSON object when
// requireObject is true).
func ValidateStaticTemplateJSON(raw, fieldName string, requireObject bool) error {
	staticText, isStatic, err := StaticTemplateText(raw)
	if err != nil {
		return fmt.Errorf("%s is not a valid template: %w", fieldName, err)
	}
	if !isStatic || strings.TrimSpace(staticText) == "" {
		return nil
	}
	var val any
	if err := json.Unmarshal([]byte(staticText), &val); err != nil {
		return fmt.Errorf("%s is not valid JSON: %w", fieldName, err)
	}
	if requireObject {
		if _, ok := val.(map[string]any); !ok {
			return fmt.Errorf("%s must be a JSON object", fieldName)
		}
	}
	return nil
}

// YQConfig is the configuration for the minder.yq.evaluate method.
type YQConfig struct {
	Expression string    `json:"expression"`
	Patterns   []Pattern `json:"patterns"`
}

// DeleteConfig is the configuration for the minder.delete method.
type DeleteConfig struct {
	Patterns []Pattern `json:"patterns"`
}

// ValidatePullRequestParams validates the method-specific parameters of a
// pull request remediation.
func ValidatePullRequestParams(method string, params map[string]any) error {
	switch method {
	case MethodYQEvaluate:
		_, err := ParseYQConfig(params)
		return err
	case MethodDelete:
		_, err := ParseDeleteConfig(params)
		return err
	default:
		return nil
	}
}

// ParseYQConfig parses and validates minder.yq.evaluate parameters.
func ParseYQConfig(params map[string]any) (*YQConfig, error) {
	conf, err := parseConfig[YQConfig](params)
	if err != nil {
		return nil, err
	}

	if conf.Expression != "" {
		if _, err := textutil.NewSafeTextTemplate(&conf.Expression, "expression"); err != nil {
			return nil, fmt.Errorf("invalid expression template: %w", err)
		}
	}

	if err := validateYQPatterns(conf.Patterns); err != nil {
		return nil, err
	}

	return conf, nil
}

// parseConfig round-trips method parameters through JSON into the
// method-specific configuration type.
func parseConfig[T any](params map[string]any) (*T, error) {
	rawConfig, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("cannot marshal config: %w", err)
	}

	var conf T
	if err := json.Unmarshal(rawConfig, &conf); err != nil {
		return nil, fmt.Errorf("cannot unmarshal config: %w", err)
	}

	return &conf, nil
}

func validateYQPatterns(patterns []Pattern) error {
	if len(patterns) == 0 {
		return fmt.Errorf("yq modification requires at least one valid pattern")
	}

	for i, pattern := range patterns {
		if pattern.Pattern == "" {
			return fmt.Errorf("patterns[%d] missing required field: pattern", i)
		}
		if pattern.Type == "" {
			return fmt.Errorf("patterns[%d] missing required field: type", i)
		}

		switch pattern.Type {
		case string(PatternTypeExact):
			if !ValidExactTargetPath(pattern.Pattern) {
				return fmt.Errorf("invalid exact path %q: must be relative to the repository", pattern.Pattern)
			}
		case string(PatternTypeGlob):
			if err := ValidGlobPattern(pattern.Pattern); err != nil {
				return fmt.Errorf("patterns[%d] %w", i, err)
			}
		case string(PatternTypeEvalOutput):
			if _, err := textutil.NewSafeTextTemplate(&pattern.Pattern, "eval_output_pattern"); err != nil {
				return fmt.Errorf("patterns[%d] invalid eval_output template: %w", i, err)
			}
		default:
			return fmt.Errorf("patterns[%d] unsupported type %q (supported: %q, %q, %q)",
				i, pattern.Type, PatternTypeGlob, PatternTypeEvalOutput, PatternTypeExact)
		}
	}

	return nil
}

// ParseDeleteConfig parses and validates minder.delete parameters.
func ParseDeleteConfig(params map[string]any) (*DeleteConfig, error) {
	conf, err := parseConfig[DeleteConfig](params)
	if err != nil {
		return nil, err
	}

	if err := validateDeletePatterns(conf.Patterns); err != nil {
		return nil, err
	}

	return conf, nil
}

func validateDeletePatterns(patterns []Pattern) error {
	if len(patterns) == 0 {
		return fmt.Errorf("delete modification requires at least one valid pattern")
	}

	for i, pattern := range patterns {
		if pattern.Pattern == "" {
			return fmt.Errorf("patterns[%d] missing required field: pattern", i)
		}
		if pattern.Type == "" {
			return fmt.Errorf("patterns[%d] missing required field: type", i)
		}
		if pattern.Type != string(PatternTypeGlob) {
			return fmt.Errorf("patterns[%d] unsupported type %q (only %q is supported)", i, pattern.Type, PatternTypeGlob)
		}
		if err := ValidGlobPattern(pattern.Pattern); err != nil {
			return fmt.Errorf("patterns[%d] %w", i, err)
		}
	}

	return nil
}
