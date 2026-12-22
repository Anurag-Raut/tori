package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Anurag-Raut/tori/internal/config"
	"github.com/Anurag-Raut/tori/internal/store"
	"github.com/Anurag-Raut/tori/internal/vault"
)

// ErrPerm indicates an active account's token expired and the official app must refresh it.
var ErrPerm = errors.New("permission/expired active login")
var errSkipUsage = errors.New("skip usage")

// UserError represents a user-facing error formatted as "tori: <msg>".
type UserError struct {
	Msg string
}

func (e *UserError) Error() string { return e.Msg }

// Fail returns a *UserError.
func Fail(msg string) error { return &UserError{Msg: msg} }

// Failf returns a formatted *UserError.
func Failf(format string, args ...any) error {
	return &UserError{Msg: fmt.Sprintf(format, args...)}
}

// HTTPError represents a non-2xx HTTP response.
type HTTPError struct {
	StatusCode int
	RetryAfter time.Duration
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("http %d", e.StatusCode)
}

// HTTPStatusText maps HTTP status codes to concise user-facing labels.
func HTTPStatusText(code int) string {
	switch code {
	case 400, 401, 403:
		return "login expired"
	case 429:
		return "rate limited"
	default:
		return fmt.Sprintf("http %d", code)
	}
}

// KeyringStore abstracts OS keyring access so production uses the system keyring
// while tests can inject an in-memory store or leave it nil to disable keyring I/O.
type KeyringStore interface {
	Get(service, user string) (string, error)
	Set(service, user, secret string) error
	Delete(service, user string) error
}

// Env holds runtime configuration, filesystem overrides, clock, and HTTP client.
type Env struct {
	Root           string
	RootOverridden bool
	Home           string
	HTTPClient     *http.Client
	Now            func() time.Time
	GOOS           string
	GOARCH         string
	ForceUsageOff  bool
	DisableNetwork bool
	ASCII          bool
	Warn           func(string)
	Environ        func(string) string
	Keyring        KeyringStore
	// Vault seals saved logins. Nil builds one from Root and Keyring.
	Vault *vault.Vault
	// ProcessRunning reports whether a program, "t3" or "antigravity-app", runs now. Nil uses the system's process list.
	ProcessRunning func(program string) bool
	LookPath       func(name string) (string, error)

	// Streams and runner for commands the user interacts with (sign-in, install).
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	RunCommand func(cmd *exec.Cmd) error

	// UpdateNotice is a one-line "newer version available" message shown by the
	// picker. Empty means nothing to show.
	UpdateNotice string

	// Targets picks the Antigravity targets to sign in to (see Antigravity.Targets).
	// Empty means the remembered choice, else every installed target.
	Targets []string
	// AuthUI lets the TUI handle Google sign-in inside its own dialogs instead of
	// writing prompts to the terminal. Nil uses CLI terminal prompts.
	AuthUI AuthUI
	// OpenBrowser opens a validated Google sign-in URL in the system browser.
	// Nil disables auto-opening (e.g. in tests).
	OpenBrowser func(url string) error
	// Ctx ends an Antigravity sign-in when cancelled. Nil means Ctrl+C only.
	Ctx context.Context
	// Executable returns Tori's own path, for the link opener. Nil uses os.Executable.
	Executable func() (string, error)
	// ProcEnviron lists the environment given to agy and T3 Code's runtime. Nil uses os.Environ.
	ProcEnviron func() []string
	// OnUsage receives each account's reading as soon as UsageForAll has it. Nil does nothing.
	OnUsage func(slot int, u *UsageInfo)
}

// AuthStep describes one app's sign-in step in an Antigravity flow.
type AuthStep struct {
	Index     int    // 1-based step number
	Total     int    // total apps needing sign-in
	Target    Target // target being signed in to
	Account   string // account alias or email, if known
	NeedsCode bool   // true when the user must paste an authorization code (agy)
}

// AuthUI lets an interactive UI (the TUI) present Google sign-in steps and read
// authorization codes without releasing the terminal screen.
type AuthUI interface {
	Step(step AuthStep)
	OpenURL(url string, opened bool)
	StepDone(target Target)
	ReadCode(ctx context.Context) (string, error)
}

