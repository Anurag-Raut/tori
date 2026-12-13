package tui

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Anurag-Raut/tori/internal/provider"
	"github.com/Anurag-Raut/tori/internal/store"
)

// signInModel returns a model with agy installed whose sign-ins run in-process.
func signInModel(t *testing.T, accounts ...string) (Model, *provider.Env, *[][]string, *error) {
	t.Helper()
	withASCIIProfile(t)
	env, envMap := setupTestEnv(t, nil)
	env.DisableNetwork = true
	bin := env.Home + "/agy"
	if err := store.WriteBytesAtomic(bin, []byte("stub"), 0o700, false); err != nil {
		t.Fatal(err)
	}
	envMap["TORI_AGY_BIN"] = bin
	ran := &[][]string{}
	runErr := new(error)
	// A sign-in leaves a new login in agy's token file; a sign-out removes it.
	signInCount := 0
	agySignInAs = ""
	live := filepath.Join(env.Home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	env.RunCommand = func(cmd *exec.Cmd) error {
		*ran = append(*ran, cmd.Args)
		if *runErr == nil && slices.Contains(cmd.Args, "/logout") {
			_ = os.Remove(live)
		} else if *runErr == nil && slices.Contains(cmd.Args, "--login") {
			signInCount++
			who := agySignInAs
			if who == "" {
				who = fmt.Sprintf("signin%d", signInCount)
			}
			writeAgyLogin(t, env, who)
		}
		return *runErr
	}
	for _, name := range accounts {
		writeAgyLogin(t, env, name)
		if _, err := (&provider.Antigravity{}).Add(env, []string{name}); err != nil {
			t.Fatal(err)
		}
	}
	m := NewModel(env)
	m.execTerminal = func(c tea.ExecCommand, fn tea.ExecCallback) tea.Cmd {
		return func() tea.Msg { return fn(c.Run()) }
	}
	return m, env, ran, runErr
}

// agySignInAs names the account the next fake agy sign-in signs in to.
var agySignInAs string

// writeAgyLogin makes name the account agy is signed in to.
func writeAgyLogin(t *testing.T, env *provider.Env, name string) {
	t.Helper()
	raw := fmt.Sprintf(`{"token":{"refresh_token":"rt-%s","access_token":"at"},"id_token_email":"%s@example.com"}`, name, name)
	if err := store.WriteBytesAtomic(filepath.Join(env.Home, ".gemini", "antigravity-cli", "antigravity-oauth-token"), []byte(raw), 0o600, false); err != nil {
		t.Fatal(err)
	}
}

func press(t *testing.T, m Model, k tea.KeyMsg) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(k)
	return next.(Model), cmd
}

func agyAccounts(t *testing.T, env *provider.Env) []provider.AccountEntry {
	t.Helper()
	entries, _, err := provider.Entries(env, &provider.Antigravity{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	return entries
}

func TestAddSignInProviderNeedsNameThenSignsIn(t *testing.T) {
	m, env, ran, _ := signInModel(t)
	m, _ = m.openSignIn(&provider.Antigravity{})

	m, cmd := press(t, m, keyType(tea.KeyEnter))
	if cmd != nil || m.dlg.kind != dialogAddName || !m.dlg.needName {
		t.Fatalf("empty name must keep the dialog open: kind=%v", m.dlg.kind)
	}
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("work")})
	m, _ = press(t, m, keyType(tea.KeyEnter))
	m, cmd = confirmTargets(t, m)
	m = drainAuth(t, m, cmd)
	if len(*ran) != 1 || strings.Join((*ran)[0][1:], " ") != "acp --login" {
		t.Fatalf("ran %q", *ran)
	}
	got := agyAccounts(t, env)
	if len(got) != 1 || got[0].Email != "signin1@example.com" || got[0].Alias == nil || *got[0].Alias != "work" || !got[0].Active {
		t.Fatalf("accounts = %+v", got)
	}
}

func TestSwitchSignInProviderChangesOnlyOnSuccess(t *testing.T) {
	m, env, ran, runErr := signInModel(t, "work")
	// An account saved by an older version has a name and no login, so switching signs in.
	dir := store.SlotDir(env.Root, "antigravity", 2)
	if err := store.WriteJSONAtomic(filepath.Join(dir, "meta.json"), store.Meta{Alias: "ghost"}, 0o600, false); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteJSONAtomic(filepath.Join(dir, "account.json"), map[string]any{}, 0o600, false); err != nil {
		t.Fatal(err)
	}
	m.loadLocalData()
	m.reconcileSelection()
	var target flatRow
	for _, r := range m.rows() {
		if r.provider.Key() == "antigravity" && r.account != nil && r.account.Number == 2 {
			target = r
		}
	}
	if target.account == nil {
		t.Fatal("expected the ghost account")
	}
	before := agyAccounts(t, env)

	*runErr = errors.New("exit status 1")
	m, _ = m.activateRow(target)
	m, cmd := confirmTargets(t, m)
	m = drainAuth(t, m, cmd)
	if m.headerMsg.kind != msgError || !strings.Contains(m.headerMsg.text, "didn't finish") {
		t.Fatalf("header = %+v", m.headerMsg)
	}
	for i, a := range agyAccounts(t, env) {
		if a.Active != before[i].Active {
			t.Fatalf("failed sign-in changed the live account: %+v", a)
		}
	}
	if len(*ran) != 1 {
		t.Fatalf("ran %q", *ran)
	}
}

func TestSwitchToSavedLoginStartsNoSignIn(t *testing.T) {
	m, env, ran, _ := signInModel(t, "work", "personal")
	m, _ = m.activateRow(agyRow(t, m, false))
	m, cmd := confirmTargets(t, m)
	m, opened := drainAuthTracking(t, m, cmd)
	if len(*ran) != 0 {
		t.Fatalf("a saved login must not sign in: %q", *ran)
	}
	if opened || m.dlg.kind != dialogNone || m.auth != nil {
		t.Fatalf("a saved-login switch must not open the sign-in dialog (kind=%v)", m.dlg.kind)
	}
	if m.headerMsg.kind != msgSuccess || !strings.Contains(m.headerMsg.text, "Switched to work@example.com") {
		t.Fatalf("header = %+v", m.headerMsg)
	}
	for _, a := range agyAccounts(t, env) {
		if a.Active != (a.Email == "work@example.com") {
			t.Fatalf("expected work to be live: %+v", a)
		}
	}
	_ = m
}

