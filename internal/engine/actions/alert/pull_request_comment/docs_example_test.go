// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package pull_request_comment_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/pkg/ruletest"
)

// TestLicenseHeaderExample keeps the pr_license_header fixture in sync with
// docs/docs/how-to/custom-rules.md and runs its Starlark tests through ruletest.
func TestLicenseHeaderExample(t *testing.T) {
	t.Parallel()

	docsPath := filepath.Join("..", "..", "..", "..", "..", "docs", "docs", "how-to", "custom-rules.md")
	docsRaw, err := os.ReadFile(docsPath)
	require.NoError(t, err)

	fixturePath := filepath.Join("testdata", "pr_license_header.yaml")
	fixtureRaw, err := os.ReadFile(fixturePath)
	require.NoError(t, err)

	docsYAML := extractDocsRuleYAML(t, string(docsRaw), "name: pr_license_header")
	fixtureYAML := strings.ReplaceAll(string(fixtureRaw), "\r\n", "\n")
	if idx := strings.Index(fixtureYAML, "---\n"); idx >= 0 {
		fixtureYAML = fixtureYAML[idx:]
	}
	require.Equal(t, docsYAML, fixtureYAML,
		"%s must match the pr_license_header example in %s", fixturePath, docsPath)

	runs, err := ruletest.NewRunner().RunPaths([]string{"testdata/pr_license_header_test.star"})
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.NotEmpty(t, runs[0].Results)
	for _, res := range runs[0].Results {
		require.Empty(t, res.Errors, "unexpected errors in %s/%s", res.Filename, res.Name)
		require.Empty(t, res.Failures, "unexpected failures in %s/%s", res.Filename, res.Name)
	}
}

func extractDocsRuleYAML(t *testing.T, markdown, marker string) string {
	t.Helper()
	normalized := strings.ReplaceAll(markdown, "\r\n", "\n")
	const openFence = "```yaml\n"
	searchFrom := 0
	for {
		rel := strings.Index(normalized[searchFrom:], openFence)
		require.NotEqual(t, -1, rel, "could not find YAML block containing %q", marker)
		start := searchFrom + rel + len(openFence)
		endRel := strings.Index(normalized[start:], "\n```")
		require.NotEqual(t, -1, endRel, "unterminated YAML fence after offset %d", start)
		block := normalized[start : start+endRel+1]
		if strings.Contains(block, marker) {
			return block
		}
		searchFrom = start + endRel
	}
}