// NewEnv constructs a default Env from process environment variables.
func NewEnv() *Env {
	root, overridden := config.RootDir()
	e := &Env{
		Root:           root,
		RootOverridden: overridden,
		Home:           config.HomeDir(),
		HTTPClient:     &http.Client{Timeout: 8 * time.Second},
		Now:            time.Now,
		GOOS:           runtime.GOOS,
		GOARCH:         runtime.GOARCH,
		Environ:        os.Getenv,
		Keyring:        osKeyring{},
		LookPath:       exec.LookPath,
		Stdin:          os.Stdin,
		Stdout:         os.Stdout,
		Stderr:         os.Stderr,
		RunCommand:     (*exec.Cmd).Run,
		OpenBrowser:    func(u string) error { return OpenBrowserURL(runtime.GOOS, u) },
	}
	e.Warn = func(msg string) {
		w := e.Stderr
		if w == nil {
			w = os.Stderr
		}
		fmt.Fprintf(w, "tori: %s\n", msg)
	}
	e.Vault = vault.New(root, e.Keyring, func(msg string) { e.warn(msg) })
	return e
}

// runInteractive runs cmd attached to the user's terminal.
func (e *Env) runInteractive(cmd *exec.Cmd) error {
	if e.RunCommand == nil {
		return Fail("can't run external commands here")
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = e.Stdin, e.Stdout, e.Stderr
	// Ctrl+C belongs to the command: if Tori exited first, the command would be
	// left reading the terminal. Notify (unlike Ignore) isn't inherited by it.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	return e.RunCommand(cmd)
}

// say prints guidance shown around an interactive command.
func (e *Env) say(format string, args ...any) {
	if e.Stdout != nil {
		fmt.Fprintf(e.Stdout, format+"\n", args...)
	}
}

// Getenv reads an environment variable using Env.Environ if set, else os.Getenv.
func (e *Env) Getenv(k string) string {
	return e.getenv(k)
}

func (e *Env) getenv(k string) string {
	if e.Environ != nil {
		return e.Environ(k)
	}
	return os.Getenv(k)
}

func (e *Env) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Env) client() *http.Client {
	if e.HTTPClient != nil {
		return e.HTTPClient
	}
	return &http.Client{Timeout: 8 * time.Second}
}

func (e *Env) warn(msg string) {
	if e.Warn != nil {
		e.Warn(msg)
	}
}

// IsUsageEnabled returns true if usage meters are enabled for key and not forced off.
func (e *Env) IsUsageEnabled(key string) bool {
	if e.ForceUsageOff {
		return false
	}
	return config.UsageEnabled(e.Root, key)
}

// Window represents a single quota window (e.g. 5h, 7d, 30d).
type Window struct {
	Label    string  `json:"label"`
	Pct      float64 `json:"pct"`
	ResetsAt any     `json:"resetsAt"`
}

// UsageCache is the on-disk schema for usage.json in each slot.
type UsageCache struct {
	Windows       []Window       `json:"windows,omitempty"`
	FiveHour      map[string]any `json:"fiveHour,omitempty"`
	SevenDay      map[string]any `json:"sevenDay,omitempty"`
	FetchedAt     float64        `json:"fetchedAt,omitempty"`
	CooldownUntil float64        `json:"cooldownUntil,omitempty"`
	LastError     string         `json:"lastError,omitempty"`
	FailCount     int            `json:"failCount,omitempty"`
}

// UsageInfo is the runtime usage summary returned in entries and --json.
type UsageInfo struct {
	Windows           []Window `json:"windows"`
	FetchedAt         *float64 `json:"fetchedAt"`
	AgeSeconds        *int     `json:"ageSeconds"`
	Error             *string  `json:"error"`
	RetryAfterSeconds *int     `json:"retryAfterSeconds,omitempty"`
	Throttled         bool     `json:"-"`
}

// PlanInfo matches the --json plan object {"label": "..."}.
type PlanInfo struct {
	Label string `json:"label"`
}

// AccountEntry represents one saved account row for CLI list, --json, and the TUI.
type AccountEntry struct {
	Number int        `json:"number"`
	Email  string     `json:"email"`
	Alias  *string    `json:"alias"`
	Active bool       `json:"active"`
	Plan   *PlanInfo  `json:"plan"`
	Usage  *UsageInfo `json:"usage"`
	Note   string     `json:"-"`
	KeyID  string     `json:"-"`
	// SignedIn names the targets where the account is live now (Antigravity).
	SignedIn []string `json:"-"`
	// SwitchToCheck is set when the reading is old and Tori can't read this
	// account until it is switched to (Antigravity not signed in to agy).
	SwitchToCheck bool `json:"switchToCheck,omitempty"`
}

// JSONList is the schemaVersion 1 JSON payload for `tori <tool> list --json`.
type JSONList struct {
	SchemaVersion       int            `json:"schemaVersion"`
	ActiveAccountNumber *int           `json:"activeAccountNumber"`
	Accounts            []AccountEntry `json:"accounts"`
}

// StatusInfo describes the live signed-in login state for a provider.
type StatusInfo struct {
	LoggedIn    bool
	DisplayName string // email or "API key" or "(unknown email)"
	Plan        string // optional plan label (e.g. "Pro", "Plus", "API")
	ManagedSlot *int   // nil if not saved in tori
	Message     string // custom status line (e.g. Antigravity)
}