func TestRotateAllSkipsSignInProvider(t *testing.T) {
	m, _, ran, _ := signInModel(t, "work", "personal")
	msg := rotateAllCmd(m.env, m.providers)().(actionDoneMsg)
	if len(*ran) != 0 || msg.ok || !strings.Contains(msg.text, "isn't rotated") {
		t.Fatalf("rotate: ran=%q msg=%+v", *ran, msg)
	}
}

func TestRemoveSignInAccountOnlyForgetsName(t *testing.T) {
	m, _, _, _ := signInModel(t, "work")
	m = m.openRemoveDialog(&provider.Antigravity{}, m.data["antigravity"][0])
	var ids []string
	for _, c := range m.dialogChoices() {
		ids = append(ids, c.id)
	}
	if strings.Join(ids, ",") != "cancel,remove" || m.dlg.cursor != 0 {
		t.Fatalf("choices = %v cursor=%d", ids, m.dlg.cursor)
	}
}

func TestAddCanOnlySaveName(t *testing.T) {
	m, env, ran, _ := signInModel(t)
	m, _ = m.openSignIn(&provider.Antigravity{})
	// j and k are part of the name; only the arrows move between choices.
	writeAgyLogin(t, env, "jkacct")
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("jk")})
	m, _ = press(t, m, keyType(tea.KeyDown))
	m, cmd := press(t, m, keyType(tea.KeyEnter))
	m, _ = execCmd(m, cmd)
	if len(*ran) != 0 {
		t.Fatalf("saving a name must not run agy: %q", *ran)
	}
	got := agyAccounts(t, env)
	if len(got) != 1 || got[0].Email != "jkacct@example.com" || got[0].Alias == nil || *got[0].Alias != "jk" || !got[0].Active {
		t.Fatalf("accounts = %+v", got)
	}
}

func TestMissingAgyOffersInstallThenContinues(t *testing.T) {
	m, env, ran, _ := signInModel(t)
	bin := env.Getenv("TORI_AGY_BIN")
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	m.env.RunCommand = func(cmd *exec.Cmd) error {
		*ran = append(*ran, cmd.Args)
		return store.WriteBytesAtomic(bin, []byte("stub"), 0o700, false)
	}

	m, _ = m.openSignIn(&provider.Antigravity{})
	if m.dlg.kind != dialogInstall || m.dlg.cursor != 0 {
		t.Fatalf("expected the install question, kind=%v", m.dlg.kind)
	}
	m, _ = press(t, m, keyType(tea.KeyEsc))
	if m.dlg.kind != dialogNone || len(*ran) != 0 {
		t.Fatalf("esc must not install: ran=%q", *ran)
	}

	m, _ = m.openSignIn(&provider.Antigravity{})
	m, cmd := press(t, m, keyType(tea.KeyEnter))
	if cmd == nil {
		t.Fatal("expected the installer to start")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	if len(*ran) != 1 || !strings.Contains(strings.Join((*ran)[0], " "), "antigravity.google/cli/install.sh") {
		t.Fatalf("ran %q", *ran)
	}
	if m.dlg.kind != dialogAddName {
		t.Fatalf("expected the name prompt after installing, kind=%v", m.dlg.kind)
	}
}

func TestFailedInstallWaitsAndStops(t *testing.T) {
	m, env, _, runErr := signInModel(t)
	if err := os.Remove(env.Getenv("TORI_AGY_BIN")); err != nil {
		t.Fatal(err)
	}
	*runErr = errors.New("exit status 1")
	var out strings.Builder
	m.execTerminal = func(c tea.ExecCommand, fn tea.ExecCallback) tea.Cmd {
		c.SetStdin(strings.NewReader("\n"))
		c.SetStdout(&out)
		return func() tea.Msg { return fn(c.Run()) }
	}
	m, _ = m.openSignIn(&provider.Antigravity{})
	m, cmd := press(t, m, keyType(tea.KeyEnter))
	next, _ := m.Update(cmd())
	m = next.(Model)
	if !strings.Contains(out.String(), "Press Enter to return to Tori.") {
		t.Fatalf("output = %q", out.String())
	}
	if m.dlg.kind != dialogNone || m.headerMsg.kind != msgError || !strings.Contains(m.headerMsg.text, "installer failed") {
		t.Fatalf("kind=%v header=%+v", m.dlg.kind, m.headerMsg)
	}
}

func TestSwitchWithoutAgyInstallsThenSignsIn(t *testing.T) {
	m, env, ran, _ := signInModel(t, "work", "personal")
	bin := env.Getenv("TORI_AGY_BIN")
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	m.env.RunCommand = func(cmd *exec.Cmd) error {
		*ran = append(*ran, cmd.Args)
		return store.WriteBytesAtomic(bin, []byte("stub"), 0o700, false)
	}
	m, _ = m.activateRow(agyRow(t, m, false))
	if m.dlg.kind != dialogInstall {
		t.Fatalf("expected the install question, kind=%v", m.dlg.kind)
	}
	m, cmd := press(t, m, keyType(tea.KeyEnter))
	next, _ := m.Update(cmd())
	m, cmd = confirmTargets(t, next.(Model))
	m = drainAuth(t, m, cmd)
	if len(*ran) != 1 {
		t.Fatalf("only the installer should run, ran %q", *ran)
	}
	for _, a := range agyAccounts(t, env) {
		if a.Active != (a.Email == "work@example.com") {
			t.Fatalf("expected work to be marked: %+v", a)
		}
	}
}

func TestSignedInAccountCanSignInAgainOrOut(t *testing.T) {
	for _, tc := range []struct {
		downs       int
		args        string
		stillActive bool
	}{
		{0, "acp --login", true},
		{1, "-i /logout", false},
	} {
		m, env, ran, _ := signInModel(t, "work")
		agySignInAs = "work"
		m, _ = m.activateRow(agyRow(t, m, true))
		if m.dlg.kind != dialogAccount {
			t.Fatalf("expected the account dialog, kind=%v", m.dlg.kind)
		}
		for range tc.downs {
			m, _ = press(t, m, keyType(tea.KeyDown))
		}
		m, _ = press(t, m, keyType(tea.KeyEnter))
		m, cmd := confirmTargets(t, m)
		if tc.downs == 0 {
			m = drainAuth(t, m, cmd)
		} else {
			m, _ = execCmd(m, cmd)
		}
		if len(*ran) != 1 || strings.Join((*ran)[0][1:], " ") != tc.args {
			t.Fatalf("ran %q, want %q", *ran, tc.args)
		}
		if got := agyAccounts(t, env); got[0].Active != tc.stillActive {
			t.Fatalf("after %q: %+v", tc.args, got)
		}
	}
}

func TestOldTokensCanBeDeletedFromPicker(t *testing.T) {
	env, _ := setupTestEnv(t, nil)
	env.DisableNetwork = true
	token := filepath.Join(store.SlotDir(env.Root, "antigravity", 1), "auth.json")
	if err := store.WriteJSONAtomic(token, map[string]any{"refreshToken": "rt"}, 0o600, false); err != nil {
		t.Fatal(err)
	}
	m := NewModel(env)
	if m.headerMsg.kind != msgWarning || !strings.Contains(m.headerMsg.text, "press x") {
		t.Fatalf("header = %+v", m.headerMsg)
	}
	if footer, _ := m.renderFooter(); !strings.Contains(footer, "old tokens") {
		t.Fatalf("footer = %q", footer)
	}
	x := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("x")}

	// Keeping is the default.
	m, _ = press(t, m, x)
	m, _ = press(t, m, keyType(tea.KeyEnter))
	if _, err := os.Stat(token); err != nil || m.dlg.kind != dialogNone {
		t.Fatalf("default choice must keep the file: %v", err)
	}

	m, _ = press(t, m, x)
	m, _ = press(t, m, keyType(tea.KeyDown))
	m, cmd := press(t, m, keyType(tea.KeyEnter))
	m, _ = execCmd(m, cmd)
	if _, err := os.Stat(token); !os.IsNotExist(err) {
		t.Fatalf("token still there: %v", err)
	}
	if footer, _ := m.renderFooter(); strings.Contains(footer, "old tokens") {
		t.Fatalf("footer = %q", footer)
	}
	if got := agyAccounts(t, env); len(got) != 1 {
		t.Fatalf("the account name must stay: %+v", got)
	}
}

