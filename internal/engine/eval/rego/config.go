// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rego

import (
	"errors"
	"fmt"

	"github.com/go-playground/validator/v10"
	"github.com/go-viper/mapstructure/v2"

	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

// Config is the configuration for the rego evaluator
type Config struct {
	// Type is the type of evaluation to perform
	Type EvaluationType `json:"type" mapstructure:"type" validate:"required"`
	// Def is the definition of the profile
	Def             string           `json:"def" mapstructure:"def" validate:"required"`
	ViolationFormat EvalOutputFormat `json:"violation_format" mapstructure:"violationFormat"`
}

func (c *Config) getEvalType() resultEvaluator {
	switch c.Type {
	case DenyByDefaultEvaluationType:
		return &denyByDefaultEvaluator{}
	case ConstraintsEvaluationType:
		return &constraintsEvaluator{
			format: c.ViolationFormat,
		}
	}

	return nil
}

func parseConfig(cfg *minderv1.RuleType_Definition_Eval_Rego) (*Config, error) {
	if cfg == nil {
		return nil, errors.New("config was missing")
	}

	var conf Config
	validate := validator.New(validator.WithRequiredStructEnabled())

	if err := mapstructure.Decode(cfg, &conf); err != nil {
		return nil, fmt.Errorf("could not parse config: %w", err)
	}

	if err := validate.Struct(&conf); err != nil {
		return nil, fmt.Errorf("config failed validation: %w", err)
	}

	if cfg.ViolationFormat == nil {
		conf.ViolationFormat = OutputText
	}

	if conf.Type == ConstraintsEvaluationType {
		switch conf.ViolationFormat {
		case OutputText, OutputJSON:
		default:
			return nil, fmt.Errorf("unknown violation format %q: must be %q or %q", conf.ViolationFormat, OutputText, OutputJSON)
		}
	}

	typ := conf.getEvalType()
	if typ == nil {
		return nil, fmt.Errorf("unknown evaluation type: %s", conf.Type)
	}

	return &conf, nil
}
