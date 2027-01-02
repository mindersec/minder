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

// What a reader needs is the value, not the exact column widths: a value that
// wrapped is still readable, a value that was cut in half is lost. So the table
// has to fit the terminal at every width, and whatever a case says has to
// survive the render whole.
//
// 100 is the width the issue was reported at. `main` cut the value in half at
// 67 and 68, so those widths and the neighbours either side of them are here.
//
//nolint:paralleltest // Each case sets the terminal width through the environment.
func TestRenderFitsTerminal(t *testing.T) {
	headers := []string{"ID", "ENTITY", "PROFILE / RULE", "EXPIRES AT", "VALUE"}
	row := []string{
		"exception-123",
		"example/repository",
		"security / dependency-vulnerability",
		"2027-01-16T00:00:00Z",
		"0123456789",
	}

	tests := []struct {
		name    string
		columns string
		// want lists the strings that have to survive the render. There is room
		// for every header from 80 columns up, so those cases ask for the
		// headers; below that only the short value has to come through.
		want []string
	}{
		{name: "reported width", columns: "100", want: headers},
		{name: "wider terminal", columns: "120", want: headers},
		{name: "narrowest terminal with room for the headers", columns: "80", want: headers},
		{name: "value at 67", columns: "67", want: []string{"0123456789"}},
		{name: "value at 68", columns: "68", want: []string{"0123456789"}},
		{name: "value at 72", columns: "72", want: []string{"0123456789"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("COLUMNS", tt.columns)

			var out bytes.Buffer
			tbl := New(Simple, layouts.Default, &out, headers)
			tbl.AddRow(row...)
			tbl.Render()

			rendered := out.String()
			require.NotContains(t, rendered, "≈",
				"the table was wider than the terminal, so go-pretty cut it")
			for _, want := range tt.want {
				require.Contains(t, rendered, want,
					"%q did not survive the render", want)
			}

			limit, err := strconv.Atoi(tt.columns)
			require.NoError(t, err)
			for _, line := range strings.Split(strings.TrimSuffix(rendered, "\n"), "\n") {
				require.LessOrEqual(t, text.StringWidthWithoutEscSequences(line), limit,
					"rendered line is wider than the terminal")
			}
		})
	}
}

func TestAllocateWidths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		titles []string
		widths []int
		noWrap []bool
		total  int
		want   []int
	}{
		{
			// The columns ask for more than the terminal has while every one of
			// them still clears its header, so checking the headers alone
			// misses it: 8+8+8+5 is 29 cells in a 25-cell terminal.
			name:   "over budget",
			titles: []string{"AAAAA", "BBBBB", "CCCCC", "DDDDD"},
			widths: []int{8, 8, 8, 5},
			total:  25,
			want:   []int{6, 7, 7, 5},
		},
		{
			// A column whose header needs all twelve cells cannot give
			// anything up, so the narrower one has to.
			name:   "widest column is at its minimum",
			titles: []string{"AAAAAAAAAAAA", "BBBBB"},
			widths: []int{12, 10},
			total:  19,
			want:   []int{12, 7},
		},
		{
			// When the content does not fit, the short column is served first:
			// it reaches the whole ten cells while the forty-cell column is
			// still short.
			name:   "short column finishes first",
			titles: []string{"ID", "ENTITY", "PROFILE / RULE", "EXPIRES AT", "VALUE"},
			widths: []int{13, 18, 40, 20, 10},
			total:  67,
			want:   []int{13, 14, 15, 15, 10},
		},
		{
			// A no-wrap column keeps its full width as its floor, so other
			// columns shrink instead (100-column terminal: usable = 86).
			name:   "no-wrap column keeps full width at 100 columns",
			titles: []string{"Time", "Entity", "Rule", "Status", "ID"},
			widths: []int{19, 12, 15, 6, 36},
			noWrap: []bool{false, false, false, false, true},
			total:  86,
			want:   []int{17, 12, 15, 6, 36},
		},
		{
			// Same table at 80 columns (usable = 66): Time, Entity, and Rule
			// shrink while ID keeps all 36 cells.
			name:   "no-wrap column keeps full width at 80 columns",
			titles: []string{"Time", "Entity", "Rule", "Status", "ID"},
			widths: []int{19, 12, 15, 6, 36},
			noWrap: []bool{false, false, false, false, true},
			total:  66,
			want:   []int{8, 8, 8, 6, 36},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := (&goPrettyTable{
				numCols:      len(tt.titles),
				headers:      tt.titles,
				maxColWidths: tt.widths,
				noWrap:       tt.noWrap,
			}).allocateWidths(tt.total)

			require.Equal(t, tt.want, got)
			require.LessOrEqual(t, sum(got), tt.total,
				"the widths add up to more than the terminal has")
		})
	}
}

//nolint:paralleltest // Each case sets the terminal width through the environment.
func TestRenderNoWrapColumn(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000001"
	headers := []string{"Time", "Entity", "Rule", "Status", "ID"}
	row := []string{"2024-01-01 00:00:00", "example-repo", "secret_scanning", "Ok", id}

	for _, width := range []string{"80", "100"} {
		t.Run(width+" columns", func(t *testing.T) {
			t.Setenv("COLUMNS", width)

			var out bytes.Buffer
			tbl := New(Simple, layouts.Default, &out, headers).SetNoWrap(4)
			tbl.AddRow(row...)
			tbl.Render()

			rendered := out.String()
			require.Contains(t, rendered, id, "no-wrap column value must stay on one line")
			require.NotContains(t, rendered, "≈")

			limit, err := strconv.Atoi(width)
			require.NoError(t, err)
			for _, line := range strings.Split(strings.TrimSuffix(rendered, "\n"), "\n") {
				require.LessOrEqual(t, text.StringWidthWithoutEscSequences(line), limit,
					"rendered line is wider than the terminal")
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

// sum adds the column widths up, so a test can check the total against the
// terminal.
func sum(widths []int) int {
	total := 0
	for _, w := range widths {
		total += w
	}
	return total
}