func agyRow(t *testing.T, m Model, active bool) flatRow {
	t.Helper()
	for _, r := range m.rows() {
		if r.provider.Key() == "antigravity" && r.account != nil && r.account.Active == active {
			return r
		}
	}
	t.Fatalf("no Antigravity row with active=%v", active)
	return flatRow{}
}

// withT3Target adds a T3 Code Antigravity instance to the model's env. Its
// runtime is a stub that is never started in these tests.
// withT3CLITarget adds a T3 Code instance on the agy CLI runtime (T3 Code
// 0.1.11 and later), whose login is antigravity-oauth-token.
func withT3CLITarget(t *testing.T, m Model) Model {
	t.Helper()
	m = withT3Script(t, m, "stub", nil)
	agy := filepath.Join(t.TempDir(), "agy")
	if err := store.WriteBytesAtomic(agy, []byte("stub"), 0o700, false); err != nil {
		t.Fatal(err)
	}
	base := m.env.Environ("T3CODE_HOME")
	settings := map[string]any{"providerInstances": map[string]any{
		"antigravity": map[string]any{"driver": "antigravity", "enabled": true, "config": map[string]any{"binaryPath": agy}},
	}}
	if err := store.WriteJSONAtomic(filepath.Join(base, "userdata", "settings.json"), settings, 0o600, false); err != nil {
		t.Fatal(err)
	}
	return m
}

func withT3Target(t *testing.T, m Model) Model {
	t.Helper()
	return withT3Script(t, m, "stub", nil)
}

// withT3Script adds a T3 Code instance whose runtime is script, and overrides
// the given environment variables.
func withT3Script(t *testing.T, m Model, script string, vars map[string]string) Model {
	t.Helper()
	envMap := map[string]string{}
	for k, v := range vars {
		envMap[k] = v
	}
	old := m.env.Environ
	m.env.Environ = func(k string) string {
		if v, ok := envMap[k]; ok {
			return v
		}
		return old(k)
	}
	base := filepath.Join(t.TempDir(), "t3")
	envMap["T3CODE_HOME"] = base
	// An old-runtime layout: the ACP server with its harness beside it.
	stub := filepath.Join(t.TempDir(), "agy_acp_server.par")
	if err := store.WriteBytesAtomic(stub, []byte(script), 0o700, false); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteBytesAtomic(filepath.Join(filepath.Dir(stub), "localharness_external"), []byte("x"), 0o700, false); err != nil {
		t.Fatal(err)
	}
	settings := map[string]any{"providerInstances": map[string]any{
		"antigravity": map[string]any{"driver": "antigravity", "enabled": true, "config": map[string]any{"binaryPath": stub}},
	}}
	if err := store.WriteJSONAtomic(filepath.Join(base, "userdata", "settings.json"), settings, 0o600, false); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSwitchAsksWhichTargetsAndRemembers(t *testing.T) {
	m, _, ran, _ := signInModel(t, "work", "personal")
	m = withT3Target(t, m)

	m, _ = m.activateRow(agyRow(t, m, false))
	if m.dlg.kind != dialogTargets {
		t.Fatalf("expected the checklist, kind=%v", m.dlg.kind)
	}
	if !strings.HasPrefix(m.dlg.title, "Switch Antigravity to ") {
		t.Fatalf("title = %q", m.dlg.title)
	}
	view := m.View()
	for _, want := range []string{"[x] Antigravity CLI & App", "(agy)", "[x] T3 Code", "restart or start a new chat after", "space toggle", "esc cancel"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in\n%s", want, view)
		}
	}
	// Unchecking everything keeps the dialog open with a warning.
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	m, _ = press(t, m, keyType(tea.KeyDown))
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	m, cmd := press(t, m, keyType(tea.KeyEnter))
	if cmd != nil || m.dlg.kind != dialogTargets || !m.dlg.needTarget || !strings.Contains(m.View(), "Pick at least one") {
		t.Fatalf("nothing checked must not start: kind=%v", m.dlg.kind)
	}
	// Check agy only and start.
	m, _ = press(t, m, keyType(tea.KeyUp))
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	m, cmd = press(t, m, keyType(tea.KeyEnter))
	if m.dlg.kind != dialogNone || cmd == nil {
		t.Fatalf("expected the sign-in to start, kind=%v", m.dlg.kind)
	}
	m = drainAuth(t, m, cmd)
	if len(*ran) != 0 {
		t.Fatalf("a saved login must not sign in: %q", *ran)
	}
	// The choice is remembered: next time only agy is pre-checked.
	m, _ = m.activateRow(agyRow(t, m, false))
	if m.dlg.kind != dialogTargets || !m.dlg.checked[0] || m.dlg.checked[1] {
		t.Fatalf("remembered selection not used: kind=%v checked=%v", m.dlg.kind, m.dlg.checked)
	}
	// Esc cancels without signing in.
	m, _ = press(t, m, keyType(tea.KeyEsc))
	if m.dlg.kind != dialogNone || len(*ran) != 0 {
		t.Fatalf("esc: kind=%v ran=%d", m.dlg.kind, len(*ran))
	}
}

