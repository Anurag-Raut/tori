package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func targetSummary(ts []Target) []string {
	var out []string
	for _, t := range ts {
		s := t.ID
		if t.Unavailable != "" {
			s += " (off)"
		}
		out = append(out, s)
	}
	return out
}

func TestAllTargetsShowsUninstalledAsUnavailable(t *testing.T) {
	g := &Antigravity{}
	check := func(name string, env *Env, want ...string) {
		t.Helper()
		got := targetSummary(g.AllTargets(env))
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("%s: AllTargets = %v, want %v", name, got, want)
		}
		for _, tg := range g.AllTargets(env) {
			if tg.Unavailable != "" && (tg.Note != "not installed" || !strings.Contains(tg.Unavailable, "Not installed")) {
				t.Fatalf("%s: disabled target %+v", name, tg)
			}
		}
		for _, tg := range g.Targets(env) {
			if tg.Unavailable != "" {
				t.Fatalf("%s: Targets must list only ready targets, got %+v", name, tg)
			}
		}
	}

	agyOnly := newAgyFixture(t, nil)
	check("agy only", agyOnly.env, TargetAgy, TargetT3All+" (off)")
	if ts := g.AllTargets(agyOnly.env); !strings.Contains(ts[1].Unavailable, "T3 Code settings") {
		t.Fatalf("T3 hint = %q", ts[1].Unavailable)
	}

	t3Only := newT3Fixture(t, "ok")
	check("T3 only", t3Only.env, TargetAgy+" (off)", "t3:antigravity")
	if ts := g.AllTargets(t3Only.env); !strings.Contains(ts[0].Unavailable, "tori g install") {
		t.Fatalf("agy hint = %q", ts[0].Unavailable)
	}

	both := newBothFixture(t)
	check("both", both.env, TargetAgy, "t3:antigravity")

	none, _ := newTestEnv(t, nil)
	check("neither", none, TargetAgy+" (off)", TargetT3All+" (off)")
	if len(g.Targets(none)) != 0 {
		t.Fatal("nothing is installed")
	}
}

const fakeAgyAuthURL = "https://accounts.google.com/o/oauth2/auth?client_id=x&state=y"

// fakeAgyLogin installs a shell script that behaves like `agy acp --login`:
// it prints the link, reads one line and records it.
func fakeAgyLogin(t *testing.T, env *Env) (gotFile string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script")
	}
	dir := t.TempDir()
	gotFile = filepath.Join(dir, "got")
	script := "#!/bin/sh\n" +
		"echo 'Open this link to sign in:'\n" +
		"echo '    " + fakeAgyAuthURL + "'\n" +
		"if ! read code; then echo 'login cancelled: no authorization code was entered'; exit 1; fi\n" +
		"printf '%s' \"$code\" > '" + gotFile + "'\n" +
		"[ \"$code\" = good ] || { echo \"couldn't log in: bad code\"; exit 1; }\n" +
		"echo 'Signed in.'\n"
	bin := filepath.Join(dir, "agy")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	env.Environ = func(k string) string {
		if k == "TORI_AGY_BIN" {
			return bin
		}
		return ""
	}
	env.RunCommand = (*exec.Cmd).Run
	return gotFile
}

type fakeAuthUI struct {
	mu     sync.Mutex
	steps  []AuthStep
	urls   []string
	opened []bool
	done   []string
	code   func(ctx context.Context) (string, error)
}

func (u *fakeAuthUI) Step(s AuthStep) { u.mu.Lock(); u.steps = append(u.steps, s); u.mu.Unlock() }
func (u *fakeAuthUI) OpenURL(url string, opened bool) {
	u.mu.Lock()
	u.urls, u.opened = append(u.urls, url), append(u.opened, opened)
	u.mu.Unlock()
}
func (u *fakeAuthUI) StepDone(t Target)                            { u.mu.Lock(); u.done = append(u.done, t.ID); u.mu.Unlock() }
func (u *fakeAuthUI) ReadCode(ctx context.Context) (string, error) { return u.code(ctx) }

