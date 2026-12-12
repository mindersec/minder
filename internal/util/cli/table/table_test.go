// SPDX-FileCopyrightText: Copyright 2026 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package table

import (
	"bytes"
	"slices"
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

func TestAllocateColumnWidths(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		requested    []int
		usableWidth  int
		equalColumns bool
		want         []int
		wantFallback bool
	}{
		{
			name:        "exception table at terminal width 100",
			requested:   []int{13, 18, 35, 20, 6},
			usableWidth: 86,
			want:        []int{13, 18, 29, 20, 6},
		},
		{
			name:        "exception table at terminal width 80",
			requested:   []int{13, 18, 35, 20, 6},
			usableWidth: 66,
			want:        []int{13, 16, 16, 15, 6},
		},
		{
			name:        "only unsatisfied columns grow",
			requested:   []int{5, 5, 10},
			usableWidth: 20,
			want:        []int{5, 5, 10},
		},
		{
			name:        "preferred widths below minimum",
			requested:   []int{0, 2, 10},
			usableWidth: 20,
			want:        []int{5, 5, 10},
		},
		{
			name:        "exact minimum budget",
			requested:   []int{20, 30, 40},
			usableWidth: 15,
			want:        []int{5, 5, 5},
		},
		{
			name:        "exact preferred budget",
			requested:   []int{6, 8, 10},
			usableWidth: 24,
			want:        []int{6, 8, 10},
		},
		{
			name:        "surplus divides exactly",
			requested:   []int{5, 5},
			usableWidth: 20,
			want:        []int{10, 10},
		},
		{
			name:        "surplus has remainder",
			requested:   []int{5, 5},
			usableWidth: 21,
			want:        []int{11, 10},
		},
		{
			name:        "single column fills width",
			requested:   []int{10},
			usableWidth: 38,
			want:        []int{38},
		},
		{
			name:         "equal columns ignore preferences",
			requested:    []int{5, 5, 50},
			usableWidth:  18,
			equalColumns: true,
			want:         []int{6, 6, 6},
		},
		{
			name:         "equal columns distribute remainder",
			requested:    []int{5, 5, 50},
			usableWidth:  17,
			equalColumns: true,
			want:         []int{6, 6, 5},
		},
		{
			name:         "insufficient width",
			requested:    []int{5, 5},
			usableWidth:  9,
			wantFallback: true,
		},
		{
			name:         "insufficient width in equal mode",
			requested:    []int{5, 5},
			usableWidth:  9,
			equalColumns: true,
			wantFallback: true,
		},
		{
			name:         "negative usable width",
			requested:    []int{5, 5},
			usableWidth:  -1,
			wantFallback: true,
		},
		{
			name:        "zero columns",
			usableWidth: 100,
			want:        []int{},
		},
		{
			name:         "zero columns in equal mode",
			usableWidth:  100,
			equalColumns: true,
			want:         []int{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, fallback := allocateColumnWidths(tt.requested, tt.usableWidth, tt.equalColumns)
			if fallback != tt.wantFallback {
				t.Fatalf("fallback = %v, want %v", fallback, tt.wantFallback)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("widths = %v, want %v", got, tt.want)
			}
			if fallback && got != nil {
				t.Fatalf("fallback returned non-nil widths: %v", got)
			}
		})
	}
}

// FuzzAllocateColumnWidths checks the allocation contract independently of
// the exact order in which a remainder is distributed.
func FuzzAllocateColumnWidths(f *testing.F) {
	f.Add([]byte{13, 18, 35, 20, 6}, uint16(86), false)
	f.Add([]byte{5, 5}, uint16(20), false)
	f.Add([]byte{5, 5, 50}, uint16(17), true)
	f.Add([]byte{5, 5}, uint16(9), false)
	f.Add([]byte{}, uint16(100), true)

	f.Fuzz(func(t *testing.T, raw []byte, width uint16, equalColumns bool) {
		// Bound the inputs so the character-by-character allocator is cheap
		// to exercise even when the fuzzer generates large values.
		if len(raw) > 32 {
			raw = raw[:32]
		}
		requested := make([]int, len(raw))
		for i, value := range raw {
			requested[i] = int(value)
		}
		usableWidth := int(width % 1024)

		got, fallback := allocateColumnWidths(requested, usableWidth, equalColumns)
		if fallback != (usableWidth < 5*len(requested)) {
			t.Fatalf("unexpected fallback: width=%d, requested=%v, fallback=%v",
				usableWidth, requested, fallback)
		}
		if fallback {
			if got != nil {
				t.Fatalf("fallback returned non-nil widths: %v", got)
			}
			return
		}
		if len(got) != len(requested) {
			t.Fatalf("got %d widths for %d columns", len(got), len(requested))
		}
		if len(got) == 0 {
			return
		}

		total := 0

		for i, assigned := range got {
			if assigned < 5 {
				t.Fatalf(
					"column %d has width %d, below minimum",
					i, assigned,
				)
			}

			total += assigned
		}

		if total != usableWidth {
			t.Fatalf(
				"allocated %d of %d available characters: %v",
				total, usableWidth, got,
			)
		}

		assertDistributionInvariants(t, requested, got, equalColumns)
	})
}

