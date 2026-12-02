package provider

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// newCLILoginFixture is a T3 fixture whose runtime is the fake agy CLI, with
// RunCommand wired and decoys for the real T3 profile and the real agy login.
func newCLILoginFixture(t *testing.T, mode string) (*t3Fixture, Target, string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake runtime uses unix paths")
	}
	f := newT3Fixture(t, mode)
	f.bin = fakeRuntimeLink(t, "agy")
	f.writeSettings(t, map[string]any{
		"antigravity": map[string]any{"driver": "antigravity", "enabled": true, "config": map[string]any{"binaryPath": f.bin}},
	})
	f.env.RunCommand = (*exec.Cmd).Run
	f.env.OpenBrowser = func(string) error { return nil }
	base := f.env.ProcEnviron
	f.env.ProcEnviron = func() []string {
		return append(base(), "DISPLAY=:0", "WAYLAND_DISPLAY=wayland-0")
	}
	// Decoys: the real T3 profile and the agy login must stay as they are.
	if err := os.MkdirAll(filepath.Join(f.profile, "antigravity-acp"), 0o700); err != nil {
		t.Fatal(err)
	}
	real := filepath.Join(f.profile, "antigravity-acp", t3CLITokenFile)
	if err := os.WriteFile(real, []byte("REAL"), 0o600); err != nil {
		t.Fatal(err)
	}
	agyTok := filepath.Join(f.env.Home, ".gemini", "antigravity-oauth-token")
	if err := os.MkdirAll(filepath.Dir(agyTok), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agyTok, []byte("AGY"), 0o600); err != nil {
		t.Fatal(err)
	}
	var tg Target
	for _, c := range (&Antigravity{}).AllTargets(f.env) {
		if c.IsT3() {
			tg = c
		}
	}
	if !tg.IsT3() {
		t.Fatal("no T3 target")
	}
	return f, tg, real, agyTok
}

func assertUntouched(t *testing.T, f *t3Fixture, real, agyTok string) {
	t.Helper()
	for p, want := range map[string]string{real: "REAL", agyTok: "AGY"} {
		if b, _ := os.ReadFile(p); string(b) != want {
			t.Fatalf("%s changed: %q", p, b)
		}
	}
	if entries, _ := os.ReadDir(filepath.Join(f.env.Root, "tmp")); len(entries) != 0 {
		t.Fatalf("temporary profile left behind: %v", entries)
	}
	for _, c := range f.calls(t) {
		if c == "logout" {
			t.Fatal("logout must never be called")
		}
	}
}

func TestT3CLILoginSucceeds(t *testing.T) {
	f, tg, real, agyTok := newCLILoginFixture(t, "ok")
	var browsed []string
	f.env.OpenBrowser = func(u string) error { browsed = append(browsed, u); return nil }
	ui := &fakeAuthUI{code: func(context.Context) (string, error) { return " abc \n", nil }}
	f.env.AuthUI = ui
	step := AuthStep{Index: 1, Total: 1, Target: tg}
	raw, err := (&Antigravity{}).signInT3Fresh(f.env, step)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(fakeLoginToken("abc")) {
		t.Fatalf("login = %s", raw)
	}
	if len(browsed) != 1 || !strings.HasPrefix(browsed[0], "https://accounts.google.com/o/oauth2/auth?") {
		t.Fatalf("browser = %v", browsed)
	}
	if len(ui.steps) != 1 || !ui.steps[0].NeedsCode {
		t.Fatalf("steps = %+v", ui.steps)
	}
	log, _ := os.ReadFile(f.log)
	l := string(log)
	for _, want := range []string{"ssh=true", `noupdate="true"`, "display=false", "wayland=false", "gemini_key=false", "--app-data-dir antigravity-acp --login]", "code abc"} {
		if !strings.Contains(l, want) {
			t.Fatalf("log missing %q:\n%s", want, l)
		}
	}
	assertUntouched(t, f, real, agyTok)
}

func TestT3CLILoginInTerminal(t *testing.T) {
	f, tg, real, agyTok := newCLILoginFixture(t, "ok")
	f.env.Stdin = strings.NewReader("tty\n")
	raw, err := (&Antigravity{}).signInT3Fresh(f.env, AuthStep{Index: 1, Total: 1, Target: tg})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(fakeLoginToken("tty")) {
		t.Fatalf("login = %s", raw)
	}
	if out := f.out.String(); !strings.Contains(out, tg.Name) || strings.Contains(out, agyStepName) {
		t.Fatalf("header should name the T3 target: %q", out)
	}
	assertUntouched(t, f, real, agyTok)
}

