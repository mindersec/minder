// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

// Package rego provides the rego rule evaluator
package rego

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/rego"
	"github.com/open-policy-agent/opa/v1/topdown"
	"github.com/open-policy-agent/opa/v1/topdown/print"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"

	eoptions "github.com/mindersec/minder/internal/engine/options"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
	v1datasources "github.com/mindersec/minder/pkg/datasources/v1"
	"github.com/mindersec/minder/pkg/engine/v1/interfaces"
	"github.com/mindersec/minder/pkg/flags"
)

const (
	// RegoEvalType is the type of the rego evaluator
	RegoEvalType = "rego"
	// MinderRegoFile is the default rego file for minder.
	MinderRegoFile = "minder.rego"
	// RegoQueryPrefix is the prefix for rego queries
	RegoQueryPrefix = "data.minder"
)

const (
	// EnablePrintEnvVar is the environment variable to enable print statements
	EnablePrintEnvVar = "REGO_ENABLE_PRINT"
)

// Evaluator is the evaluator for rego rules
// It initializes the rego engine and evaluates the rules
// The default rego package is "minder"
type Evaluator struct {
	cfg          *Config
	featureFlags flags.Interface
	regoOpts     []func(*rego.Rego)
	reseval      resultEvaluator
	datasources  *v1datasources.DataSourceRegistry
	regoVersion  ast.RegoVersion
}

// Input is the input for the rego evaluator
type Input struct {
	// Profile is the values set for the profile
	Profile map[string]any `json:"profile"`
	// Params is the rule's params, as set in the profile and validated
	// against the rule type's param_schema. It is never null, so that
	// object.get(input.params, ...) works when no params are set.
	Params map[string]any `json:"params"`
	// Ingested is the values set for the ingested data
	Ingested any `json:"ingested"`
	// Properties contains the entity's properties as defined by
	// the provider
	Properties map[string]any `json:"properties"`
	// OutputFormat is the format to output violations in
	OutputFormat EvalOutputFormat `json:"output_format"`
}

type hook struct {
	fn func(string)
}

func (h *hook) Print(_ print.Context, msg string) error {
	h.fn(msg)
	return nil
}

var _ print.Hook = (*hook)(nil)

// WithPrintHook returns an Option that routes Rego print() output to fn
// instead of stdout. It automatically enables print statements.
func WithPrintHook(fn func(string)) interfaces.Option {
	return func(eval interfaces.Evaluator) error {
		e, ok := eval.(*Evaluator)
		if ok {
			e.regoOpts = append(e.regoOpts,
				rego.EnablePrintStatements(true),
				rego.PrintHook(&hook{fn: fn}),
			)
		}
		return nil
	}
}

// NewRegoEvaluator creates a new rego evaluator
func NewRegoEvaluator(
	cfg *minderv1.RuleType_Definition_Eval_Rego,
	opts ...interfaces.Option,
) (*Evaluator, error) {
	c, err := parseConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("could not parse rego config: %w", err)
	}

	re := c.getEvalType()

	eval := &Evaluator{
		cfg:     c,
		reseval: re,
		regoOpts: []func(*rego.Rego){
			rego.Query(RegoQueryPrefix),
			rego.Module(MinderRegoFile, c.Def),
			rego.Strict(true),
		},
	}

	for _, opt := range opts {
		if err := opt(eval); err != nil {
			return nil, err
		}
	}

	// The server passes the version stored with the rule type. Other callers,
	// such as mindev, have none, so detect it as the server does on creation.
	if eval.regoVersion == ast.RegoUndefined {
		eval.regoVersion = DetectRegoVersion(c.Def)
	}

	// Note: this block appends after WithPrintHook options are applied, so
	// REGO_ENABLE_PRINT=true replaces any capture hook with stdout printing.
	if os.Getenv(EnablePrintEnvVar) == "true" {
		h := &hook{fn: func(msg string) { fmt.Println(msg) }}
		eval.regoOpts = append(eval.regoOpts,
			rego.EnablePrintStatements(true),
			rego.PrintHook(h),
		)
	}

	return eval, nil
}

var _ eoptions.SupportsFlags = (*Evaluator)(nil)

func (e *Evaluator) newRegoFromOptions(opts ...func(*rego.Rego)) *rego.Rego {
	return rego.New(append(e.regoOpts, opts...)...)
}

// SetFlagsClient implements the SupportsFlags interface.
func (e *Evaluator) SetFlagsClient(client flags.Interface) error {
	e.featureFlags = client
	return nil
}

// SetShortFailureMessage sets the short failure message for deny-by-default evaluations.
func (e *Evaluator) SetShortFailureMessage(msg string) error {
	if dbd, ok := e.reseval.(*denyByDefaultEvaluator); ok {
		dbd.shortFailureMessage = msg
	}
	return nil
}

