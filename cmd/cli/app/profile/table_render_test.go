// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package profile

import (
	"bytes"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"

	"github.com/mindersec/minder/internal/util/cli/table"
	"github.com/mindersec/minder/internal/util/cli/table/layouts"
	minderv1 "github.com/mindersec/minder/pkg/api/protobuf/go/minder/v1"
)

func TestFormatEvaluationReasoning(t *testing.T) {
	t.Parallel()

	eval := &minderv1.RuleEvaluationStatus{
		Details:             "the base check failed",
		Guidance:            "rebuild with the required settings",
		RemediationDetails:  "apply the remediation workflow",
		RemediationUrl:      "https://example.com/remediate",
		RuleDescriptionName: "Require artifact attestation",
		RuleTypeName:        "artifact_attestation_slsa",
		Status:              "failure",
		Alert: &minderv1.EvalResultAlert{
			Status:  "on",
			Details: "alert is enabled",
			Url:     "https://example.com/alert",
		},
	}

	assert.Equal(t, "Alert: alert is enabled\nURL: https://example.com/alert\nRemediation: apply the remediation workflow\nURL: https://example.com/remediate\nDetails: the base check failed\nGuidance: rebuild with the required settings", FormatEvaluationReasoning(eval))
}

func TestFormatEvaluationReasoning_Empty(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "-", FormatEvaluationReasoning(&minderv1.RuleEvaluationStatus{}))
}

func TestFormatYAMLCell(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		value string
		width int
		want  string
	}{
		{
			name:  "lines that fit are unchanged",
			value: "a: b\nlist:\n  - one",
			width: 20,
			want:  "a: b\nlist:\n  - one",
		},
		{
			name:  "value moves under its key",
			value: "runner_environment: mock-hosted",
			width: 20,
			want:  "runner_environment:\n  mock-hosted",
		},
		{
			name:  "breaks after a slash",
			value: "workflow_repository: https://github.com/acme-corp/fake-repo",
			width: 22,
			want:  "workflow_repository:\n  https://github.com/\n  acme-corp/fake-repo",
		},
		{
			name:  "breaks at a space",
			value: "reason: needs review before release",
			width: 20,
			want:  "reason:\n  needs review\n  before release",
		},
		{
			name:  "nested key keeps its indent",
			value: "def:\n  signer_identity: .github/workflows/mock-workflow.yml",
			width: 22,
			want:  "def:\n  signer_identity:\n    .github/workflows/\n    mock-workflow.yml",
		},
		{
			name:  "no break point falls back to cutting at the width",
			value: "digest: sha256:0123456789abcdef0123456789abcdef",
			width: 20,
			want:  "digest:\n  sha256:0123456789a\n  bcdef0123456789abc\n  def",
		},
		{
			name:  "list item without a key",
			value: "- https://example.com/one/two",
			width: 16,
			want:  "- https://\nexample.com/one/\ntwo",
		},
		{
			name:  "narrow width is left to the table",
			value: "runner_environment: mock-hosted",
			width: 6,
			want:  "runner_environment: mock-hosted",
		},
		{
			name:  "deep indent is left to the table",
			value: "a:\n      deeply_nested_key: value",
			width: 10,
			want:  "a:\n      deeply_nested_key:\n        value",
		},
		{
			name:  "fits by display width, not bytes",
			value: "名前: 値",
			width: 8,
			want:  "名前: 値",
		},
		{
			name:  "accented value is wrapped by characters",
			value: "name: café-crème-brûlée-über",
			width: 12,
			want:  "name:\n  café-crème\n  -brûlée-üb\n  er",
		},
		{
			name:  "wide characters count as two columns",
			value: "title: 日本語の/テキストです",
			width: 12,
			want:  "title:\n  日本語の/\n  テキストで\n  す",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := formatYAMLCell(tt.value, tt.width)
			assert.Equal(t, tt.want, got)
			assert.True(t, utf8.ValidString(got), "a character was cut in half: %q", got)
			assert.Equal(t, withoutSpace(tt.value), withoutSpace(got), "characters were lost or added")
		})
	}
}

//nolint:paralleltest // Sets COLUMNS, which the table reads for its width
func TestFormatYAMLCellNarrowTableKeepsAllCharacters(t *testing.T) {
	const columns = 30
	t.Setenv("COLUMNS", "30")

	def := strings.Join([]string{
		"digest: sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08",
		"workflow_repository: https://github.com/acme-corp/fake-repo",
		"signer_identity: .github/workflows/mock-workflow.yml",
	}, "\n")

	var out bytes.Buffer
	tbl := table.New(table.Simple, layouts.Default, &out, []string{"Rule Definition"})
	tbl.AddRowWithFormatter(0, formatYAMLCell, def)
	tbl.Render()

	for _, line := range strings.Split(strings.TrimRight(out.String(), "\n"), "\n") {
		assert.LessOrEqual(t, utf8.RuneCountInString(line), columns, "line wider than the terminal: %q", line)
	}
	// With one column, the cell's text in order is everything that isn't
	// whitespace or a table border.
	assert.Contains(t, withoutSpace(asciiOnly(out.String())), withoutSpace(def))
}

func withoutSpace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func asciiOnly(s string) string {
	return strings.Map(func(r rune) rune {
		if r > unicode.MaxASCII {
			return -1
		}
		return r
	}, s)
}
