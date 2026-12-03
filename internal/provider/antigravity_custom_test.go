package provider

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Anurag-Raut/tori/internal/config"
)

func targetIDsOf(ts []Target) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return out
}

func targetByID(t *testing.T, g *Antigravity, env *Env, id string) Target {
	t.Helper()
	for _, tg := range g.Targets(env) {
		if tg.ID == id {
			return tg
		}
	}
	t.Fatalf("no target %s in %v", id, targetIDsOf(g.Targets(env)))
	return Target{}
}

func TestCustomTargetAddValidateRemove(t *testing.T) {
	g := &Antigravity{}
	f := newAgyFixture(t, nil)
	env := f.env
	f.envMap["WORK"] = filepath.Join(env.Home, "work")

	bad := []config.CustomTarget{
		{Name: "x"},                                 // no location
		{Name: "x", File: "/a", Dir: "/b"},          // two locations
		{Name: "Bad Name", File: "/a"},              // spaces
		{Name: "agy", File: "/a"},                   // built-in
		{Name: "t3", File: "/a"},                    // built-in
		{Name: "x", File: "/a", AppDataDir: "acp"},  // app dir without dir
		{Name: "x", Dir: "/a", AppDataDir: "../up"}, // app dir is a path
		{Name: "x", Keyring: "nouser"},              // keyring needs service/user
		{Name: "x", Keyring: "gemini/antigravity"},  // agy's own entry
	}
	for _, c := range bad {
		if _, err := g.AddCustomTarget(env, c); err == nil {
			t.Errorf("AddCustomTarget(%+v) accepted", c)
		}
	}

	if _, err := g.AddCustomTarget(env, config.CustomTarget{Name: "Paseo", File: "~/p/token", Label: "Paseo over SSH"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.AddCustomTarget(env, config.CustomTarget{Name: "work", Dir: "$WORK/.gemini", AppDataDir: "antigravity-acp"}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.AddCustomTarget(env, config.CustomTarget{Name: "kr", Keyring: "myapp/login"}); err != nil {
		t.Fatal(err)
	}
	// The same location can't be added twice under another name.
	if _, err := g.AddCustomTarget(env, config.CustomTarget{Name: "again", File: filepath.Join(env.Home, "p", "token")}); err == nil {
		t.Fatal("duplicate location accepted")
	}
	// Re-adding a name replaces it.
	out, err := g.AddCustomTarget(env, config.CustomTarget{Name: "paseo", File: "~/p/token", Label: "Paseo"})
	if err != nil || !strings.HasPrefix(out[0], "Updated target paseo") {
		t.Fatalf("update = %v %v", out, err)
	}

	want := []string{TargetAgy, "custom:paseo", "custom:work", "custom:kr"}
	if got := targetIDsOf(g.Targets(env)); !reflect.DeepEqual(got, want) {
		t.Fatalf("targets = %v", got)
	}
	work := targetByID(t, g, env, "custom:work")
	if got, want := customTokenPath(env, work.custom), filepath.Join(env.Home, "work", ".gemini", "antigravity-acp", agyTokenName); got != want {
		t.Fatalf("work path = %s, want %s", got, want)
	}
	paseo := targetByID(t, g, env, "custom:paseo")
	if paseo.Name != "Paseo" || customTokenPath(env, paseo.custom) != filepath.Join(env.Home, "p", "token") {
		t.Fatalf("paseo = %+v", paseo)
	}

	// Selecting by --target keeps the order of Targets.
	env.Targets = []string{"custom:kr", TargetAgy, "custom:paseo"}
	sel, err := g.selection(env)
	if err != nil {
		t.Fatal(err)
	}
	if got := targetIDsOf(sel); !reflect.DeepEqual(got, []string{TargetAgy, "custom:paseo", "custom:kr"}) {
		t.Fatalf("selection = %v", got)
	}
	env.Targets = []string{"custom:nope"}
	if _, err := g.selection(env); err == nil || !strings.Contains(err.Error(), "no target named 'nope'") {
		t.Fatalf("unknown target err = %v", err)
	}
	env.Targets = nil

	if _, err := g.RemoveCustomTarget(env, "kr"); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(config.AntigravityTargets(env.Root), "custom:kr") {
		t.Fatal("removed target still remembered")
	}
	if _, err := g.RemoveCustomTarget(env, "kr"); err == nil {
		t.Fatal("removing twice should fail")
	}
}

func TestCustomTargetsSwapExactBytes(t *testing.T) {
	g := &Antigravity{}
	f := newAgyFixture(t, nil)
	env := f.env
	file := filepath.Join(t.TempDir(), "nested", "token")
	if _, err := g.AddCustomTarget(env, config.CustomTarget{Name: "file", File: file}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.AddCustomTarget(env, config.CustomTarget{Name: "kr", Keyring: "myapp/login"}); err != nil {
		t.Fatal(err)
	}
	krKey := "myapp\x00login"

	a := map[string][]byte{
		"agy":  cliLoginJSON("rt-a1", "a@example.com", farFuture),
		"file": append(cliLoginJSON("rt-a2", "a@example.com", farFuture), '\n'),
		"kr":   cliLoginJSON("rt-a3", "a@example.com", farFuture),
	}
	b := map[string][]byte{
		"agy":  cliLoginJSON("rt-b1", "b@example.com", farFuture),
		"file": cliLoginJSON("rt-b2", "b@example.com", farFuture),
		"kr":   cliLoginJSON("rt-b3", "b@example.com", farFuture),
	}
	setAll := func(m map[string][]byte) {
		f.setLive(string(m["agy"]))
		writeFile(t, file, m["file"])
		f.keyring.items[krKey] = string(m["kr"])
	}
	setAll(a)
	if _, err := g.Add(env, []string{"a"}); err != nil {
		t.Fatal(err)
	}
	setAll(b)
	if _, err := g.Add(env, []string{"b"}); err != nil {
		t.Fatal(err)
	}
	accts, _ := g.Slots(env)
	if len(accts) != 2 {
		t.Fatalf("want 2 accounts grouped by email, got %d", len(accts))
	}

	env.Targets = []string{TargetAgy, "custom:file", "custom:kr"}
	if _, err := Switch(env, g, "a"); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(file); string(raw) != string(a["file"]) {
		t.Fatalf("file = %q", raw)
	}
	if f.keyring.items[krKey] != string(a["kr"]) || f.live(t) != string(a["agy"]) {
		t.Fatal("keyring targets not switched to a")
	}
	if got := g.SignedInTargets(env, mustSlot(t, g, env, 1)); !reflect.DeepEqual(got, []string{"agy", "file", "kr"}) {
		t.Fatalf("signed in = %v", got)
	}

	// Only the file target: the others keep account a.
	env.Targets = []string{"custom:file"}
	if _, err := Switch(env, g, "b"); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(file); string(raw) != string(b["file"]) {
		t.Fatalf("file = %q", raw)
	}
	if f.keyring.items[krKey] != string(a["kr"]) {
		t.Fatal("kr changed though not selected")
	}

	// Logout removes the login here only.
	env.Targets = []string{"custom:file", "custom:kr"}
	if _, err := g.Logout(env); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("file login not removed")
	}
	if _, ok := f.keyring.items[krKey]; ok {
		t.Fatal("keyring login not removed")
	}
	if len(f.ran) != 0 {
		t.Fatalf("custom logout ran %v", f.ran)
	}
}

func TestCustomTargetSignsInWithItsBin(t *testing.T) {
	g := &Antigravity{}
	f, _, real, agyTok := newCLILoginFixture(t, "ok")
	env := f.env
	bin := fakeRuntimeLink(t, "myagy")
	dir := filepath.Join(t.TempDir(), "gem")
	if _, err := g.AddCustomTarget(env, config.CustomTarget{Name: "box", Dir: dir, Bin: bin, Label: "Box"}); err != nil {
		t.Fatal(err)
	}
	f.env.AuthUI = &fakeAuthUI{code: func(context.Context) (string, error) { return "boxcode", nil }}
	env.Targets = []string{"custom:box"}
	if _, err := g.Login(env, "work"); err != nil {
		t.Fatal(err)
	}
	tok := filepath.Join(dir, agyDefaultAppDataDir, agyTokenName)
	if raw, _ := os.ReadFile(tok); string(raw) != string(fakeLoginToken("boxcode")) {
		t.Fatalf("box login = %q", raw)
	}
	log, _ := os.ReadFile(f.log)
	if !strings.Contains(string(log), "ssh=true") || !strings.Contains(string(log), "code boxcode") {
		t.Fatalf("log:\n%s", log)
	}
	assertUntouched(t, f, real, agyTok)

	// A bin that doesn't exist fails before anything runs.
	missing := filepath.Join(t.TempDir(), "nope", "agy")
	if _, err := g.AddCustomTarget(env, config.CustomTarget{Name: "box", Dir: dir, Bin: missing}); err != nil {
		t.Fatal(err)
	}
	env.Targets = []string{"custom:box"}
	if _, err := g.Login(env, "other"); err == nil || !strings.Contains(err.Error(), missing) {
		t.Fatalf("missing bin err = %v", err)
	}
}

func TestCustomTargetWithoutAgyNeedsBin(t *testing.T) {
	g := &Antigravity{}
	env, _ := newTestEnv(t, nil)
	env.RunCommand = (*exec.Cmd).Run
	if _, err := g.AddCustomTarget(env, config.CustomTarget{Name: "x", File: filepath.Join(t.TempDir(), "t")}); err != nil {
		t.Fatal(err)
	}
	if !g.Installed(env) {
		t.Fatal("a custom target alone counts as installed")
	}
	env.Targets = []string{"custom:x"}
	if _, err := g.Login(env, "a"); err == nil || !strings.Contains(err.Error(), "--bin") {
		t.Fatalf("err = %v", err)
	}
}

func TestDetectTargets(t *testing.T) {
	g := &Antigravity{}
	f := newAgyFixture(t, nil)
	env := f.env
	known := filepath.Join(env.Home, "known")
	if _, err := g.AddCustomTarget(env, config.CustomTarget{Name: "known", Dir: known}); err != nil {
		t.Fatal(err)
	}
	old := processArgs
	t.Cleanup(func() { processArgs = old })
	processArgs = func() [][]string {
		return [][]string{
			{"/usr/bin/agy", "acp", "--gemini-dir", "/data/app", "--app-data-dir", "antigravity-acp"},
			{"/usr/bin/agy", "acp", "--gemini-dir=/data/app", "--app-data-dir=antigravity-acp"}, // same folder
			{"/opt/x/antigravity", "acp", "--gemini-dir", known},
			{"/usr/bin/agy", "acp"},             // shared login: nothing to add
			{"vim", "--gemini-dir", "/not/agy"}, // not an agy acp process
		}
	}
	got := g.DetectTargets(env)
	want := []DetectedTarget{
		{Dir: expandPath(env, "/data/app"), AppDataDir: "antigravity-acp", Program: "agy"},
		{Dir: known, Program: "antigravity", Known: "known"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("detect = %+v", got)
	}
}

func TestExpandPath(t *testing.T) {
	env, envMap := newTestEnv(t, nil)
	// Rooted paths without a drive gain the current drive on Windows.
	abs := func(p string) string { a, _ := filepath.Abs(p); return a }
	envMap["APPDATA"] = "/appdata"
	for in, want := range map[string]string{
		"rel/x":          abs("rel/x"),
		"~/x":            filepath.Join(env.Home, "x"),
		"$APPDATA/agy":   abs("/appdata/agy"),
		"${APPDATA}/agy": abs("/appdata/agy"),
		"%APPDATA%/agy":  abs("/appdata/agy"),
		"/plain/./path/": abs("/plain/path"),
	} {
		if got := expandPath(env, in); got != want {
			t.Errorf("expandPath(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMatchNamedProgram(t *testing.T) {
	for _, c := range []struct {
		comm, name string
		want       bool
	}{
		{"paseo", "Paseo", true},
		{"paseo.exe", "paseo", true},
		{"/usr/bin/paseo", "paseo", true},
		{"paseo-desktop-a", "paseo-desktop-app", true}, // cut to 15 bytes
		{"paseod", "paseo", false},
		{"x", "", false},
	} {
		if got := matchProgram(c.comm, "name:"+c.name); got != c.want {
			t.Errorf("matchProgram(%q, %q) = %v", c.comm, c.name, got)
		}
	}
}