func TestT3CLILoginCancelled(t *testing.T) {
	f, tg, real, agyTok := newCLILoginFixture(t, "ok")
	f.env.AuthUI = &fakeAuthUI{code: func(context.Context) (string, error) { return "", nil }}
	_, err := (&Antigravity{}).signInT3Fresh(f.env, AuthStep{Index: 1, Total: 1, Target: tg})
	if err == nil || err.Error() != "Sign-in cancelled." {
		t.Fatalf("err = %v", err)
	}
	assertUntouched(t, f, real, agyTok)

	ctx, cancel := context.WithCancel(context.Background())
	f.env.Ctx = ctx
	f.env.AuthUI = &fakeAuthUI{code: func(c context.Context) (string, error) {
		cancel()
		<-c.Done()
		return "", c.Err()
	}}
	_, err = (&Antigravity{}).signInT3Fresh(f.env, AuthStep{Index: 1, Total: 1, Target: tg})
	if err == nil || err.Error() != "Sign-in cancelled." {
		t.Fatalf("ctx cancel: %v", err)
	}
	assertUntouched(t, f, real, agyTok)
}

func TestT3CLILoginFailures(t *testing.T) {
	for mode, want := range map[string]string{
		"loginfail": "didn't finish",
		"nologin":   "saved no login",
	} {
		t.Run(mode, func(t *testing.T) {
			f, tg, real, agyTok := newCLILoginFixture(t, mode)
			f.env.AuthUI = &fakeAuthUI{code: func(context.Context) (string, error) { return "abc", nil }}
			raw, err := (&Antigravity{}).signInT3Fresh(f.env, AuthStep{Index: 1, Total: 1, Target: tg})
			if err == nil || !strings.Contains(err.Error(), want) || raw != nil {
				t.Fatalf("raw=%q err=%v", raw, err)
			}
			assertUntouched(t, f, real, agyTok)
		})
	}
}

// Two accounts sign in once each through the CLI runtime; switching back then
// writes the saved login into T3 Code's real profile with no new sign-in.
func TestT3CLISwitchEndToEnd(t *testing.T) {
	f, _, real, agyTok := newCLILoginFixture(t, "ok")
	if err := os.Remove(real); err != nil {
		t.Fatal(err)
	}
	g := &Antigravity{}
	logins := func() int {
		b, _ := os.ReadFile(f.log)
		return strings.Count(string(b), "code ")
	}
	f.env.Stdin = strings.NewReader("work\n")
	if _, err := g.Login(f.env, "work"); err != nil {
		t.Fatalf("login work: %v\n%s", err, f.out.String())
	}
	f.env.Stdin = strings.NewReader("home\n")
	if _, err := g.Login(f.env, "home"); err != nil {
		t.Fatalf("login home: %v\n%s", err, f.out.String())
	}
	if got, _ := os.ReadFile(real); string(got) != string(fakeLoginToken("home")) {
		t.Fatalf("live after second login = %s", got)
	}
	if logins() != 2 {
		t.Fatalf("sign-ins = %d, want 2", logins())
	}
	slots, err := g.Slots(f.env)
	if err != nil || len(slots) != 2 {
		t.Fatalf("slots = %v err=%v", slots, err)
	}
	work := mustSlot(t, g, f.env, 1)
	if _, err := g.Activate(f.env, work, slots, nil); err != nil {
		t.Fatalf("activate: %v\n%s", err, f.out.String())
	}
	if got, _ := os.ReadFile(real); string(got) != string(fakeLoginToken("work")) {
		t.Fatalf("live after switch = %s", got)
	}
	if logins() != 2 {
		t.Fatal("switching to a saved account must not sign in again")
	}
	if cur := g.Current(f.env, slots); cur == nil || *cur != 1 {
		t.Fatalf("current = %v", cur)
	}
	if b, _ := os.ReadFile(agyTok); string(b) != "AGY" {
		t.Fatal("the agy login changed")
	}
	if fileExists(filepath.Join(f.profile, "antigravity-acp", t3LegacyTokenFile)) {
		t.Fatal("acp_token.json written for the CLI runtime")
	}
	for _, c := range f.calls(t) {
		if c == "logout" {
			t.Fatal("logout must never be called")
		}
	}
}
