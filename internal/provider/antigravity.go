package provider

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Anurag-Raut/tori/internal/store"
)

const (
	agyDailyEndpoint = "https://daily-cloudcode-pa.googleapis.com"
	agyProdEndpoint  = "https://cloudcode-pa.googleapis.com"
	agyUserinfoURL   = "https://www.googleapis.com/oauth2/v2/userinfo"
	agyTokenSkewSec  = 60.0

	// agy keeps its login in this OS keyring entry, or in a token file when no
	// keyring is available. Tori saves it and writes it back on switch.
	agyKeyringService = "gemini"
	agyKeyringUser    = "antigravity"

	agyInstallShURL  = "https://antigravity.google/cli/install.sh"
	agyInstallPS1URL = "https://antigravity.google/cli/install.ps1"

	// agyAccountFile marks a slot. The logins sit sealed under logins/.
	agyAccountFile = "account.json"
)

// Token copies written by earlier releases. They are never read any more;
// `tori g cleanup` deletes them.
var agyLegacyTokenFiles = []string{"auth.json", "acp_token.json", "access.json"}

// A directory holding only old token files still counts as a saved account.
var agySlotFiles = []string{agyAccountFile, "auth.json", "acp_token.json"}

// Antigravity implements SignInProvider for the Antigravity CLI and App (agy)
// and for T3 Code. Each saved account holds one sealed login per target.
type Antigravity struct{}

func (g *Antigravity) Key() string       { return "antigravity" }
func (g *Antigravity) Title() string     { return "Antigravity" }
func (g *Antigravity) Short() string     { return "g" }
func (g *Antigravity) Names() []string   { return []string{"g", "a", "agy", "antigravity", "gemini"} }
func (g *Antigravity) LegacyDir() string { return ".aswap" }
func (g *Antigravity) SlotFile() string  { return agyAccountFile }
func (g *Antigravity) AddHint() string   { return "tori g add" }
func (g *Antigravity) PermError() string { return "open agy to renew" }
func (g *Antigravity) SetupHint() string {
	return "Sign in to agy, the App or T3 Code, then run `tori g add`."
}
func (g *Antigravity) HelpTitle() string {
	return "Antigravity accounts (agy CLI and App, and T3 Code)"
}
func (g *Antigravity) SetupText() string {
	return "Setup: sign in as account A (agy, the App or T3 Code) -> `tori g add`; repeat for B.\n" +
		"Switching swaps encrypted saved logins; a target with none signs in with Google once.\n" +
		"Restart agy and the App, or T3 Code, after switching."
}

func (g *Antigravity) Slots(env *Env) ([]store.Slot, error) {
	return store.SlotsAny(env.Root, g.Key(), agySlotFiles...)
}

func (g *Antigravity) Compact(env *Env) (bool, error) {
	return store.CompactAny(env.Root, g.Key(), agySlotFiles...)
}

func (g *Antigravity) NoUsage(store.Meta) bool    { return false }
func (g *Antigravity) ListNote(store.Meta) string { return "" }

func (g *Antigravity) NameOf(n int, m store.Meta) string {
	if m.Email != "" {
		return m.Email
	}
	if m.Alias != "" {
		return m.Alias
	}
	return fmt.Sprintf("account-%d", n)
}

func (g *Antigravity) Label(n int, m store.Meta) string {
	if m.Email != "" {
		return DefaultLabel(g.NameOf(n, m), m)
	}
	return g.NameOf(n, m)
}

// binary locates agy on PATH or where Google's installer puts it.
func (g *Antigravity) binary(env *Env) (string, bool) {
	if v := env.getenv("TORI_AGY_BIN"); v != "" {
		return v, fileExists(v)
	}
	if env.LookPath != nil {
		if p, err := env.LookPath("agy"); err == nil {
			return p, true
		}
	}
	var p string
	switch {
	case env.GOOS == "windows":
		local := env.getenv("LOCALAPPDATA")
		if local == "" && env.Home != "" {
			local = filepath.Join(env.Home, "AppData", "Local")
		}
		if local != "" {
			p = filepath.Join(local, "agy", "bin", "agy.exe")
		}
	case env.Home != "":
		p = filepath.Join(env.Home, ".local", "bin", "agy")
	}
	if p != "" && fileExists(p) {
		return p, true
	}
	return "", false
}

