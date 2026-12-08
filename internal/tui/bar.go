package tui

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/mattn/go-runewidth"
)

// barLevel categorizes a quota bar by percent left.
type barLevel int

const (
	barOK barLevel = iota
	barWarn
	barBad
	barStale // an old reading: drawn dimmed so it doesn't pass for live
)

// barCellKind represents the visual content of one cell in a quota bar.
type barCellKind int

const (
	cellTrack barCellKind = iota
	cellFill
	cellPace
)

// barState maps percent left (0..100) to a threshold state.
// > 20%: OK, 1%..20%: Warn, 0%: Bad.
func barState(leftPct float64) barLevel {
	if leftPct <= 0 {
		return barBad
	}
	if leftPct <= 20 {
		return barWarn
	}
	return barOK
}

// barCells computes the cell-by-cell layout for a quota bar of the given width.
//
// leftPct is percent of quota left in [0, 100]. Any positive quota (> 0) fills
// at least 1 cell; 100% fills all cells; 0% fills none.
//
// timeLeft is the share of the window still ahead in [0, 1], or negative when
// no pace line should be drawn (e.g. window not started or no reading yet).
// When >= 0, one cell is replaced by cellPace using center-aligned mapping
// floor(timeLeft * width), clamped to [0, width-1]. When quota left and time
// left diverge by at least 4%, the adjacent cell boundary is adjusted by at
// most 1 cell (choosing the minimal-error shift) so surplus fill past the pace
// line or a track gap before it remains visible even on compact bars.
func barCells(leftPct, timeLeft float64, width int) []barCellKind {
	if width <= 0 {
		return nil
	}
	leftPct = math.Max(0, math.Min(100, leftPct))
	leftFrac := leftPct / 100.0

	filled := 0
	switch {
	case leftPct <= 0:
		filled = 0
	case leftPct >= 100:
		filled = width
	default:
		filled = int(math.Round(leftFrac * float64(width)))
		if filled < 1 {
			filled = 1
		}
		if filled > width {
			filled = width
		}
	}

	paceIdx := -1
	if timeLeft >= 0 {
		clamped := math.Max(0, math.Min(1, timeLeft))
		paceIdx = int(math.Floor(clamped * float64(width)))
		if paceIdx < 0 {
			paceIdx = 0
		}
		if paceIdx >= width {
			paceIdx = width - 1
		}

		const sepThreshold = 0.04
		diff := leftFrac - clamped
		w := float64(width)
		if diff >= sepThreshold && filled <= paceIdx+1 && width >= 2 {
			// Ahead of pace: ensure at least 1 filled cell appears past paceIdx.
			bestCost := math.Inf(1)
			bestFilled, bestPace := filled, paceIdx
			if paceIdx > 0 {
				np := paceIdx - 1
				nf := filled
				if nf < np+2 {
					nf = np + 2
				}
				if nf <= width {
					cost := math.Abs((float64(np)+0.5)/w-clamped) + math.Abs(float64(nf)/w-leftFrac)
					if cost < bestCost {
						bestCost, bestFilled, bestPace = cost, nf, np
					}
				}
			}
			if paceIdx+2 <= width {
				nf := paceIdx + 2
				cost := math.Abs((float64(paceIdx)+0.5)/w-clamped) + math.Abs(float64(nf)/w-leftFrac)
				if cost < bestCost {
					bestCost, bestFilled, bestPace = cost, nf, paceIdx
				}
			}
			filled, paceIdx = bestFilled, bestPace
		} else if diff <= -sepThreshold && filled >= paceIdx && width >= 2 {
			// Behind pace: ensure at least 1 track cell separates fill from paceIdx.
			minFilled := 0
			if leftPct > 0 {
				minFilled = 1
			}
			bestCost := math.Inf(1)
			bestFilled, bestPace := filled, paceIdx
			if paceIdx-1 >= minFilled {
				nf := paceIdx - 1
				cost := math.Abs((float64(paceIdx)+0.5)/w-clamped) + math.Abs(float64(nf)/w-leftFrac)
				if cost < bestCost {
					bestCost, bestFilled, bestPace = cost, nf, paceIdx
				}
			}
			np := paceIdx + 1
			if np < minFilled+1 {
				np = minFilled + 1
			}
			if np < width {
				nf := filled
				if nf > np-1 {
					nf = np - 1
				}
				if nf >= minFilled {
					cost := math.Abs((float64(np)+0.5)/w-clamped) + math.Abs(float64(nf)/w-leftFrac)
					if cost < bestCost {
						bestCost, bestFilled, bestPace = cost, nf, np
					}
				}
			}
			filled, paceIdx = bestFilled, bestPace
		}
	}

	cells := make([]barCellKind, width)
	for i := 0; i < filled; i++ {
		cells[i] = cellFill
	}
	if paceIdx >= 0 {
		cells[paceIdx] = cellPace
	}
	return cells
}

