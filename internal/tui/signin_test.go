package tui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
	m, cmd = press(t, m, keyType(tea.KeyEnter))
	if m.dlg.kind != dialogNone || cmd == nil {
		t.Fatalf("expected sign-in to start, kind=%v", m.dlg.kind)
	}
	m, _ = execCmd(m, cmd)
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
	m, cmd := m.activateRow(target)
	m, _ = execCmd(m, cmd)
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
	m, cmd := m.activateRow(agyRow(t, m, false))
	m, _ = execCmd(m, cmd)
	if len(*ran) != 0 {
		t.Fatalf("a saved login must not sign in: %q", *ran)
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
	next, cmd := m.Update(cmd())
	m, _ = execCmd(next.(Model), cmd)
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
		m, cmd := press(t, m, keyType(tea.KeyEnter))
		m, _ = execCmd(m, cmd)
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
func withT3Target(t *testing.T, m Model) Model {
	t.Helper()
	envMap := map[string]string{}
	old := m.env.Environ
	m.env.Environ = func(k string) string {
		if v, ok := envMap[k]; ok {
			return v
		}
		return old(k)
	}
	base := filepath.Join(t.TempDir(), "t3")
	envMap["T3CODE_HOME"] = base
	stub := filepath.Join(t.TempDir(), "agy")
	if err := store.WriteBytesAtomic(stub, []byte("stub"), 0o700, false); err != nil {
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
	m, _ = execCmd(m, cmd)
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

func TestSingleTargetSkipsChecklist(t *testing.T) {
	m, _, ran, _ := signInModel(t, "work", "personal")
	m, cmd := m.activateRow(agyRow(t, m, false))
	if m.dlg.kind != dialogNone || cmd == nil {
		t.Fatalf("kind=%v", m.dlg.kind)
	}
	execCmd(m, cmd)
	if len(*ran) != 0 {
		t.Fatalf("ran %q", *ran)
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
