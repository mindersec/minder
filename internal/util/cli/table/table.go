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
		numCols:      len(header),
		headers:      header,
		maxColWidths: maxColWidths,
	}
}

type goPrettyTable struct {
	t            table.Writer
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
	if usableWidth < 10 {
		usableWidth = 10
	}

	assignedWidths := make([]int, g.numCols)

	if g.equalColumns && g.numCols > 0 {
		equalWidth := usableWidth / g.numCols
		for i := range assignedWidths {
			assignedWidths[i] = equalWidth
		}
		assignedWidths[g.numCols-1] += (usableWidth % g.numCols)
	} else if g.numCols > 0 {
		assignedWidths = g.allocateWidths(usableWidth)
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

// minColumnWidth is the narrowest a column is allowed to get. Below it, a
// header can't be read even when it wraps.
const minColumnWidth = 5

// allocateWidths gives every column a width, so that the table fills usable
// without ever running past it.
//
// The columns first get the share the proportional split has always given them,
// so a table that already fits renders exactly as it did. What changes is the
// case that used to break: the shares can add up to more than usable, because a
// column narrower than a third of the terminal keeps its whole content width.
// The last column was the only one that gave way, and once it reached five
// cells the row still ran past the edge -- go-pretty then cut the right-hand end
// of every line, which is how a value lost its last characters. Now the widest
// columns give way first, down to the width their header needs.
func (g *goPrettyTable) allocateWidths(usable int) []int {
	widths := make([]int, g.numCols)
	if g.numCols == 0 {
		return widths
	}

	total := sumWidths(g.maxColWidths)
	if total == 0 {
		// No rows were added: share the width evenly.
		return evenWidths(widths, usable)
	}

	floors := g.headerFloors()
	proportionalWidths(widths, g.maxColWidths, usable)

	if excess := sumWidths(widths) - usable; excess > 0 {
		if !shrinkToFit(widths, floors, excess) {
			// Even the headers do not fit: share what there is evenly, so no
			// column collapses to nothing and no line overflows.
			return evenWidths(widths, usable)
		}
	} else {
		// The table already fits. The last column takes the slack, as the
		// proportional split has always done, so it still reaches the edge.
		widths[len(widths)-1] -= excess
	}

	// A column can come out narrower than its header while another one still
	// has room; move that room across so no header is cut short.
	spreadToFloors(widths, floors)
	return widths
}

// proportionalWidths is the split the CLI has always used: each column gets a
// share of usable in proportion to what its content asked for, except that a
// column narrower than a third of the terminal keeps its whole width. Those
// shares can add up to more than usable; allocateWidths deals with that after
// the fact.
func proportionalWidths(widths []int, requested []int, usable int) {
	totalRequested := sumWidths(requested)
	for i, req := range requested {
		share := int(float64(req) / float64(totalRequested) * float64(usable))
		switch {
		case share < req && req <= usable/3:
			share = req
		case share < minColumnWidth:
			share = minColumnWidth
		}
		widths[i] = share
	}
}

// shrinkToFit takes excess width off the widest columns, one cell at a time,
// never going below a column's floor, and reports whether it took all of it.
// The columns that have room give it up before a narrow one is squeezed.
func shrinkToFit(widths []int, floors []int, excess int) bool {
	for ; excess > 0; excess-- {
		widest := -1
		for i, w := range widths {
			if w <= floors[i] {
				continue
			}
			if widest == -1 || w > widths[widest] {
				widest = i
			}
		}
		if widest == -1 {
			return false
		}
		widths[widest]--
	}
	return true
}

// spreadToFloors moves width from the columns that still have room to the ones
// whose share came out narrower than their header, so no header is cut short.
func spreadToFloors(widths []int, floors []int) {
	for i := range widths {
		for widths[i] < floors[i] {
			giver := -1
			for j, w := range widths {
				if w <= floors[j] {
					continue
				}
				if giver == -1 || w > widths[giver] {
					giver = j
				}
			}
			if giver == -1 {
				// Nothing left with room to give: the header wraps instead.
				return
			}
			widths[giver]--
			widths[i]++
		}
	}
}

// headerFloors returns the narrowest each column can be without cutting its
// header, which is never more than the column asked for.
func (g *goPrettyTable) headerFloors() []int {
	floors := make([]int, g.numCols)
	for i, header := range g.headers {
		floors[i] = max(minColumnWidth, utf8.RuneCountInString(header))
		if floors[i] > g.maxColWidths[i] {
			floors[i] = g.maxColWidths[i]
		}
	}
	return floors
}

// evenWidths splits usable across the columns, giving the extra columns of
// width to the leftmost ones.
func evenWidths(widths []int, usable int) []int {
	n := len(widths)
	share := max(usable/n, 1)
	for i := range widths {
		widths[i] = share
	}
	for i := 0; i < usable-share*n && i < n; i++ {
		widths[i]++
	}
	return widths
}

func sumWidths(widths []int) int {
	total := 0
	for _, w := range widths {
		total += w
	}
	return total
}