// Installed reports whether any target is available: agy, or T3 Code's runtime.
func (g *Antigravity) Installed(env *Env) bool {
	return len(g.Targets(env)) > 0
}

func (g *Antigravity) agyInstalled(env *Env) bool {
	_, ok := g.binary(env)
	return ok
}

// InstallCommand returns the command line of Google's official installer.
func (g *Antigravity) InstallCommand(env *Env) string {
	if env.GOOS == "windows" {
		return "irm " + agyInstallPS1URL + " | iex"
	}
	return "curl -fsSL " + agyInstallShURL + " | bash"
}

// Install runs Google's official installer. Callers confirm with the user first.
func (g *Antigravity) Install(env *Env) ([]string, error) {
	if p, ok := g.binary(env); ok {
		return []string{fmt.Sprintf("agy is already installed at %s.", p)}, nil
	}
	var cmd *exec.Cmd
	if env.GOOS == "windows" {
		cmd = exec.Command("powershell", "-NoProfile", "-Command", g.InstallCommand(env))
	} else {
		cmd = exec.Command("bash", "-c", "set -o pipefail; "+g.InstallCommand(env))
	}
	if err := env.runInteractive(cmd); err != nil {
		return nil, Failf("the agy installer failed: %v", err)
	}
	p, ok := g.binary(env)
	if !ok {
		return nil, Fail("the installer finished, but agy wasn't found. Open a new terminal and run `agy --version`.")
	}
	return []string{
		fmt.Sprintf("agy is installed at %s.", p),
		"Next: tori g login <name>",
	}, nil
}

func (g *Antigravity) run(env *Env, args ...string) error {
	bin, ok := g.binary(env)
	if !ok {
		return Fail("agy isn't installed. Run `tori g install` first.")
	}
	return env.runInteractive(exec.Command(bin, args...))
}

// stepTitle is the one-line header for a sign-in step: "[1/2] T3 Code — work".
func stepTitle(step AuthStep, name string) string {
	title := name
	if step.Total > 1 {
		title = fmt.Sprintf("[%d/%d] %s", step.Index, step.Total, name)
	}
	if step.Account != "" {
		title += " — " + step.Account
	}
	return title
}

// agyStepName names agy in sign-in steps.
const agyStepName = "Antigravity (agy)"

// signIn runs agy's Google sign-in (`agy acp --login`) with piped streams: Tori
// finds the sign-in link in its output, opens the browser and hands agy the
// code the user pastes, in the TUI (env.AuthUI) or the terminal.
func (g *Antigravity) signIn(env *Env, step AuthStep) error {
	bin, ok := g.binary(env)
	if !ok {
		return Fail("agy isn't installed. Run `tori g install` first.")
	}
	if env.RunCommand == nil {
		return Fail("can't run external commands here")
	}
	ctx, stopSig := signal.NotifyContext(env.context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSig()

	return g.codeLogin(env, ctx, exec.CommandContext(ctx, bin, "acp", "--login"), step, agyStepName)
}

// codeLogin drives a prepared `... --login` command that prints a Google
// sign-in link and reads the authorization code from stdin. cmd must come from
// exec.CommandContext(ctx, ...); title names the step in the sign-in header.
func (g *Antigravity) codeLogin(env *Env, ctx context.Context, cmd *exec.Cmd, step AuthStep, title string) error {
	if env.RunCommand == nil {
		return Fail("can't run external commands here")
	}
	detach(cmd)
	cmd.Cancel = func() error { terminateProc(cmd); return nil }
	cmd.WaitDelay = 2 * time.Second
	// stdin is a real pipe, so exec starts no copier that Wait would block on
	// when agy exits before reading anything.
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return Failf("can't start agy's sign-in (%v).", err)
	}
	defer stdinR.Close()
	var closeOnce sync.Once
	closeStdin := func() { closeOnce.Do(func() { _ = stdinW.Close() }) }
	defer closeStdin()
	stdoutR, stdoutW := io.Pipe()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, stdoutW, stdoutW

	urlCh := make(chan string, 1)
	doneCh := make(chan error, 1)
	scanDone := make(chan struct{})
	var mu sync.Mutex
	var lastLine string
	go func() {
		defer close(scanDone)
		sc := bufio.NewScanner(stdoutR)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		sent := false
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if !sent {
				if u, ok := validAgyAuthURL(line); ok {
					urlCh <- u
					sent = true
					continue
				}
			}
			if line != "" && !strings.HasPrefix(line, "Open this link") && !strings.HasPrefix(line, "Then paste") {
				mu.Lock()
				lastLine = line
				mu.Unlock()
			}
		}
		_, _ = io.Copy(io.Discard, stdoutR)
	}()
	go func() {
		defer stdoutW.Close()
		doneCh <- env.RunCommand(cmd)
	}()

	if env.AuthUI != nil {
		env.AuthUI.Step(step)
	} else {
		env.say("%s", stepTitle(step, title))
	}

	var runErr error
	cancelled := false
	select {
	case <-ctx.Done():
		cancelled = true
	case runErr = <-doneCh:
		doneCh <- runErr
	case u := <-urlCh:
		opened := env.OpenBrowser != nil && env.OpenBrowser(u) == nil
		code, rerr := g.readCode(ctx, env, u, opened, doneCh)
		code = strings.TrimSpace(code)
		if errors.Is(rerr, errAgyExited) {
			break
		}
		if rerr != nil || code == "" || ctx.Err() != nil {
			cancelled = true
		} else if _, err := io.WriteString(stdinW, code+"\n"); err != nil {
			cancelled = ctx.Err() != nil
		}
	}
	closeStdin()
	runErr = <-doneCh
	<-scanDone
	if cancelled || ctx.Err() != nil {
		return Fail("Sign-in cancelled.")
	}
	if runErr != nil {
		var ue *UserError
		if errors.As(runErr, &ue) {
			return runErr
		}
		mu.Lock()
		detail := lastLine
		mu.Unlock()
		if detail != "" {
			return Failf("Google sign-in didn't finish (%v: %s).", runErr, detail)
		}
		return Failf("Google sign-in didn't finish (%v).", runErr)
	}
	return nil
}

