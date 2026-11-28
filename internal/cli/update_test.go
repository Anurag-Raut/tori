package cli

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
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
	_, errOut, seen := runWithUpdate(env, updateChecker(t))
	if seen == nil || !strings.Contains(seen.UpdateNotice, "Tori 0.5.0 is available") {
		t.Fatalf("picker env missing notice: %+v", seen)
	}
	if strings.Contains(errOut, "is available") {
		t.Errorf("picker must not also print to stderr: %q", errOut)
	}
}
