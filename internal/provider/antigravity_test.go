package provider

import (
	"bytes"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/Anurag-Raut/tori/internal/config"
	"github.com/Anurag-Raut/tori/internal/store"
)

type memKeyring struct {
	mu     sync.Mutex
	items  map[string]string
	gets   int
	writes int
}

func newMemKeyring() *memKeyring {
	return &memKeyring{items: map[string]string{}}
}

func (k *memKeyring) Get(service, user string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.gets++
	v, ok := k.items[service+"\x00"+user]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}

func (k *memKeyring) Set(service, user, secret string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.writes++
	k.items[service+"\x00"+user] = secret
	return nil
}

func (k *memKeyring) Delete(service, user string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.writes++
	delete(k.items, service+"\x00"+user)
	return nil
}

type agyFixture struct {
	warns   []string
	onRun   func()
	env     *Env
	envMap  map[string]string
	keyring *memKeyring
	bin     string
	ran     [][]string
	runErr  error
	clock   time.Time
}

// newAgyFixture returns an env with agy installed and a recording command runner.
func newAgyFixture(t *testing.T, rt http.RoundTripper) *agyFixture {
	t.Helper()
	env, envMap := newTestEnv(t, rt)
	f := &agyFixture{env: env, envMap: envMap, keyring: newMemKeyring(), clock: env.now()}
	f.bin = filepath.Join(env.Home, ".local", "bin", "agy")
	if err := store.WriteBytesAtomic(f.bin, []byte("stub"), 0o700, false); err != nil {
		t.Fatal(err)
	}
	env.Keyring = f.keyring
	env.Now = func() time.Time { return f.clock }
	env.RunCommand = func(cmd *exec.Cmd) error {
		f.ran = append(f.ran, cmd.Args)
		if f.runErr == nil && f.onRun != nil {
			f.onRun()
		}
		return f.runErr
	}
	env.Warn = func(m string) { f.warns = append(f.warns, m) }
	return f
}

func (f *agyFixture) tick() { f.clock = f.clock.Add(time.Minute) }

func (f *agyFixture) current(t *testing.T) int {
	t.Helper()
	g := &Antigravity{}
	accts, err := g.Slots(f.env)
	if err != nil {
		t.Fatal(err)
	}
	if cur := g.Current(f.env, accts); cur != nil {
		return *cur
	}
	return 0
}

func (f *agyFixture) login(t *testing.T, name string) {
	t.Helper()
	f.tick()
	if _, err := (&Antigravity{}).Login(f.env, name); err != nil {
		t.Fatalf("login %q: %v", name, err)
	}
}