// Provider defines the contract for an AI tool account switcher.
type Provider interface {
	Key() string
	Title() string
	Short() string
	Names() []string
	LegacyDir() string
	SlotFile() string
	AddHint() string
	PermError() string
	SetupHint() string
	HelpTitle() string
	SetupText() string

	Slots(env *Env) ([]store.Slot, error)
	Compact(env *Env) (bool, error)
	Current(env *Env, accts []store.Slot) *int
	Status(env *Env) (StatusInfo, error)
	Add(env *Env, args []string) ([]string, error)
	Activate(env *Env, slot store.Slot, accts []store.Slot, cur *int) ([]string, error)
	ClearLive(env *Env) (restore func() error, err error)

	NameOf(n int, m store.Meta) string
	Label(n int, m store.Meta) string
	NoUsage(m store.Meta) bool
	ListNote(m store.Meta) string

	UsageCtx(env *Env) any
	Preload(env *Env, slot store.Slot, cache UsageCache) UsageCache
	Fetch(env *Env, slot store.Slot, active bool, ctx any) ([]Window, error)
}

// SignInProvider saves each account's login and swaps it in on switch. When an
// account has no saved login for a target, it runs the tool's own sign-in.
type SignInProvider interface {
	Provider
	Installed(env *Env) bool
	InstallCommand(env *Env) string
	Install(env *Env) ([]string, error)
	Login(env *Env, name string) ([]string, error)
	Logout(env *Env) ([]string, error)
	LegacyTokenFiles(env *Env) []string
	DeleteLegacyTokens(env *Env) (int, error)
}

// TargetedProvider is a SignInProvider with several places to sign in to.
type TargetedProvider interface {
	SignInProvider
	// Targets lists what can be signed in to now.
	Targets(env *Env) []Target
	// AllTargets lists every supported target, including uninstalled ones with Unavailable set.
	AllTargets(env *Env) []Target
	// Remembered returns the target IDs to pre-check.
	Remembered(env *Env) []string
}

// slotUsageFilter is implemented by providers that can only refresh quota for
// some slots (e.g. Antigravity slots with a usable saved or live login). Other
// slots keep their last cached reading without triggering network errors.
type slotUsageFilter interface {
	CanFetchUsage(env *Env, slot store.Slot, active bool) bool
}

// liveReconciler is implemented by providers whose external runtime may rotate
// live tokens (e.g. T3 Code rotating acp_token.json). It reconciles rotated
// live tokens back to their matching saved slot, locally.
type liveReconciler interface {
	ReconcileLive(env *Env, accts []store.Slot) []store.Slot
}

// UsageError is a quota failure with its own user-facing label.
type UsageError struct {
	Text string
}

func (e *UsageError) Error() string { return e.Text }

// All returns the canonical list of supported providers: Claude, Codex, Antigravity.
func All() []Provider {
	return []Provider{
		&Claude{},
		&Codex{},
		&Antigravity{},
	}
}

// Find looks up a provider by any accepted CLI name/prefix.
func Find(name string) Provider {
	for _, p := range All() {
		for _, n := range p.Names() {
			if n == name {
				return p
			}
		}
	}
	return nil
}

// Ordered returns providers with saved accounts first, then empty providers,
// preserving the canonical Claude, Codex, Antigravity order within each group.
func Ordered(providers []Provider, counts map[string]int) []Provider {
	withAccts := make([]Provider, 0, len(providers))
	empty := make([]Provider, 0, len(providers))
	for _, p := range providers {
		if counts[p.Key()] > 0 {
			withAccts = append(withAccts, p)
		} else {
			empty = append(empty, p)
		}
	}
	return append(withAccts, empty...)
}

// OrderedForEnv loads slot counts from disk and returns providers in display order.
func OrderedForEnv(env *Env) []Provider {
	all := All()
	counts := make(map[string]int, len(all))
	for _, p := range all {
		slots, _ := p.Slots(env)
		counts[p.Key()] = len(slots)
		if env.LauncherKey(p.Key()) != nil {
			counts[p.Key()]++
		}
	}
	return Ordered(all, counts)
}

// MigrateAll performs legacy folder migration (~/.claudeswap, ~/.codexswap, ~/.aswap)
// when TORI_HOME is not overridden.
func MigrateAll(env *Env) (notices []string, warnings []string) {
	all := All()
	migrations := make([]store.LegacyMigration, 0, len(all))
	for _, p := range all {
		if leg := p.LegacyDir(); leg != "" {
			migrations = append(migrations, store.LegacyMigration{
				Key:       p.Key(),
				LegacyDir: leg,
			})
		}
	}
	return store.MigrateLegacy(env.Root, env.Home, env.RootOverridden, migrations)
}