func TestMissingTargetIsShownDisabled(t *testing.T) {
	m, _, ran, _ := signInModel(t, "work", "personal")
	m, cmd := m.activateRow(agyRow(t, m, false))
	if m.dlg.kind != dialogTargets || cmd != nil {
		t.Fatalf("the checklist must show T3 Code too, kind=%v", m.dlg.kind)
	}
	if len(m.dlg.targets) != 2 || m.dlg.targets[1].Unavailable == "" {
		t.Fatalf("targets = %+v", m.dlg.targets)
	}
	if m.dlg.cursor != 0 || !m.dlg.checked[0] || m.dlg.checked[1] {
		t.Fatalf("cursor=%d checked=%v", m.dlg.cursor, m.dlg.checked)
	}
	view := m.View()
	for _, want := range []string{"[x] Antigravity CLI & App", "[ ] T3 Code", "not installed"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in\n%s", want, view)
		}
	}
	hint := "Not installed - enable Antigravity in T3 Code settings."
	// Space and Enter on the missing target explain instead of toggling.
	m, _ = press(t, m, keyType(tea.KeyDown))
	for _, k := range []tea.KeyMsg{{Type: tea.KeySpace, Runes: []rune(" ")}, keyType(tea.KeyEnter)} {
		m, cmd = press(t, m, k)
		if cmd != nil || m.dlg.kind != dialogTargets || m.dlg.checked[1] || m.dlg.targetNotice != hint {
			t.Fatalf("%v: kind=%v checked=%v notice=%q", k, m.dlg.kind, m.dlg.checked, m.dlg.targetNotice)
		}
		if !strings.Contains(m.View(), "enable Antigravity in T3 Code") {
			t.Fatalf("notice not shown:\n%s", m.View())
		}
	}
	// Moving clears it; a click on the missing target shows it again.
	m, _ = press(t, m, keyType(tea.KeyUp))
	if m.dlg.targetNotice != "" {
		t.Fatalf("notice = %q", m.dlg.targetNotice)
	}
	_, hits, _ := m.buildDialog()
	var hit dialogHit
	for _, h := range hits {
		if h.id == "target:"+provider.TargetT3All {
			hit = h
		}
	}
	next, _ := m.Update(tea.MouseMsg{X: hit.x0 + 1, Y: hit.y, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m = next.(Model)
	if m.dlg.kind != dialogTargets || m.dlg.checked[1] || m.dlg.targetNotice != hint {
		t.Fatalf("click: kind=%v checked=%v notice=%q", m.dlg.kind, m.dlg.checked, m.dlg.targetNotice)
	}
	// Enter on agy goes.
	m, _ = press(t, m, keyType(tea.KeyUp))
	m, cmd = press(t, m, keyType(tea.KeyEnter))
	if m.dlg.kind != dialogNone || cmd == nil {
		t.Fatalf("kind=%v", m.dlg.kind)
	}
	m = drainAuth(t, m, cmd)
	if len(*ran) != 0 || m.headerMsg.kind != msgSuccess {
		t.Fatalf("ran %q header=%+v", *ran, m.headerMsg)
	}
}

func TestSignOutShowsChecklistWithTwoTargets(t *testing.T) {
	m, _, _, _ := signInModel(t, "work")
	m = withT3Target(t, m)
	m, _ = m.activateRow(agyRow(t, m, true))
	m, _ = press(t, m, keyType(tea.KeyDown))
	m, _ = press(t, m, keyType(tea.KeyEnter))
	if m.dlg.kind != dialogTargets || m.dlg.title != "Sign out of Antigravity" {
		t.Fatalf("kind=%v title=%q", m.dlg.kind, m.dlg.title)
	}
}

func TestNothingInstalledOffersInstallWithT3Hint(t *testing.T) {
	m, env, _, _ := signInModel(t, "work", "personal")
	if err := os.Remove(env.Getenv("TORI_AGY_BIN")); err != nil {
		t.Fatal(err)
	}
	m, _ = m.activateRow(agyRow(t, m, false))
	if m.dlg.kind != dialogInstall {
		t.Fatalf("kind=%v", m.dlg.kind)
	}
	view := m.View()
	for _, want := range []string{"No Antigravity app found", "Install the Antigravity CLI (agy) now?", "also covers the Antigravity App", "Using T3 Code?", "Install", "Cancel"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in\n%s", want, view)
		}
	}
	// Cancel installs nothing.
	m, _ = press(t, m, keyType(tea.KeyDown))
	m, cmd := press(t, m, keyType(tea.KeyEnter))
	if m.dlg.kind != dialogNone || cmd != nil {
		t.Fatalf("cancel: kind=%v", m.dlg.kind)
	}
	// The add flow offers it too.
	m, _ = m.openSignIn(&provider.Antigravity{})
	if m.dlg.kind != dialogInstall {
		t.Fatalf("add: kind=%v", m.dlg.kind)
	}
}

// confirmTargets checks the target checklist is open and presses Enter.
func confirmTargets(t *testing.T, m Model) (Model, tea.Cmd) {
	t.Helper()
	if m.dlg.kind != dialogTargets {
		t.Fatalf("expected the target checklist, kind=%v", m.dlg.kind)
	}
	m, cmd := press(t, m, keyType(tea.KeyEnter))
	if m.dlg.kind != dialogNone || cmd == nil {
		t.Fatalf("expected the action to start, kind=%v notice=%q", m.dlg.kind, m.dlg.targetNotice)
	}
	return m, cmd
}

// drainAuth runs cmd, then applies the background sign-in's messages until it
// finishes or waits for the user.
func drainAuth(t *testing.T, m Model, cmd tea.Cmd) Model {
	t.Helper()
	m, _ = drainAuthTracking(t, m, cmd)
	return m
}

// drainAuthTracking is drainAuth that also reports whether the sign-in dialog opened.
func drainAuthTracking(t *testing.T, m Model, cmd tea.Cmd) (Model, bool) {
	t.Helper()
	m, _ = execCmd(m, cmd)
	opened := m.dlg.kind == dialogSignIn
	for m.auth != nil {
		if m.dlg.kind == dialogSignIn && (m.dlg.signInPhase == signInNeedCode || m.dlg.signInPhase == signInBrowser) {
			return m, true
		}
		m = nextAuthMsg(t, m)
		opened = opened || m.dlg.kind == dialogSignIn
	}
	return m, opened
}

// nextAuthMsg applies one message from the running sign-in.
func nextAuthMsg(t *testing.T, m Model) Model {
	t.Helper()
	select {
	case msg := <-m.auth.events:
		next, _ := m.Update(msg)
		return next.(Model)
	case <-time.After(10 * time.Second):
		t.Fatal("the sign-in stalled")
	}
	return m
}

