package cli

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Anurag-Raut/tori/internal/provider"
	"github.com/Anurag-Raut/tori/internal/update"
)

func updateChecker(t *testing.T) *update.Checker {
	t.Helper()
	root := t.TempDir()
	now := time.Now()
	data := `{"checkedAt":"` + now.Format(time.RFC3339) + `","latest":"0.5.0"}`
	if err := os.WriteFile(filepath.Join(root, "update-check.json"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return &update.Checker{Version: "0.4.0", Root: root, Now: func() time.Time { return now }}
}

func runWithUpdate(env *provider.Env, u *update.Checker, args ...string) (string, string, *provider.Env) {
	var outBuf, errBuf bytes.Buffer
	var seen *provider.Env
	Run(env, args, "0.4.0", IO{
		Stdin: strings.NewReader(""), Stdout: &outBuf, Stderr: &errBuf, IsTTY: true, Update: u,
	}, func(e *provider.Env) int { seen = e; return 0 })
	return outBuf.String(), errBuf.String(), seen
}

func noNetEnv(t *testing.T) *provider.Env {
	env, _ := setupCLIEnv(t, roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return nil, errors.New("no net")
	}))
	return env
}

func TestUpdateNoticeCLI(t *testing.T) {
	env := noNetEnv(t)
	const want = "Tori 0.5.0 is available (you have 0.4.0). Update: "

	out, errOut, _ := runWithUpdate(env, updateChecker(t), "help")
	if !strings.Contains(errOut, want) {
		t.Errorf("expected notice on stderr, got %q", errOut)
	}
	if strings.Contains(out, want) {
		t.Error("notice must not go to stdout")
	}

	for _, args := range [][]string{{"help", "--json"}, {"__open-url", "x"}} {
		_, errOut, _ = runWithUpdate(env, updateChecker(t), args...)
		if strings.Contains(errOut, "is available") {
			t.Errorf("%v should be silent, got %q", args, errOut)
		}
	}

	// No checker (non-TTY, CI, opt-out) means silence.
	_, errOut, _ = runWithUpdate(env, nil, "help")
	if strings.Contains(errOut, "is available") {
		t.Errorf("nil checker should be silent, got %q", errOut)
	}

	// Dev builds are silent.
	dev := updateChecker(t)
	dev.Version = "dev"
	_, errOut, _ = runWithUpdate(env, dev, "help")
	if strings.Contains(errOut, "is available") {
		t.Errorf("dev build should be silent, got %q", errOut)
	}
}

func TestUpdateNoticeGoesToPicker(t *testing.T) {
	env := noNetEnv(t)
	var outBuf, errBuf bytes.Buffer
	var seen *provider.Env
	var during string
	Run(env, nil, "0.4.0", IO{
		Stdin: strings.NewReader(""), Stdout: &outBuf, Stderr: &errBuf, IsTTY: true, Update: updateChecker(t),
	}, func(e *provider.Env) int {
		seen = e
		during = errBuf.String()
		return 0
	})
	if seen == nil || !strings.Contains(seen.UpdateNotice, "Tori 0.5.0 is available") {
		t.Fatalf("picker env missing notice: %+v", seen)
	}
	if during != "" {
		t.Errorf("picker must not print to stderr while running: %q", during)
	}
	if !strings.Contains(errBuf.String(), "Tori 0.5.0 is available") {
		t.Errorf("expected notice after picker exits, got %q", errBuf.String())
	}
	if runtime.GOOS == "windows" {
		if strings.Contains(errBuf.String(), "Update now?") {
			t.Errorf("windows without npm must not prompt: %q", errBuf.String())
		}
		if !strings.Contains(errBuf.String(), update.ReleasesURL) {
			t.Errorf("expected release link after picker exits, got %q", errBuf.String())
		}
		return
	}
	if !strings.Contains(errBuf.String(), "Update now? [y/N]") {
		t.Errorf("expected update prompt after picker exits, got %q", errBuf.String())
	}
}

func stubInstall(t *testing.T, err error) *[]string {
	t.Helper()
	prev := runInstall
	t.Cleanup(func() { runInstall = prev })
	var got []string
	runInstall = func(name string, args []string, _ io.Reader, _, _ io.Writer) error {
		got = append([]string{name}, args...)
		return err
	}
	return &got
}

