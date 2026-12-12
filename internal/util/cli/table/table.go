// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package table

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jedib0t/go-pretty/v6/table"
	"github.com/jedib0t/go-pretty/v6/text"
	"github.com/mattn/go-isatty"
	"golang.org/x/term"

	"github.com/mindersec/minder/internal/util/cli/table/layouts"
)

const (
	// Simple defines the standard table layout used across the Minder CLI.
	Simple               = "simple"
	defaultTerminalWidth = 100
)

// Table is the interface for rendering CLI tables using the go-pretty engine.
type Table interface {
	AddRow(row ...string)
	// AddRowWithFormatter formats one zero-based column after its width is assigned.
	AddRowWithFormatter(column int, formatter func(string, int) string, row ...string)
	AddRowWithColor(row ...layouts.ColoredColumn)
	Render()
	// SeparateRows ensures each row is clearly separated (probably because it is multi-line)
	SeparateRows() Table
	SetAutoMerge(merge bool) Table
	SetEqualColumns(equal bool) Table
}

// New creates a new table.
func New(_ string, layout layouts.TableLayout, out io.Writer, header []string) Table {
	t := table.NewWriter()

	switch layout {
	case layouts.Condensed:
		t.SetStyle(table.StyleLight) // Thin lines for tight spaces
	case layouts.Heavy:
		t.SetStyle(table.StyleBold) // Thick lines for importance
	case layouts.Default:
		t.SetStyle(table.StyleRounded) // Rounded corner for table
	default:
		t.SetStyle(table.StyleRounded) // The standard Minder look
	}

	t.SetOutputMirror(out)

	headerRow := make(table.Row, len(header))
	maxColWidths := make([]int, len(header))

	for i, h := range header {
		headerRow[i] = h
		maxColWidths[i] = utf8.RuneCountInString(h)
	}
	t.AppendHeader(headerRow)

	t.Style().Options.DrawBorder = false
	t.Style().Options.SeparateColumns = true
	t.Style().Options.SeparateHeader = true
	t.Style().Options.SeparateRows = true
	t.Style().Box.PaddingLeft = " "
	t.Style().Box.PaddingRight = " "

	return &goPrettyTable{
		t:            t,
		out:          out,
		numCols:      len(header),
		headers:      header,
		maxColWidths: maxColWidths,
	}
}

type goPrettyTable struct {
	t            table.Writer
	out          io.Writer
	rows         []table.Row
	autoMerge    bool
	equalColumns bool
	numCols      int
	headers      []string
	maxColWidths []int
}

func (g *goPrettyTable) SetAutoMerge(merge bool) Table {
	g.autoMerge = merge
	return g
}

func (g *goPrettyTable) SetEqualColumns(equal bool) Table {
	g.equalColumns = equal
	return g
}

func (g *goPrettyTable) updateWidths(row []string) {
	for i, val := range row {
		if i >= g.numCols {
			break
		}
		w := 0
		for line := range strings.SplitSeq(val, "\n") {
			lw := text.StringWidthWithoutEscSequences(line)
			if lw > w {
				w = lw
			}
		}
		if w > g.maxColWidths[i] {
			g.maxColWidths[i] = w
		}
	}
}

func (g *goPrettyTable) AddRow(row ...string) {
	r := make(table.Row, len(row))
	for i, val := range row {
		r[i] = val
	}
	g.updateWidths(row)
	g.appendRow(r)
}

type formattedCell struct {
	value     string
	formatter func(string, int) string
}

func formatCell(value any, width int) string {
	if cell, ok := value.(formattedCell); ok {
		return cell.formatter(cell.value, width)
	}
	return fmt.Sprint(value)
}

func (g *goPrettyTable) AddRowWithFormatter(column int, formatter func(string, int) string, row ...string) {
	r := make(table.Row, len(row))
	for i, val := range row {
		if i == column {
			r[i] = formattedCell{value: val, formatter: formatter}
		} else {
			r[i] = val
		}
	}
	g.updateWidths(row)
	g.appendRow(r)
}

func (g *goPrettyTable) AddRowWithColor(row ...layouts.ColoredColumn) {
	r := make(table.Row, len(row))
	rawRow := make([]string, len(row))

	isTerminal := isatty.IsTerminal(os.Stdout.Fd()) || isatty.IsCygwinTerminal(os.Stdout.Fd())

	for i, cell := range row {
		val := cell.Column
		rawRow[i] = val

		if isTerminal {
			switch cell.Color {
			case layouts.ColorRed:
				val = text.FgRed.Sprint(val)
			case layouts.ColorGreen:
				val = text.FgGreen.Sprint(val)
			case layouts.ColorYellow:
				val = text.FgYellow.Sprint(val)
			}
		}
		r[i] = val
	}

	g.updateWidths(rawRow)
	g.appendRow(r)
}