func typeText(t *testing.T, m Model, s string) Model {
	t.Helper()
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
	return m
}

const tuiAgyURL = "https://accounts.google.com/o/oauth2/auth?client_id=x&state=agy"
const tuiT3URL = "https://accounts.google.com/o/oauth2/v2/auth?client_id=x&state=t3"

// scriptedAuth starts an auth flow that drives the dialog like the provider
// does for agy followed by T3 Code.
func scriptedAuth(t *testing.T, m Model, gotCode *string, finish <-chan struct{}) (Model, tea.Cmd) {
	t.Helper()
	agy := provider.Target{ID: provider.TargetAgy, Name: "Antigravity CLI & App", Short: "agy"}
	t3 := provider.Target{ID: "t3:antigravity", Name: "T3 Code", Short: "T3 Code"}
	return m.startAuthFlow(&provider.Antigravity{}, "Switched to work@example.com", func(env *provider.Env) error {
		ui := env.AuthUI
		ui.Step(provider.AuthStep{Index: 1, Total: 2, Target: agy, Account: "work@example.com", NeedsCode: true})
		ui.OpenURL(tuiAgyURL, false)
		code, err := ui.ReadCode(env.Ctx)
		if err != nil {
			return provider.Fail("Sign-in cancelled.")
		}
		*gotCode = code
		ui.StepDone(agy)
		ui.Step(provider.AuthStep{Index: 2, Total: 2, Target: t3, Account: "work@example.com"})
		ui.OpenURL(tuiT3URL, true)
		select {
		case <-finish:
		case <-env.Ctx.Done():
			return provider.Fail("Sign-in cancelled.")
		}
		ui.StepDone(t3)
		return nil
	})
}

func TestSignInDialogPastesCodeThenWaitsForBrowser(t *testing.T) {
	m, _, _, _ := signInModel(t, "work")
	var browsed []string
	m.env.OpenBrowser = func(u string) error { browsed = append(browsed, u); return nil }
	var code string
	finish := make(chan struct{})
	m, cmd := scriptedAuth(t, m, &code, finish)
	m = drainAuth(t, m, cmd)

	if m.dlg.kind != dialogSignIn || m.dlg.signInPhase != signInNeedCode {
		t.Fatalf("kind=%v phase=%v", m.dlg.kind, m.dlg.signInPhase)
	}
	view := m.View()
	for _, want := range []string{"Sign in " + m.glyphs.sep + " Antigravity (1/2)", "work@example.com",
		"Open the link in your browser, then paste the code.", "client_id=x", "Code", "paste code or URL", "ctrl+o", "esc cancel"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in\n%s", want, view)
		}
	}
	// Keys type into the code box; nothing outside the dialog reacts.
	next, _ := m.Update(tea.MouseMsg{X: 0, Y: 0, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	m = next.(Model)
	if m.dlg.kind != dialogSignIn {
		t.Fatal("a click outside must not close the sign-in")
	}
	m, _ = press(t, m, keyType(tea.KeyEnter))
	if !m.dlg.needCode || !strings.Contains(m.View(), "Paste the code first.") {
		t.Fatal("an empty code must be refused")
	}
	var copied []string
	copyOK := true
	prevCopy := copyToClipboard
	copyToClipboard = func(s string) bool { copied = append(copied, s); return copyOK }
	t.Cleanup(func() { copyToClipboard = prevCopy })
	m, c := press(t, m, keyType(tea.KeyCtrlL))
	if c == nil {
		t.Fatal("ctrl+l must copy the link")
	}
	next, _ = m.Update(c())
	m = next.(Model)
	if len(copied) != 1 || copied[0] != tuiAgyURL || !strings.Contains(m.View(), "Link copied.") {
		t.Fatalf("copied %v\n%s", copied, m.View())
	}
	m, c = press(t, m, keyType(tea.KeyCtrlO))
	if c == nil {
		t.Fatal("ctrl+o must open the link")
	}
	c()
	if len(browsed) != 1 || browsed[0] != tuiAgyURL {
		t.Fatalf("browsed %v", browsed)
	}
	m = typeText(t, m, "4/0-qcode")
	m, _ = press(t, m, keyType(tea.KeyEnter))
	if m.dlg.signInPhase != signInSubmitting || !strings.Contains(m.View(), "Signing in...") {
		t.Fatalf("phase=%v\n%s", m.dlg.signInPhase, m.View())
	}

	// Step 2: T3 Code finishes in the browser.
	for m.dlg.signInPhase != signInBrowser {
		m = nextAuthMsg(t, m)
	}
	if code != "4/0-qcode" {
		t.Fatalf("code = %q", code)
	}
	view = m.View()
	for _, want := range []string{"Sign in " + m.glyphs.sep + " T3 Code (2/2)", m.glyphs.done + " Antigravity (agy) saved",
		"Finish sign-in in your browser...", "o open", "l copy link"} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in\n%s", want, view)
		}
	}
	if strings.Contains(view, "state=t3") {
		t.Fatal("the link stays hidden when the browser opened")
	}
	// When the copy can't be confirmed, the link is shown instead.
	copyOK = false
	m, c = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("l")})
	if c == nil {
		t.Fatal("l must copy the link")
	}
	next, _ = m.Update(c())
	m = next.(Model)
	if copied[len(copied)-1] != tuiT3URL || !strings.Contains(m.View(), "state=t3") || !strings.Contains(m.View(), "Couldn't confirm the copy") {
		t.Fatalf("l fallback:\n%s", m.View())
	}
	// Stray keys don't act while the sign-in runs.
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if m.dlg.kind != dialogSignIn {
		t.Fatal("q must not close the sign-in")
	}
	close(finish)
	for m.auth != nil {
		m = nextAuthMsg(t, m)
	}
	if m.dlg.kind != dialogNone || m.headerMsg.kind != msgSuccess || m.headerMsg.text != "Switched to work@example.com" {
		t.Fatalf("kind=%v header=%+v", m.dlg.kind, m.headerMsg)
	}
}

