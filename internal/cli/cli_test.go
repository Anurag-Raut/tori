package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anurag-Raut/tori/internal/config"
	"github.com/Anurag-Raut/tori/internal/provider"
	"github.com/Anurag-Raut/tori/internal/store"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func makeJWT(payload map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	b, _ := json.Marshal(payload)
	pl := base64.RawURLEncoding.EncodeToString(b)
	return hdr + "." + pl + ".sig"
}

func setupCLIEnv(t *testing.T, rt http.RoundTripper) (*provider.Env, map[string]string) {
	t.Helper()
	home := t.TempDir()
	envMap := map[string]string{}
	now := time.Unix(1770000000, 0).UTC()
	env := &provider.Env{
		Root:       filepath.Join(home, ".tori"),
		Home:       home,
		HTTPClient: &http.Client{Transport: rt, Timeout: 5 * time.Second},
		Now:        func() time.Time { return now },
		GOOS:       "linux",
		GOARCH:     "amd64",
		Environ:    func(k string) string { return envMap[k] },
	}
	return env, envMap
}

func runCmd(env *provider.Env, stdin string, isTTY bool, args ...string) (int, string, string) {
	var outBuf, errBuf bytes.Buffer
	rc := Run(env, args, "1.2.3", IO{
		Stdin:  strings.NewReader(stdin),
		Stdout: &outBuf,
		Stderr: &errBuf,
		IsTTY:  isTTY,
	}, func(*provider.Env) int { return 0 })
	return rc, outBuf.String(), errBuf.String()
}

func TestVersionHelpAndNonTTYRoot(t *testing.T) {
	env, _ := setupCLIEnv(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("no net")
	}))

	rc, out, _ := runCmd(env, "", false, "--version")
	if rc != 0 || strings.TrimSpace(out) != "tori 1.2.3" {
		t.Fatalf("unexpected --version: rc=%d out=%q", rc, out)
	}

	rc, out, _ = runCmd(env, "", false, "help")
	if rc != 0 || !strings.Contains(out, "tori usage on|off") {
		t.Fatalf("unexpected help: rc=%d out=%q", rc, out)
	}

	rc, _, errOut := runCmd(env, "", false)
	if rc != 2 || !strings.Contains(errOut, "interactive mode needs a terminal") {
		t.Fatalf("expected rc=2 for non-TTY root, got rc=%d err=%q", rc, errOut)
	}

	// --ascii passes ASCII=true into TUI launcher.
	var gotASCII bool
	rc = Run(env, []string{"--ascii"}, "1.2.3", IO{
		Stdin:  strings.NewReader(""),
		Stdout: &bytes.Buffer{},
		Stderr: &bytes.Buffer{},
		IsTTY:  true,
	}, func(e *provider.Env) int {
		gotASCII = e.ASCII
		return 0
	})
	if rc != 0 || !gotASCII {
		t.Fatalf("expected --ascii to launch TUI with ASCII=true, got rc=%d ascii=%v", rc, gotASCII)
	}
}