// Resolve finds a slot matching ref (slot number, case-insensitive email, or case-insensitive alias).
func Resolve(p Provider, ref string, accts []store.Slot) (store.Slot, error) {
	r := strings.ToLower(ref)
	for _, s := range accts {
		if ref == strconv.Itoa(s.Number) ||
			(s.Meta.Email != "" && r == strings.ToLower(s.Meta.Email)) ||
			(s.Meta.Alias != "" && r == strings.ToLower(s.Meta.Alias)) {
			return s, nil
		}
	}
	return store.Slot{}, Failf("no account matches '%s' (try: tori %s list)", ref, p.Short())
}

// DefaultNameOf returns the display name for a slot.
func DefaultNameOf(n int, m store.Meta) string {
	if m.Email != "" {
		return m.Email
	}
	return fmt.Sprintf("account-%d", n)
}

// DefaultLabel formats "<name> [alias] · <plan>".
func DefaultLabel(name string, m store.Meta) string {
	bits := []string{name}
	if m.Alias != "" && !strings.EqualFold(m.Alias, name) {
		bits = append(bits, fmt.Sprintf("[%s]", m.Alias))
	}
	if m.Plan != "" && m.Plan != "API key" {
		bits = append(bits, "· "+m.Plan)
	}
	return strings.Join(bits, " ")
}

// Switch switches to ref, or rotates to the next account when ref is empty.
func Switch(env *Env, p Provider, ref string) ([]string, error) {
	accts, err := p.Slots(env)
	if err != nil {
		return nil, err
	}
	if key, ok := ResolveLauncherKey(accts, env.LauncherKeys(p.Key()), ref); ok {
		if len(env.Targets) > 0 && (len(env.Targets) != 1 || env.Targets[0] != TargetAgy) {
			return nil, Fail("Gemini API keys apply only to agy")
		}
		if err := env.SetAPIKeyActive(p.Key(), key.KeyID); err != nil {
			return nil, err
		}
		return []string{fmt.Sprintf("API key selected. Launch with tori %s run.", p.Short())}, nil
	}
	if len(accts) == 0 {
		return nil, Failf("no accounts saved yet (%s)", p.SetupHint())
	}
	_, signsIn := p.(SignInProvider)
	if signsIn && ref == "" {
		// Antigravity accounts are switched explicitly by name; never rotate.
		return nil, Failf("choose the account to switch to: tori %s switch <num|email|alias>", p.Short())
	}
	cur := p.Current(env, accts)
	var target store.Slot
	if ref != "" {
		target, err = Resolve(p, ref, accts)
		if err != nil {
			return nil, err
		}
		// A sign-in provider is live on several targets, so it checks each itself.
		if cur != nil && target.Number == *cur && !signsIn {
			if p.Key() == "claude" && env.ClaudeAPIActive() {
				if err := env.SetAPIActive("claude", false); err != nil {
					return nil, err
				}
				return []string{fmt.Sprintf("Switched to slot %d: %s", target.Number, p.Label(target.Number, target.Meta))}, nil
			}
			return []string{fmt.Sprintf("Already on slot %d: %s", target.Number, p.Label(target.Number, target.Meta))}, nil
		}
	} else {
		if len(accts) < 2 {
			return nil, Fail("only one account saved; add another first")
		}
		nextIdx := 0
		if cur != nil {
			for i, s := range accts {
				if s.Number == *cur {
					nextIdx = (i + 1) % len(accts)
					break
				}
			}
		}
		target = accts[nextIdx]
	}
	extra, err := p.Activate(env, target, accts, cur)
	if err != nil {
		return nil, err
	}
	if p.Key() == "claude" && env.ClaudeAPIActive() {
		if err := env.SetAPIActive("claude", false); err != nil {
			return nil, err
		}
	}
	out := []string{fmt.Sprintf("Switched to slot %d: %s", target.Number, p.Label(target.Number, target.Meta))}
	out = append(out, extra...)
	return out, nil
}

// Remove removes the resolved slot and compacts remaining slots to 1..N.
func Remove(env *Env, p Provider, slot store.Slot) (string, error) {
	if err := os.RemoveAll(slot.Dir); err != nil {
		return "", err
	}
	renumbered, err := p.Compact(env)
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("Removed %s.", p.Label(slot.Number, slot.Meta))
	if renumbered {
		msg += " Remaining accounts were renumbered."
	}
	return msg, nil
}

