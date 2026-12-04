// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package interfaces

import (
	"encoding/json"
	"slices"
	"sync"
)

// Plan describes what a remediation would do if it ran. Dry runs record a
// Plan instead of logging when they were created with a PlanRecorder.
// Exactly one of the remediation-specific fields is set.
type Plan struct {
	// Remediation is the remediation type, e.g. "rest" or "issue".
	Remediation string `json:"remediation"`
	// Request is set by remediations that make an HTTP request.
	Request *RequestPlan `json:"request,omitempty"`
	// Issue is set by the issue remediation.
	Issue *IssuePlan `json:"issue,omitempty"`
}

// RequestPlan is an HTTP request a remediation would send.
type RequestPlan struct {
	Method string          `json:"method"`
	URL    string          `json:"url"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// IssuePlanAction is what an issue remediation would do to an issue.
type IssuePlanAction string

const (
	// IssuePlanActionCreate means a new issue would be opened.
	IssuePlanActionCreate IssuePlanAction = "create"
	// IssuePlanActionClose means an existing issue would be closed.
	IssuePlanActionClose IssuePlanAction = "close"
)

// IssuePlan is an issue a remediation would open or close. Number is set
// when closing; Title, Body, Labels and Assignees are set when creating.
type IssuePlan struct {
	Action    IssuePlanAction `json:"action"`
	Owner     string          `json:"owner"`
	Repo      string          `json:"repo"`
	Number    int             `json:"number,omitempty"`
	Title     string          `json:"title,omitempty"`
	Body      string          `json:"body,omitempty"`
	Labels    []string        `json:"labels,omitempty"`
	Assignees []string        `json:"assignees,omitempty"`
}

// PlanRecorder collects the plans recorded by dry-run remediations.
// It is safe for concurrent use.
type PlanRecorder struct {
	mu    sync.Mutex
	plans []Plan
}

// Record appends p to the recorded plans.
func (r *PlanRecorder) Record(p Plan) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.plans = append(r.plans, p)
}

// Plans returns a copy of the plans recorded so far, in order.
func (r *PlanRecorder) Plans() []Plan {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.plans)
}

// ActionOption configures an Action when it is created.
type ActionOption func(*ActionOptions)

// ActionOptions holds the optional settings of an Action. Actions that
// don't support a setting ignore it.
type ActionOptions struct {
	// PlanRecorder, when set, makes dry-run remediations record a Plan
	// instead of logging what they would do.
	PlanRecorder *PlanRecorder
}

// WithPlanRecorder makes dry-run remediations record their plans in rec.
func WithPlanRecorder(rec *PlanRecorder) ActionOption {
	return func(o *ActionOptions) {
		o.PlanRecorder = rec
	}
}

// NewActionOptions applies opts and returns the result.
func NewActionOptions(opts ...ActionOption) ActionOptions {
	var o ActionOptions
	for _, opt := range opts {
		opt(&o)
	}
	return o
}
