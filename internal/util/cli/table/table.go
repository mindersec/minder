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

// allocateWidths gives every column a width. The proportional split below is
// kept as is, except when it squeezes a column so far that its header no longer
// fits: then the width is handed out again, taking it from the widest columns
// first.
func (g *goPrettyTable) allocateWidths(usable int) []int {
	widths := g.proportionalWidths(usable)

	minimums := g.minColWidths()
	for i, w := range widths {
		if w < minimums[i] {
			fitted := fitWidths(g.maxColWidths, minimums, usable)
			fitted[len(fitted)-1] += usable - sumWidths(fitted)
			return fitted
		}
	}
	return widths
}

// proportionalWidths splits usable across the columns in proportion to what
// they asked for, and lets the last column take up the remainder.
func (g *goPrettyTable) proportionalWidths(usable int) []int {
	widths := make([]int, g.numCols)
	totalRequested := sumWidths(g.maxColWidths)
	if totalRequested == 0 {
		// Fallback if no rows were added: default to equal.
		equalWidth := usable / g.numCols
		for i := range widths {
			widths[i] = equalWidth
		}
		return widths
	}

	used := 0
	for i, req := range g.maxColWidths {
		// Calculate share: (column_req / total_req) * usable_width
		share := int(float64(req) / float64(totalRequested) * float64(usable))

		// Ensure a minimum width so columns don't disappear
		if share < req && req <= (usable/3) {
			share = req
		} else if share < minColumnWidth {
			share = minColumnWidth
		}

		widths[i] = share
		used += share
	}

	last := g.numCols - 1
	if widths[last]+(usable-used) > minColumnWidth {
		widths[last] += usable - used
	} else {
		widths[last] = minColumnWidth
	}
	return widths
}

// minColWidths returns how narrow each column can get before its header is cut
// short: a header wider than a few characters keeps its width for as long as
// the terminal allows.
func (g *goPrettyTable) minColWidths() []int {
	mins := make([]int, g.numCols)
	for i, header := range g.headers {
		mins[i] = max(minColumnWidth, utf8.RuneCountInString(header))
		if mins[i] > g.maxColWidths[i] {
			mins[i] = g.maxColWidths[i]
		}
	}
	return mins
}

// fitWidths assigns a width to every column so the columns fit in usable. A
// column keeps the width its content asked for while there is room; when there
// isn't, the widest columns give way first, down to their header, and only then
// does everything shrink evenly.
func fitWidths(requested []int, minimums []int, usable int) []int {
	widths := make([]int, len(requested))
	if len(widths) == 0 {
		return widths
	}

	total := initialWidths(requested, minimums, widths)
	if total == 0 {
		// No rows were added: share the width evenly.
		return evenWidths(widths, usable)
	}

	for excess := total - usable; excess > 0; {
		var shrunk bool
		shrunk, excess = shrinkWidest(widths, minimums, excess)
		if !shrunk {
			// Even the headers don't fit: share what there is evenly, so no
			// column collapses to nothing and no line overflows.
			return evenWidths(widths, usable)
		}
	}

	return widths
}

// initialWidths copies the requested widths, caps each minimum at the width the
// column asked for, and returns the total requested width.
func initialWidths(requested []int, minimums []int, widths []int) int {
	total := 0
	for i, req := range requested {
		if minimums[i] > req {
			minimums[i] = req
		}
		widths[i] = req
		total += req
	}
	return total
}

// shrinkWidest takes one column of width off every widest column that is still
// above its minimum, and reports whether it took any width off.
func shrinkWidest(widths []int, minimums []int, excess int) (bool, int) {
	widest := 0
	for _, w := range widths {
		if w > widest {
			widest = w
		}
	}

	shrunk := false
	for i, w := range widths {
		if excess == 0 {
			break
		}
		if w == widest && w > minimums[i] {
			widths[i]--
			excess--
			shrunk = true
		}
	}
	return shrunk, excess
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