// SetAlias sets or clears the alias on the resolved slot.
func SetAlias(env *Env, p Provider, ref, alias string, unset bool) (string, error) {
	accts, err := p.Slots(env)
	if err != nil {
		return "", err
	}
	if key, ok := ResolveLauncherKey(accts, env.LauncherKeys(p.Key()), ref); ok && key.KeyID != "" {
		label, err := env.SetAPIKeyAlias(p.Key(), key.KeyID, alias, unset)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Slot %d: %s", key.Number, label), nil
	}
	slot, err := Resolve(p, ref, accts)
	if err != nil {
		return "", err
	}
	if unset {
		slot.Meta.Alias = ""
	} else {
		slot.Meta.Alias = alias
	}
	if err := store.WriteJSONAtomic(filepath.Join(slot.Dir, "meta.json"), slot.Meta, 0o600, false); err != nil {
		return "", err
	}
	return fmt.Sprintf("Slot %d: %s", slot.Number, p.Label(slot.Number, slot.Meta)), nil
}

// WindowsOf extracts windows from either the current windows array or legacy fiveHour/sevenDay fields.
func WindowsOf(cache UsageCache) []Window {
	if len(cache.Windows) > 0 {
		out := make([]Window, 0, len(cache.Windows))
		for _, w := range cache.Windows {
			if w.Label != "" {
				out = append(out, w)
			}
		}
		return out
	}
	var out []Window
	for _, pair := range []struct {
		label string
		m     map[string]any
	}{
		{"5h", cache.FiveHour},
		{"7d", cache.SevenDay},
	} {
		if pair.m == nil {
			continue
		}
		if pct, ok := toFloat(pair.m["pct"]); ok {
			out = append(out, Window{
				Label:    pair.label,
				Pct:      pct,
				ResetsAt: pair.m["resetsAt"],
			})
		}
	}
	return out
}

type usageFlightCall struct {
	done chan struct{}
	wins []Window
	err  error
}

var (
	usageFlightMu sync.Mutex
	usageFlights  = make(map[string]*usageFlightCall)
)

// coalesceUsageFetch ensures concurrent callers for the same slot share a single
// in-flight HTTP fetch instead of firing duplicate requests.
func coalesceUsageFetch(key string, fn func() ([]Window, error)) ([]Window, error) {
	usageFlightMu.Lock()
	if c, ok := usageFlights[key]; ok {
		usageFlightMu.Unlock()
		<-c.done
		return c.wins, c.err
	}
	c := &usageFlightCall{done: make(chan struct{})}
	usageFlights[key] = c
	usageFlightMu.Unlock()

	defer func() {
		usageFlightMu.Lock()
		delete(usageFlights, key)
		usageFlightMu.Unlock()
		close(c.done)
	}()

	c.wins, c.err = fn()
	return c.wins, c.err
}

// ClearUsageCooldown resets persisted failure backoff for slotDir while keeping
// any last-known usage windows (e.g. after updating credentials on re-login).
func ClearUsageCooldown(slotDir string) {
	path := filepath.Join(slotDir, "usage.json")
	var cache UsageCache
	if !store.ReadJSON(path, &cache) {
		return
	}
	if cache.CooldownUntil == 0 && cache.LastError == "" && cache.FailCount == 0 {
		return
	}
	cache.CooldownUntil = 0
	cache.LastError = ""
	cache.FailCount = 0
	_ = store.WriteJSONAtomic(path, cache, 0o600, false)
}

func expBackoff(base, maxDur time.Duration, failCount int) time.Duration {
	if failCount < 1 {
		failCount = 1
	}
	dur := base
	for i := 1; i < failCount; i++ {
		if dur >= maxDur/2 {
			return maxDur
		}
		dur *= 2
	}
	if dur > maxDur {
		return maxDur
	}
	return dur
}

func usageErrorBackoff(err error, failCount int) time.Duration {
	var he *HTTPError
	if errors.As(err, &he) {
		switch he.StatusCode {
		case 429:
			dur := expBackoff(config.UsageRateLimitBase, config.UsageRateLimitMax, failCount)
			if he.RetryAfter > dur {
				dur = he.RetryAfter
			}
			return dur
		case 400, 401, 403:
			return config.UsageAuthErrorCooldown
		default:
			dur := expBackoff(config.UsageErrorBase, config.UsageErrorMax, failCount)
			if he.RetryAfter > dur {
				dur = he.RetryAfter
			}
			return dur
		}
	}
	if errors.Is(err, ErrPerm) {
		return config.UsageAuthErrorCooldown
	}
	var userErr *UserError
	if errors.As(err, &userErr) {
		return config.UsageAuthErrorCooldown
	}
	return expBackoff(config.UsageErrorBase, config.UsageErrorMax, failCount)
}