func TestUsageOptInFlowAndStrictNoNetwork(t *testing.T) {
	var calls atomic.Int32
	forbidNet := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		t.Errorf("unexpected network call: %s", r.URL.String())
		return nil, errors.New("forbidden")
	})
	env, _ := setupCLIEnv(t, forbidNet)

	// Default status: all on
	rc, out, _ := runCmd(env, "", false, "usage")
	if rc != 0 || !strings.Contains(out, "Claude Code  usage on") {
		t.Fatalf("unexpected usage status: rc=%d out=%q", rc, out)
	}

	// Turn off all
	rc, out, _ = runCmd(env, "", false, "usage", "off", "all")
	if rc != 0 || !strings.Contains(out, "Usage meters off") {
		t.Fatalf("unexpected usage off output: rc=%d out=%q", rc, out)
	}
	if config.UsageEnabled(env.Root, "claude") {
		t.Fatal("expected claude usage off")
	}

	// Non-TTY without --yes fails cleanly when turning back on
	rc, _, errOut := runCmd(env, "", false, "usage", "on", "c")
	if rc != 1 || !strings.Contains(errOut, "--yes") {
		t.Fatalf("expected confirmation failure without --yes: rc=%d err=%q", rc, errOut)
	}
	if config.UsageEnabled(env.Root, "claude") {
		t.Fatal("expected claude usage still off")
	}

	// Interactive TTY cancel with "n"
	rc, out, _ = runCmd(env, "n\n", true, "usage", "on", "c")
	if rc != 0 || !strings.Contains(out, config.DisclaimerHead) || !strings.Contains(out, "Cancelled.") {
		t.Fatalf("unexpected cancel output: rc=%d out=%q", rc, out)
	}
	if config.UsageEnabled(env.Root, "claude") {
		t.Fatal("expected claude usage still off after cancel")
	}

	// --yes turns it on
	rc, out, _ = runCmd(env, "", false, "usage", "on", "c", "--yes")
	if rc != 0 || !strings.Contains(out, "Usage meters on for Claude Code.") {
		t.Fatalf("unexpected usage on output: rc=%d out=%q", rc, out)
	}
	if !config.UsageEnabled(env.Root, "claude") {
		t.Fatal("expected claude usage on")
	}

	// Turn off again
	rc, out, _ = runCmd(env, "", false, "usage", "off", "all")
	if rc != 0 || !strings.Contains(out, "Usage meters off") {
		t.Fatalf("unexpected usage off output: rc=%d out=%q", rc, out)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 HTTP calls, got %d", calls.Load())
	}
}