// renderBar turns barCells into a styled string using pre-built rowStyles.
func renderBar(cells []barCellKind, level barLevel, rs rowStyles, g glyphs, noColor bool) string {
	if len(cells) == 0 {
		return ""
	}
	fillStyle := rs.barOK
	switch level {
	case barWarn:
		fillStyle = rs.barWarn
	case barBad:
		fillStyle = rs.barBad
	case barStale:
		fillStyle = rs.dim
	}
	trackGlyph := g.barTrack
	if noColor {
		trackGlyph = g.barTrackBW
	}

	var b strings.Builder
	i := 0
	for i < len(cells) {
		kind := cells[i]
		j := i + 1
		for j < len(cells) && cells[j] == kind {
			j++
		}
		count := j - i
		switch kind {
		case cellFill:
			b.WriteString(fillStyle.Render(strings.Repeat(g.barFill, count)))
		case cellTrack:
			b.WriteString(rs.track.Render(strings.Repeat(trackGlyph, count)))
		case cellPace:
			b.WriteString(rs.pace.Render(strings.Repeat(g.pace, count)))
		}
		i = j
	}
	return b.String()
}

// renderLoadingBar renders an empty track with a short highlight sweeping left
// to right, used as the meter placeholder while a first reading is fetched.
// With noAnim (frame < 0) it renders a plain track.
func renderLoadingBar(width, frame int, rs rowStyles, g glyphs, noColor bool) string {
	if width <= 0 {
		return ""
	}
	if frame < 0 {
		return renderBar(barCells(0, -1, width), barOK, rs, g, noColor)
	}
	trackGlyph := g.barTrack
	if noColor {
		trackGlyph = g.barTrackBW
	}
	const sweepW = 3
	period := width + sweepW
	head := frame % period // highlight covers [head-sweepW, head)
	var b strings.Builder
	for i := 0; i < width; i++ {
		if i < head && i >= head-sweepW {
			b.WriteString(rs.brand.Render(g.barFill))
		} else {
			b.WriteString(rs.track.Render(trackGlyph))
		}
	}
	return b.String()
}

// formatReset formats a duration until quota reset:
// under 1h: "42m", under 1d: "1h20m" (or "1h"), otherwise "5d10h" (or "1d").
// No seconds, no spaces inside a value.
func formatReset(d time.Duration) string {
	totalMin := int(d / time.Minute)
	if d <= 0 {
		return "now"
	}
	if totalMin < 1 {
		totalMin = 1
	}
	days := totalMin / (24 * 60)
	rem := totalMin % (24 * 60)
	hours := rem / 60
	mins := rem % 60
	switch {
	case days > 0:
		if hours == 0 {
			return fmt.Sprintf("%dd", days)
		}
		return fmt.Sprintf("%dd%dh", days, hours)
	case hours > 0:
		if mins == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh%dm", hours, mins)
	default:
		return fmt.Sprintf("%dm", mins)
	}
}

// formatResetFit formats a reset duration with the reset glyph so it fits within maxW cells.
// If the exact representation exceeds maxW (e.g. "↻23h59m" in a 6-cell column), it drops
// the minor unit ("↻23h") rather than truncating mid-number.
func formatResetFit(d time.Duration, g glyphs, maxW int) string {
	s := g.reset + formatReset(d)
	if lipgloss.Width(s) <= maxW {
		return s
	}
	totalMin := int(d / time.Minute)
	days := totalMin / (24 * 60)
	hours := (totalMin % (24 * 60)) / 60
	if days > 0 {
		s = g.reset + fmt.Sprintf("%dd", days)
	} else if hours > 0 {
		s = g.reset + fmt.Sprintf("%dh", hours)
	}
	if lipgloss.Width(s) <= maxW {
		return s
	}
	return ansi.Truncate(s, maxW, "")
}