// Prepare compiles the policy with the functions it can call during an
// evaluation. It does not evaluate the policy.
func (e *Evaluator) Prepare(
	ctx context.Context, res *interfaces.Ingested, opts ...func(*rego.Rego),
) (rego.PreparedEvalQuery, error) {
	// Register options to expose functions
	regoFuncOptions := []func(*rego.Rego){
		rego.SetRegoVersion(e.regoVersion),
	}
	regoFuncOptions = append(regoFuncOptions, opts...)

	// Initialize the built-in minder library rego functions
	regoFuncOptions = append(regoFuncOptions, instantiateRegoLib(res)...)

	// If the evaluator has data sources defined, expose their functions
	regoFuncOptions = append(regoFuncOptions, buildDataSourceOptions(res, e.datasources)...)

	// Create the rego object
	r := e.newRegoFromOptions(
		regoFuncOptions...,
	)

	pq, err := r.PrepareForEval(ctx)
	if err != nil {
		return pq, fmt.Errorf("could not prepare Rego: %w", err)
	}
	return pq, nil
}

// Eval implements the Evaluator interface. The rule's params are available
// to Rego as input.params, alongside the rule's def as input.profile.
func (e *Evaluator) Eval(
	ctx context.Context, pol map[string]any, params map[string]any,
	entity protoreflect.ProtoMessage, res *interfaces.Ingested,
) (*interfaces.EvaluationResult, error) {
	// The rego engine is actually able to handle nil
	// objects quite gracefully, so we don't need to check
	// this explicitly.
	obj := res.Object

	// OPA treats failed built-ins as undefined. Collect the errors without
	// stopping other rules from reporting violations.
	var builtinErrors []topdown.Error
	var evalOptions []func(*rego.Rego)
	if e.cfg.Type == ConstraintsEvaluationType {
		evalOptions = append(evalOptions, rego.BuiltinErrorList(&builtinErrors))
	}

	pq, err := e.Prepare(ctx, res, evalOptions...)
	if err != nil {
		return nil, err
	}

	if params == nil {
		params = map[string]any{}
	}

	input := &Input{
		Profile:      pol,
		Params:       params,
		Ingested:     obj,
		OutputFormat: e.cfg.ViolationFormat,
	}

	enrichInputWithEntityProps(input, entity)
	rs, err := pq.Eval(ctx, rego.EvalInput(input), rego.EvalHTTPRoundTripper(LimitedDialer))
	if err != nil {
		return nil, fmt.Errorf("error evaluating profile. Might be wrong input: %w", err)
	}

	return e.reseval.parseResult(rs, entity, constraintBuiltinError(builtinErrors))
}

// constraintBuiltinError reports the call sites and function names.
// OPA's error messages can include private input values.
func constraintBuiltinError(errs []topdown.Error) error {
	if len(errs) == 0 {
		return nil
	}
	const maxReported = 5
	var msg strings.Builder
	msg.WriteString("Incomplete constraint evaluation")
	for i, err := range errs {
		if i == maxReported {
			fmt.Fprintf(&msg, "\n%d more built-in errors", len(errs)-i)
			break
		}
		msg.WriteByte('\n')
		if err.Location != nil {
			fmt.Fprintf(&msg, "%s:%d: ", err.Location.File, err.Location.Row)
		}
		if name, _, ok := strings.Cut(err.Message, ": "); ok {
			fmt.Fprintf(&msg, "built-in %s failed", name)
		} else {
			msg.WriteString("built-in failed")
		}
	}
	return errors.New(msg.String())
}

type propertiesFetcher interface {
	GetProperties() *structpb.Struct
}

func enrichInputWithEntityProps(
	input *Input,
	entity protoreflect.ProtoMessage,
) {
	if inner, ok := entity.(propertiesFetcher); ok {
		input.Properties = inner.GetProperties().AsMap()
	}
}

// WithRegoVersion returns an Option that sets the Rego language version used
// for evaluation. The version is typically determined at rule type creation
// time via dual-parse detection and stored in the database. Without this option,
// NewRegoEvaluator detects the version from the policy.
func WithRegoVersion(v ast.RegoVersion) interfaces.Option {
	return func(eval interfaces.Evaluator) error {
		if e, ok := eval.(*Evaluator); ok {
			e.regoVersion = v
		}
		return nil
	}
}

// WithShortFailureMessage returns an Option that sets the short failure message for deny-by-default evaluations.
// This message will be used as a fallback when the rego policy doesn't provide a custom "message" field,
// but before defaulting to the generic "denied" message.
//
// The fallback priority is: custom rego message > short_failure_message > "denied"
//
// This option only applies to deny-by-default evaluation type and is silently ignored for other evaluator types
// (such as constraints evaluator).
func WithShortFailureMessage(msg string) interfaces.Option {
	return func(eval interfaces.Evaluator) error {
		if e, ok := eval.(*Evaluator); ok {
			return e.SetShortFailureMessage(msg)
		}
		return nil
	}
}
