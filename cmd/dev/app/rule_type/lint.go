// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/bundle"
	"github.com/spf13/cobra"
	regalBundle "github.com/styrainc/regal/bundle"
	"github.com/styrainc/regal/pkg/linter"
	"github.com/styrainc/regal/pkg/rules"
	"gopkg.in/yaml.v3"

	"github.com/mindersec/minder/internal/engine/eval/rego"
	"github.com/mindersec/minder/internal/util"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	v1datasources "github.com/mindersec/minder/pkg/datasources/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/fileconvert"
	"github.com/mindersec/minder/pkg/ruletypes"
)

// CmdLint is the command for linting a rule type definition
func CmdLint() *cobra.Command {
	var lintCmd = &cobra.Command{
		Use:          "lint",
		Short:        "lint a rule type definition",
		Long:         `The 'rule type lint' subcommand allows you lint a rule type definition`,
		Args:         cobra.NoArgs,
		RunE:         lintCmdRun,
		SilenceUsage: true,
	}
	lintCmd.Flags().StringP("rule-type", "r", "", "file to read rule type definition from")
	lintCmd.Flags().BoolP("skip-rego", "s", false, "skip rego rule validation")

	if err := lintCmd.MarkFlagRequired("rule-type"); err != nil {
		fmt.Fprintf(os.Stderr, "Error marking flag as required: %s\n", err)
		os.Exit(1)
	}

	return lintCmd
}

func lintCmdRun(cmd *cobra.Command, _ []string) error {
	rtpath := cmd.Flag("rule-type")
	skipRego := cmd.Flag("skip-rego").Value.String() == "true"

	ctx := cmd.Context()
	rtpathStr := rtpath.Value.String()

	files, err := util.ExpandFileArgs(nil, rtpathStr)
	if err != nil {
		return fmt.Errorf("error expanding file args: %w", err)
	}

	var lintErrors []error
	for _, f := range files {
		if shouldSkipFile(f.Path) {
			continue
		}

		rt, err := readRuleTypeFromFile(f.Path)
		if err != nil && f.Expanded && isNotRuleType(f.Path, err) {
			cmd.PrintErrf("Skipping file %s: not a rule type\n", f.Path)
			continue
		}
		if err != nil {
			lintErrors = append(lintErrors, fmt.Errorf("error reading rule type from file %s: %w", f.Path, err))
			continue
		}

		if err := rt.Validate(); err != nil {
			lintErrors = append(lintErrors, fmt.Errorf("error validating rule type from file %s: %w", f.Path, err))
			continue
		}
		// get file name without extension
		ruleName := strings.TrimSuffix(filepath.Base(f.Path), filepath.Ext(f.Path))
		if rt.Name != ruleName {
			lintErrors = append(lintErrors, fmt.Errorf("rule type name does not match file name: %s != %s", rt.Name, ruleName))
			continue
		}

		if err := validateDefinition(ctx, rt, f.Path, skipRego, cmd.OutOrStdout()); err != nil {
			lintErrors = append(lintErrors, err)
			continue
		}
	}

	if len(lintErrors) > 0 {
		for _, err := range lintErrors {
			cmd.PrintErrf("%s\n", err)
		}
		return fmt.Errorf("failed linting rule type")
	}

	return nil
}

// validateDefinition runs the checks that depend on the rule type's evaluation
// and remediation engines.
func validateDefinition(
	ctx context.Context, rt *minderv1.RuleType, path string, skipRego bool, out io.Writer,
) error {
	if rt.Def.Eval.Type == rego.RegoEvalType && !skipRego {
		if err := validateRegoRule(ctx, rt.Def.Eval.Rego, path, out); err != nil {
			return fmt.Errorf("failed validating rego rule from file %s: %w", path, err)
		}
		if err := compileRegoRule(ctx, rt.Def.Eval); err != nil {
			return fmt.Errorf("failed compiling rego rule from file %s: %w", path, err)
		}
	}

	if err := ruletypes.ValidateRuleTypeDefinition(rt); err != nil {
		return fmt.Errorf("failed validating rule type from file %s: %w", path, err)
	}
	return nil
}

func shouldSkipFile(f string) bool {
	// if the file is not json, yaml or rego, skip it
	// Get file extension
	ext := strings.ToLower(filepath.Ext(f))
	switch ext {
	case ".yaml", ".yml", ".json", ".rego":
		return false
	default:
		fmt.Fprintf(os.Stderr, "Skipping file %s: not a yaml, json or rego file\n", f)
		return true
	}
}

// isNotRuleType reports whether a file that failed to load was never meant to be
// a rule type, so that it can be skipped when found in a directory.
func isNotRuleType(fpath string, err error) bool {
	if minderv1.YouMayHaveTheWrongResource(err) || errors.Is(err, fileconvert.ErrNoRegoMetadata) {
		return true
	}
	return strings.EqualFold(filepath.Ext(fpath), ".rego") && isAnnotatedPolicy(fpath)
}

