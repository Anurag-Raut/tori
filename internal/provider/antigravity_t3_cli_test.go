package provider

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const cliTestID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

type cliLayout struct {
	env     *Env
	dir     string // managed platform dir
	release string
	pathDir string
	goos    string
}

func newCLILayout(t *testing.T, goos, goarch string) *cliLayout {
	t.Helper()
	env, envMap := newTestEnv(t, nil)
	env.GOOS, env.GOARCH = goos, goarch
	base := filepath.Join(t.TempDir(), "t3")
	envMap["T3CODE_HOME"] = base
	pathDir := t.TempDir()
	env.LookPath = func(name string) (string, error) {
		if p := filepath.Join(pathDir, name); fileExists(p) {
			return p, nil
		}
		return "", os.ErrNotExist
	}
	osName, arch := t3Platform(env)
	dir := filepath.Join(base, "tools", "antigravity-acp", osName+"-"+arch)
	return &cliLayout{env: env, dir: dir, release: filepath.Join(dir, "versions", cliTestID), pathDir: pathDir, goos: goos}
}

func (l *cliLayout) active(t *testing.T) {
	t.Helper()
	if err := os.MkdirAll(l.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.dir, "active.json"), []byte(`{"releaseId":"`+cliTestID+`"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (l *cliLayout) cliName() string {
	if l.goos == "windows" {
		return "agy.exe"
	}
	return "antigravity"
}

func (l *cliLayout) record(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(l.release, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(l.release, ".install-complete.json"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (l *cliLayout) goodRecord(t *testing.T) string {
	t.Helper()
	l.record(t, `{"releaseId":"`+cliTestID+`","version":"1.5.20","executable":{"name":"`+l.cliName()+`","bytes":1}}`)
	return filepath.Join(l.release, l.cliName())
}

func (l *cliLayout) oldFiles(t *testing.T) (string, string) {
	t.Helper()
	server, harness := t3ExeNames(l.env)
	return touch(t, filepath.Join(l.release, server)), touch(t, filepath.Join(l.release, harness))
}

var cliPlatforms = []struct{ goos, arch string }{{"linux", "amd64"}, {"darwin", "arm64"}, {"windows", "amd64"}}

func TestT3ManagedCLIRuntime(t *testing.T) {
	for _, p := range cliPlatforms {
		t.Run(p.goos, func(t *testing.T) {
			l := newCLILayout(t, p.goos, p.arch)
			l.active(t)
			exe := l.goodRecord(t)
			touch(t, exe) // one byte
			rt, err := t3ResolveRuntime(l.env, t3Instance{ID: "antigravity"})
			if err != nil || !rt.CLI || rt.Path != exe || rt.Harness != "" || len(rt.Args) != 0 {
				t.Fatalf("runtime = %+v err=%v", rt, err)
			}
			want := []string{"acp", "--gemini-dir", "/prof", "--app-data-dir", "antigravity-acp"}
			if got := rt.launchArgs("/prof"); !reflect.DeepEqual(got, want) {
				t.Fatalf("args = %v", got)
			}
			if !t3UsesCLI(l.env, t3Instance{ID: "antigravity"}) {
				t.Fatal("expected CLI")
			}
		})
	}
}

func TestT3ManagedOldRuntimeUnchanged(t *testing.T) {
	for _, p := range cliPlatforms {
		t.Run(p.goos, func(t *testing.T) {
			l := newCLILayout(t, p.goos, p.arch)
			l.active(t)
			srv, h := l.oldFiles(t)
			rt, err := t3ResolveRuntime(l.env, t3Instance{ID: "antigravity"})
			if err != nil || rt.CLI || rt.Path != srv || rt.Harness != h {
				t.Fatalf("runtime = %+v err=%v", rt, err)
			}
			wantArgs := []string(nil)
			if p.goos == "linux" {
				wantArgs = []string{"--uid="}
			}
			if !reflect.DeepEqual(rt.launchArgs("/prof"), wantArgs) {
				t.Fatalf("args = %v", rt.launchArgs("/prof"))
			}
			if t3UsesCLI(l.env, t3Instance{ID: "antigravity"}) {
				t.Fatal("old runtime is not the CLI")
			}
		})
	}
}

func TestT3ManagedCLIRejectsBadRecords(t *testing.T) {
	for _, p := range cliPlatforms {
		t.Run(p.goos, func(t *testing.T) {
			l := newCLILayout(t, p.goos, p.arch)
			l.active(t)
			name := l.cliName()
			exe := filepath.Join(l.release, name)
			touch(t, exe)
			good := `"executable":{"name":"` + name + `","bytes":1}`
			cases := map[string]string{
				"wrong release id": `{"releaseId":"other","version":"1.5.20",` + good + `}`,
				"blank version":    `{"releaseId":"` + cliTestID + `","version":"  ",` + good + `}`,
				"size mismatch":    `{"releaseId":"` + cliTestID + `","version":"1.5.20","executable":{"name":"` + name + `","bytes":2}}`,
				"zero bytes":       `{"releaseId":"` + cliTestID + `","version":"1.5.20","executable":{"name":"` + name + `","bytes":0}}`,
				"old exe name":     `{"releaseId":"` + cliTestID + `","version":"1.5.20","executable":{"name":"agy_acp_server.par","bytes":1}}`,
				"path in name":     `{"releaseId":"` + cliTestID + `","version":"1.5.20","executable":{"name":"../` + name + `","bytes":1}}`,
				"not json":         `nope`,
				"too large":        `{"releaseId":"` + cliTestID + `","version":"1.5.20",` + good + `,"pad":"` + strings.Repeat("a", 9000) + `"}`,
			}
			for label, body := range cases {
				l.record(t, body)
				if rt, err := t3ResolveRuntime(l.env, t3Instance{ID: "antigravity"}); err != errT3NoRuntime {
					t.Fatalf("%s: runtime = %+v err=%v", label, rt, err)
				}
			}
			// Missing executable.
			if err := os.Remove(exe); err != nil {
				t.Fatal(err)
			}
			l.goodRecord(t)
			if _, err := t3ResolveRuntime(l.env, t3Instance{ID: "antigravity"}); err != errT3NoRuntime {
				t.Fatalf("missing exe: err=%v", err)
			}
			// A bad record with the old files present is the old runtime.
			l.record(t, `nope`)
			srv, _ := l.oldFiles(t)
			rt, err := t3ResolveRuntime(l.env, t3Instance{ID: "antigravity"})
			if err != nil || rt.CLI || rt.Path != srv {
				t.Fatalf("old fallback = %+v err=%v", rt, err)
			}
		})
	}
}

func TestT3PathRuntimes(t *testing.T) {
	for _, p := range cliPlatforms {
		t.Run(p.goos, func(t *testing.T) {
			l := newCLILayout(t, p.goos, p.arch)
			in := t3Instance{ID: "antigravity"}
			agy := touch(t, filepath.Join(l.pathDir, "agy"))
			rt, err := t3ResolveRuntime(l.env, in)
			if err != nil || !rt.CLI || rt.Path != agy {
				t.Fatalf("agy on PATH = %+v err=%v", rt, err)
			}
			server, harness := t3ExeNames(l.env)
			srv := touch(t, filepath.Join(l.pathDir, server))
			if rt, err := t3ResolveRuntime(l.env, in); err != nil || !rt.CLI {
				t.Fatalf("server without harness must not win: %+v err=%v", rt, err)
			}
			touch(t, filepath.Join(l.pathDir, harness))
			rt, err = t3ResolveRuntime(l.env, in)
			if err != nil || rt.CLI || rt.Path != srv {
				t.Fatalf("old runtime must be preferred: %+v err=%v", rt, err)
			}
		})
	}
}

func TestT3CustomAgyIsCLI(t *testing.T) {
	for _, name := range []string{"agy", "agy.exe", "antigravity"} {
		l := newCLILayout(t, "linux", "amd64")
		bin := touch(t, filepath.Join(t.TempDir(), name))
		rt, err := t3ResolveRuntime(l.env, t3Instance{ID: "x", BinaryPath: bin})
		if err != nil || !rt.CLI || rt.Path != bin || rt.Harness != "" || len(rt.Args) != 0 {
			t.Fatalf("%s: %+v err=%v", name, rt, err)
		}
	}
}

func envCount(env []string, key string) int {
	n := 0
	for _, kv := range env {
		if k, _, _ := strings.Cut(kv, "="); strings.EqualFold(k, key) {
			n++
		}
	}
	return n
}

func TestT3SpawnEnvCLI(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	rt := &t3Runtime{Path: "/r/agy", CLI: true}

	got := t3SpawnEnv(env, []string{"PATH=/bin", "GEMINI_API_KEY=k", "AGY_CLI_DISABLE_AUTO_UPDATE=false"}, rt, "/p", "/t", "")
	if !slices.Contains(got, "SSH_CONNECTION=127.0.0.1 0 127.0.0.1 0") || envCount(got, "SSH_CONNECTION") != 1 {
		t.Fatalf("default SSH_CONNECTION: %v", got)
	}
	if !slices.Contains(got, "AGY_CLI_DISABLE_AUTO_UPDATE=true") || envCount(got, "AGY_CLI_DISABLE_AUTO_UPDATE") != 1 {
		t.Fatalf("auto update: %v", got)
	}
	if envCount(got, "GEMINI_API_KEY") != 0 || envCount(got, "ANTIGRAVITY_HARNESS_PATH") != 0 {
		t.Fatalf("removed keys: %v", got)
	}
	for _, want := range []string{"GEMINI_HOME=/p", "AGY_ACP_FORCE_FILE_STORAGE=1", "PYTHONUNBUFFERED=1", "TMPDIR=/t", "PATH=/bin"} {
		if !slices.Contains(got, want) {
			t.Fatalf("missing %s in %v", want, got)
		}
	}

	kept := t3SpawnEnv(env, []string{"SSH_CONNECTION=1.2.3.4 5 6.7.8.9 10", "ssh_connection=dup"}, rt, "/p", "/t", "")
	if !slices.Contains(kept, "SSH_CONNECTION=1.2.3.4 5 6.7.8.9 10") || envCount(kept, "SSH_CONNECTION") != 1 {
		t.Fatalf("kept SSH_CONNECTION: %v", kept)
	}

	empty := t3SpawnEnv(env, []string{"SSH_CONNECTION="}, rt, "/p", "/t", "")
	if !slices.Contains(empty, "SSH_CONNECTION=127.0.0.1 0 127.0.0.1 0") || envCount(empty, "SSH_CONNECTION") != 1 {
		t.Fatalf("empty SSH_CONNECTION: %v", empty)
	}
}

func TestT3SpawnEnvOldRuntimeNoSSH(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	rt := &t3Runtime{Path: "/r/server", Harness: "/r/harness"}
	got := t3SpawnEnv(env, []string{"PATH=/bin", "AGY_CLI_DISABLE_AUTO_UPDATE=false"}, rt, "/p", "/t", "")
	if envCount(got, "SSH_CONNECTION") != 0 || envCount(got, "AGY_CLI_DISABLE_AUTO_UPDATE") != 0 {
		t.Fatalf("old runtime env: %v", got)
	}
	if !slices.Contains(got, "ANTIGRAVITY_HARNESS_PATH=/r/harness") {
		t.Fatalf("missing harness: %v", got)
	}
	// A base SSH_CONNECTION passes through untouched.
	got = t3SpawnEnv(env, []string{"SSH_CONNECTION=a b c d"}, rt, "/p", "/t", "")
	if !slices.Contains(got, "SSH_CONNECTION=a b c d") {
		t.Fatalf("base SSH_CONNECTION lost: %v", got)
	}
}

func TestT3TokenFile(t *testing.T) {
	p := filepath.Join("a", "prof")
	if got := t3TokenFile(p, true); got != filepath.Join(p, "antigravity-acp", "antigravity-oauth-token") {
		t.Fatalf("cli token = %q", got)
	}
	if got := t3TokenFile(p, false); got != filepath.Join(p, "antigravity-acp", "acp_token.json") {
		t.Fatalf("legacy token = %q", got)
	}
	env, _ := newTestEnv(t, nil)
	if t3UsesCLI(env, t3Instance{ID: "antigravity"}) {
		t.Fatal("no runtime must not report CLI")
	}
}

func TestTargetsListsManagedCLIInstance(t *testing.T) {
	l := newCLILayout(t, "linux", "amd64")
	l.active(t)
	touch(t, l.goodRecord(t))
	if err := os.MkdirAll(t3ProfileDir(l.env, "antigravity"), 0o700); err != nil {
		t.Fatal(err)
	}
	var g Antigravity
	var found bool
	for _, tg := range g.Targets(l.env) {
		if tg.ID == t3TargetID("antigravity") {
			found = true
		}
	}
	if !found {
		t.Fatalf("T3 target missing: %+v", g.Targets(l.env))
	}
}

// A custom path may start with ~, and may be a link with another name whose
// target is agy; both are the CLI, like in T3 Code.
func TestT3CustomAgyPathForms(t *testing.T) {
	l := newCLILayout(t, runtime.GOOS, runtime.GOARCH)
	bin := touch(t, filepath.Join(l.env.Home, ".local", "bin", "agy"))
	for _, p := range []string{"~/.local/bin/agy", "  ~/.local/bin/agy  "} {
		rt, err := t3ResolveRuntime(l.env, t3Instance{ID: "x", BinaryPath: p})
		if err != nil || !rt.CLI || rt.Path != bin {
			t.Fatalf("%q: %+v err=%v", p, rt, err)
		}
	}
	if runtime.GOOS != "windows" {
		link := filepath.Join(t.TempDir(), "gagy")
		if err := os.Symlink(bin, link); err != nil {
			t.Fatal(err)
		}
		rt, err := t3ResolveRuntime(l.env, t3Instance{ID: "x", BinaryPath: link})
		if err != nil || !rt.CLI || rt.Path != link {
			t.Fatalf("link: %+v err=%v", rt, err)
		}
	}
	other := touch(t, filepath.Join(t.TempDir(), "something-else"))
	_, err := t3ResolveRuntime(l.env, t3Instance{ID: "x", BinaryPath: other})
	if err == nil || !strings.Contains(err.Error(), "isn't the agy CLI") {
		t.Fatalf("non-agy path: %v", err)
	}
}

func TestT3HomeExpandsTilde(t *testing.T) {
	env, envMap := newTestEnv(t, nil)
	envMap["T3CODE_HOME"] = "~/t3data"
	if got, want := t3BaseDir(env), filepath.Join(env.Home, "t3data"); got != want {
		t.Fatalf("t3BaseDir = %q, want %q", got, want)
	}
	if got := expandHome(env, `~\bin\agy.exe`); got != filepath.Join(env.Home, `bin\agy.exe`) {
		t.Fatalf("backslash form = %q", got)
	}
	if got := expandHome(env, "/abs/agy"); got != "/abs/agy" {
		t.Fatalf("absolute path changed: %q", got)
	}
}