func TestSignInDialogEscCancels(t *testing.T) {
	m, _, _, _ := signInModel(t, "work")
	var code string
	finish := make(chan struct{})
	defer close(finish)
	m, cmd := scriptedAuth(t, m, &code, finish)
	m = drainAuth(t, m, cmd)
	if m.dlg.kind != dialogSignIn {
		t.Fatalf("kind=%v", m.dlg.kind)
	}
	m = typeText(t, m, "half")
	m, _ = press(t, m, keyType(tea.KeyEsc))
	if m.dlg.kind != dialogNone || m.codeInput.Focused() {
		t.Fatalf("esc: kind=%v", m.dlg.kind)
	}
	// Keys wait until the cancelled sign-in has stopped.
	m, c := press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if c != nil || m.dlg.kind != dialogNone {
		t.Fatalf("stray key acted: kind=%v", m.dlg.kind)
	}
	for m.auth != nil {
		m = nextAuthMsg(t, m)
	}
	if code != "" || m.dlg.kind != dialogNone || m.headerMsg.kind != msgError || m.headerMsg.text != "Sign-in cancelled." {
		t.Fatalf("code=%q kind=%v header=%+v", code, m.dlg.kind, m.headerMsg)
	}
}

func TestSignInDialogRealAgyThenT3(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses shell scripts")
	}
	m, env, _, _ := signInModel(t, "work")
	// An account with no saved login for either app signs in to both.
	dir := store.SlotDir(env.Root, "antigravity", 2)
	if err := store.WriteJSONAtomic(filepath.Join(dir, "meta.json"), store.Meta{Alias: "ghost"}, 0o600, false); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteJSONAtomic(filepath.Join(dir, "account.json"), map[string]any{}, 0o600, false); err != nil {
		t.Fatal(err)
	}
	scripts := t.TempDir()
	gotCode := filepath.Join(scripts, "code")
	agyLive := filepath.Join(env.Home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	agyScript := "#!/bin/sh\n" +
		"echo 'Sign in:'\n" +
		"echo '   " + tuiAgyURL + "'\n" +
		"read code || exit 1\n" +
		"printf '%s' \"$code\" > '" + gotCode + "'\n" +
		"printf '%s' '{\"token\":{\"refresh_token\":\"rt-ghost\",\"access_token\":\"at\"},\"id_token_email\":\"ghost@example.com\"}' > '" + agyLive + "'\n"
	agyBin := filepath.Join(scripts, "agy-login")
	if err := os.WriteFile(agyBin, []byte(agyScript), 0o700); err != nil {
		t.Fatal(err)
	}
	goFile := filepath.Join(scripts, "go")
	t3Script := "#!/bin/sh\n" +
		"while IFS= read -r line; do\n" +
		"  id=$(printf '%s' \"$line\" | sed -n 's/.*\"id\":\\([0-9]*\\).*/\\1/p')\n" +
		"  case \"$line\" in\n" +
		"  *'\"initialize\"'*) printf '{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{\"protocolVersion\":1,\"authMethods\":[{\"id\":\"oauth-personal\"}]}}\\n' \"$id\" ;;\n" +
		"  *'\"authenticate\"'*)\n" +
		"    echo 'Open the following link to authenticate the ACP server: " + tuiT3URL + "' >&2\n" +
		"    while [ ! -f '" + goFile + "' ]; do sleep 0.05; done\n" +
		"    mkdir -p antigravity-acp\n" +
		"    printf '%s' '{\"client_id\":\"cid\",\"client_secret\":\"cs\",\"refresh_token\":\"rt-t3-ghost\"}' > antigravity-acp/acp_token.json\n" +
		"    printf '{\"jsonrpc\":\"2.0\",\"id\":%s,\"result\":{}}\\n' \"$id\" ;;\n" +
		"  esac\n" +
		"done\n"
	m = withT3Script(t, m, t3Script, map[string]string{"TORI_AGY_BIN": agyBin})
	m.env.RunCommand = (*exec.Cmd).Run
	m.env.ProcessRunning = func(string) bool { return false }
	m.env.OpenBrowser = func(string) error { return nil }
	m.loadLocalData()
	m.reconcileSelection()

	var ghost flatRow
	for _, r := range m.rows() {
		if r.provider.Key() == "antigravity" && r.account != nil && r.account.Number == 2 {
			ghost = r
		}
	}
	m, _ = m.activateRow(ghost)
	if !m.dlg.checked[0] || !m.dlg.checked[1] {
		t.Fatalf("checked = %v", m.dlg.checked)
	}
	m, cmd := confirmTargets(t, m)
	m = drainAuth(t, m, cmd)
	if m.dlg.kind != dialogSignIn || m.dlg.signInPhase != signInNeedCode {
		t.Fatalf("kind=%v phase=%v", m.dlg.kind, m.dlg.signInPhase)
	}
	view := m.View()
	for _, want := range []string{"Antigravity (1/2)", "ghost", "Browser opened. Paste the code below."} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in\n%s", want, view)
		}
	}
	m = typeText(t, m, "good")
	m, _ = press(t, m, keyType(tea.KeyEnter))
	for m.auth != nil && m.dlg.signInPhase != signInBrowser {
		m = nextAuthMsg(t, m)
	}
	if b, _ := os.ReadFile(gotCode); string(b) != "good" {
		t.Fatalf("agy got %q", b)
	}
	view = m.View()
	for _, want := range []string{"T3 Code (2/2)", m.glyphs.done + " Antigravity (agy) saved", "Finish sign-in in your browser..."} {
		if !strings.Contains(view, want) {
			t.Fatalf("missing %q in\n%s", want, view)
		}
	}
	if err := os.WriteFile(goFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for m.auth != nil {
		m = nextAuthMsg(t, m)
	}
	if m.dlg.kind != dialogNone || m.headerMsg.kind != msgSuccess {
		t.Fatalf("kind=%v header=%+v", m.dlg.kind, m.headerMsg)
	}
	for _, a := range agyAccounts(t, env) {
		if a.Active != (a.Number == 2) {
			t.Fatalf("expected ghost to be live: %+v", a)
		}
	}
}

type tuiRoundTrip func(*http.Request) (*http.Response, error)