var errAgyExited = errors.New("agy stopped")

// readCode asks for the authorization code after the sign-in link is known.
// doneCh is peeked: if agy exits first, reading stops.
func (g *Antigravity) readCode(ctx context.Context, env *Env, u string, opened bool, doneCh chan error) (string, error) {
	if env.AuthUI != nil {
		env.AuthUI.OpenURL(u, opened)
		return env.AuthUI.ReadCode(ctx)
	}
	if env.Stdout != nil {
		if opened {
			fmt.Fprint(env.Stdout, "Browser opened. Paste code: ")
		} else {
			fmt.Fprintf(env.Stdout, "Open in browser:\n  %s\nPaste code: ", u)
		}
	}
	if env.Stdin == nil {
		return "", errors.New("no input")
	}
	type result struct {
		line string
		err  error
	}
	lines := make(chan result, 1)
	go func() {
		line, err := bufio.NewReader(env.Stdin).ReadString('\n')
		if err == io.EOF && line != "" {
			err = nil
		}
		lines <- result{line, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case err := <-doneCh:
		doneCh <- err
		return "", errAgyExited
	case r := <-lines:
		return r.line, r.err
	}
}

// find returns the saved account matching ref, or nil when ref names a new one.
func (g *Antigravity) find(ref string, accts []store.Slot) (*store.Slot, error) {
	if strings.HasPrefix(ref, "-") {
		return nil, Failf("unknown option '%s'; account names can't start with '-'", ref)
	}
	s, err := Resolve(g, ref, accts)
	if err == nil {
		return &s, nil
	}
	// A number is always a slot reference, never the name of a new account.
	if strings.Trim(ref, "0123456789") == "" {
		return nil, err
	}
	return nil, nil
}

// LegacyTokenFiles lists token copies left behind by earlier releases.
func (g *Antigravity) LegacyTokenFiles(env *Env) []string {
	accts, _ := g.Slots(env)
	var out []string
	for _, s := range accts {
		for _, name := range agyLegacyTokenFiles {
			if p := filepath.Join(s.Dir, name); fileExists(p) {
				out = append(out, p)
			}
		}
	}
	return out
}

// DeleteLegacyTokens removes old token copies and keeps the account names.
func (g *Antigravity) DeleteLegacyTokens(env *Env) (int, error) {
	accts, err := g.Slots(env)
	if err != nil {
		return 0, err
	}
	// Write every slot marker first, so no account disappears with its tokens.
	for _, s := range accts {
		marker := filepath.Join(s.Dir, agyAccountFile)
		if !fileExists(marker) {
			if err := store.WriteJSONAtomic(marker, map[string]any{}, 0o600, false); err != nil {
				return 0, err
			}
		}
	}
	n := 0
	for _, p := range g.LegacyTokenFiles(env) {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return n, err
		}
		n++
	}
	return n, nil
}