func parseRetryAfter(val string, now time.Time) time.Duration {
	val = strings.TrimSpace(val)
	if val == "" {
		return 0
	}
	if secs, err := strconv.Atoi(val); err == nil {
		if secs <= 0 {
			return 0
		}
		dur := time.Duration(secs) * time.Second
		if dur > config.UsageRetryAfterCap {
			return config.UsageRetryAfterCap
		}
		return dur
	}
	if t, err := http.ParseTime(val); err == nil {
		dur := t.Sub(now)
		if dur <= 0 {
			return 0
		}
		if dur > config.UsageRetryAfterCap {
			return config.UsageRetryAfterCap
		}
		return dur
	}
	return 0
}

// UsageForSlot reads cached usage and refreshes over network when enabled and due.
// Never makes a network call when usage is disabled for p or network is false.
// Repeated retries honor persisted failure/429 backoff (plus HTTP Retry-After),
// a minimum manual refresh interval, and per-slot in-flight coalescing.
func UsageForSlot(env *Env, p Provider, slot store.Slot, active bool, ctx any, network, force bool) *UsageInfo {
	if p.NoUsage(slot.Meta) || !env.IsUsageEnabled(p.Key()) {
		return nil
	}
	now := float64(env.now().UnixNano()) / 1e9
	ttl := config.UsageTTLFor(p.Key()).Seconds()
	usagePath := filepath.Join(slot.Dir, "usage.json")
	var cache UsageCache
	_ = store.ReadJSON(usagePath, &cache)
	prevFetched := cache.FetchedAt
	if f, ok := p.(slotUsageFilter); ok && !f.CanFetchUsage(env, slot, active) {
		network = false
	}
	cache = p.Preload(env, slot, cache)
	if cache.FetchedAt > prevFetched {
		// Preload supplied fresher local data; clear any stale failure backoff.
		cache.CooldownUntil = 0
		cache.LastError = ""
		cache.FailCount = 0
	}

	var errText string
	var retryAfterSec int
	throttled := false

	fresh := cache.FetchedAt > 0 && (now-cache.FetchedAt) < ttl
	inBackoff := cache.CooldownUntil > now
	recentManual := force && cache.FetchedAt > 0 && (now-cache.FetchedAt) < config.UsageMinRefresh.Seconds()

	if inBackoff {
		retryAfterSec = int(math.Ceil(cache.CooldownUntil - now))
		if retryAfterSec < 1 {
			retryAfterSec = 1
		}
		if network && !env.DisableNetwork {
			throttled = true
		}
		if cache.LastError != "" {
			// Preserve quiet cached bars during short 429 grace period, just like fresh 429s.
			if !(cache.LastError == "rate limited" && cache.FetchedAt > 0 && (now-cache.FetchedAt) < ttl*2) {
				errText = cache.LastError
			}
		}
	} else if network && !env.DisableNetwork && recentManual {
		retryAfterSec = int(math.Ceil(cache.FetchedAt + config.UsageMinRefresh.Seconds() - now))
		if retryAfterSec < 1 {
			retryAfterSec = 1
		}
		throttled = true
	} else if network && !env.DisableNetwork && !(fresh && !force) {
		flightKey := filepath.Clean(slot.Dir)
		wins, err := coalesceUsageFetch(flightKey, func() ([]Window, error) {
			return p.Fetch(env, slot, active, ctx)
		})
		if err == nil {
			cache = UsageCache{Windows: wins, FetchedAt: now}
			_ = store.WriteJSONAtomic(usagePath, cache, 0o600, false)
		} else if !errors.Is(err, errSkipUsage) {
			rawErr := "offline"
			var he *HTTPError
			var ue *UsageError
			var userErr *UserError
			if errors.As(err, &ue) {
				rawErr = ue.Text
				errText = rawErr
			} else if errors.As(err, &userErr) {
				rawErr = userErr.Msg
				errText = rawErr
			} else if errors.As(err, &he) {
				rawErr = HTTPStatusText(he.StatusCode)
				if he.StatusCode == 429 && cache.FetchedAt > 0 && (now-cache.FetchedAt) < ttl*2 {
					errText = ""
				} else {
					errText = rawErr
				}
			} else if errors.Is(err, ErrPerm) {
				rawErr = p.PermError()
				errText = rawErr
			} else {
				errText = rawErr
			}
			failCount := cache.FailCount + 1
			dur := usageErrorBackoff(err, failCount)
			cache.FailCount = failCount
			cache.LastError = rawErr
			cache.CooldownUntil = now + dur.Seconds()
			_ = store.WriteJSONAtomic(usagePath, cache, 0o600, false)
			retryAfterSec = int(math.Ceil(dur.Seconds()))
			throttled = true
		}
	} else if cache.LastError == "rate limited" && (now-cache.FetchedAt) >= ttl*2 {
		// The wait is over but no new reading exists yet; don't present the old one as current.
		errText = cache.LastError
	}

	if cache.FetchedAt == 0 && errText == "" {
		return nil
	}
	var fetchedPtr *float64
	var agePtr *int
	if cache.FetchedAt > 0 {
		f := cache.FetchedAt
		fetchedPtr = &f
		age := int(now - cache.FetchedAt)
		if age < 0 {
			age = 0
		}
		agePtr = &age
	}
	var errPtr *string
	if errText != "" {
		s := errText
		errPtr = &s
	}
	var retryPtr *int
	if retryAfterSec > 0 {
		r := retryAfterSec
		retryPtr = &r
	}
	return &UsageInfo{
		Windows:           WindowsOf(cache),
		FetchedAt:         fetchedPtr,
		AgeSeconds:        agePtr,
		Error:             errPtr,
		RetryAfterSeconds: retryPtr,
		Throttled:         throttled,
	}
}

