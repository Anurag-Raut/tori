package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		latest, cur string
		want        bool
	}{
		{"0.5.0", "0.4.0", true},
		{"0.10.0", "0.9.0", true},
		{"0.9.0", "0.10.0", false},
		{"1.0.0", "0.99.99", true},
		{"0.4.0", "0.4.0", false},
		{"0.4.1", "0.4.0", true},
		{"v0.5.0", "0.4.0", true},
		{"0.5.0-beta.1", "0.4.0", false},
		{"0.5.0", "dev", false},
		{"0.5.0", "0.4.0-2-gabc", false},
		{"0.5.0", "", false},
		{"", "0.4.0", false},
		{"garbage", "0.4.0", false},
	}
	for _, c := range cases {
		if got := Newer(c.latest, c.cur); got != c.want {
			t.Errorf("Newer(%q,%q)=%v want %v", c.latest, c.cur, got, c.want)
		}
	}
}

func TestEligible(t *testing.T) {
	for v, want := range map[string]bool{"0.4.0": true, "v1.2.3": true, "dev": false, "": false, "0.4.0-2-gabc": false, "0.4.0-rc1": false} {
		if Eligible(v) != want {
			t.Errorf("Eligible(%q) want %v", v, want)
		}
	}
}

func TestSilenced(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if Silenced(env(nil)) {
		t.Error("empty env should not silence")
	}
	if !Silenced(env(map[string]string{"CI": "true"})) {
		t.Error("CI should silence")
	}
	if !Silenced(env(map[string]string{"TORI_NO_UPDATE_CHECK": "1"})) {
		t.Error("opt-out should silence")
	}
	if Silenced(env(map[string]string{"TORI_NO_UPDATE_CHECK": "0"})) {
		t.Error("0 should not silence")
	}
}

func TestInstallCommand(t *testing.T) {
	cases := []struct{ goos, exe, want string }{
		{"linux", "/usr/lib/node_modules/tori-switch-linux-x64/bin/tori", InstallNPM},
		{"windows", `C:\Users\a\AppData\Roaming\npm\node_modules\tori-switch\bin\tori.exe`, InstallNPM},
		{"darwin", "/Users/a/.local/bin/tori", InstallScript},
		{"linux", "/home/a/node_modules_backup/tori", InstallScript},
		{"windows", `C:\tools\tori.exe`, ReleasesURL},
		{"linux", "", InstallScript},
	}
	for _, c := range cases {
		if got := InstallCommand(c.goos, c.exe); got != c.want {
			t.Errorf("InstallCommand(%q,%q)=%q want %q", c.goos, c.exe, got, c.want)
		}
	}
}

func TestUpdateCommand(t *testing.T) {
	if n, a, ok := UpdateCommand("linux", "/home/a/.local/bin/tori"); !ok || n != "sh" || len(a) != 2 || a[0] != "-c" || a[1] != InstallScript {
		t.Errorf("script install: %q %q %v", n, a, ok)
	}
	if n, a, ok := UpdateCommand("linux", "/usr/lib/node_modules/tori-switch-linux-x64/bin/tori"); !ok || n != "npm" || strings.Join(a, " ") != "install -g tori-switch@latest" {
		t.Errorf("npm install: %q %q %v", n, a, ok)
	}
	if _, _, ok := UpdateCommand("windows", `C:\tools\tori.exe`); ok {
		t.Error("windows without npm should not self-update")
	}
}

func TestMessage(t *testing.T) {
	got := Message("0.5.0", "0.4.0", InstallNPM)
	want := "Tori 0.5.0 is available (you have 0.4.0). Update: npm install -g tori-switch@latest"
	if got != want {
		t.Errorf("got %q", got)
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func servers(t *testing.T, npmBody string, npmCode int, ghBody string, ghCode int) (*httptest.Server, *httptest.Server, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var n, g atomic.Int32
	npm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		if r.Header.Get("User-Agent") != "tori/0.4.0" {
			t.Errorf("bad UA %q", r.Header.Get("User-Agent"))
		}
		w.WriteHeader(npmCode)
		_, _ = w.Write([]byte(npmBody))
	}))
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.Add(1)
		w.WriteHeader(ghCode)
		_, _ = w.Write([]byte(ghBody))
	}))
	t.Cleanup(npm.Close)
	t.Cleanup(gh.Close)
	return npm, gh, &n, &g
}

func newChecker(t *testing.T, npm, gh *httptest.Server, clk *clock) *Checker {
	return &Checker{Version: "0.4.0", Root: t.TempDir(), NPMURL: npm.URL, GitHubURL: gh.URL, Now: clk.now}
}