func (g *goPrettyTable) SeparateRows() Table {
	g.t.Style().Options.SeparateRows = true
	return g
}

func (g *goPrettyTable) Render() {
	w := getTerminalWidth()

	// With DrawBorder = false and SeparateColumns = true:
	barsAndPadding := (g.numCols - 1) + (g.numCols * 2)
	usableWidth := w - barsAndPadding

	assignedWidths, needsFallback := allocateColumnWidths(g.maxColWidths, usableWidth, g.equalColumns)
	if needsFallback {
		g.renderFallback(w)
		return
	}

	configs := make([]table.ColumnConfig, len(g.headers))
	for i := range g.headers {
		width := assignedWidths[i]
		configs[i] = table.ColumnConfig{
			Number:           i + 1,
			WidthMax:         assignedWidths[i],
			WidthMin:         assignedWidths[i], // Forcing Min to match Max ensures full stretch
			WidthMaxEnforcer: wrapLines,
			AutoMerge:        g.autoMerge,
			VAlign:           text.VAlignTop,
			Transformer: func(value any) string {
				return formatCell(value, width)
			},
		}
	}

	g.t.SetColumnConfigs(configs)

	g.t.Style().Size.WidthMax = w

	g.t.Render()
}

func (g *goPrettyTable) appendRow(row table.Row) {
	g.rows = append(g.rows, row)
	g.t.AppendRow(row)
}

func (g *goPrettyTable) renderFallback(width int) {
	if width <= 0 || g.out == nil {
		return
	}

	indent := ""
	if width > 2 {
		indent = "  "
	}

	valueWidth := width - len(indent)

	for rowIndex, row := range g.rows {
		if rowIndex > 0 {
			_, _ = fmt.Fprintln(g.out)
		}

		for colIndex, cell := range row {
			header := fmt.Sprintf("Column %d", colIndex+1)

			if colIndex < len(g.headers) {
				header = g.headers[colIndex]
			}

			// Render the header independently of the value.
			_, _ = fmt.Fprintln(
				g.out,
				wrapLines(header+":", width),
			)

			value := formatCell(cell, valueWidth)

			// Wrap the value while preserving explicit line breaks.
			for line := range strings.SplitSeq(
				wrapLines(value, valueWidth), "\n",
			) {
				_, _ = fmt.Fprintln(g.out, indent+line)
			}
		}
	}
}

func allocateColumnWidths(
	requested []int,
	usableWidth int,
	equalColumns bool,
) ([]int, bool) {
	numCols := len(requested)
	const MinColumnWidth = 5

	if MinColumnWidth*numCols > usableWidth {
		return nil, true
	}

	if numCols == 0 {
		return []int{}, false
	}

	remainingWidth := usableWidth
	initialWidth := MinColumnWidth
	if equalColumns {
		initialWidth = usableWidth / numCols
	}

	assignedWidths := make([]int, numCols)

	for i := range assignedWidths {
		assignedWidths[i] = initialWidth
		remainingWidth -= initialWidth
	}

	var eligibleColumns []int // initialized outside to reduce iterative allocations
	for remainingWidth > 0 {
		for i, assigned := range assignedWidths {
			if assigned < requested[i] && !equalColumns {
				eligibleColumns = append(eligibleColumns, i)
			}
		}

		if len(eligibleColumns) == 0 {
			break
		}

		for _, i := range eligibleColumns {
			assignedWidths[i]++
			remainingWidth--

			if remainingWidth <= 0 {
				break
			}
		}
		eligibleColumns = eligibleColumns[:0] // Reset for next iteration
	}

	// Distribute remaining surplus equally across all columns
	if remainingWidth > 0 {
		padding := remainingWidth / numCols
		for i := range assignedWidths {
			assignedWidths[i] += padding
			remainingWidth -= padding
		}

		if remainingWidth > 0 {
			// Distribute any leftover width one by one to the first few columns
			for i := range assignedWidths {
				assignedWidths[i]++
				remainingWidth--

				if remainingWidth <= 0 {
					break
				}
			}
		}
	}

	return assignedWidths, false
}

func wrapLines(value string, width int) string {
	// Preserve explicit line breaks in YAML and evaluation details.
	lines := strings.Split(value, "\n")
	var escape text.EscSeqParser
	for i, line := range lines {
		lines[i] = text.WrapSoft(escape.Sequence()+line, width)
		// Track the input colors, since wrapping may insert its own resets.
		escape.ParseString(line)
	}
	return strings.Join(lines, "\n")
}

func getTerminalWidth() int {
	if cols := os.Getenv("COLUMNS"); cols != "" {
		if w, err := strconv.Atoi(cols); err == nil && w > 0 {
			return w
		}
	}

	//nolint:gosec // G115
	if w, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && w > 0 {
		return w
	}
	return defaultTerminalWidth
}