func storedFiles(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(filepath.Join(root, "antigravity"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, d.Name())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func TestAntigravityNotInstalled(t *testing.T) {
	env, _ := newTestEnv(t, nil)
	env.RunCommand = func(cmd *exec.Cmd) error {
		t.Fatalf("unexpected command: %v", cmd.Args)
		return nil
	}
	g := &Antigravity{}

	st, err := g.Status(env)
	if err != nil || st.LoggedIn || !strings.Contains(st.Message, "tori g install") {
		t.Fatalf("unexpected status: %+v err=%v", st, err)
	}
	for name, run := range map[string]func() error{
		"login":  func() error { _, err := g.Login(env, "work"); return err },
		"logout": func() error { _, err := g.Logout(env); return err },
		"add":    func() error { _, err := g.Add(env, []string{"work"}); return err },
	} {
		if err := run(); err == nil || !strings.Contains(err.Error(), "tori g install") {
			t.Fatalf("%s: expected install hint, got %v", name, err)
		}
	}
	if slots, _ := g.Slots(env); len(slots) != 0 {
		t.Fatalf("expected no accounts saved, got %+v", slots)
	}
}

func TestAntigravityInstallRunsOfficialInstaller(t *testing.T) {
	cases := []struct {
		goos string
		bin  []string
		want []string
	}{
		{"linux", []string{".local", "bin", "agy"}, []string{"bash", "-c", "set -o pipefail; curl -fsSL https://antigravity.google/cli/install.sh | bash"}},
		{"windows", []string{"AppData", "Local", "agy", "bin", "agy.exe"}, []string{"powershell", "-NoProfile", "-Command", "irm https://antigravity.google/cli/install.ps1 | iex"}},
	}
	for _, tc := range cases {
		env, _ := newTestEnv(t, nil)
		env.GOOS = tc.goos
		var ran [][]string
		env.RunCommand = func(cmd *exec.Cmd) error {
			ran = append(ran, cmd.Args)
			return store.WriteBytesAtomic(filepath.Join(append([]string{env.Home}, tc.bin...)...), []byte("stub"), 0o700, false)
		}
		g := &Antigravity{}
		if _, err := g.Install(env); err != nil {
			t.Fatalf("%s install: %v", tc.goos, err)
		}
		if len(ran) != 1 || !reflect.DeepEqual(ran[0], tc.want) {
			t.Fatalf("%s ran %q, want %q", tc.goos, ran, tc.want)
		}
		// A second install finds agy and runs nothing.
		out, err := g.Install(env)
		if err != nil || len(ran) != 1 || !strings.Contains(out[0], "already installed") {
			t.Fatalf("%s reinstall: out=%v ran=%d err=%v", tc.goos, out, len(ran), err)
		}
	}
}

// agyLoginJSON is the login agy keeps. The spacing and the trailing newline are
// deliberate: Tori must write back exactly the bytes it read.
func agyLoginJSON(rt, email string) string {
	return "{\"token\": {\"access_token\":\"at-" + rt + "\",\"token_type\":\"Bearer\",\"refresh_token\":\"" + rt +
		"\",\"expiry\":\"2030-01-01T00:00:00Z\",\"expires_in\":3599},\"auth_method\":\"consumer\",\"id_token_email\":\"" + email + "\"}\n"
}

const agyKeyringKey = agyKeyringService + "\x00" + agyKeyringUser

func (f *agyFixture) live(t *testing.T) string {
	t.Helper()
	return f.keyring.items[agyKeyringKey]
}

func (f *agyFixture) setLive(raw string) { f.keyring.items[agyKeyringKey] = raw }

func TestAntigravityAddCurrentSwitchViaKeyring(t *testing.T) {
	f := newAgyFixture(t, nil)
	g := &Antigravity{}
	a, b := agyLoginJSON("rt-alice", "alice@example.com"), agyLoginJSON("rt-bob", "bob@example.com")

	f.setLive(a)
	out, err := g.Add(f.env, nil)
	if err != nil || !strings.Contains(strings.Join(out, "\n"), "Added slot 1: alice@example.com (agy)") {
		t.Fatalf("add a: %v %v", out, err)
	}
	f.setLive(b)
	if out, err = g.Add(f.env, []string{"bob-work"}); err != nil || !strings.Contains(strings.Join(out, "\n"), "Added slot 2") {
		t.Fatalf("add b: %v %v", out, err)
	}
	if cur := f.current(t); cur != 2 {
		t.Fatalf("current = %d, want 2 (live)", cur)
	}
	// Re-adding updates the same slot instead of making a new one.
	if out, err = g.Add(f.env, nil); err != nil || !strings.Contains(strings.Join(out, "\n"), "Updated slot 2") {
		t.Fatalf("re-add: %v %v", out, err)
	}
	if slots, _ := g.Slots(f.env); len(slots) != 2 {
		t.Fatalf("slots = %d", len(slots))
	}

	// agy rotated bob's token. Switching saves the live copy first.
	rotated := agyLoginJSON("rt-bob-2", "bob@example.com")
	f.setLive(rotated)
	out, err = Switch(f.env, g, "1")
	if err != nil {
		t.Fatal(err)
	}
	if f.live(t) != a {
		t.Fatalf("live login is not alice's exact bytes: %q", f.live(t))
	}
	if len(f.ran) != 0 {
		t.Fatalf("a saved login must not start a sign-in: %q", f.ran)
	}
	if !strings.Contains(strings.Join(out, "\n"), "Restart agy and the Antigravity App") {
		t.Fatalf("out = %v", out)
	}
	if cur := f.current(t); cur != 1 {
		t.Fatalf("current = %d, want 1", cur)
	}
	if got := g.SignedInTargets(f.env, mustSlot(t, g, f.env, 1)); !reflect.DeepEqual(got, []string{"agy"}) {
		t.Fatalf("live on %v", got)
	}
	if got := g.SignedInTargets(f.env, mustSlot(t, g, f.env, 2)); len(got) != 0 {
		t.Fatalf("bob is not live: %v", got)
	}
	if _, err := Switch(f.env, g, "bob-work"); err != nil {
		t.Fatal(err)
	}
	if f.live(t) != rotated {
		t.Fatalf("bob's rotated login was not kept: %q", f.live(t))
	}
	// Switching to the live account is a no-op that keeps the bytes.
	out, err = Switch(f.env, g, "2")
	if err != nil || f.live(t) != rotated || !strings.Contains(strings.Join(out, "\n"), "already uses this login") {
		t.Fatalf("no-op switch: %v %v", out, err)
	}

	// Encrypted at rest, and the key sits in the keyring, not on disk.
	assertNoPlaintext(t, f.env.Root, "rt-alice", "rt-bob", "at-rt-")
	if _, ok := f.keyring.items["tori\x00vault-key"]; !ok {
		t.Fatal("the vault key is not in the keyring")
	}
	if fileExists(filepath.Join(f.env.Root, "vault.key")) {
		t.Fatal("a key file exists although the keyring works")
	}
	raw, _ := os.ReadFile(filepath.Join(mustSlot(t, g, f.env, 1).Dir, "logins", "agy.enc"))
	if !vaultSealed(raw) {
		t.Fatalf("saved login is not sealed: %q", raw)
	}
}

func TestAntigravityAppFileOnlyAddAndSwitch(t *testing.T) {
	f := newAgyFixture(t, nil)
	f.env.Keyring = nil
	g := &Antigravity{}
	app := filepath.Join(f.env.Home, ".gemini", "jetski-standalone-oauth-token")
	a, b := agyLoginJSON("rt-app-a", "a@example.com"), agyLoginJSON("rt-app-b", "b@example.com")
	if err := store.WriteBytesAtomic(app, []byte(a), 0o600, false); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteBytesAtomic(app, []byte(b), 0o600, false); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(app)
	if err != nil || string(got) != a {
		t.Fatalf("app file = %q, err = %v", got, err)
	}
	if fileExists(filepath.Join(f.env.Home, ".gemini", "antigravity-cli", "antigravity-oauth-token")) {
		t.Fatal("CLI token file should not be created when only the App file existed")
	}
}

func TestMatchProgram(t *testing.T) {
	cases := []struct {
		comm    string
		program string
		want    bool
	}{
		{"T3 Code\n", "t3", true},
		{"t3-code", "t3", true},
		{"t3code-helper", "t3", true},
		{"Antigravity", "antigravity-app", true},
		{"/Applications/Antigravity.app/Contents/MacOS/Antigravity", "antigravity-app", true},
		{"/usr/bin/antigravity", "antigravity-app", true},
		{"antigravity-acp", "antigravity-app", false},
		{"agy", "antigravity-app", false},
		{"", "t3", false},
	}
	for _, tc := range cases {
		if got := matchProgram(tc.comm, tc.program); got != tc.want {
			t.Errorf("matchProgram(%q, %q) = %v, want %v", tc.comm, tc.program, got, tc.want)
		}
	}
}

func vaultSealed(b []byte) bool { return bytes.HasPrefix(b, []byte("TORI1")) }

func TestAntigravitySwitchViaTokenFilesKeepsBytes(t *testing.T) {
	f := newAgyFixture(t, nil)
	f.env.Keyring = nil // no keyring: agy and the App use their token files
	g := &Antigravity{}
	cli := filepath.Join(f.env.Home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	app := filepath.Join(f.env.Home, ".gemini", "jetski-standalone-oauth-token")
	a, b := agyLoginJSON("rt-alice", "alice@example.com"), agyLoginJSON("rt-bob", "bob@example.com")
	write := func(p, s string) {
		if err := store.WriteBytesAtomic(p, []byte(s), 0o600, false); err != nil {
			t.Fatal(err)
		}
	}
	read := func(p string) string { raw, _ := os.ReadFile(p); return string(raw) }

	write(cli, a)
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	write(cli, b)
	write(app, b)
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	if !fileExists(filepath.Join(f.env.Root, "vault.key")) {
		t.Fatal("expected a key file without a keyring")
	}
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	// Written where it was read, and to the App's file because that exists.
	if read(cli) != a || read(app) != a {
		t.Fatalf("cli=%q app=%q", read(cli), read(app))
	}
	if st, err := os.Stat(cli); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Fatalf("mode: %v %v", st, err)
	}
	if _, err := Switch(f.env, g, "2"); err != nil {
		t.Fatal(err)
	}
	if read(cli) != b || read(app) != b {
		t.Fatalf("cli=%q app=%q", read(cli), read(app))
	}
	if len(f.ran) != 0 {
		t.Fatalf("no sign-in expected, ran %q", f.ran)
	}
	assertNoPlaintext(t, f.env.Root, "rt-alice", "rt-bob")
}

func TestAntigravitySwitchWarnsWhenLiveLoginIsNotSaved(t *testing.T) {
	f := newAgyFixture(t, nil)
	g := &Antigravity{}
	f.setLive(agyLoginJSON("rt-alice", "alice@example.com"))
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	f.setLive(agyLoginJSON("rt-carol", "carol@example.com"))
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	if want := "The current agy login isn't saved; run `tori g add` first to keep it."; !slices.Contains(f.warns, want) {
		t.Fatalf("warnings = %q", f.warns)
	}
}

func TestAntigravitySwitchWarnsWhenAppRuns(t *testing.T) {
	f := newAgyFixture(t, nil)
	g := &Antigravity{}
	f.setLive(agyLoginJSON("rt-a", "a@example.com"))
	_, _ = g.Add(f.env, nil)
	f.setLive(agyLoginJSON("rt-b", "b@example.com"))
	_, _ = g.Add(f.env, nil)
	f.env.ProcessRunning = func(p string) bool { return p == "antigravity-app" }
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	if want := "The Antigravity App is running; restart it now so it doesn't keep using the old login."; !slices.Contains(f.warns, want) {
		t.Fatalf("warnings = %q", f.warns)
	}
}

func TestAntigravitySwitchSignsInOnlyWithoutSavedLogin(t *testing.T) {
	f := newAgyFixture(t, nil)
	g := &Antigravity{}
	f.setLive(agyLoginJSON("rt-alice", "alice@example.com"))
	if _, err := g.Add(f.env, nil); err != nil {
		t.Fatal(err)
	}
	// An account saved by an older Tori: a name and no login.
	old := store.Slot{Number: 2, Dir: store.SlotDir(f.env.Root, g.Key(), 2), Meta: store.Meta{Alias: "old"}}
	if err := store.WriteJSONAtomic(filepath.Join(old.Dir, "meta.json"), old.Meta, 0o600, false); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteJSONAtomic(filepath.Join(old.Dir, agyAccountFile), map[string]any{"signedInAt": 5}, 0o600, false); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	f.env.Stdout = &out
	newLogin := agyLoginJSON("rt-old", "old@example.com")
	f.onRun = func() { f.setLive(newLogin) }

	// A sign-in that fails changes nothing.
	f.runErr = errors.New("exit status 1")
	if _, err := Switch(f.env, g, "old"); err == nil || !strings.Contains(err.Error(), "didn't finish") {
		t.Fatalf("expected sign-in failure, got %v", err)
	}
	f.runErr = nil
	if _, err := Switch(f.env, g, "old"); err != nil {
		t.Fatal(err)
	}
	if want := []string{f.bin, "acp", "--login"}; !reflect.DeepEqual(f.ran[len(f.ran)-1], want) {
		t.Fatalf("ran %q", f.ran)
	}
	n := len(f.ran)
	slot := mustSlot(t, g, f.env, 2)
	if slot.Meta.Email != "old@example.com" || slot.Meta.Alias != "old" || slot.Meta.Fingerprints[TargetAgy] == "" {
		t.Fatalf("the sign-in was not captured: %+v", slot.Meta)
	}
	// The next switches are silent swaps.
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := Switch(f.env, g, "old"); err != nil {
		t.Fatal(err)
	}
	if len(f.ran) != n || f.live(t) != newLogin {
		t.Fatalf("a second sign-in ran (%d) or bytes differ", len(f.ran)-n)
	}
	// A sign-in as someone else is refused, and saved nowhere.
	f.setLive(agyLoginJSON("rt-alice", "alice@example.com"))
	_ = os.Remove(filepath.Join(slot.Dir, "logins", "agy.enc"))
	f.onRun = func() { f.setLive(agyLoginJSON("rt-mallory", "mallory@example.com")) }
	if _, err := Switch(f.env, g, "old"); err == nil || !strings.Contains(err.Error(), "signed in as mallory@example.com, not old@example.com") {
		t.Fatalf("err = %v", err)
	}
}

func TestAntigravityLoginSavesAndNamesAccounts(t *testing.T) {
	f := newAgyFixture(t, nil)
	g := &Antigravity{}
	f.onRun = func() { f.setLive(agyLoginJSON("rt-work", "work@example.com")) }
	out, err := g.Login(f.env, "work")
	if err != nil || !strings.Contains(strings.Join(out, "\n"), "Added slot 1: work@example.com") {
		t.Fatalf("login: %v %v", out, err)
	}
	if want := []string{f.bin, "acp", "--login"}; !reflect.DeepEqual(f.ran[0], want) {
		t.Fatalf("ran %q", f.ran)
	}
	slot := mustSlot(t, g, f.env, 1)
	if slot.Meta.Alias != "work" || slot.Meta.Email != "work@example.com" {
		t.Fatalf("meta = %+v", slot.Meta)
	}
	if _, err := g.Login(f.env, "--oops"); err == nil || len(f.ran) != 1 {
		t.Fatalf("expected an option to be rejected before sign-in, err=%v ran=%q", err, f.ran)
	}
	// Signing in again by name reuses the slot, and the same account under a new name too.
	if _, err := g.Login(f.env, "work"); err != nil {
		t.Fatal(err)
	}
	if slots, _ := g.Slots(f.env); len(slots) != 1 {
		t.Fatalf("slots = %d", len(slots))
	}
	// Another account in the named slot is refused.
	f.onRun = func() { f.setLive(agyLoginJSON("rt-other", "other@example.com")) }
	if _, err := g.Login(f.env, "work"); err == nil || !strings.Contains(err.Error(), "not work@example.com") {
		t.Fatalf("err = %v", err)
	}
}

func TestAntigravityAddNeedsALogin(t *testing.T) {
	f := newAgyFixture(t, nil)
	g := &Antigravity{}
	if _, err := g.Add(f.env, nil); err == nil || !strings.Contains(err.Error(), "no Antigravity login to save") {
		t.Fatalf("err = %v", err)
	}
	if _, err := g.Add(f.env, []string{"--oops"}); err == nil {
		t.Fatal("expected an option to be rejected")
	}
	// A login without a refresh token can't be told apart, so it isn't saved.
	f.setLive(`{"token":{"access_token":"at"}}`)
	if _, err := g.Add(f.env, nil); err == nil {
		t.Fatal("expected a login without refresh token to be refused")
	}
}

func TestAntigravityLogoutWarnsAndKeepsSavedLogins(t *testing.T) {
	f := newAgyFixture(t, nil)
	g := &Antigravity{}
	f.setLive(agyLoginJSON("rt-a", "a@example.com"))
	_, _ = g.Add(f.env, nil)
	if _, err := g.Logout(f.env); err != nil {
		t.Fatal(err)
	}
	if want := []string{f.bin, "-i", "/logout"}; !reflect.DeepEqual(f.ran[len(f.ran)-1], want) {
		t.Fatalf("logout ran %q", f.ran)
	}
	if !slices.Contains(f.warns, "Signing out may cancel this login at Google, so its saved copy may stop working.") {
		t.Fatalf("warnings = %q", f.warns)
	}
	if slots, _ := g.Slots(f.env); len(slots) != 1 {
		t.Fatal("logout must keep the saved account")
	}
}

func TestSlotsKeepWorkingAfterRenumbering(t *testing.T) {
	f := newAgyFixture(t, nil)
	g := &Antigravity{}
	a, b := agyLoginJSON("rt-a", "a@example.com"), agyLoginJSON("rt-b", "b@example.com")
	f.setLive(a)
	_, _ = g.Add(f.env, nil)
	f.setLive(b)
	_, _ = g.Add(f.env, nil)
	slots, _ := g.Slots(f.env)
	if _, err := Remove(f.env, g, slots[0]); err != nil {
		t.Fatal(err)
	}
	f.setLive(agyLoginJSON("rt-z", "z@example.com"))
	_, _ = g.Add(f.env, nil)
	// b moved to slot 1 and still opens (the sealing name doesn't hold a slot number).
	if _, err := Switch(f.env, g, "b@example.com"); err != nil {
		t.Fatal(err)
	}
	if f.live(t) != b {
		t.Fatalf("live = %q", f.live(t))
	}
}

func TestAntigravityNoSecretsInOutput(t *testing.T) {
	f := newAgyFixture(t, nil)
	g := &Antigravity{}
	var out strings.Builder
	f.env.Stdout = &out
	f.setLive(agyLoginJSON("rt-secret-a", "a@example.com"))
	lines, _ := g.Add(f.env, nil)
	f.setLive(agyLoginJSON("rt-secret-b", "b@example.com"))
	more, _ := g.Add(f.env, nil)
	sw, _ := Switch(f.env, g, "1")
	all := out.String() + strings.Join(lines, "\n") + strings.Join(more, "\n") + strings.Join(sw, "\n") + strings.Join(f.warns, "\n")
	for _, s := range []string{"rt-secret", "at-rt-", "vault-key"} {
		if strings.Contains(all, s) {
			t.Fatalf("output contains %q:\n%s", s, all)
		}
	}
	for k, v := range f.keyring.items {
		if strings.HasPrefix(k, "tori\x00") && strings.Contains(all, v) {
			t.Fatal("the key was printed")
		}
	}
}

func TestAntigravityLegacyTokenCleanup(t *testing.T) {
	f := newAgyFixture(t, nil)
	g := &Antigravity{}
	dir1 := store.SlotDir(f.env.Root, g.Key(), 1)
	dir2 := store.SlotDir(f.env.Root, g.Key(), 2)
	for path, v := range map[string]any{
		filepath.Join(dir1, "auth.json"):      map[string]any{"refreshToken": "rt"},
		filepath.Join(dir1, "access.json"):    map[string]any{"accessToken": "at"},
		filepath.Join(dir1, "meta.json"):      store.Meta{Email: "a@example.com", Alias: "work"},
		filepath.Join(dir2, "acp_token.json"): map[string]any{"refresh_token": "rt"},
		filepath.Join(dir2, "meta.json"):      store.Meta{Alias: "old"},
	} {
		if err := store.WriteJSONAtomic(path, v, 0o600, false); err != nil {
			t.Fatal(err)
		}
	}

	if slots, _ := g.Slots(f.env); len(slots) != 2 || f.current(t) != 0 {
		t.Fatalf("old slots: %d, current=%d", len(slots), f.current(t))
	}
	if files := g.LegacyTokenFiles(f.env); len(files) != 3 {
		t.Fatalf("legacy files = %v", files)
	}
	n, err := g.DeleteLegacyTokens(f.env)
	if err != nil || n != 3 {
		t.Fatalf("cleanup: n=%d err=%v", n, err)
	}
	slots, _ := g.Slots(f.env)
	if len(slots) != 2 || slots[0].Meta.Email != "a@example.com" || slots[1].Meta.Alias != "old" {
		t.Fatalf("accounts lost by cleanup: %+v", slots)
	}
	if got, want := storedFiles(t, f.env.Root), []string{"account.json", "meta.json"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("files after cleanup %v, want %v", got, want)
	}
}

func agyQuotaTransport(t *testing.T, email *string, calls *int) http.RoundTripper {
	var mu sync.Mutex
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		defer mu.Unlock()
		*calls++
		if got := req.Header.Get("Authorization"); got != "Bearer live-access" {
			t.Errorf("unexpected authorization %q", got)
		}
		switch req.URL.String() {
		case agyUserinfoURL:
			return jsonResponse(200, map[string]any{"email": *email}), nil
		case agyDailyEndpoint + "/v1internal:retrieveUserQuotaSummary":
			return jsonResponse(200, map[string]any{}), nil // empty: try the next endpoint
		case agyProdEndpoint + "/v1internal:retrieveUserQuotaSummary":
			return jsonResponse(500, map[string]any{"error": "boom"}), nil
		case agyDailyEndpoint + "/v1internal:fetchAvailableModels":
			return jsonResponse(200, map[string]any{
				"models": map[string]any{
					"gemini-2.5-pro": map[string]any{
						"modelProvider":   "MODEL_PROVIDER_GOOGLE",
						"quotaInfo":       map[string]any{"remainingFraction": 0.75},
						"weeklyQuotaInfo": map[string]any{"remainingFraction": 0.4},
					},
				},
			}), nil
		default:
			t.Errorf("unexpected URL: %s", req.URL.String())
			return nil, errors.New("unexpected")
		}
	})
}