// isAnnotatedPolicy reports whether a Rego file has readable METADATA that sets
// nothing specific to rule types, such as an annotated helper policy.
func isAnnotatedPolicy(fpath string) bool {
	contents, err := os.ReadFile(filepath.Clean(fpath))
	if err != nil {
		return false
	}
	isRuleType, err := fileconvert.HasRuleTypeMetadata(contents)
	return err == nil && !isRuleType
}

func validateRegoRule(ctx context.Context, r *minderv1.RuleType_Definition_Eval_Rego, path string, out io.Writer) error {
	if r == nil {
		return fmt.Errorf("rego rule is nil")
	}

	if r.Def == "" {
		return fmt.Errorf("rego rule definition is empty")
	}

	inputs, err := rules.InputFromTextWithOptions(path, r.Def, ast.ParserOptions{RegoVersion: ast.RegoV1})
	if err != nil {
		if _, v0Err := ast.ParseModuleWithOpts(path, r.Def, ast.ParserOptions{RegoVersion: ast.RegoV0}); v0Err == nil {
			return fmt.Errorf("%s", rego.V0MigrationMessage)
		}
		return fmt.Errorf("failed parsing rego rule: %w", err)
	}

	// tests run this command more than once, and we need a new linter bundle
	// each time to avoid race detector checks.
	// copied from LoadRegalBundleFS in regal/internal/io
	lintLoader, err := bundle.NewFSLoader(regalBundle.Bundle)
	if err != nil {
		return fmt.Errorf("failed creating lint bundle: %w", err)
	}
	lintBundle, err := bundle.NewCustomReader(lintLoader).WithSkipBundleVerification(true).
		WithProcessAnnotations(true).WithBundleName("regal").Read()
	if err != nil {
		return fmt.Errorf("failed loading lint bundle: %w", err)
	}
	lint := linter.NewEmptyLinter().WithAddedBundle(&lintBundle).WithInputModules(&inputs)

	res, err := lint.Lint(ctx)
	if err != nil {
		return fmt.Errorf("failed linting rego rule: %w", err)
	}

	if err := yaml.NewEncoder(out).Encode(res); err != nil {
		return fmt.Errorf("failed writing lint results: %w", err)
	}

	return nil
}

// compileRegoRule compiles the policy as the engine does before evaluating it,
// which catches errors that parsing does not, such as an unsafe variable.
func compileRegoRule(ctx context.Context, e *minderv1.RuleType_Definition_Eval) error {
	def := e.GetRego().GetDef()
	// The version the server stores for a policy that passes validateRegoRule.
	version := rego.DetectRegoVersion(def)

	module, err := ast.ParseModuleWithOpts(rego.MinderRegoFile, def, ast.ParserOptions{RegoVersion: version})
	if err != nil {
		return fmt.Errorf("failed parsing rego rule: %w", err)
	}
	dataSources, err := standInDataSources(module, e.GetDataSources())
	if err != nil {
		return err
	}

	evaluator, err := rego.NewRegoEvaluator(e.GetRego(), rego.WithRegoVersion(version))
	if err != nil {
		return err
	}
	evaluator.RegisterDataSources(dataSources)

	_, err = evaluator.Prepare(ctx, &interfaces.Ingested{})
	return err
}

// standInDataSource declares data source functions that are never called.
type standInDataSource []v1datasources.DataSourceFuncKey

// GetFuncs implements the v1datasources.DataSource interface.
func (s standInDataSource) GetFuncs() map[v1datasources.DataSourceFuncKey]v1datasources.DataSourceFuncDef {
	funcs := make(map[v1datasources.DataSourceFuncKey]v1datasources.DataSourceFuncDef, len(s))
	for _, key := range s {
		funcs[key] = nil
	}
	return funcs
}

// standInDataSources registers, for each declared data source, the functions the
// policy calls under it. Lint has no data source definitions to check the
// function names against.
func standInDataSources(
	module *ast.Module, refs []*minderv1.DataSourceReference,
) (*v1datasources.DataSourceRegistry, error) {
	var calls []string
	ast.NewGenericVisitor(func(node any) bool {
		switch n := node.(type) {
		case *ast.Expr:
			if n.IsCall() {
				calls = append(calls, n.Operator().String())
			}
		case ast.Call:
			calls = append(calls, n[0].String())
		}
		return false
	}).Walk(module)

	registry := v1datasources.NewDataSourceRegistry()
	for _, ref := range refs {
		alias := cmp.Or(ref.GetAlias(), ref.GetName())
		// The engine lowercases function names and replaces "-" with "_".
		prefix := "minder.datasource." + strings.ReplaceAll(strings.ToLower(alias), "-", "_") + "."

		var funcs standInDataSource
		for _, call := range calls {
			name, found := strings.CutPrefix(call, prefix)
			if key := v1datasources.DataSourceFuncKey(name); found && !slices.Contains(funcs, key) {
				funcs = append(funcs, key)
			}
		}
		if err := registry.RegisterDataSource(alias, funcs); err != nil {
			return nil, fmt.Errorf("failed to register data source %s: %w", alias, err)
		}
	}
	return registry, nil
}
