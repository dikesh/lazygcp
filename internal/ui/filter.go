package ui

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/dikesh/lazygcp/internal/resource"
)

// FilterItems filters resource items using case-insensitive multi-token substring matching
// across item name, location, status, and rendered columns.
func FilterItems(items []resource.Item, query string) []resource.Item {
	q := strings.TrimSpace(strings.ToLower(query))
	if q == "" {
		return items
	}
	tokens := strings.Fields(q)
	out := make([]resource.Item, 0, len(items))
	for _, it := range items {
		haystack := strings.ToLower(it.Name + " " + it.Location + " " + it.Status + " " + strings.Join(it.Columns, " "))
		matched := true
		for _, tok := range tokens {
			if !strings.Contains(haystack, tok) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, it)
		}
	}
	return out
}

// ComputeColumnWidths distributes totalWidth across columns respecting MinWidth and Weight.
func ComputeColumnWidths(cols []resource.Column, totalWidth int) []int {
	n := len(cols)
	if n == 0 {
		return nil
	}
	gapTotal := (n - 1) * 2
	avail := totalWidth - gapTotal
	if avail < n*4 {
		avail = n * 4
	}

	widths := make([]int, n)
	minSum := 0
	weightSum := 0
	for i, c := range cols {
		mw := c.MinWidth
		if mw < 4 {
			mw = 4
		}
		widths[i] = mw
		minSum += mw
		w := c.Weight
		if w <= 0 {
			w = 1
		}
		weightSum += w
	}

	if avail >= minSum {
		extra := avail - minSum
		for i, c := range cols {
			w := c.Weight
			if w <= 0 {
				w = 1
			}
			add := (extra * w) / weightSum
			widths[i] += add
		}
		// Distribute rounding remainder to the widest-weight column.
		used := 0
		for _, w := range widths {
			used += w
		}
		if rem := avail - used; rem > 0 {
			widths[0] += rem
		}
	} else {
		// Narrow terminal: scale down proportionally with a 4-cell floor.
		for i := range widths {
			scaled := (widths[i] * avail) / minSum
			if scaled < 4 {
				scaled = 4
			}
			widths[i] = scaled
		}
	}
	return widths
}

// TruncateCell clips s to maxWidth terminal cells with an ellipsis.
func TruncateCell(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	return ansi.Truncate(s, maxWidth, "…")
}

// PadCell truncates and right-pads a plain string to exactly width terminal cells.
func PadCell(s string, width int) string {
	clipped := TruncateCell(s, width)
	w := lipgloss.Width(clipped)
	if w >= width {
		return clipped
	}
	return clipped + strings.Repeat(" ", width-w)
}