func TestAgySignInThroughAuthUI(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	got := fakeAgyLogin(t, env)
	var out syncBuilder
	env.Stdout = &out
	var browsed []string
	env.OpenBrowser = func(u string) error { browsed = append(browsed, u); return nil }
	ui := &fakeAuthUI{code: func(context.Context) (string, error) { return "  good \n", nil }}
	env.AuthUI = ui
	step := AuthStep{Index: 1, Total: 2, Target: Target{ID: TargetAgy}, Account: "work"}
	if err := (&Antigravity{}).signIn(env, step); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(got); string(b) != "good" {
		t.Fatalf("agy got code %q", b)
	}
	if len(browsed) != 1 || browsed[0] != fakeAgyAuthURL {
		t.Fatalf("browser opened %v", browsed)
	}
	if len(ui.steps) != 1 || ui.steps[0] != step || len(ui.urls) != 1 || ui.urls[0] != fakeAgyAuthURL || !ui.opened[0] {
		t.Fatalf("ui = %+v", ui)
	}
	if out.String() != "" {
		t.Fatalf("the TUI flow must not print: %q", out.String())
	}

	// A bad code fails with agy's message.
	ui.code = func(context.Context) (string, error) { return "bad", nil }
	err := (&Antigravity{}).signIn(env, step)
	if err == nil || !strings.Contains(err.Error(), "didn't finish") || !strings.Contains(err.Error(), "couldn't log in") {
		t.Fatalf("bad code: %v", err)
	}

	// The browser failing to open is reported to the UI.
	env.OpenBrowser = func(string) error { return errors.New("no browser") }
	ui.code = func(context.Context) (string, error) { return "good", nil }
	if err := (&Antigravity{}).signIn(env, step); err != nil {
		t.Fatal(err)
	}
	if ui.opened[len(ui.opened)-1] {
		t.Fatal("opened must be false when the browser didn't open")
	}
}

func TestAgySignInCancelledByContext(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	got := fakeAgyLogin(t, env)
	ctx, cancel := context.WithCancel(context.Background())
	env.Ctx = ctx
	ui := &fakeAuthUI{code: func(c context.Context) (string, error) {
		cancel()
		<-c.Done()
		return "", c.Err()
	}}
	env.AuthUI = ui
	start := time.Now()
	err := (&Antigravity{}).signIn(env, AuthStep{Index: 1, Total: 1, Target: Target{ID: TargetAgy}})
	if err == nil || err.Error() != "Sign-in cancelled." {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("cancel took too long")
	}
	if _, err := os.Stat(got); err == nil {
		t.Fatal("agy must not receive a code after cancel")
	}
}

func TestAgySignInInTerminal(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	got := fakeAgyLogin(t, env)
	var out syncBuilder
	env.Stdout = &out
	env.Stdin = strings.NewReader("good\n")
	g := &Antigravity{}
	if err := g.signIn(env, AuthStep{Index: 1, Total: 2, Target: Target{ID: TargetAgy}, Account: "work"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(got); string(b) != "good" {
		t.Fatalf("agy got code %q", b)
	}
	want := "[1/2] Antigravity (agy) — work\nOpen in browser:\n  " + fakeAgyAuthURL + "\nPaste code: "
	if out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}

	out = syncBuilder{}
	env.OpenBrowser = func(string) error { return nil }
	env.Stdin = strings.NewReader("good\n")
	if err := g.signIn(env, AuthStep{Index: 1, Total: 1, Target: Target{ID: TargetAgy}}); err != nil {
		t.Fatal(err)
	}
	if want := "Antigravity (agy)\nBrowser opened. Paste code: "; out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}

	// Empty input or EOF cancels.
	for _, in := range []string{"\n", ""} {
		env.Stdin = strings.NewReader(in)
		if err := g.signIn(env, AuthStep{Index: 1, Total: 1}); err == nil || err.Error() != "Sign-in cancelled." {
			t.Fatalf("input %q: err = %v", in, err)
		}
	}
}
