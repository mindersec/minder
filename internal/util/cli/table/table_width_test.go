// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package table

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/util/cli/table/layouts"
)

// exceptionTable mirrors `minder exception list` for an active exception that
// has no reason, rendered at the given terminal width.
func exceptionTable(t *testing.T, columns string) []string {
	t.Helper()

	headers := []string{"ID", "ENTITY", "PROFILE / RULE", "EXPIRES AT", "REASON"}
	row := []string{
		"exception-123",
		"example/repository",
		"security / dependency-vulnerability",
		"2027-01-16T00:00:00Z",
		"",
	}

	t.Setenv("COLUMNS", columns)

	var out bytes.Buffer
	tbl := New(Simple, layouts.Default, &out, headers)
	tbl.AddRow(row...)
	tbl.Render()

	return strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")
}

//nolint:paralleltest // Sets the terminal width through the environment.
func TestRenderFitsTerminalWidth(t *testing.T) {
	headers := []string{"ID", "ENTITY", "PROFILE / RULE", "EXPIRES AT", "REASON"}

	// 100 is the width the issue was reported at; the others check that a wider
	// terminal does not regress and a narrower one still fits.
	for _, columns := range []string{"100", "120", "80"} {
		t.Run("columns="+columns, func(t *testing.T) {
			lines := exceptionTable(t, columns)

			limit, err := strconv.Atoi(columns)
			require.NoError(t, err)

			for _, line := range lines {
				t.Logf("|%s|", line)
				require.LessOrEqual(t, runewidth.StringWidth(line), limit,
					"rendered line is wider than the terminal")
			}

			// There is room for every header at these widths, so none of them
			// may be cut short, and no cell may collapse to the overflow marker.
			rendered := strings.Join(lines, "\n")
			for _, header := range headers {
				require.Contains(t, rendered, header,
					"header %q was clipped out of the table", header)
			}
			require.NotContains(t, rendered, "≈")
		})
	}
}