func TestFullCLICRUDAndJSONAndEmptyLast(t *testing.T) {
	var netCalls atomic.Int32
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		netCalls.Add(1)
		b, _ := json.Marshal(map[string]any{
			"rate_limit": map[string]any{
				"primary_window": map[string]any{"used_percent": 33.0, "limit_window_seconds": 18000, "reset_after_seconds": 300},
			},
		})
		return &http.Response{
			StatusCode: 200,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(b)),
		}, nil
	})
	env, _ := setupCLIEnv(t, rt)

	// Add 2 Codex accounts.
	codexAuth := filepath.Join(env.Home, ".codex", "auth.json")
	writeCodex := func(id, email string) {
		_ = store.WriteJSONAtomic(codexAuth, map[string]any{
			"tokens": map[string]any{
				"access_token":  makeJWT(map[string]any{"exp": env.Now().Unix() + 3600}),
				"refresh_token": "rt-" + id,
				"account_id":    id,
				"id_token": makeJWT(map[string]any{
					"email":                       email,
					"https://api.openai.com/auth": map[string]any{"chatgpt_plan_type": "plus"},
				}),
			},
		}, 0o600, false)
	}

	writeCodex("acct-1", "one@example.com")
	if rc, out, errOut := runCmd(env, "", false, "x", "add", "Work"); rc != 0 || !strings.Contains(out, "Added slot 1") {
		t.Fatalf("add 1 failed: rc=%d out=%q err=%q", rc, out, errOut)
	}

	writeCodex("acct-2", "two@example.com")
	if rc, out, errOut := runCmd(env, "", false, "codex", "add", "Personal"); rc != 0 || !strings.Contains(out, "Added slot 2") {
		t.Fatalf("add 2 failed: rc=%d out=%q err=%q", rc, out, errOut)
	}

	// Alias update & --unset.
	if rc, out, _ := runCmd(env, "", false, "x", "alias", "1", "Primary"); rc != 0 || !strings.Contains(out, "[Primary]") {
		t.Fatalf("alias failed: rc=%d out=%q", rc, out)
	}

	// Switch by alias.
	if rc, out, _ := runCmd(env, "", false, "x", "switch", "primary"); rc != 0 || !strings.Contains(out, "Switched to slot 1") {
		t.Fatalf("switch by alias failed: rc=%d out=%q", rc, out)
	}

	// Turn usage off to verify zero network when off.
	_ = config.SetUsage(env.Root, config.ToolKeys, false)

	// `tori list` should show Codex FIRST, and Claude Code / Antigravity LAST!
	rc, listOut, _ := runCmd(env, "", false, "list")
	if rc != 0 {
		t.Fatalf("list failed: %d", rc)
	}
	idxCodex := strings.Index(listOut, "== Codex ==")
	idxClaude := strings.Index(listOut, "== Claude Code ==")
	idxAgy := strings.Index(listOut, "== Antigravity ==")
	if idxCodex == -1 || idxClaude == -1 || idxAgy == -1 || !(idxCodex < idxClaude && idxClaude < idxAgy) {
		t.Fatalf("expected Codex first and Claude < Antigravity last, got:\n%s", listOut)
	}
	if netCalls.Load() != 0 {
		t.Fatalf("expected 0 HTTP calls with usage off, got %d", netCalls.Load())
	}

	// Enable Codex usage and verify --no-usage prevents network while default fetches.
	_ = config.SetUsage(env.Root, []string{"codex"}, true)
	rc, jsonNoUsage, _ := runCmd(env, "", false, "x", "list", "--json", "--no-usage")
	if rc != 0 {
		t.Fatalf("list --json --no-usage failed")
	}
	if netCalls.Load() != 0 {
		t.Fatalf("expected 0 HTTP calls with --no-usage, got %d", netCalls.Load())
	}
	var parsed provider.JSONList
	if err := json.Unmarshal([]byte(jsonNoUsage), &parsed); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, jsonNoUsage)
	}
	if parsed.SchemaVersion != 1 || parsed.ActiveAccountNumber == nil || *parsed.ActiveAccountNumber != 1 || len(parsed.Accounts) != 2 {
		t.Fatalf("unexpected JSON payload: %+v", parsed)
	}

	// Now fetch with --refresh.
	rc, jsonWithUsage, _ := runCmd(env, "", false, "x", "list", "--json", "--refresh")
	if rc != 0 {
		t.Fatal("list --json --refresh failed")
	}
	if netCalls.Load() != 2 {
		t.Fatalf("expected 2 HTTP calls for 2 codex slots, got %d", netCalls.Load())
	}
	if err := json.Unmarshal([]byte(jsonWithUsage), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Accounts[0].Usage == nil || parsed.Accounts[0].Usage.Windows[0].Pct != 33.0 {
		t.Fatalf("expected 33%% usage in JSON, got %+v", parsed.Accounts[0].Usage)
	}

	// Remove slot 1: non-TTY without --yes fails; with -y succeeds and renumbers slot 2 -> 1.
	rc, _, errOut := runCmd(env, "", false, "x", "remove", "1")
	if rc != 1 || !strings.Contains(errOut, "--yes") {
		t.Fatalf("expected remove without --yes to fail: rc=%d err=%q", rc, errOut)
	}
	rc, out, _ := runCmd(env, "", false, "x", "remove", "1", "-y")
	if rc != 0 || !strings.Contains(out, "Remaining accounts were renumbered.") {
		t.Fatalf("remove -y failed: rc=%d out=%q", rc, out)
	}
	rc, out, _ = runCmd(env, "", false, "x", "list", "--no-usage")
	if rc != 0 || !strings.Contains(out, "1: two@example.com") {
		t.Fatalf("expected slot 2 renumbered to 1, got:\n%s", out)
	}
}

// fakeAgySignIn makes an `agy acp --login` leave a login for account n behind.
func fakeAgySignIn(t *testing.T, env *provider.Env, n int) {
	t.Helper()
	raw := fmt.Sprintf(`{"token":{"refresh_token":"rt-%d","access_token":"at"},"id_token_email":"user%d@example.com"}`, n, n)
	if err := store.WriteBytesAtomic(filepath.Join(env.Home, ".gemini", "antigravity-cli", "antigravity-oauth-token"), []byte(raw), 0o600, false); err != nil {
		t.Fatal(err)
	}
}