func TestCacheFreshness(t *testing.T) {
	clk := &clock{time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	npm, gh, _, _ := servers(t, `{"version":"0.5.0"}`, 200, "", 500)
	c := newChecker(t, npm, gh, clk)
	if _, fresh := c.Cached(); fresh {
		t.Fatal("no cache must not be fresh")
	}
	if _, err := c.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if l, fresh := c.Cached(); l != "0.5.0" || !fresh {
		t.Fatalf("got %q fresh=%v", l, fresh)
	}
	clk.t = clk.t.Add(23*time.Hour + 59*time.Minute)
	if _, fresh := c.Cached(); !fresh {
		t.Error("should be fresh at 23h59m")
	}
	clk.t = clk.t.Add(2 * time.Minute)
	if l, fresh := c.Cached(); fresh || l != "0.5.0" {
		t.Errorf("should be stale but keep value, got %q fresh=%v", l, fresh)
	}
}

func TestNPMSuccessSkipsGitHub(t *testing.T) {
	clk := &clock{time.Now()}
	npm, gh, n, g := servers(t, `{"name":"tori-switch","version":"0.5.0"}`, 200, `{"tag_name":"v9.9.9"}`, 200)
	c := newChecker(t, npm, gh, clk)
	got, err := c.Refresh(context.Background())
	if err != nil || got != "0.5.0" || n.Load() != 1 || g.Load() != 0 {
		t.Fatalf("got=%q err=%v npm=%d gh=%d", got, err, n.Load(), g.Load())
	}
	want := "Tori 0.5.0 is available (you have 0.4.0). Update: " + InstallScript
	if msg := c.Notice("linux", "/home/a/.local/bin/tori"); msg != want {
		t.Errorf("notice %q", msg)
	}
}

func TestNPMFailureFallsBackToGitHub(t *testing.T) {
	clk := &clock{time.Now()}
	npm, gh, n, g := servers(t, `oops`, 503, `{"tag_name":"v0.6.0"}`, 200)
	c := newChecker(t, npm, gh, clk)
	got, err := c.Refresh(context.Background())
	if err != nil || got != "0.6.0" || n.Load() != 1 || g.Load() != 1 {
		t.Fatalf("got=%q err=%v npm=%d gh=%d", got, err, n.Load(), g.Load())
	}
	if l, _ := c.Cached(); l != "0.6.0" {
		t.Errorf("cached %q", l)
	}
}

func TestBothFailNoMessage(t *testing.T) {
	clk := &clock{time.Now()}
	npm, gh, _, _ := servers(t, `bad`, 500, `{"tag_name":"nope"}`, 200)
	c := newChecker(t, npm, gh, clk)
	if _, err := c.Refresh(context.Background()); err == nil {
		t.Fatal("expected error")
	}
	if msg := c.Notice("linux", ""); msg != "" {
		t.Errorf("unexpected notice %q", msg)
	}
	// The attempt is recorded, so we do not retry on every command.
	if _, fresh := c.Cached(); !fresh {
		t.Error("failed attempt should still be throttled")
	}
}

func TestFailureKeepsPreviousValue(t *testing.T) {
	clk := &clock{time.Now()}
	npm, gh, _, _ := servers(t, `bad`, 500, `bad`, 500)
	c := newChecker(t, npm, gh, clk)
	_ = os.WriteFile(filepath.Join(c.Root, cacheFileName), []byte(`{"checkedAt":"2000-01-01T00:00:00Z","latest":"0.5.0"}`), 0o600)
	_, _ = c.Refresh(context.Background())
	if l, _ := c.Cached(); l != "0.5.0" {
		t.Errorf("lost previous value: %q", l)
	}
}

func TestNoNoticeForDevOrCurrent(t *testing.T) {
	clk := &clock{time.Now()}
	npm, gh, _, _ := servers(t, `{"version":"0.5.0"}`, 200, "", 500)
	for _, v := range []string{"dev", "0.4.0-2-gabc", "0.5.0", "0.6.0"} {
		c := newChecker(t, npm, gh, clk)
		c.Version = v
		_ = os.WriteFile(filepath.Join(c.Root, cacheFileName), []byte(`{"checkedAt":"`+clk.t.Format(time.RFC3339)+`","latest":"0.5.0"}`), 0o600)
		if msg := c.Notice("linux", ""); msg != "" {
			t.Errorf("version %q got notice %q", v, msg)
		}
	}
}

func TestStartRefreshSkipsWhenFreshOrIneligible(t *testing.T) {
	clk := &clock{time.Now()}
	npm, gh, n, _ := servers(t, `{"version":"0.5.0"}`, 200, "", 500)
	c := newChecker(t, npm, gh, clk)
	c.StartRefresh()
	c.Wait(2 * time.Second)
	if n.Load() != 1 {
		t.Fatalf("expected 1 request, got %d", n.Load())
	}
	c.StartRefresh() // fresh now
	c.Wait(time.Second)
	if n.Load() != 1 {
		t.Errorf("fresh cache should not refetch, got %d", n.Load())
	}
	d := newChecker(t, npm, gh, clk)
	d.Version = "dev"
	d.StartRefresh()
	d.Wait(time.Second)
	if n.Load() != 1 {
		t.Errorf("dev build must not fetch, got %d", n.Load())
	}
}