// UsageForAll fetches usage concurrently (max 4 workers) for all slots of p.
func UsageForAll(env *Env, p Provider, accts []store.Slot, cur *int, network, force bool) map[int]*UsageInfo {
	if !env.IsUsageEnabled(p.Key()) || len(accts) == 0 {
		return nil
	}
	ctx := p.UsageCtx(env)
	out := make(map[int]*UsageInfo, len(accts))
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)

	for _, slot := range accts {
		wg.Add(1)
		go func(s store.Slot) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			active := cur != nil && s.Number == *cur
			info := UsageForSlot(env, p, s, active, ctx, network, force)
			mu.Lock()
			out[s.Number] = info
			mu.Unlock()
			if env.OnUsage != nil {
				env.OnUsage(s.Number, info)
			}
		}(slot)
	}
	wg.Wait()
	return out
}

// Entries builds the account entry list for CLI and TUI.
func Entries(env *Env, p Provider, network, force bool) ([]AccountEntry, *int, error) {
	accts, err := p.Slots(env)
	if err != nil {
		return nil, nil, err
	}
	if r, ok := p.(liveReconciler); ok {
		accts = r.ReconcileLive(env, accts)
	}
	cur := p.Current(env, accts)
	usage := UsageForAll(env, p, accts, cur, network, force)
	// Re-read slots in case usage fetch learned metadata (e.g., Antigravity email).
	if len(accts) > 0 && usage != nil {
		if reloaded, err := p.Slots(env); err == nil {
			accts = reloaded
		}
	}
	out := make([]AccountEntry, 0, len(accts))
	for _, s := range accts {
		name := p.NameOf(s.Number, s.Meta)
		var aliasPtr *string
		if s.Meta.Alias != "" && !strings.EqualFold(s.Meta.Alias, name) {
			a := s.Meta.Alias
			aliasPtr = &a
		}
		var planPtr *PlanInfo
		if s.Meta.Plan == "API key" {
			planPtr = &PlanInfo{Label: "API"}
		} else if s.Meta.Plan != "" {
			planPtr = &PlanInfo{Label: s.Meta.Plan}
		}
		active := cur != nil && s.Number == *cur
		entry := AccountEntry{
			Number: s.Number,
			Email:  name,
			Alias:  aliasPtr,
			Active: active,
			Plan:   planPtr,
			Usage:  usage[s.Number],
			Note:   p.ListNote(s.Meta),
		}
		if tp, ok := p.(interface {
			SignedInTargets(*Env, store.Slot) []string
		}); ok {
			entry.SignedIn = tp.SignedInTargets(env, s)
		}
		entry.SwitchToCheck = switchToCheck(env, p, s, entry)
		out = append(out, entry)
	}
	return out, cur, nil
}

// switchToCheck reports whether e's reading is older than
// config.SwitchToCheckAge on an account Tori can't read in place: only
// switching to it gets a new reading.
func switchToCheck(env *Env, p Provider, slot store.Slot, e AccountEntry) bool {
	u := e.Usage
	if e.Active || u == nil || u.AgeSeconds == nil || len(u.Windows) == 0 {
		return false
	}
	if time.Duration(*u.AgeSeconds)*time.Second <= config.SwitchToCheckAge {
		return false
	}
	f, ok := p.(slotUsageFilter)
	return ok && !f.CanFetchUsage(env, slot, false)
}