func TestPromptUpdateYesRunsInstallScript(t *testing.T) {
	got := stubInstall(t, nil)
	var errBuf bytes.Buffer
	ok := promptUpdate(IO{
		Stdin: strings.NewReader("y\n"), Stdout: &bytes.Buffer{}, Stderr: &errBuf, IsTTY: true,
	}, "linux", "/home/a/.local/bin/tori", "Tori 0.5.0 is available (you have 0.4.0). Update: "+update.InstallScript)
	if !ok {
		t.Fatal("expected update to succeed")
	}
	want := []string{"sh", "-c", update.InstallScript}
	if strings.Join(*got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("ran %q, want %q", *got, want)
	}
	if !strings.Contains(errBuf.String(), "Update now? [y/N]") {
		t.Errorf("missing prompt: %q", errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "Re-run tori") {
		t.Errorf("missing restart hint: %q", errBuf.String())
	}
}

func TestPromptUpdateYesRunsNPMForNodeInstall(t *testing.T) {
	got := stubInstall(t, nil)
	exe := "/home/a/.nvm/versions/node/v24/lib/node_modules/tori-switch/node_modules/tori-switch-linux-x64/bin/tori"
	promptUpdate(IO{
		Stdin: strings.NewReader("yes\n"), Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, IsTTY: true,
	}, "linux", exe, "notice")
	want := []string{"npm", "install", "-g", "tori-switch@latest"}
	if strings.Join(*got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("ran %q, want %q", *got, want)
	}
}

func TestPromptUpdateDefaultNo(t *testing.T) {
	for _, in := range []string{"", "\n", "n\n", "no\n", "maybe\n"} {
		got := stubInstall(t, nil)
		var errBuf bytes.Buffer
		if promptUpdate(IO{
			Stdin: strings.NewReader(in), Stdout: &bytes.Buffer{}, Stderr: &errBuf, IsTTY: true,
		}, "linux", "/home/a/.local/bin/tori", "notice") {
			t.Errorf("input %q: expected no update", in)
		}
		if len(*got) != 0 {
			t.Errorf("input %q: ran %q", in, *got)
		}
	}
}

func TestPromptUpdateNonTTYOnlyPrintsNotice(t *testing.T) {
	got := stubInstall(t, nil)
	var errBuf bytes.Buffer
	promptUpdate(IO{
		Stdin: strings.NewReader("y\n"), Stdout: &bytes.Buffer{}, Stderr: &errBuf, IsTTY: false,
	}, "linux", "/home/a/.local/bin/tori", "notice")
	if len(*got) != 0 {
		t.Errorf("ran %q without a terminal", *got)
	}
	if strings.Contains(errBuf.String(), "Update now?") || !strings.Contains(errBuf.String(), "notice") {
		t.Errorf("unexpected stderr: %q", errBuf.String())
	}
}

func TestPromptUpdateWindowsWithoutNPMDoesNotPrompt(t *testing.T) {
	got := stubInstall(t, nil)
	var errBuf bytes.Buffer
	promptUpdate(IO{
		Stdin: strings.NewReader("y\n"), Stdout: &bytes.Buffer{}, Stderr: &errBuf, IsTTY: true,
	}, "windows", `C:\tools\tori.exe`, update.Message("0.5.0", "0.4.0", update.ReleasesURL))
	if len(*got) != 0 {
		t.Errorf("ran %q", *got)
	}
	if strings.Contains(errBuf.String(), "Update now?") || !strings.Contains(errBuf.String(), update.ReleasesURL) {
		t.Errorf("unexpected stderr: %q", errBuf.String())
	}
}

func TestPromptUpdateFailureShowsManualCommand(t *testing.T) {
	stubInstall(t, errors.New("boom"))
	var errBuf bytes.Buffer
	ok := promptUpdate(IO{
		Stdin: strings.NewReader("y\n"), Stdout: &bytes.Buffer{}, Stderr: &errBuf, IsTTY: true,
	}, "linux", "/home/a/.local/bin/tori", "notice")
	if ok {
		t.Fatal("expected failure")
	}
	if !strings.Contains(errBuf.String(), "update failed: boom") {
		t.Errorf("missing error: %q", errBuf.String())
	}
	if !strings.Contains(errBuf.String(), "Update manually: "+update.InstallScript) {
		t.Errorf("missing manual command: %q", errBuf.String())
	}
}