func (f tuiRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func tuiJSONResp(code int, body string) *http.Response {
	return &http.Response{
		StatusCode: code,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestSwitchSingleTargetMovesActiveDot(t *testing.T) {
	m, _, _, _ := signInModel(t, "work", "personal")
	m = withT3CLITarget(t, m)
	env := m.env
	// Seed saved T3 logins on both slots and set T3 live to slot 1 (work).
	g := &provider.Antigravity{}
	var t3Target provider.Target
	for _, tgt := range g.Targets(env) {
		if tgt.IsT3() {
			t3Target = tgt
		}
	}
	if t3Target.ID == "" {
		t.Fatal("missing T3 target")
	}
	t3File := filepath.Join(env.Environ("T3CODE_HOME"), "userdata", "providers", "antigravity",
		"ac0a3dfd6dddb20962cecff6ee5fe65e19d3923be20e52c5ab52ff877f7e4c32", "antigravity-acp", "antigravity-oauth-token")
	// T3 Code's login carries its own email, so Tori groups it without asking Google.
	writeT3 := func(rt string) {
		email := "work@example.com"
		if rt == "rt-t3-personal" {
			email = "personal@example.com"
		}
		raw := `{"token":{"access_token":"at","refresh_token":"` + rt + `","expiry":"2999-01-01T00:00:00Z"},"auth_method":"consumer","id_token_email":"` + email + `"}`
		if err := store.WriteBytesAtomic(t3File, []byte(raw), 0o600, false); err != nil {
			t.Fatal(err)
		}
	}
	env.HTTPClient = &http.Client{Transport: tuiRoundTrip(func(req *http.Request) (*http.Response, error) {
		t.Errorf("Antigravity must make no requests: %s", req.URL)
		return nil, errors.New("forbidden")
	})}
	env.DisableNetwork = false
	writeT3("rt-t3-work")
	if _, err := g.Add(env, nil); err != nil {
		t.Fatal(err)
	}
	writeT3("rt-t3-personal")
	if _, err := g.Add(env, nil); err != nil {
		t.Fatal(err)
	}
	// Reset both targets to slot 1 (work).
	env.Targets = nil
	if _, err := provider.Switch(env, g, "1"); err != nil {
		t.Fatal(err)
	}
	env.DisableNetwork = true
	m.loadLocalData()
	m.reconcileSelection()

	// Switch slot 2 (personal) with ONLY T3 Code checked (uncheck agy).
	m, _ = m.activateRow(agyRow(t, m, false))
	if m.dlg.kind != dialogTargets {
		t.Fatalf("expected target picker, got %v", m.dlg.kind)
	}
	// Cursor starts on agy (index 0); toggle it off so only T3 Code stays checked.
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeySpace, Runes: []rune(" ")})
	m, cmd := confirmTargets(t, m)
	m = drainAuth(t, m, cmd)
	if m.headerMsg.kind != msgSuccess {
		t.Fatalf("header=%+v", m.headerMsg)
	}
	// Active dot must move to slot 2 (personal) even though agy stayed on slot 1.
	for _, a := range agyAccounts(t, env) {
		if a.Active != (a.Number == 2) {
			t.Fatalf("expected personal active after T3-only switch: %+v", a)
		}
	}

	// Switch slot 1 (work) with the remembered T3-only selection: dot moves back to slot 1.
	m, _ = m.activateRow(agyRow(t, m, false))
	m, cmd = confirmTargets(t, m)
	m = drainAuth(t, m, cmd)
	for _, a := range agyAccounts(t, env) {
		if a.Active != (a.Number == 1) {
			t.Fatalf("expected work active after T3-only switch back: %+v", a)
		}
	}
}

// T3 Code's agy CLI runtime signs in with a pasted code, like agy, so its step
// shows the code box instead of waiting for the browser.
func TestSignInDialogT3CLIRuntimeAsksForCode(t *testing.T) {
	m, _, _, _ := signInModel(t, "work")
	m.env.OpenBrowser = func(string) error { return nil }
	t3 := provider.Target{ID: "t3:antigravity", Name: "T3 Code", Short: "T3 Code"}
	got := make(chan string, 1)
	m, cmd := m.startAuthFlow(&provider.Antigravity{}, "Switched to work@example.com", func(env *provider.Env) error {
		env.AuthUI.Step(provider.AuthStep{Index: 1, Total: 1, Target: t3, Account: "work@example.com", NeedsCode: true})
		env.AuthUI.OpenURL(tuiT3URL, true)
		code, err := env.AuthUI.ReadCode(env.Ctx)
		if err != nil {
			return provider.Fail("Sign-in cancelled.")
		}
		got <- code
		return nil
	})
	m = drainAuth(t, m, cmd)
	if m.dlg.signInPhase != signInNeedCode || !strings.Contains(m.View(), "Paste the code below.") {
		t.Fatalf("phase=%v\n%s", m.dlg.signInPhase, m.View())
	}
	m = typeText(t, m, "4/0-t3code")
	m, _ = press(t, m, keyType(tea.KeyEnter))
	if c := <-got; c != "4/0-t3code" {
		t.Fatalf("code = %q", c)
	}
	for m.auth != nil {
		m = nextAuthMsg(t, m)
	}
}

// With an account only a switch can read selected, Enter says what it does.
func TestFooterSaysSwitchToCheck(t *testing.T) {
	env, _ := setupTestEnv(t, nil)
	env.DisableNetwork = true
	m := NewModel(env)
	m.layout.contentW = 200
	now := time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC)
	m.now = now
	fetched := float64(now.Add(-45 * time.Minute).Unix())
	acct := provider.AccountEntry{Number: 2, Email: "b@example.com", SwitchToCheck: true,
		Usage: &provider.UsageInfo{FetchedAt: &fetched, Windows: []provider.Window{{Label: "5h", Pct: 10}}}}
	m.data["antigravity"] = []provider.AccountEntry{acct}
	m.usageOn["antigravity"] = true
	m.selectedID = rowID{providerKey: "antigravity", slotNum: 2, email: "b@example.com"}
	if footer, _ := m.renderFooter(); !strings.Contains(footer, "switch to refresh (read 45m ago)") {
		t.Fatalf("footer = %q", footer)
	}
	m.data["antigravity"][0].SwitchToCheck = false
	if footer, _ := m.renderFooter(); strings.Contains(footer, "switch to refresh") {
		t.Fatalf("footer = %q", footer)
	}
}

// TestGeminiKeyPaste keeps the key masked and encrypted until an API launch.
func TestGeminiKeyPaste(t *testing.T) {
	m, env, _, _ := signInModel(t)
	m, _ = m.openKeyInput(&provider.Antigravity{})
	const value = "fixture-key-for-paste"
	m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value), Paste: true})
	if m.dlg.kind != dialogAPIKey || strings.Contains(m.dlg.keyInput.View(), value) {
		t.Fatal("expected masked key input")
	}
	m, _ = press(t, m, keyType(tea.KeyEnter))
	keys := m.apiRows["antigravity"]
	if len(keys) != 1 || keys[0].KeyID == "" {
		t.Fatal("expected one saved key")
	}
	data, err := os.ReadFile(filepath.Join(env.Root, "antigravity", "api-keys", keys[0].KeyID+".key"))
	if err != nil || strings.Contains(string(data), value) || m.dlg.keyInput.Value() != "" {
		t.Fatal("expected sealed storage and cleared input")
	}
	if mode, err := provider.AgyBilling(env, "status"); err != nil || mode != "subscription" {
		t.Fatal("saving must not enable API billing")
	}
	m, _ = press(t, m, keyType(tea.KeyEnter))
	env.ProcEnviron = func() []string { return nil }
	env.RunCommand = func(cmd *exec.Cmd) error {
		if !slices.Contains(cmd.Env, "GEMINI_API_KEY="+value) || strings.Contains(strings.Join(cmd.Args, " "), value) {
			t.Fatal("expected key only in launch environment")
		}
		return nil
	}
	if err := provider.RunCLI(env, &provider.Antigravity{}, nil); err != nil {
		t.Fatal(err)
	}
}

