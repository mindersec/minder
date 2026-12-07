// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package table

import (
	"bytes"
	"strings"
	"testing"

	"github.com/jedib0t/go-pretty/v6/text"
	"github.com/stretchr/testify/require"

	"github.com/mindersec/minder/internal/util/cli/table/layouts"
)

//nolint:paralleltest // Each case sets the terminal width through the environment.
func TestRenderPreservesLineBreaks(t *testing.T) {
	tests := []struct {
		name  string
		width string
		input string
		want  []string
	}{
		{
			name:  "nested YAML",
			width: "40",
			input: "event:\n  - workflow_dispatch\nrunner: hosted",
			want:  []string{"event:", "  - workflow_dispatch", "runner: hosted"},
		},
		{
			name:  "soft wrapping within each line",
			width: "20",
			input: "first line has several words\nsecond: value",
			want:  []string{"first line has", "several words", "second: value"},
		},
		{
			name:  "blank line",
			width: "20",
			input: "first: value\n\nsecond: value",
			want:  []string{"first: value", "", "second: value"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("COLUMNS", tt.width)
			for _, colored := range []bool{false, true} {
				var out bytes.Buffer
				table := New(Simple, layouts.Default, &out, []string{"Definition"})
				if colored {
					table.AddRowWithColor(layouts.NoColor(tt.input))
				} else {
					table.AddRow(tt.input)
				}
				table.Render()

				lines := strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n")[2:]
				for i, line := range lines {
					lines[i] = strings.TrimRight(strings.TrimPrefix(line, " "), " ")
				}
				require.Equal(t, tt.want, lines)
			}
		})
	}
}

func TestWrapLinesPreservesColors(t *testing.T) {
	t.Parallel()
	for _, color := range []text.Color{text.FgRed, text.FgGreen, text.FgYellow} {
		start := color.EscapeSeq()
		input := start + "first line has several words\nsecond: value" + text.EscapeReset
		wrapped := wrapLines(input, 18)
		require.Equal(t, "first line has    \nseveral words\nsecond: value", text.StripEscape(wrapped))
		require.Contains(t, wrapped, "\n"+start+"second: value"+text.EscapeReset)

		input = start + "first line has several words" + text.EscapeReset + "\nplain"
		require.True(t, strings.HasSuffix(wrapLines(input, 18), "\nplain"))
	}
}

//nolint:paralleltest // Sets the terminal width through the environment.
func TestFormattedCellUsesFinalWidth(t *testing.T) {
	t.Setenv("COLUMNS", "40")
	var out bytes.Buffer
	tbl := New(Simple, layouts.Default, &out, []string{"Details"})
	calls := 0
	tbl.AddRowWithFormatter(0, func(value string, width int) string {
		calls++
		require.Equal(t, "markdown", value)
		require.Equal(t, 38, width)
		return "formatted\nparagraph"
	}, "markdown")
	tbl.AddRow("key:\n  value")
	tbl.Render()
	require.Equal(t, 1, calls)
	require.Contains(t, out.String(), "formatted")
	require.Contains(t, out.String(), "paragraph")
	require.Regexp(t, `key:[^\n]*\n   value`, out.String())
}

//nolint:paralleltest // Sets the terminal width through the environment.
func TestRenderPreservesSingleWordHeaderWhenLastColumnIsEmpty(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	var out bytes.Buffer
	tbl := New(Simple, layouts.Default, &out, []string{
		"ID",
		"ENTITY",
		"PROFILE / RULE",
		"EXPIRES AT",
		"REASON",
	})

	tbl.AddRow(
		strings.Repeat("i", 13),
		strings.Repeat("e", 18),
		strings.Repeat("p", 35),
		strings.Repeat("x", 20),
		"",
	)
	tbl.Render()

	lines := strings.Split(out.String(), "\n")
	headerCells := strings.Split(lines[0], "│")

	require.Equal(t, "REASON", strings.TrimSpace(headerCells[len(headerCells)-1]))
}

//nolint:paralleltest // Sets the terminal width through the environment.
func TestRenderAllowsMultiWordHeadersToWrap(t *testing.T) {
	t.Setenv("COLUMNS", "100")

	var out bytes.Buffer
	tbl := New(Simple, layouts.Default, &out, []string{
		"ID",
		"TYPE",
		"OWNER",
		"NAME",
		"REPOSITORY",
		"VISIBILITY",
		"CREATION DATE",
	})

	tbl.AddRow(
		strings.Repeat("i", 36),
		strings.Repeat("t", 5),
		strings.Repeat("o", 7),
		strings.Repeat("n", 10),
		strings.Repeat("r", 10),
		strings.Repeat("v", 10),
		strings.Repeat("d", 20),
	)
	tbl.Render()

	lines := strings.Split(out.String(), "\n")

	creationLine := -1
	dateLine := -1

	for i, line := range lines {
		if strings.Contains(line, "CREATION") {
			creationLine = i
		}
		if strings.Contains(line, "DATE") {
			dateLine = i
		}
	}

	require.NotEqual(t, -1, creationLine)
	require.NotEqual(t, -1, dateLine)
	require.NotEqual(t, creationLine, dateLine)
}
