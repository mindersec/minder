// SPDX-FileCopyrightText: Copyright 2023 The Minder Authors
// SPDX-License-Identifier: Apache-2.0

package table

import (
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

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
	minimumColumnWidth   = 5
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
		maxColWidths[i] = text.RuneWidthWithoutEscSequences(h)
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
		for _, line := range strings.Split(val, "\n") {
			lw := text.RuneWidthWithoutEscSequences(line)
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
	g.t.AppendRow(r)
	g.rows = append(g.rows, r)
}

type formattedCell struct {
	value     string
	formatter func(string, int) string
}

func formatCell(value interface{}, width int) string {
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
	g.t.AppendRow(r)
	g.rows = append(g.rows, r)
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
	g.t.AppendRow(r)
	g.rows = append(g.rows, r)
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
	if g.numCols > 0 && usableWidth < g.numCols*minimumColumnWidth {
		g.renderStacked(w)
		return
	}

	assignedWidths := make([]int, g.numCols)

	if g.equalColumns && g.numCols > 0 {
		equalWidth := usableWidth / g.numCols
		for i := range assignedWidths {
			assignedWidths[i] = equalWidth
		}
		assignedWidths[g.numCols-1] += (usableWidth % g.numCols)
	} else {
		assignedWidths = allocateColumnWidths(g.maxColWidths, usableWidth)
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
			Transformer: func(value interface{}) string {
				return formatCell(value, width)
			},
		}
	}

	g.t.SetColumnConfigs(configs)

	g.t.Style().Size.WidthMax = w

	g.t.Render()
}

// allocateColumnWidths scales requested widths to fit the available space.
// The largest-remainder method keeps the total within the terminal width while
// distributing rounding leftovers deterministically.
func allocateColumnWidths(requested []int, available int) []int {
	if len(requested) == 0 {
		return nil
	}

	widths := make([]int, len(requested))
	baseTotal := 0
	for i, width := range requested {
		if width < minimumColumnWidth {
			width = minimumColumnWidth
		}
		widths[i] = width
		baseTotal += width
	}

	if baseTotal <= available {
		widths[len(widths)-1] += available - baseTotal
		return widths
	}

	// Give every column a small readable width, then apportion the rest by each
	// column's remaining requested width.
	remaining := available - len(widths)*minimumColumnWidth
	if remaining <= 0 {
		return widths
	}

	demands := make([]int, len(requested))
	demandTotal := 0
	for i, width := range requested {
		if width > minimumColumnWidth {
			demands[i] = width - minimumColumnWidth
			demandTotal += demands[i]
		}
	}
	if demandTotal == 0 {
		for i := 0; i < remaining; i++ {
			widths[i%len(widths)]++
		}
		return widths
	}

	for i := range widths {
		widths[i] = minimumColumnWidth
	}
	remainders := make([]int, len(requested))
	allocated := 0
	for i, demand := range demands {
		share := remaining * demand
		widths[i] += share / demandTotal
		remainders[i] = share % demandTotal
		allocated += share / demandTotal
	}

	order := make([]int, len(remainders))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		return remainders[order[i]] > remainders[order[j]]
	})
	for i := 0; i < remaining-allocated; i++ {
		widths[order[i]]++
	}

	return widths
}

// renderStacked keeps every field readable when a terminal is too narrow to
// display the table columns side by side.
func (g *goPrettyTable) renderStacked(width int) {
	if width < 1 {
		width = defaultTerminalWidth
	}
	if len(g.rows) == 0 {
		for _, header := range g.headers {
			fmt.Fprintln(g.out, wrapLines(header, width))
		}
		return
	}

	for rowIndex, row := range g.rows {
		if rowIndex > 0 {
			fmt.Fprintln(g.out)
		}
		for column, cell := range row {
			if column >= len(g.headers) {
				break
			}
			label := g.headers[column]
			valueWidth := width - text.RuneWidthWithoutEscSequences(label) - 2
			if valueWidth < 1 {
				fmt.Fprintln(g.out, wrapLines(label+":", width))
				indentWidth := 0
				if width >= 3 {
					indentWidth = 2
				}
				valueWidth = width - indentWidth
				for _, line := range strings.Split(wrapLines(formatCell(cell, valueWidth), valueWidth), "\n") {
					fmt.Fprintf(g.out, "%s%s\n", strings.Repeat(" ", indentWidth), line)
				}
				continue
			}

			lines := strings.Split(wrapLines(formatCell(cell, valueWidth), valueWidth), "\n")
			fmt.Fprintf(g.out, "%s: %s\n", label, lines[0])
			indent := strings.Repeat(" ", text.RuneWidthWithoutEscSequences(label)+2)
			for _, line := range lines[1:] {
				fmt.Fprintf(g.out, "%s%s\n", indent, line)
			}
		}
	}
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
