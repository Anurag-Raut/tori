package tui

import (
	"math"
	"strings"
	"time"

	"github.com/Anurag-Raut/tori/internal/config"
	"github.com/Anurag-Raut/tori/internal/provider"
)

// accountRowState identifies the single display state of an account row (Section 7).
type accountRowState int

const (
	stateMetersOff accountRowState = iota
	stateAPIKey
	stateReading
	stateNoReading
	stateLoginExpired
	stateRateLimited
	stateOffline
	stateError
	stateOutdated
	stateHealthy
	stateRunningLow
	stateExhausted
)

// outdatedAge is twice a tool's automatic refresh interval (6m for Claude
// Code and Codex, 10m for Antigravity).
func outdatedAge(key string) time.Duration { return 2 * config.UsageTTLFor(key) }

// windowView holds display-ready values for one quota window.
type windowView struct {
	label     string
	leftPct   float64       // 0..100
	timeLeft  float64       // 0..1, or -1 if unknown / no reading
	hasReset  bool          // true when reset duration is known and window started
	resetDur  time.Duration // positive duration until reset
	level     barLevel
	noReading bool
	loading   bool   // placeholder while the first reading is fetched
	frame     int    // animation frame for the loading shimmer
	stale     bool   // an old reading, drawn dimmed
	note      string // replaces the flag and reset cells, e.g. "26h ago"
	noteLong  string // the note where there is room (narrow lines), if longer
	act       bool   // the note asks for an action: drawn in the warning color
	approx    bool   // an old reading Tori can't refresh in place: percent shown as "~52%"
}

// isAPIKey reports whether an account entry represents an API-key slot (no usage).
func isAPIKey(acct provider.AccountEntry) bool {
	if strings.Contains(strings.ToLower(acct.Note), "api key") {
		return true
	}
	if acct.Plan != nil && (strings.EqualFold(acct.Plan.Label, "API") || strings.EqualFold(acct.Plan.Label, "API key")) {
		return true
	}
	return false
}

// planLabel returns the plan column text for an account ("API" for API-key slots).
func planLabel(acct provider.AccountEntry) string {
	if isAPIKey(acct) {
		return "API"
	}
	if acct.Plan != nil {
		return acct.Plan.Label
	}
	return ""
}

// usageAge returns the elapsed duration since the reading was fetched.
func usageAge(u *provider.UsageInfo, now time.Time) (time.Duration, bool) {
	if u == nil {
		return 0, false
	}
	if u.FetchedAt != nil && *u.FetchedAt > 0 {
		fetched := time.Unix(int64(*u.FetchedAt), 0)
		d := now.Sub(fetched)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	if u.AgeSeconds != nil {
		sec := *u.AgeSeconds
		if sec < 0 {
			sec = 0
		}
		return time.Duration(sec) * time.Second, true
	}
	return 0, false
}

func isAuthError(errText string) bool {
	lower := strings.ToLower(errText)
	return strings.Contains(lower, "expired") ||
		strings.Contains(lower, "refresh") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "401") ||
		strings.Contains(lower, "403")
}

// rowState determines the single display state for an account row.
func rowState(acct provider.AccountEntry, key string, metersOn, loading bool, now time.Time) accountRowState {
	if !metersOn {
		return stateMetersOff
	}
	if isAPIKey(acct) {
		return stateAPIKey
	}
	u := acct.Usage
	if u == nil {
		if loading {
			return stateReading
		}
		return stateNoReading
	}
	if u.Error != nil && *u.Error != "" {
		errText := *u.Error
		lower := strings.ToLower(errText)
		switch {
		case isAuthError(errText):
			return stateLoginExpired
		case strings.Contains(lower, "rate limited"):
			if len(u.Windows) > 0 {
				// Show the last reading and its age; Tori retries by itself.
				return stateOutdated
			}
			return stateRateLimited
		case strings.Contains(lower, "offline"):
			return stateOffline
		default:
			return stateError
		}
	}
	if len(u.Windows) == 0 {
		if loading {
			return stateReading
		}
		return stateNoReading
	}
	if age, ok := usageAge(u, now); ok && age > outdatedAge(key) {
		return stateOutdated
	}

	worst := barOK
	for _, w := range u.Windows {
		left := math.Max(0, math.Min(100, 100-w.Pct))
		lvl := barState(left)
		if lvl > worst {
			worst = lvl
		}
	}
	switch worst {
	case barBad:
		return stateExhausted
	case barWarn:
		return stateRunningLow
	default:
		return stateHealthy
	}
}

// buildWindowViews prepares display-ready window views for an account's usage data.
func buildWindowViews(u *provider.UsageInfo, now time.Time) []windowView {
	if u == nil || len(u.Windows) == 0 {
		return nil
	}
	out := make([]windowView, 0, len(u.Windows))
	for _, w := range u.Windows {
		left := math.Max(0, math.Min(100, 100-w.Pct))
		v := windowView{
			label:    w.Label,
			leftPct:  left,
			timeLeft: -1,
			level:    barState(left),
		}
		epoch, hasEpoch := provider.ResetEpoch(w.ResetsAt)
		if hasEpoch {
			rem := time.Duration((epoch - float64(now.Unix())) * float64(time.Second))
			if rem <= 0 {
				// The window has reset since this reading, so it is full again.
				v.leftPct = 100
				v.level = barOK
				out = append(out, v)
				continue
			}
			v.hasReset = true
			v.resetDur = rem
			if winDur, ok := windowDuration(w.Label); ok && winDur > 0 {
				v.timeLeft = math.Max(0, math.Min(1, rem.Seconds()/winDur.Seconds()))
			}
		}
		out = append(out, v)
	}
	return out
}

// staleWindowViews returns an old reading's windows, dimmed, with the reading's
// age in place of the last shown window's reset time. On an account only a
// switch can read, the age is drawn in the warning color.
func staleWindowViews(acct provider.AccountEntry, now time.Time, maxWindows int) []windowView {
	views := buildWindowViews(acct.Usage, now)
	for i := range views {
		views[i].stale = true
		views[i].level = barStale
		views[i].approx = acct.SwitchToCheck
	}
	if last := min(len(views), maxWindows) - 1; last >= 0 {
		age, ok := usageAge(acct.Usage, now)
		switch {
		case acct.SwitchToCheck:
			views[last].note = "old"
			if ok {
				views[last].note = formatAge(age)
				views[last].noteLong = "read " + formatAge(age)
			}
			views[last].act = true
		case ok:
			views[last].note = formatAge(age)
		}
	}
	return views
}

// defaultNoReadingWindows returns the placeholder empty-track windows for "No reading yet".
func defaultNoReadingWindows() []windowView {
	return []windowView{
		{label: "5h", timeLeft: -1, noReading: true},
		{label: "7d", timeLeft: -1, noReading: true},
	}
}

// loadingWindows returns the placeholder windows shown while the first reading
// is fetched; they are noReading windows with a shimmer at the given frame.
func loadingWindows(frame int) []windowView {
	ws := defaultNoReadingWindows()
	for i := range ws {
		ws[i].loading = true
		ws[i].frame = frame
	}
	return ws
}

// lowestWindow returns the window with the least quota remaining.
func lowestWindow(views []windowView) (windowView, bool) {
	if len(views) == 0 {
		return windowView{}, false
	}
	best := views[0]
	for _, v := range views[1:] {
		if v.leftPct < best.leftPct {
			best = v
		}
	}
	return best, true
}