// TestAPIKeyRows verifies that adding a key leaves the subscription selected
// and switching back to the same live login exits API mode.
func TestAPIKeyRows(t *testing.T) {
	for _, tool := range []string{"claude", "antigravity", "codex"} {
		t.Run(tool, func(t *testing.T) {
			m, env, _, _ := signInModel(t, "work", "personal")
			writeClaudeSlot(t, env, "one", "one@example.com", "pro", "", true)
			writeCodexSlot(t, env, "two", "two@example.com", "plus", "", true)
			m.loadLocalData()
			m, _ = press(t, m, keyRune('a'))
			foundTool := false
			for i, c := range m.dialogChoices() {
				if strings.HasPrefix(c.id, "key:") {
					t.Fatalf("unexpected top-level key choice %q in Add menu", c.id)
				}
				if c.id == "tool:"+tool {
					m.dlg.cursor = i
					foundTool = true
				}
			}
			if !foundTool {
				t.Fatal("tool missing from Add menu")
			}
			m, _ = press(t, m, keyType(tea.KeyEnter))
			found := false
			for i, c := range m.dialogChoices() {
				if c.id == "edit-key" {
					m.dlg.cursor = i
					found = true
					break
				}
			}
			if !found {
				t.Fatal("key missing from provider Add dialog")
			}
			m, _ = press(t, m, keyType(tea.KeyEnter))
			m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Paste: true, Runes: []rune("fixture-only")})
			m, _ = press(t, m, keyType(tea.KeyEnter))
			rows := m.rows()
			r := rows[m.selectedIndex(rows)]
			if r.provider.Key() != tool || r.account == nil || !isAPIKey(*r.account) || r.account.Active {
				t.Fatal("expected new inactive key row")
			}
			var cmd tea.Cmd
			m, cmd = press(t, m, keyType(tea.KeyEnter))
			if tool == "codex" {
				m, _ = execCmd(m, cmd)
			}
			active, count := 0, 0
			var sub flatRow
			for _, r := range m.rows() {
				if r.provider.Key() != tool || r.account == nil {
					continue
				}
				count++
				if r.account.Active {
					active++
					if !isAPIKey(*r.account) {
						t.Fatal("subscription still selected")
					}
				}
				if !isAPIKey(*r.account) {
					sub = r
				}
			}
			if active != 1 || count != map[string]int{"claude": 2, "antigravity": 3, "codex": 2}[tool] {
				t.Fatalf("rows %d, active %d", count, active)
			}
			m, cmd = m.activateRow(sub)
			if tool == "antigravity" {
				m, cmd = confirmTargets(t, m)
				m = drainAuth(t, m, cmd)
			} else {
				m, _ = execCmd(m, cmd)
			}
			if tool == "codex" {
				if !m.data[tool][0].Active || m.data[tool][1].Active {
					t.Fatal("Codex login not restored")
				}
			} else if m.hasActiveAPIKey(tool) {
				t.Fatal("API mode still active after switching back")
			}
		})
	}
}

// Re-pasting a known Codex key must select its own slot, even if other keys exist.
func TestCodexKeyResaveSelection(t *testing.T) {
	env, _ := setupTestEnv(t, nil)
	m := NewModel(env)
	for _, value := range []string{"first-fixture", "second-fixture", "first-fixture"} {
		m, _ = m.openKeyInput(&provider.Codex{})
		m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value), Paste: true})
		m, _ = press(t, m, keyType(tea.KeyEnter))
	}
	if len(m.data["codex"]) != 2 || m.selectedID.slotNum != 1 {
		t.Fatal("expected first key selected and no duplicate")
	}
}

func TestMultiAPIKeysClaudeAndAntigravity(t *testing.T) {
	for _, p := range []provider.Provider{&provider.Claude{}, &provider.Antigravity{}} {
		t.Run(p.Key(), func(t *testing.T) {
			m, env, _, _ := signInModel(t, "work")
			writeClaudeSlot(t, env, "one", "one@example.com", "pro", "", true)
			m.loadLocalData()

			for i, value := range []string{"key-one-fixture", "key-two-fixture", "key-one-fixture"} {
				m, _ = m.openKeyInput(p)
				m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(value), Paste: true})
				if i == 0 {
					m, _ = press(t, m, keyType(tea.KeyTab))
					m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Personal")})
				} else if i == 1 {
					m, _ = press(t, m, keyType(tea.KeyTab))
					m, _ = press(t, m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("Work")})
				}
				m, _ = press(t, m, keyType(tea.KeyEnter))
			}
			keys := m.apiRows[p.Key()]
			if len(keys) != 2 {
				t.Fatalf("expected 2 saved keys, got %d", len(keys))
			}
			if keys[0].Alias == nil || *keys[0].Alias != "Personal" || keys[1].Alias == nil || *keys[1].Alias != "Work" {
				t.Fatalf("expected aliases Personal and Work, got %+v", keys)
			}
			if m.selectedID.slotNum != 2 {
				t.Fatalf("expected first key (slot 2) selected on re-paste, got %+v", m.selectedID)
			}

			rows := m.rows()
			var keyRows []flatRow
			for _, r := range rows {
				if r.provider.Key() == p.Key() && r.launcherKey {
					keyRows = append(keyRows, r)
				}
			}
			if len(keyRows) != 2 {
				t.Fatalf("expected 2 launcher key rows, got %d", len(keyRows))
			}

			m, _ = m.activateRow(keyRows[1])
			if !m.apiRows[p.Key()][1].Active || m.apiRows[p.Key()][0].Active {
				t.Fatalf("expected second key active, got %+v", m.apiRows[p.Key()])
			}

			if err := env.RemoveAPIKeyByID(p.Key(), m.apiRows[p.Key()][0].KeyID); err != nil {
				t.Fatal(err)
			}
			m.loadLocalData()
			if len(m.apiRows[p.Key()]) != 1 || !m.apiRows[p.Key()][0].Active {
				t.Fatalf("removing inactive key should keep active key selected, got %+v", m.apiRows[p.Key()])
			}
		})
	}
}
