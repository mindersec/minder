// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package rule_type

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	engif "github.com/mindersec/minder/internal/engine/interfaces"
)

const (
	planOutputText = "text"
	planOutputJSON = "json"
)

func validatePlanOutput(format string) error {
	switch format {
	case planOutputText, planOutputJSON:
		return nil
	default:
		return fmt.Errorf("unknown output format %q, expected %q or %q", format, planOutputText, planOutputJSON)
	}
}

// planDocument is the JSON output of the remediation plan. It is an object
// so fields can be added without breaking scripts that read it.
type planDocument struct {
	Plans []engif.Plan `json:"plans"`
}

// writePlans prints the plans recorded by dry-run remediations. As JSON it
// always prints one document, with an empty list if nothing was recorded; as
// text it prints nothing in that case.
func writePlans(w io.Writer, format string, plans []engif.Plan) error {
	if format == planOutputJSON {
		if plans == nil {
			plans = []engif.Plan{}
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(planDocument{Plans: plans})
	}

	if len(plans) == 0 {
		return nil
	}

	var sb strings.Builder
	sb.WriteString("Remediation plan (dry run):\n")
	for _, p := range plans {
		writePlanText(&sb, p)
	}
	_, err := io.WriteString(w, sb.String())
	return err
}

func writePlanText(sb *strings.Builder, p engif.Plan) {
	switch {
	case p.Request != nil:
		fmt.Fprintf(sb, "  %s: %s %s\n", p.Remediation, p.Request.Method, p.Request.URL)
		writeIndented(sb, string(p.Request.Body), "    ")
	case p.Issue != nil:
		writeIssuePlanText(sb, p.Remediation, p.Issue)
	}
}

func writeIssuePlanText(sb *strings.Builder, remediation string, issue *engif.IssuePlan) {
	repo := issue.Owner + "/" + issue.Repo
	if issue.Action == engif.IssuePlanActionClose {
		fmt.Fprintf(sb, "  %s: close issue #%d in %s\n", remediation, issue.Number, repo)
		return
	}

	fmt.Fprintf(sb, "  %s: %s issue in %s\n", remediation, issue.Action, repo)
	fmt.Fprintf(sb, "    title: %s\n", issue.Title)
	if len(issue.Labels) > 0 {
		fmt.Fprintf(sb, "    labels: %s\n", strings.Join(issue.Labels, ", "))
	}
	if len(issue.Assignees) > 0 {
		fmt.Fprintf(sb, "    assignees: %s\n", strings.Join(issue.Assignees, ", "))
	}
	if issue.Body != "" {
		sb.WriteString("    body:\n")
		writeIndented(sb, issue.Body, "      ")
	}
}

func writeIndented(sb *strings.Builder, s, indent string) {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return
	}
	for line := range strings.SplitSeq(s, "\n") {
		if line != "" {
			sb.WriteString(indent)
			sb.WriteString(line)
		}
		sb.WriteString("\n")
	}
}