func TestAntigravitySignInCommands(t *testing.T) {
	env, _ := setupCLIEnv(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request: %s", r.URL)
		return nil, errors.New("no net")
	}))
	var ran [][]string
	logins := 0
	env.RunCommand = func(cmd *exec.Cmd) error {
		ran = append(ran, cmd.Args)
		if cmd.Args[0] == "bash" {
			return store.WriteBytesAtomic(filepath.Join(env.Home, ".local", "bin", "agy"), []byte("stub"), 0o700, false)
		}
		if cmd.Args[len(cmd.Args)-1] == "--login" {
			logins++
			fakeAgySignIn(t, env, logins)
		}
		return nil
	}

	// Install asks first and runs nothing until confirmed.
	if rc, _, errOut := runCmd(env, "", false, "g", "install"); rc == 0 || !strings.Contains(errOut, "--yes") {
		t.Fatalf("install without confirmation: rc=%d err=%q", rc, errOut)
	}
	rc, out, _ := runCmd(env, "n\n", true, "g", "install")
	if rc != 0 || len(ran) != 0 || !strings.Contains(out, "https://antigravity.google/cli/install.sh") || !strings.Contains(out, "Cancelled.") {
		t.Fatalf("declined install: rc=%d ran=%q out=%q", rc, ran, out)
	}
	if rc, out, errOut := runCmd(env, "y\n", true, "g", "install"); rc != 0 || len(ran) != 1 {
		t.Fatalf("install: rc=%d out=%q err=%q", rc, out, errOut)
	}

	for _, name := range []string{"work", "personal"} {
		if rc, _, errOut := runCmd(env, "", false, "g", "login", name); rc != 0 {
			t.Fatalf("login %s: %q", name, errOut)
		}
	}
	if rc, _, errOut := runCmd(env, "", false, "g", "switch"); rc == 0 || !strings.Contains(errOut, "choose the account") {
		t.Fatalf("bare switch: rc=%d err=%q", rc, errOut)
	}
	// The saved login is swapped in with no sign-in.
	n := len(ran)
	if rc, out, errOut := runCmd(env, "", false, "g", "switch", "user1@example.com"); rc != 0 || len(ran) != n || !strings.Contains(out, "Restart agy") {
		t.Fatalf("switch: rc=%d ran=%q out=%q err=%q", rc, ran[n:], out, errOut)
	}
	if _, out, _ := runCmd(env, "", false, "g", "list", "--no-usage"); !strings.Contains(out, "* 1: user1@example.com [work]  (agy)") {
		t.Fatalf("list = %q", out)
	}
	_, out, _ = runCmd(env, "", false, "switch")
	if len(ran) != n || !strings.Contains(out, "Not rotated: choose an account explicitly") {
		t.Fatalf("rotate all must not sign in: ran=%q out=%q", ran[n:], out)
	}
	if rc, out, _ := runCmd(env, "", false, "g", "help"); rc != 0 || !strings.Contains(out, "tori g cleanup") {
		t.Fatalf("help: rc=%d out=%q", rc, out)
	}
	if rc, _, errOut := runCmd(env, "", false, "g", "logout"); rc != 0 {
		t.Fatalf("logout: rc=%d %q", rc, errOut)
	}

	// Old token copies are announced, and deleted only after confirmation.
	old := filepath.Join(env.Root, "antigravity", "accounts", "1", "auth.json")
	if err := store.WriteJSONAtomic(old, map[string]any{"refreshToken": "rt"}, 0o600, false); err != nil {
		t.Fatal(err)
	}
	env.Warn = nil // Run binds warnings to its own stderr
	if _, _, errOut := runCmd(env, "", false, "g", "list"); !strings.Contains(errOut, "tori g cleanup") {
		t.Fatalf("expected old token notice, got %q", errOut)
	}
	if _, out, _ := runCmd(env, "n\n", true, "g", "cleanup"); !strings.Contains(out, "Cancelled.") {
		t.Fatalf("declined cleanup: %q", out)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("declined cleanup deleted the file: %v", err)
	}
	if rc, out, _ := runCmd(env, "", false, "g", "cleanup", "--yes"); rc != 0 || !strings.Contains(out, "Deleted 1") {
		t.Fatalf("cleanup: rc=%d out=%q", rc, out)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("expected old token removed, err=%v", err)
	}

	// The other tools have no sign-in commands.
	if rc, _, errOut := runCmd(env, "", false, "c", "login"); rc == 0 || !strings.Contains(errOut, "unknown command") {
		t.Fatalf("claude login: rc=%d err=%q", rc, errOut)
	}
}