// formatAge formats a reading age as "12s ago", "4m ago", "2h ago", or "3d ago".
// It stays within 8 cells so it fits a window's flag and reset cells.
func formatAge(d time.Duration) string {
	sec := int(d / time.Second)
	if sec < 0 {
		sec = 0
	}
	if sec < 60 {
		return fmt.Sprintf("%ds ago", sec)
	}
	if sec < 3600 {
		return fmt.Sprintf("%dm ago", sec/60)
	}
	if sec < 48*3600 {
		return fmt.Sprintf("%dh ago", sec/3600)
	}
	return fmt.Sprintf("%dd ago", sec/86400)
}

// formatWait formats a retry wait in seconds compactly without internal spaces.
func formatWait(sec int) string {
	if sec <= 0 {
		return "now"
	}
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	return formatReset(time.Duration(sec) * time.Second)
}

// formatPct formats leftPct into a 4-cell right-aligned percent string ("100%", " 78%", "  0%").
// Any strictly positive quota (< 0.5%) displays as "1%" to match the non-zero amber state.
// approxPct is formatPct marked as approximate, e.g. "~52%", with no padding.
func approxPct(leftPct float64) string {
	return "~" + strings.TrimSpace(formatPct(leftPct))
}

func formatPct(leftPct float64) string {
	if leftPct <= 0 {
		return "  0%"
	}
	if leftPct < 0.5 {
		return "  1%"
	}
	if leftPct >= 100 {
		return "100%"
	}
	return fmt.Sprintf("%3.0f%%", leftPct)
}

// windowDuration parses window labels such as "5h", "7d", "30d", or "90m".
func windowDuration(label string) (time.Duration, bool) {
	if len(label) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(label[:len(label)-1])
	if err != nil || n <= 0 {
		return 0, false
	}
	switch label[len(label)-1] {
	case 'm':
		return time.Duration(n) * time.Minute, true
	case 'h':
		return time.Duration(n) * time.Hour, true
	case 'd':
		return time.Duration(n) * 24 * time.Hour, true
	}
	return 0, false
}

// truncateEmail truncates an email in the middle of its local part while keeping
// the @domain intact whenever space permits. Measures display width using runewidth.
func truncateEmail(email string, maxW int, ellipsis string) string {
	if maxW <= 0 {
		return ""
	}
	if lipgloss.Width(email) <= maxW {
		return email
	}
	ellW := lipgloss.Width(ellipsis)
	at := strings.LastIndex(email, "@")
	if at > 0 {
		local := email[:at]
		domain := email[at:] // includes '@'
		domW := lipgloss.Width(domain)
		availLocal := maxW - domW
		if availLocal >= ellW+2 {
			budget := availLocal - ellW
			leftW := (budget + 1) / 2
			rightW := budget - leftW
			prefix := takePrefixWidth(local, leftW)
			suffix := takeSuffixWidth(local, rightW)
			out := prefix + ellipsis + suffix + domain
			if lipgloss.Width(out) <= maxW {
				return out
			}
		}
	}
	return ansi.Truncate(email, maxW, ellipsis)
}

func takePrefixWidth(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := runewidth.RuneWidth(r)
		if w+rw > maxW {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	return b.String()
}

func takeSuffixWidth(s string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	runes := []rune(s)
	w := 0
	start := len(runes)
	for i := len(runes) - 1; i >= 0; i-- {
		rw := runewidth.RuneWidth(runes[i])
		if w+rw > maxW {
			break
		}
		w += rw
		start = i
	}
	return string(runes[start:])
}

// fitCell truncates plain text to width cells and pads with spaces to exact width.
// Never wraps. Uses lipgloss.Width and ansi.Truncate.
func fitCell(text string, width int, rightAlign bool) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(text) > width {
		text = ansi.Truncate(text, width, "")
	}
	pad := width - lipgloss.Width(text)
	if pad <= 0 {
		return text
	}
	if rightAlign {
		return strings.Repeat(" ", pad) + text
	}
	return text + strings.Repeat(" ", pad)
}

// fitColumn truncates text to at most width-gap cells (with ellipsis if truncated)
// and right-pads with spaces to exact width cells, preserving gap trailing spaces.
func fitColumn(text string, width, gap int, ellipsis string) string {
	if width <= 0 {
		return ""
	}
	maxText := width - gap
	if maxText < 0 {
		maxText = 0
	}
	if lipgloss.Width(text) > maxText {
		text = ansi.Truncate(text, maxText, ellipsis)
	}
	pad := width - lipgloss.Width(text)
	if pad > 0 {
		return text + strings.Repeat(" ", pad)
	}
	return text
}