func agyTokenJSON(access string, expiry time.Time) string {
	return agyTokenJSONFor(access, "never-used", expiry)
}

func agyTokenJSONFor(access, refresh string, expiry time.Time) string {
	return `{"token":{"access_token":"` + access + `","refresh_token":"` + refresh + `","expiry":"` +
		expiry.Format(time.RFC3339Nano) + `"},"auth_method":"consumer"}`
}

func TestAntigravityQuotaOnlyForSignedInAccount(t *testing.T) {
	email := "work@example.com"
	calls := 0
	f := newAgyFixture(t, agyQuotaTransport(t, &email, &calls))
	g := &Antigravity{}
	key := agyKeyringService + "\x00" + agyKeyringUser
	f.keyring.items[key] = agyTokenJSONFor("live-access", "rt-work", f.clock.Add(2*time.Hour))
	if _, err := g.Add(f.env, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	// An inactive agy-only account whose saved access token has expired cannot
	// be refreshed without a T3 login, so it must not be fetched.
	f.keyring.items[key] = agyTokenJSONFor("expired-access", "rt-personal", f.clock.Add(-time.Hour))
	if _, err := g.Add(f.env, []string{"personal"}); err != nil {
		t.Fatal(err)
	}
	f.tick()
	if _, err := Switch(f.env, g, "work"); err != nil {
		t.Fatal(err)
	}

	// Meters are off by default: no network.
	writes := f.keyring.writes
	if _, _, err := Entries(f.env, g, true, false); err != nil {
		t.Fatal(err)
	}
	if calls != 0 {
		t.Fatalf("meters off: calls=%d", calls)
	}

	if err := config.SetUsage(f.env.Root, []string{"antigravity"}, true); err != nil {
		t.Fatal(err)
	}
	entries, _, err := Entries(f.env, g, true, false)
	if err != nil {
		t.Fatal(err)
	}
	u := entries[0].Usage
	if u == nil || len(u.Windows) != 2 || u.Windows[0].Pct != 25 || u.Windows[1].Pct != 60 {
		t.Fatalf("signed-in account usage: %+v", u)
	}
	if entries[0].Email != "work@example.com" {
		t.Fatalf("expected learned email, got %q", entries[0].Email)
	}
	if entries[1].Usage != nil {
		t.Fatalf("expired inactive agy-only account must not be read: %+v", entries[1].Usage)
	}
	if f.keyring.writes != writes {
		t.Fatalf("quota wrote to the keyring %d times", f.keyring.writes-writes)
	}

	// A different account signed in directly in agy must not be shown as this one.
	email = "someone-else@example.com"
	f.clock = f.clock.Add(10 * time.Minute)
	entries, _, err = Entries(f.env, g, true, false)
	if err != nil {
		t.Fatal(err)
	}
	u = entries[0].Usage
	if u == nil || u.Error == nil || *u.Error != "another account is signed in" || entries[0].Email != "work@example.com" {
		t.Fatalf("mismatched account: %+v email=%q", u, entries[0].Email)
	}
}

func TestAntigravityQuotaForAllSlotsViaSavedLogins(t *testing.T) {
	f := newBothFixture(t)
	g := &Antigravity{}
	prevTokenAllowed := tokenURIAllowed
	prevUserinfo := googleUserinfoURL
	tokenURIAllowed = func(string) bool { return true }
	googleUserinfoURL = "https://userinfo.test/me"
	t.Cleanup(func() {
		tokenURIAllowed = prevTokenAllowed
		googleUserinfoURL = prevUserinfo
	})

	f.env.HTTPClient = &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		switch req.URL.String() {
		case "https://oauth2.googleapis.com/token":
			_ = req.ParseForm()
			rt := req.FormValue("refresh_token")
			return jsonResponse(200, map[string]any{"access_token": "at-" + rt}), nil
		case "https://userinfo.test/me":
			switch req.Header.Get("Authorization") {
			case "Bearer agy-work", "Bearer at-rt-t3-work":
				return jsonResponse(200, map[string]any{"email": "work@example.com"}), nil
			case "Bearer agy-personal", "Bearer at-rt-t3-personal":
				return jsonResponse(200, map[string]any{"email": "personal@example.com"}), nil
			}
			return jsonResponse(401, map[string]any{}), nil
		case agyDailyEndpoint + "/v1internal:retrieveUserQuotaSummary":
			switch req.Header.Get("Authorization") {
			case "Bearer agy-work", "Bearer at-rt-t3-work":
				return jsonResponse(200, map[string]any{
					"buckets": []any{
						map[string]any{"bucketId": "gemini-5h", "window": "5h", "remainingFraction": 1.0},
						map[string]any{"bucketId": "gemini-weekly", "window": "weekly", "remainingFraction": 0.1},
					},
				}), nil
			case "Bearer at-rt-t3-personal":
				return jsonResponse(200, map[string]any{
					"buckets": []any{
						map[string]any{"bucketId": "gemini-5h", "window": "5h", "remainingFraction": 0.7},
						map[string]any{"bucketId": "gemini-weekly", "window": "weekly", "remainingFraction": 0.2},
					},
				}), nil
			}
			return jsonResponse(401, map[string]any{}), nil
		default:
			t.Errorf("unexpected URL: %s", req.URL.String())
			return nil, errors.New("unexpected")
		}
	})}

	clock := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	f.env.Now = func() time.Time { return clock }

	// Slot 1 (work): fresh agy token + T3 login.
	f.keyring.items[agyKeyringKey] = `{"token":{"access_token":"agy-work","refresh_token":"rt-agy-work","expiry":"` + clock.Add(2*time.Hour).Format(time.RFC3339Nano) + `"},"auth_method":"consumer","id_token_email":"work@example.com"}`
	f.setT3(t, t3LoginJSON("rt-t3-work"))
	if _, err := g.Add(f.env, []string{"work"}); err != nil {
		t.Fatal(err)
	}

	// Slot 2 (personal): expired agy token + valid T3 login.
	f.keyring.items[agyKeyringKey] = `{"token":{"access_token":"agy-personal-expired","refresh_token":"rt-agy-personal","expiry":"` + clock.Add(-time.Hour).Format(time.RFC3339Nano) + `"},"auth_method":"consumer","id_token_email":"personal@example.com"}`
	f.setT3(t, t3LoginJSON("rt-t3-personal"))
	if _, err := g.Add(f.env, []string{"personal"}); err != nil {
		t.Fatal(err)
	}

	// Switch both to slot 1 so slot 2 is inactive.
	if _, err := Switch(f.env, g, "1"); err != nil {
		t.Fatal(err)
	}
	if err := config.SetUsage(f.env.Root, []string{"antigravity"}, true); err != nil {
		t.Fatal(err)
	}
	entries, _, err := Entries(f.env, g, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if entries[0].Usage == nil || len(entries[0].Usage.Windows) != 2 || entries[0].Usage.Windows[0].Pct != 0 || entries[0].Usage.Windows[1].Pct != 90 {
		t.Fatalf("slot 1 usage = %+v", entries[0].Usage)
	}
	if entries[1].Usage == nil || len(entries[1].Usage.Windows) != 2 || entries[1].Usage.Windows[0].Pct != 30 || entries[1].Usage.Windows[1].Pct != 80 {
		t.Fatalf("inactive slot 2 usage = %+v", entries[1].Usage)
	}

	// Now switch ONLY T3 Code to slot 2 (split targets: agy=slot 1, T3=slot 2).
	f.env.Targets = []string{t3TargetID("antigravity")}
	if _, err := Switch(f.env, g, "2"); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(10 * time.Minute)
	entries, cur, err := Entries(f.env, g, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if cur == nil || *cur != 2 || entries[0].Active || !entries[1].Active {
		t.Fatalf("expected slot 2 active after T3-only switch, cur=%v entries=%+v", cur, entries)
	}
	if entries[0].Usage == nil || entries[0].Usage.Error != nil || entries[0].Usage.Windows[0].Pct != 0 {
		t.Fatalf("split slot 1 usage = %+v", entries[0].Usage)
	}
	if entries[1].Usage == nil || entries[1].Usage.Error != nil || entries[1].Usage.Windows[0].Pct != 30 {
		t.Fatalf("split slot 2 usage = %+v", entries[1].Usage)
	}
}

func TestAntigravityQuotaNeverRenewsExpiredLogin(t *testing.T) {
	calls := 0
	email := "work@example.com"
	f := newAgyFixture(t, agyQuotaTransport(t, &email, &calls))
	g := &Antigravity{}
	// No keyring entry: agy's token file is the fallback.
	tokenFile := filepath.Join(f.env.Home, ".gemini", "antigravity-cli", "antigravity-oauth-token")
	if err := store.WriteBytesAtomic(tokenFile, []byte(agyTokenJSON("live-access", f.clock.Add(-time.Hour))), 0o600, false); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Add(f.env, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	if err := config.SetUsage(f.env.Root, []string{"antigravity"}, true); err != nil {
		t.Fatal(err)
	}
	entries, _, err := Entries(f.env, g, true, false)
	if err != nil {
		t.Fatal(err)
	}
	u := entries[0].Usage
	if u == nil || u.Error == nil || *u.Error != g.PermError() {
		t.Fatalf("expected renew hint, got %+v", u)
	}
	if calls != 0 {
		t.Fatalf("expired login must not reach the network, calls=%d", calls)
	}

	if err := os.WriteFile(tokenFile, []byte(agyTokenJSON("live-access", f.clock.Add(time.Hour))), 0o600); err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(10 * time.Minute)
	entries, _, err = Entries(f.env, g, true, false)
	if err != nil || entries[0].Usage == nil || len(entries[0].Usage.Windows) != 2 {
		t.Fatalf("token file fallback: %+v err=%v", entries[0].Usage, err)
	}
}