func TestParseTargetFlags(t *testing.T) {
	rest, ids, _ := parseTargetFlags([]string{"work", "--t3", "--agy", "--t3=Main", "--t3=", "-y"})
	if strings.Join(rest, ",") != "work,-y" {
		t.Fatalf("rest = %v", rest)
	}
	if want := "t3:*,agy,t3:Main,t3:*"; strings.Join(ids, ",") != want {
		t.Fatalf("ids = %v, want %s", ids, want)
	}
	if _, ids, _ := parseTargetFlags([]string{"work"}); len(ids) != 0 {
		t.Fatalf("ids = %v", ids)
	}
}

func TestOpenerCommands(t *testing.T) {
	for goos, want := range map[string]string{
		"linux":   "xdg-open U",
		"darwin":  "open U",
		"windows": "rundll32 url.dll,FileProtocolHandler U",
	} {
		name, args := openerFor(goos, "U")
		if got := name + " " + strings.Join(args, " "); got != want {
			t.Fatalf("%s: %q, want %q", goos, got, want)
		}
	}
}

func TestOpenURLRefusesOtherLinks(t *testing.T) {
	env, _ := setupCLIEnv(t, nil)
	rc, _, errOut := runCmd(env, "", false, openURLCommand, "https://evil.example/o/oauth2/v2/auth")
	if rc != 1 || !strings.Contains(errOut, "refusing") {
		t.Fatalf("rc=%d err=%q", rc, errOut)
	}
}

func TestTargetFlagsAndInstallOffer(t *testing.T) {
	env, envMap := setupCLIEnv(t, nil)
	envMap["T3CODE_HOME"] = filepath.Join(t.TempDir(), "t3")

	// No terminal and nothing installed: the error names both ways.
	rc, _, errOut := runCmd(env, "", false, "g", "login", "work")
	if rc != 1 || !strings.Contains(errOut, "tori g install") || !strings.Contains(errOut, "T3 Code") {
		t.Fatalf("rc=%d err=%q", rc, errOut)
	}
	// On a terminal, answering no stops there and installs nothing.
	var ran [][]string
	env.RunCommand = func(cmd *exec.Cmd) error {
		ran = append(ran, cmd.Args)
		return nil
	}
	rc, out, errOut := runCmd(env, "n\n", true, "g", "login", "work")
	if rc != 1 || len(ran) != 0 || !strings.Contains(out, "Install agy now? [y/N]") || !strings.Contains(out, "Tori never installs T3 Code") {
		t.Fatalf("rc=%d ran=%v out=%q err=%q", rc, ran, out, errOut)
	}
	// Yes runs Google's installer, then the sign-in starts.
	bin := filepath.Join(env.Home, ".local", "bin", "agy")
	env.RunCommand = func(cmd *exec.Cmd) error {
		ran = append(ran, cmd.Args)
		if len(ran) == 1 {
			return store.WriteBytesAtomic(bin, []byte("stub"), 0o700, false)
		}
		fakeAgySignIn(t, env, 1)
		return nil
	}
	rc, out, errOut = runCmd(env, "y\n", true, "g", "login", "work")
	if rc != 0 || len(ran) != 2 || ran[0][0] != "bash" || ran[1][len(ran[1])-2] != "acp" || ran[1][len(ran[1])-1] != "--login" {
		t.Fatalf("rc=%d ran=%v out=%q err=%q", rc, ran, out, errOut)
	}
	// --t3 with only agy installed is a clear error.
	rc, _, errOut = runCmd(env, "", false, "g", "login", "x", "--t3")
	if rc != 1 || !strings.Contains(errOut, "T3 Code isn't ready") {
		t.Fatalf("rc=%d err=%q", rc, errOut)
	}
	// --agy is remembered; list and status show where the account is signed in.
	rc, _, errOut = runCmd(env, "", false, "g", "login", "work", "--agy")
	if rc != 0 {
		t.Fatalf("rc=%d err=%q", rc, errOut)
	}
	if got := config.AntigravityTargets(env.Root); len(got) != 1 || got[0] != "agy" {
		t.Fatalf("remembered = %v", got)
	}
	_, out, _ = runCmd(env, "", false, "g", "list", "--no-usage")
	if !strings.Contains(out, "(agy)") {
		t.Fatalf("list = %q", out)
	}
	_, out, _ = runCmd(env, "", false, "g", "status")
	if !strings.Contains(out, "live on agy") {
		t.Fatalf("status = %q", out)
	}
}