func (g *Antigravity) UsageCtx(_ *Env) any { return nil }
func (g *Antigravity) Preload(_ *Env, _ store.Slot, cache UsageCache) UsageCache {
	return cache
}

func agyTokenFresh(tok agyToken, now time.Time) bool {
	return tok.access != "" && (tok.expiry.IsZero() || float64(tok.expiry.Unix()-now.Unix()) > agyTokenSkewSec)
}

// agyToken is the part of agy's login that quota meters use. Quota never
// renews agy's own login itself.
type agyToken struct {
	access     string
	expiry     time.Time
	projectID  string
	authMethod string
}

func parseAgyToken(raw []byte) (agyToken, bool) {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return agyToken{}, false
	}
	tok := getMap(doc, "token")
	if tok == nil {
		tok = doc
	}
	out := agyToken{
		access:     getString(tok, "access_token"),
		projectID:  getString(doc, "project_id"),
		authMethod: getString(doc, "auth_method"),
	}
	if t, err := time.Parse(time.RFC3339Nano, getString(tok, "expiry")); err == nil {
		out.expiry = t
	}
	return out, out.access != ""
}

func (g *Antigravity) liveAgyForSlot(env *Env, slot store.Slot, active bool) (agyToken, bool) {
	l, ok := g.readAgyLive(env)
	if !ok {
		return agyToken{}, false
	}
	if matchSlot([]store.Slot{slot}, l) == nil && !(active && len(slot.Meta.Fingerprints) == 0) {
		return agyToken{}, false
	}
	return parseAgyToken([]byte(strings.TrimSpace(string(l.raw))))
}

func (g *Antigravity) savedAgyToken(env *Env, slot store.Slot) (agyToken, bool) {
	raw, has, err := g.savedLogin(env, slot, Target{ID: TargetAgy})
	if err != nil || !has {
		return agyToken{}, false
	}
	return parseAgyToken([]byte(strings.TrimSpace(string(raw))))
}

// CanFetchUsage reports whether slot has a usable login to query quota with.
// Inactive agy-only slots with expired access tokens keep their cached reading,
// unless agy is signed in to them and can renew the login.
func (g *Antigravity) CanFetchUsage(env *Env, slot store.Slot, active bool) bool {
	if active {
		return true
	}
	now := env.now()
	if tok, ok := g.liveAgyForSlot(env, slot, false); ok {
		// An expired login signed in to agy is renewed by `agy usage`.
		if _, installed := g.binary(env); installed || agyTokenFresh(tok, now) {
			return true
		}
	}
	if tok, ok := g.savedAgyToken(env, slot); ok && agyTokenFresh(tok, now) {
		return true
	}
	// Old T3 Code logins can be refreshed; agy-format ones only while fresh.
	for _, raw := range g.t3LoginsForSlot(env, slot) {
		if !t3LoginIsCLI(raw) {
			return true
		}
		if tok, ok := parseAgyToken(raw); ok && agyTokenFresh(tok, now) {
			return true
		}
	}
	return false
}

func (g *Antigravity) userAgent(env *Env) string {
	arch := env.GOARCH
	if arch == "amd64" {
		arch = "x64"
	}
	return fmt.Sprintf("antigravity/hub/2.24.0 (aidev_client; os_type=%s; arch=%s; cl=963137146)", env.GOOS, arch)
}

func (g *Antigravity) endpoints(tok agyToken) []string {
	if strings.EqualFold(tok.authMethod, "oauth-business") || strings.EqualFold(tok.authMethod, "gcp") {
		return []string{agyProdEndpoint, agyDailyEndpoint}
	}
	return []string{agyDailyEndpoint, agyProdEndpoint}
}

