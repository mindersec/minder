// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package table

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/jedib0t/go-pretty/v6/text"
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
				require.LessOrEqual(t, text.StringWidthWithoutEscSequences(line), limit,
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

// What a reader needs is the value, not the exact column widths: a value that
// wrapped is still readable, a value that was cut in half is lost. So a short
// value has to survive at widths where the terminal cannot hold everything,
// while `main` cut it in half at 67 and 68 columns.
//
//nolint:paralleltest // Sets the terminal width through the environment.
func TestRenderKeepsShortValue(t *testing.T) {
	headers := []string{"ID", "ENTITY", "PROFILE / RULE", "EXPIRES AT", "VALUE"}
	row := []string{
		"exception-123",
		"example/repository",
		"security / dependency-vulnerability",
		"2027-01-16T00:00:00Z",
		"0123456789",
	}

	for _, columns := range []string{"67", "68", "72", "80", "100"} {
		t.Run("columns="+columns, func(t *testing.T) {
			limit, err := strconv.Atoi(columns)
			require.NoError(t, err)

			t.Setenv("COLUMNS", columns)

			var out bytes.Buffer
			tbl := New(Simple, layouts.Default, &out, headers)
			tbl.AddRow(row...)
			tbl.Render()

			rendered := out.String()
			require.Contains(t, rendered, "0123456789",
				"the value was cut short instead of kept whole")
			require.NotContains(t, rendered, "≈")

			for _, line := range strings.Split(strings.TrimSuffix(rendered, "\n"), "\n") {
				require.LessOrEqual(t, text.StringWidthWithoutEscSequences(line), limit)
			}
		})
	}
}

func TestAllocateWidthsFitsTerminal(t *testing.T) {
	t.Parallel()

	// The columns ask for more than the terminal has while every one of them
	// still clears its header, so checking the headers alone misses it:
	// 8+8+8+5 is 29 cells in a 25-cell terminal.
	t.Run("over budget", func(t *testing.T) {
		t.Parallel()

		widths := (&goPrettyTable{
			numCols:      4,
			headers:      []string{"AAAAA", "BBBBB", "CCCCC", "DDDDD"},
			maxColWidths: []int{8, 8, 8, 5},
		}).allocateWidths(25)

		require.LessOrEqual(t, sumOf(widths), 25)
		for i, width := range widths {
			require.GreaterOrEqual(t, width, minColumnWidth, "column %d was squeezed", i)
		}
	})

	// A column whose header needs all twelve cells cannot give anything up, so
	// the narrower one has to.
	t.Run("widest column is at its minimum", func(t *testing.T) {
		t.Parallel()

		widths := (&goPrettyTable{
			numCols:      2,
			headers:      []string{"AAAAAAAAAAAA", "BBBBB"},
			maxColWidths: []int{12, 10},
		}).allocateWidths(19)

		require.Equal(t, []int{12, 7}, widths)
	})

	// When the content does not fit, the short column is served first: it
	// reaches the whole ten cells while the forty-cell column is still short.
	t.Run("short column finishes first", func(t *testing.T) {
		t.Parallel()

		widths := (&goPrettyTable{
			numCols:      5,
			headers:      []string{"ID", "ENTITY", "PROFILE / RULE", "EXPIRES AT", "VALUE"},
			maxColWidths: []int{13, 18, 40, 20, 10},
		}).allocateWidths(67)

		require.LessOrEqual(t, sumOf(widths), 67)
		require.GreaterOrEqual(t, widths[4], 10, "the value column was squeezed below its content")
	})
}

// sumOf adds the widths up, so a test can check the total against the terminal.
func sumOf(widths []int) int {
	total := 0
	for _, w := range widths {
		total += w
	}
	return total
}