func TestStartupSealsPlainSavedLogins(t *testing.T) {
	env, _ := setupCLIEnv(t, nil)
	path := filepath.Join(env.Root, "codex", "accounts", "1", "auth.json")
	if err := store.WriteJSONAtomic(path, map[string]any{"tokens": map[string]any{"refresh_token": "rt-legacy-plain"}}, 0o600, false); err != nil {
		t.Fatal(err)
	}
	// Help prints text only and leaves the files alone.
	runCmd(env, "", false, "help")
	if raw, _ := os.ReadFile(path); !strings.Contains(string(raw), "rt-legacy-plain") {
		t.Fatal("help must not touch saved logins")
	}
	if rc, _, errOut := runCmd(env, "", false, "status"); rc != 0 {
		t.Fatalf("status: %q", errOut)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "rt-legacy-plain") || !strings.HasPrefix(string(raw), "TORI1") {
		t.Fatalf("saved login is still plain text: %q", raw)
	}
}

func TestParseTargetFlagsTarget(t *testing.T) {
	rest, ids, _ := parseTargetFlags([]string{"work", "--target", "agy,Paseo", "--target=t3", "--target=t3:Main", "--target", "custom:box"})
	if strings.Join(rest, ",") != "work" {
		t.Fatalf("rest = %v", rest)
	}
	if want := "agy,custom:paseo,t3:*,t3:Main,custom:box"; strings.Join(ids, ",") != want {
		t.Fatalf("ids = %v, want %s", ids, want)
	}
}

func TestTargetCommand(t *testing.T) {
	env, _ := setupCLIEnv(t, nil)
	tok := filepath.Join(t.TempDir(), "tok")
	rc, out, errOut := runCmd(env, "", false, "g", "target", "add", "box", "--file", tok, "--label=My Box", "--process", "boxapp")
	if rc != 0 || !strings.Contains(out, "Added target box: "+tok) {
		t.Fatalf("add rc=%d out=%q err=%q", rc, out, errOut)
	}
	if rc, _, errOut := runCmd(env, "", false, "g", "target", "add", "x", "--file", "a", "--dir", "b"); rc == 0 || !strings.Contains(errOut, "exactly one") {
		t.Fatalf("two locations rc=%d err=%q", rc, errOut)
	}
	if rc, _, errOut := runCmd(env, "", false, "g", "target", "add", "x", "--bogus", "1"); rc == 0 || !strings.Contains(errOut, "unknown option") {
		t.Fatalf("bogus rc=%d err=%q", rc, errOut)
	}
	rc, out, _ = runCmd(env, "", false, "g", "target", "list")
	if rc != 0 || !strings.Contains(out, "box") || !strings.Contains(out, "custom") || !strings.Contains(out, tok) {
		t.Fatalf("list rc=%d out=%q", rc, out)
	}
	rc, out, _ = runCmd(env, "", false, "g", "targets", "list", "--json")
	if rc != 0 || !strings.Contains(out, `"id": "custom:box"`) || !strings.Contains(out, `"name": "My Box"`) {
		t.Fatalf("json rc=%d out=%q", rc, out)
	}
	rc, out, _ = runCmd(env, "", false, "g", "target", "help")
	if rc != 0 || !strings.Contains(out, "--app-data-dir") {
		t.Fatalf("help rc=%d out=%q", rc, out)
	}
	rc, out, _ = runCmd(env, "", false, "g", "target", "rm", "box")
	if rc != 0 || !strings.Contains(out, "Removed target box") {
		t.Fatalf("rm rc=%d out=%q", rc, out)
	}
	if rc, _, _ := runCmd(env, "", false, "g", "target", "rm", "box"); rc == 0 {
		t.Fatal("second rm should fail")
	}
}