func (g *Antigravity) resolveProjectID(env *Env, tok agyToken) string {
	if tok.projectID != "" {
		return tok.projectID
	}
	for _, k := range []string{"TORI_AGY_PROJECT_ID", "ANTIGRAVITY_PROJECT_ID", "GEMINI_DEFAULT_PROJECT"} {
		if v := strings.TrimSpace(env.getenv(k)); v != "" {
			return v
		}
	}
	if env.Home != "" {
		p := filepath.Join(env.Home, ".gemini", "antigravity-cli", "cache", "default_project_id.txt")
		if b, err := os.ReadFile(p); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

// checkAccount stops quota from one account being shown under another, which
// happens after signing in directly in agy. It learns the slot's email once.
func (g *Antigravity) checkAccount(env *Env, slot store.Slot, at string) error {
	resp, err := HTTPJSON(env, googleUserinfoURL, nil, map[string]string{
		"Authorization": "Bearer " + at,
	})
	if err != nil {
		return err
	}
	email := strings.TrimSpace(getString(resp, "email"))
	if email == "" {
		return nil
	}
	other := &UsageError{Text: "another account is signed in"}
	if slot.Meta.Email != "" {
		if !strings.EqualFold(slot.Meta.Email, email) {
			return other
		}
		return nil
	}
	accts, err := g.Slots(env)
	if err != nil {
		return err
	}
	for _, s := range accts {
		if strings.EqualFold(s.Meta.Email, email) {
			return other
		}
	}
	slot.Meta.Email = email
	return store.WriteJSONAtomic(filepath.Join(slot.Dir, "meta.json"), slot.Meta, 0o600, false)
}

func agyQuotaEntry(quota map[string]any) (Window, bool) {
	rf, ok := toFloat(quota["remainingFraction"])
	if !ok {
		return Window{}, false
	}
	if rf < 0 {
		rf = 0
	} else if rf > 1 {
		rf = 1
	}
	pct := math.Round((1.0-rf)*1000.0) / 10.0
	return Window{
		Pct:      pct,
		ResetsAt: quota["resetTime"],
	}, true
}

func agyAsWindows(five, seven *Window) []Window {
	var out []Window
	if five != nil {
		w := *five
		w.Label = "5h"
		out = append(out, w)
	}
	if seven != nil {
		w := *seven
		w.Label = "7d"
		out = append(out, w)
	}
	return out
}

func (g *Antigravity) parseSummary(data map[string]any) []Window {
	rawGroups, _ := data["groups"].([]any)
	hasGroupBuckets := false
	for _, rg := range rawGroups {
		if gm, ok := rg.(map[string]any); ok {
			if b, _ := gm["buckets"].([]any); len(b) > 0 {
				hasGroupBuckets = true
				break
			}
		}
	}
	if !hasGroupBuckets {
		rawGroups = []any{map[string]any{"buckets": data["buckets"]}}
	}

	type bucketItem struct {
		id    string
		entry Window
	}
	byWin := map[string][]bucketItem{"5h": nil, "weekly": nil}
	for _, rg := range rawGroups {
		gm, ok := rg.(map[string]any)
		if !ok {
			continue
		}
		buckets, _ := gm["buckets"].([]any)
		for _, rb := range buckets {
			b, ok := rb.(map[string]any)
			if !ok {
				continue
			}
			if disabled, _ := b["disabled"].(bool); disabled {
				continue
			}
			win := getString(b, "window")
			if win != "5h" && win != "weekly" {
				continue
			}
			if entry, ok := agyQuotaEntry(b); ok {
				byWin[win] = append(byWin[win], bucketItem{
					id:    getString(b, "bucketId"),
					entry: entry,
				})
			}
		}
	}

	pick := func(win, exactID string) *Window {
		items := byWin[win]
		if len(items) == 0 {
			return nil
		}
		for _, it := range items {
			if it.id == exactID {
				w := it.entry
				return &w
			}
		}
		var gemini []bucketItem
		for _, it := range items {
			if strings.HasPrefix(it.id, "gemini-") {
				gemini = append(gemini, it)
			}
		}
		pool := items
		if len(gemini) > 0 {
			pool = gemini
		}
		best := pool[0].entry
		for _, it := range pool[1:] {
			if it.entry.Pct > best.Pct {
				best = it.entry
			}
		}
		return &best
	}

	return agyAsWindows(pick("5h", "gemini-5h"), pick("weekly", "gemini-weekly"))
}

func (g *Antigravity) parseModels(data map[string]any) []Window {
	models := getMap(data, "models")
	if len(models) == 0 {
		return nil
	}
	var five, seven *Window
	for mid, rm := range models {
		m, ok := rm.(map[string]any)
		if !ok {
			continue
		}
		if getString(m, "modelProvider") != "MODEL_PROVIDER_GOOGLE" && !strings.HasPrefix(mid, "gemini-") {
			continue
		}
		for _, attr := range []string{"quotaInfo", "weeklyQuotaInfo"} {
			q := getMap(m, attr)
			if q == nil {
				continue
			}
			entry, ok := agyQuotaEntry(q)
			if !ok {
				continue
			}
			if attr == "quotaInfo" {
				if five == nil || entry.Pct > five.Pct {
					w := entry
					five = &w
				}
			} else {
				if seven == nil || entry.Pct > seven.Pct {
					w := entry
					seven = &w
				}
			}
		}
	}
	return agyAsWindows(five, seven)
}

func (g *Antigravity) queryQuota(env *Env, tok agyToken) ([]Window, error) {
	reqBody := map[string]any{}
	if project := g.resolveProjectID(env, tok); project != "" {
		reqBody["project"] = project
	}
	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, err
	}
	headers := map[string]string{
		"Authorization": "Bearer " + tok.access,
		"User-Agent":    g.userAgent(env),
		"Content-Type":  "application/json",
	}

	ops := []struct {
		name   string
		parser func(map[string]any) []Window
	}{
		{"retrieveUserQuotaSummary", g.parseSummary},
		{"fetchAvailableModels", g.parseModels},
	}

	var lastErr error
	for _, op := range ops {
		for _, ep := range g.endpoints(tok) {
			resp, err := HTTPJSON(env, fmt.Sprintf("%s/v1internal:%s", ep, op.name), body, headers)
			if err != nil {
				lastErr = err
				var he *HTTPError
				if errors.As(err, &he) && (he.StatusCode == 401 || he.StatusCode == 403) {
					return nil, err
				}
				continue
			}
			if parsed := op.parser(resp); len(parsed) > 0 {
				return parsed, nil
			}
		}
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errors.New("no quota data")
}

// Fetch reads quota for slot using its matching live or saved login (a fresh
// agy access token, or a T3 Code refresh token exchanged in memory). When the
// account signed in to agy has only expired tokens, it asks agy itself with
// `agy usage`, which renews agy's login.
func (g *Antigravity) Fetch(env *Env, slot store.Slot, active bool, _ any) ([]Window, error) {
	now := env.now()
	var triedAccess string
	var hadExpiredAgy, liveExpired bool
	var lastErr error

	if tok, ok := g.liveAgyForSlot(env, slot, active); ok {
		if agyTokenFresh(tok, now) {
			if err := g.checkAccount(env, slot, tok.access); err != nil {
				return nil, err
			}
			wins, err := g.queryQuota(env, tok)
			if err == nil {
				return wins, nil
			}
			lastErr = err
			triedAccess = tok.access
		} else {
			hadExpiredAgy = true
			liveExpired = true
		}
	}

	if tok, ok := g.savedAgyToken(env, slot); ok {
		if agyTokenFresh(tok, now) {
			if tok.access != triedAccess {
				if slot.Meta.Email == "" {
					if err := g.checkAccount(env, slot, tok.access); err != nil {
						return nil, err
					}
				}
				wins, err := g.queryQuota(env, tok)
				if err == nil {
					return wins, nil
				}
				lastErr = err
			}
		} else {
			hadExpiredAgy = true
		}
	}

	for _, raw := range g.t3LoginsForSlot(env, slot) {
		tok, err := g.t3ExchangeToken(env, raw)
		if errors.Is(err, errT3LoginExpired) {
			hadExpiredAgy = true
			continue
		}
		if err != nil {
			lastErr = err
			continue
		}
		if slot.Meta.Email == "" {
			if err := g.checkAccount(env, slot, tok.access); err != nil {
				var ue *UsageError
				if errors.As(err, &ue) {
					return nil, err
				}
				lastErr = err
				continue
			}
		}
		wins, err := g.queryQuota(env, tok)
		if err == nil {
			return wins, nil
		}
		lastErr = err
	}

	if liveExpired {
		wins, err := g.agyUsage(env, slot)
		if err == nil {
			return wins, nil
		}
		var ue *UsageError
		if errors.As(err, &ue) {
			return nil, err
		}
		// agy couldn't renew its login either: the hint below says to open it.
	}

	if lastErr != nil {
		return nil, lastErr
	}
	if hadExpiredAgy {
		if active {
			return nil, ErrPerm
		}
		return nil, &UsageError{Text: "not signed in"}
	}
	return nil, &UsageError{Text: "not signed in"}
}