func assertDistributionInvariants(
	t *testing.T,
	requested []int,
	assigned []int,
	equalColumns bool,
) {
	t.Helper()

	if equalColumns {
		if slices.Max(assigned)-slices.Min(assigned) > 1 {
			t.Fatalf("unequal widths in equal-column mode: %v",
				assigned)
		}
		return
	}

	unsatisfied := false

	for i, width := range assigned {
		if width < requested[i] {
			unsatisfied = true
			break
		}
	}

	if !unsatisfied {
		return
	}

	for i, width := range assigned {
		if width > max(5, requested[i]) {
			t.Fatalf(
				"column %d grew beyond its preference while another was unsatisfied: %v",
				i, assigned,
			)
		}
	}
}

//nolint:paralleltest
func TestRenderFitsTerminalWidth(t *testing.T) {
	for _, width := range []string{"80", "100", "120"} {
		t.Run(width, func(t *testing.T) {
			t.Setenv("COLUMNS", width)
			terminalWidth, err := strconv.Atoi(width)
			require.NoError(t, err)

			var out bytes.Buffer
			tbl := New(Simple, layouts.Default, &out,
				[]string{"ID", "Entity", "Profile / Rule", "Expires At", "Reason"})
			tbl.AddRowWithColor(
				layouts.NoColor("exception-123"),
				layouts.NoColor("example/repository"),
				layouts.NoColor("security / dependency-vulnerability"),
				layouts.NoColor("2027-01-16T00:00:00Z"),
				layouts.NoColor(""),
			)
			tbl.Render()

			output := out.String()
			require.NotEmpty(t, output)
			require.NotContains(t, output, "≈")
			lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
			var cells [5]string
			for _, line := range lines {
				require.LessOrEqual(t, text.StringWidthWithoutEscSequences(line), terminalWidth)
				parts := strings.Split(line, "│")
				if len(parts) != len(cells) {
					continue // Horizontal separator.
				}
				for i, part := range parts {
					cells[i] += strings.Join(strings.Fields(part), "")
				}
			}
			require.Equal(t, [5]string{
				"IDexception-123",
				"ENTITYexample/repository",
				"PROFILE/RULEsecurity/dependency-vulnerability",
				"EXPIRESAT2027-01-16T00:00:00Z",
				"REASON",
			}, cells)
		})
	}
}

//nolint:paralleltest
func TestRenderPreservesContentWhenTooNarrow(t *testing.T) {
	t.Setenv("COLUMNS", "30")
	var out bytes.Buffer
	tbl := New(Simple, layouts.Default, &out,
		[]string{"ID", "Entity", "Profile", "Expires", "Reason"})
	tbl.AddRow("ex-123", "repo-456", "policy-789", "never", "review")
	tbl.Render()

	output := out.String()
	require.NotEmpty(t, output, "narrow terminals must not silently discard table data")
	require.NotContains(t, output, "≈")
	// Do not prescribe a particular fallback layout, but preserve all fields.
	for _, value := range []string{"ex-123", "repo-456", "policy-789", "never", "review"} {
		require.Contains(t, output, value)
	}
	for line := range strings.SplitSeq(strings.TrimRight(output, "\n"), "\n") {
		require.LessOrEqual(t, text.StringWidthWithoutEscSequences(line), 30)
	}
}