// --target without a name must fail, not fall back to the default targets or be
// read as an account.
func TestTargetFlagNeedsName(t *testing.T) {
	for _, args := range [][]string{
		{"work", "--target"},
		{"--target", "--yes", "work"},
		{"work", "--target="},
		{"work", "--target", ""},
		{"work", "--target=,"},
	} {
		if _, ids, err := parseTargetFlags(args); err == nil {
			t.Errorf("parseTargetFlags(%q) = %q, want an error", args, ids)
		}
	}

	env, _ := setupCLIEnv(t, nil)
	if rc, out, errOut := runCmd(env, "", false, "g", "help", "--target"); rc != 0 || !strings.Contains(out, "usage: tori g") {
		t.Errorf("help: rc=%d stderr=%q", rc, errOut)
	}
	rc, _, errOut := runCmd(env, "", false, "g", "switch", "--target")
	if rc != 1 || !strings.Contains(errOut, "--target needs a name") {
		t.Errorf("rc=%d stderr=%q", rc, errOut)
	}
}

// TestAgyBilling exercises both directions without a live login or API key.
func TestAgyBilling(t *testing.T) {
	env, vars := setupCLIEnv(t, nil)
	path := filepath.Join(env.Home, ".gemini", "antigravity-cli", "settings.json")
	if rc, _, _ := runCmd(env, "", false, "agy", "billing", "api"); rc == 0 {
		t.Fatal("accepted missing key")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("unexpected settings file: %v", err)
	}
	vars["GEMINI_API_KEY"] = "test-only-value"
	if err := store.WriteBytesAtomic(path, []byte(`{"other":9007199254740993}`), 0600, false); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"api", "subscription"} {
		if rc, out, stderr := runCmd(env, "", false, "agy", "billing", mode); rc != 0 || strings.Contains(out+stderr, vars["GEMINI_API_KEY"]) {
			t.Fatalf("failed to safely select %s", mode)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var settings map[string]json.RawMessage
		if json.Unmarshal(data, &settings) != nil || string(settings["other"]) != "9007199254740993" || strings.Contains(string(data), vars["GEMINI_API_KEY"]) {
			t.Fatal("unexpected settings")
		}
		if mode == "api" && string(settings["modelProvider"]) != `"gemini"` || mode == "subscription" && settings["modelProvider"] != nil {
			t.Fatalf("incorrect provider for %s", mode)
		}
	}
}

// TestAPIKeyCommands checks the same add, list and explicit switch flow for all tools.
func TestAPIKeyCommands(t *testing.T) {
	for _, tool := range []string{"claude", "codex", "agy"} {
		t.Run(tool, func(t *testing.T) {
			env, vars := setupCLIEnv(t, nil)
			env.DisableNetwork = true
			vars["TORI_AGY_BIN"] = filepath.Join(env.Home, "agy")
			if err := os.WriteFile(vars["TORI_AGY_BIN"], []byte("stub"), 0700); err != nil {
				t.Fatal(err)
			}
			const secret = "test-key-never-print"
			if rc, out, stderr := runCmd(env, "", false, tool, "add", "--api-key="+secret); rc == 0 || strings.Contains(out+stderr, secret) {
				t.Fatal("inline key must be rejected without echoing it")
			}
			for _, args := range [][]string{{tool, "add", "--api-key"}, {tool, "list", "--json"}, {tool, "switch", "1"}} {
				rc, out, stderr := runCmd(env, secret+"\n", false, args...)
				if rc != 0 || strings.Contains(out+stderr, secret) {
					t.Fatalf("failed or exposed key for %v", args)
				}
				if args[1] == "list" {
					var result provider.JSONList
					if err := json.Unmarshal([]byte(out), &result); err != nil || len(result.Accounts) != 1 || result.Accounts[0].Plan == nil || result.Accounts[0].Plan.Label != "API" || result.Accounts[0].Active {
						t.Fatal("missing API key row")
					}
				}
			}
			rc, out, _ := runCmd(env, "", false, tool, "list", "--json")
			var result provider.JSONList
			if rc != 0 || json.Unmarshal([]byte(out), &result) != nil || len(result.Accounts) != 1 || !result.Accounts[0].Active {
				t.Fatal("key row not active")
			}
			env.ProcEnviron = func() []string {
				return []string{"PATH=/usr/bin", "ANTHROPIC_API_KEY=from-shell", "OPENAI_API_KEY=from-shell", "GEMINI_API_KEY=from-shell"}
			}
			called := false
			env.RunCommand = func(cmd *exec.Cmd) error {
				called = true
				if strings.Contains(strings.Join(cmd.Args, " "), secret) {
					t.Fatal("key exposed on command line")
				}
				want := map[string]string{"claude": "ANTHROPIC_API_KEY", "agy": "GEMINI_API_KEY"}[tool]
				found := false
				for _, entry := range cmd.Env {
					if entry == map[string]string{"claude": "ANTHROPIC_API_KEY", "agy": "GEMINI_API_KEY", "codex": "OPENAI_API_KEY"}[tool]+"=from-shell" {
						t.Fatal("inherited key can shadow the selected key")
					}
					if strings.Contains(entry, secret) {
						if found || want == "" || entry != want+"="+secret {
							t.Fatal("key in unexpected environment variable")
						}
						found = true
					}
				}
				if found != (want != "") {
					t.Fatal("wrong launch authentication")
				}
				return nil
			}
			if rc, _, _ := runCmd(env, "", false, tool, "run"); rc != 0 || !called {
				t.Fatal("launch failed")
			}
			if rc, _, _ := runCmd(env, "", false, tool, "remove", "1", "--yes"); rc != 0 {
				t.Fatal("remove failed")
			}
			if rc, out, _ := runCmd(env, "", false, tool, "list", "--json"); rc != 0 || json.Unmarshal([]byte(out), &result) != nil || len(result.Accounts) != 0 {
				t.Fatal("removed key still listed")
			}
		})
	}
}