// HTTPJSON performs an HTTP GET (body == nil) or POST (body != nil) and decodes JSON response.
func HTTPJSON(env *Env, url string, body []byte, headers map[string]string) (map[string]any, error) {
	method := http.MethodGet
	var bodyReader io.Reader
	if body != nil {
		method = http.MethodPost
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, url, bodyReader)
	if err != nil {
		return nil, err
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := env.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, &HTTPError{
			StatusCode: resp.StatusCode,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), env.now()),
		}
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// Bar renders a simple ASCII/Unicode block meter for CLI output.
func Bar(pct float64, width int) string {
	filled := int(math.Round(float64(width) * pct / 100.0))
	if filled < 0 {
		filled = 0
	}
	if filled > width {
		filled = width
	}
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

// UsageLine formats one-line usage text for `tori list`.
func UsageLine(u *UsageInfo, extra string) string {
	if extra != "" {
		return extra
	}
	if u == nil {
		return ""
	}
	errLabel := ""
	if u.Error != nil && *u.Error != "" {
		errLabel = *u.Error
		if u.RetryAfterSeconds != nil && *u.RetryAfterSeconds > 0 {
			errLabel += " · retry " + FmtWait(*u.RetryAfterSeconds)
		}
	}
	if errLabel != "" && (len(u.Windows) == 0 || *u.Error == "rate limited") {
		return errLabel
	}
	bits := make([]string, 0, len(u.Windows)+1)
	for _, w := range u.Windows {
		bits = append(bits, fmt.Sprintf("%s %s %3.0f%%", w.Label, Bar(w.Pct, 10), w.Pct))
	}
	if errLabel != "" {
		bits = append(bits, fmt.Sprintf("(%s)", errLabel))
	}
	return strings.Join(bits, "   ")
}

// ResetEpoch parses resetsAt (ISO 8601 string, unix seconds, or unix milliseconds) to unix seconds.
func ResetEpoch(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		if t > 1e11 {
			return t / 1000.0, true
		}
		return t, true
	case int64:
		f := float64(t)
		if f > 1e11 {
			return f / 1000.0, true
		}
		return f, true
	case int:
		f := float64(t)
		if f > 1e11 {
			return f / 1000.0, true
		}
		return f, true
	case json.Number:
		if f, err := t.Float64(); err == nil {
			if f > 1e11 {
				return f / 1000.0, true
			}
			return f, true
		}
	case string:
		if t == "" {
			return 0, false
		}
		if parsed, err := time.Parse(time.RFC3339Nano, t); err == nil {
			return float64(parsed.UnixNano()) / 1e9, true
		}
		if parsed, err := time.Parse(time.RFC3339, t); err == nil {
			return float64(parsed.UnixNano()) / 1e9, true
		}
	}
	return 0, false
}

// FmtCountdown formats seconds remaining until epoch.
func FmtCountdown(epoch float64, now time.Time) string {
	sec := int(epoch) - int(now.Unix())
	if sec <= 0 {
		return "now"
	}
	d := sec / 86400
	r := sec % 86400
	h := r / 3600
	r = r % 3600
	m := r / 60
	if d > 0 {
		return fmt.Sprintf("%dd%dh", d, h)
	}
	if h > 0 {
		return fmt.Sprintf("%dh%02dm", h, m)
	}
	if m < 1 {
		m = 1
	}
	return fmt.Sprintf("%dm", m)
}

// FmtAge formats cache age in seconds as "Xm ago" or "Xh ago".
func FmtAge(sec int) string {
	if sec < 3600 {
		return fmt.Sprintf("%dm ago", sec/60)
	}
	return fmt.Sprintf("%dh ago", sec/3600)
}

// FmtWait formats a short retry wait duration (e.g. "24s", "1m 30s", "5m").
func FmtWait(sec int) string {
	if sec <= 0 {
		return "now"
	}
	if sec < 60 {
		return fmt.Sprintf("%ds", sec)
	}
	m := sec / 60
	s := sec % 60
	if m < 5 && s > 0 {
		return fmt.Sprintf("%dm %ds", m, s)
	}
	if m < 60 {
		return fmt.Sprintf("%dm", m)
	}
	h := m / 60
	rm := m % 60
	if rm == 0 {
		return fmt.Sprintf("%dh", h)
	}
	return fmt.Sprintf("%dh %dm", h, rm)
}

func titleCase(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	newWord := true
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			if newWord {
				b.WriteRune(unicode.ToTitle(r))
				newWord = false
			} else {
				b.WriteRune(unicode.ToLower(r))
			}
		} else {
			b.WriteRune(r)
			newWord = true
		}
	}
	return b.String()
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

func getString(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func getMap(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	v, _ := m[key].(map[string]any)
	return v
}

// NextSlotNumber places the launcher key after all saved account slots.
func NextSlotNumber(accts []store.Slot) int {
	if len(accts) == 0 {
		return 1
	}
	return accts[len(accts)-1].Number + 1
}

func maxSlotNumber(accts []store.Slot) int {
	maxN := 0
	for _, s := range accts {
		if s.Number > maxN {
			maxN = s.Number
		}
	}
	sort.SliceStable(accts, func(i, j int) bool { return accts[i].Number < accts[j].Number })
	return maxN
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