func TestMultiAPIKeyCLIWorkflow(t *testing.T) {
	for _, tool := range []string{"claude", "agy"} {
		t.Run(tool, func(t *testing.T) {
			env, vars := setupCLIEnv(t, nil)
			env.DisableNetwork = true
			vars["TORI_AGY_BIN"] = filepath.Join(env.Home, "agy")
			if err := os.WriteFile(vars["TORI_AGY_BIN"], []byte("stub"), 0700); err != nil {
				t.Fatal(err)
			}
			const first = "first-secret-fixture"
			const second = "second-secret-fixture"
			if rc, _, _ := runCmd(env, first+"\n", false, tool, "add", "--api-key"); rc != 0 {
				t.Fatal("add first key failed")
			}
			if rc, _, _ := runCmd(env, second+"\n", false, tool, "add", "--api-key"); rc != 0 {
				t.Fatal("add second key failed")
			}
			if rc, _, _ := runCmd(env, "", false, tool, "alias", "1", "personal"); rc != 0 {
				t.Fatal("alias first key failed")
			}
			if rc, _, _ := runCmd(env, "", false, tool, "alias", "2", "work"); rc != 0 {
				t.Fatal("alias second key failed")
			}
			if rc, _, _ := runCmd(env, "", false, tool, "switch", "work"); rc != 0 {
				t.Fatal("switch by alias failed")
			}
			var gotVal string
			env.RunCommand = func(cmd *exec.Cmd) error {
				wantVar := map[string]string{"claude": "ANTHROPIC_API_KEY", "agy": "GEMINI_API_KEY"}[tool]
				for _, kv := range cmd.Env {
					if v, ok := strings.CutPrefix(kv, wantVar+"="); ok {
						gotVal = v
					}
				}
				return nil
			}
			if rc, _, _ := runCmd(env, "", false, tool, "run"); rc != 0 || gotVal != second {
				t.Fatalf("expected second key injected, got rc=%d match=%v", rc, gotVal == second)
			}
			if rc, _, _ := runCmd(env, "", false, tool, "remove", "personal", "--yes"); rc != 0 {
				t.Fatal("remove by alias failed")
			}
			var result provider.JSONList
			if rc, out, _ := runCmd(env, "", false, tool, "list", "--json"); rc != 0 || json.Unmarshal([]byte(out), &result) != nil || len(result.Accounts) != 1 || !result.Accounts[0].Active || result.Accounts[0].Alias == nil || *result.Accounts[0].Alias != "work" {
				t.Fatalf("expected remaining active work key, got %s", out)
			}
		})
	}
}
