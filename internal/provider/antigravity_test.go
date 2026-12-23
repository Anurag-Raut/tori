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

func agyTokenJSON(access string, expiry time.Time) string {
	return agyTokenJSONFor(access, "never-used", expiry)
}

func agyTokenJSONFor(access, refresh string, expiry time.Time) string {
	return `{"token":{"access_token":"` + access + `","refresh_token":"` + refresh + `","expiry":"` +
		expiry.Format(time.RFC3339Nano) + `"},"auth_method":"consumer"}`
}

// noWeb fails the test on any web request: Antigravity code never makes one.
func noWeb(t *testing.T) http.RoundTripper {
	return roundTripFunc(func(req *http.Request) (*http.Response, error) {
		t.Errorf("Antigravity must make no web requests: %s", req.URL)
		return nil, errors.New("forbidden")
	})
}

// answerAgyUsage makes the fixture's agy print a quota sample for `usage`.
func answerAgyUsage(t *testing.T, f *agyFixture, envs *[][]string) {
	f.env.RunCommand = func(cmd *exec.Cmd) error {
		f.ran = append(f.ran, cmd.Args)
		if envs != nil {
			*envs = append(*envs, cmd.Env)
		}
		_, err := cmd.Stdout.Write([]byte(agyUsageSample + "\n"))
		return err
	}
}

func TestAntigravityQuotaOnlyForAccountSignedInToAgy(t *testing.T) {
	f := newAgyFixture(t, noWeb(t))
	g := &Antigravity{}
	key := agyKeyringService + "\x00" + agyKeyringUser
	f.keyring.items[key] = agyTokenJSONFor("live-access", "rt-work", f.clock.Add(2*time.Hour))
	if _, err := g.Add(f.env, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	f.keyring.items[key] = agyTokenJSONFor("other-access", "rt-personal", f.clock.Add(2*time.Hour))
	if _, err := g.Add(f.env, []string{"personal"}); err != nil {
		t.Fatal(err)
	}
	f.tick()
	if _, err := Switch(f.env, g, "work"); err != nil {
		t.Fatal(err)
	}
	f.envMap["GEMINI_API_KEY"] = "leak"
	f.env.ProcEnviron = func() []string {
		return []string{"PATH=/usr/bin", "GEMINI_API_KEY=leak", "AGY_CLI_DISABLE_AUTO_UPDATE=false"}
	}
	var envs [][]string
	answerAgyUsage(t, f, &envs)
	f.ran = nil
	writes := f.keyring.writes

	// Meters are on by default; only the account signed in to agy is read.
	entries, _, err := Entries(f.env, g, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if want := [][]string{{f.bin, "usage", "--json"}, {f.bin, "acp"}}; !reflect.DeepEqual(f.ran, want) {
		t.Fatalf("ran %v, want %v", f.ran, want)
	}
	if u := entries[0].Usage; u == nil || u.Error != nil || len(u.Windows) != 2 || u.Windows[1].Pct != 36.2 {
		t.Fatalf("signed-in account usage: %+v", u)
	}
	if entries[1].Usage != nil {
		t.Fatalf("an account not signed in to agy must not be read: %+v", entries[1].Usage)
	}
	if got := envs[0]; !slices.Contains(got, "AGY_CLI_DISABLE_AUTO_UPDATE=true") || slices.Contains(got, "GEMINI_API_KEY=leak") || slices.Contains(got, "AGY_CLI_DISABLE_AUTO_UPDATE=false") {
		t.Fatalf("agy env = %v", got)
	}
	if f.keyring.writes != writes {
		t.Fatalf("quota wrote to the keyring %d times", f.keyring.writes-writes)
	}

	usageRuns := func() int {
		n := 0
		for _, args := range f.ran {
			if len(args) >= 2 && args[1] == "usage" {
				n++
			}
		}
		return n
	}
	f.clock = f.clock.Add(9 * time.Minute)
	if _, _, err := Entries(f.env, g, true, false); err != nil || usageRuns() != 1 {
		t.Fatalf("read again within 10 minutes: ran=%d err=%v", usageRuns(), err)
	}
	f.clock = f.clock.Add(2 * time.Minute)
	if _, _, err := Entries(f.env, g, true, false); err != nil || usageRuns() != 2 {
		t.Fatalf("not read again after 10 minutes: ran=%d err=%v", usageRuns(), err)
	}

	if _, err := Switch(f.env, g, "personal"); err != nil {
		t.Fatal(err)
	}
	entries, _, err = Entries(f.env, g, true, false)
	if err != nil || usageRuns() != 3 || entries[1].Usage == nil || entries[0].Usage == nil || len(entries[0].Usage.Windows) != 2 {
		t.Fatalf("after switch: ran=%d entries=%+v err=%v", usageRuns(), entries, err)
	}

	beforeOff := len(f.ran)
	if err := config.SetUsage(f.env.Root, []string{"antigravity"}, false); err != nil {
		t.Fatal(err)
	}
	f.clock = f.clock.Add(time.Hour)
	if _, _, err := Entries(f.env, g, true, true); err != nil || len(f.ran) != beforeOff {
		t.Fatalf("meters off ran agy: ran=%d err=%v", len(f.ran), err)
	}
}

func TestAntigravityAgyUsageErrors(t *testing.T) {
	f := newAgyFixture(t, noWeb(t))
	g := &Antigravity{}
	key := agyKeyringService + "\x00" + agyKeyringUser
	f.keyring.items[key] = agyTokenJSONFor("live-access", "rt-work", f.clock.Add(2*time.Hour))
	if _, err := g.Add(f.env, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	slot := mustSlot(t, g, f.env, 1)
	run := func(stderr string) error {
		f.env.RunCommand = func(cmd *exec.Cmd) error {
			_, _ = cmd.Stderr.Write([]byte(stderr))
			return errors.New("exit status 1")
		}
		_, err := g.Fetch(f.env, slot, true, nil)
		return err
	}
	if err := run("Error: Please sign in to view account usage."); !errors.Is(err, ErrPerm) {
		t.Fatalf("sign-in error = %v, want ErrPerm", err)
	}
	if err := run("dial tcp: no route to host"); err == nil || errors.Is(err, ErrPerm) {
		t.Fatalf("network error = %v, want a plain error", err)
	}
}

// agy reads the keyring unless it runs over SSH, and never the App's file, so
// Tori only reads quota when that login belongs to the account.
func TestAntigravityQuotaFollowsTheLoginAgyReads(t *testing.T) {
	f := newAgyFixture(t, noWeb(t))
	g := &Antigravity{}
	key := agyKeyringService + "\x00" + agyKeyringUser
	f.keyring.items[key] = agyTokenJSONFor("live-access", "rt-work", f.clock.Add(2*time.Hour))
	if _, err := g.Add(f.env, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	slot := mustSlot(t, g, f.env, 1)
	if !g.CanFetchUsage(f.env, slot, true) {
		t.Fatal("the keyring login should be read")
	}
	f.env.ProcEnviron = func() []string { return []string{"SSH_CONNECTION=1.2.3.4 5 6.7.8.9 22"} }
	if g.CanFetchUsage(f.env, slot, true) {
		t.Fatal("over SSH agy reads its token file, not the keyring")
	}
	f.env.ProcEnviron = func() []string { return nil }

	// Only the App's file holds the login: agy usage wouldn't read it.
	delete(f.keyring.items, key)
	app := filepath.Join(f.env.Home, filepath.FromSlash(agyAppTokenRel))
	if err := store.WriteBytesAtomic(app, []byte(agyTokenJSONFor("live-access", "rt-work", f.clock.Add(2*time.Hour))), 0o600, false); err != nil {
		t.Fatal(err)
	}
	if g.CanFetchUsage(f.env, slot, true) {
		t.Fatal("the App's file is not what agy usage reads")
	}
	// agy's own token file is.
	cli := filepath.Join(f.env.Home, filepath.FromSlash(agyCLITokenRel))
	if err := store.WriteBytesAtomic(cli, []byte(agyTokenJSONFor("live-access", "rt-work", f.clock.Add(2*time.Hour))), 0o600, false); err != nil {
		t.Fatal(err)
	}
	if !g.CanFetchUsage(f.env, slot, true) {
		t.Fatal("agy's token file should be read")
	}
	// Without agy installed nothing is read.
	if err := os.Remove(f.bin); err != nil {
		t.Fatal(err)
	}
	if g.CanFetchUsage(f.env, slot, true) {
		t.Fatal("no agy, no meters")
	}
}

// No Antigravity source file may reach the web itself: Tori never uses an
// Antigravity login outside Google's own agy.
func TestAntigravitySourceMakesNoWebRequests(t *testing.T) {
	files, err := filepath.Glob("antigravity*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("files=%v err=%v", files, err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{`"net/http"`, "HTTPJSON(", ".client()", "googleapis.com/"} {
			if bytes.Contains(src, []byte(banned)) {
				t.Errorf("%s uses %s", name, banned)
			}
		}
	}
}

// After 30 minutes, an account Tori can't read in place (not signed in to agy)
// says to switch to it; the account signed in to agy never does.
func TestAntigravitySwitchToCheckAfter30Minutes(t *testing.T) {
	f := newAgyFixture(t, noWeb(t))
	g := &Antigravity{}
	key := agyKeyringService + "\x00" + agyKeyringUser
	f.keyring.items[key] = agyTokenJSONFor("live-access", "rt-work", f.clock.Add(2*time.Hour))
	if _, err := g.Add(f.env, []string{"work"}); err != nil {
		t.Fatal(err)
	}
	f.keyring.items[key] = agyTokenJSONFor("other-access", "rt-personal", f.clock.Add(2*time.Hour))
	if _, err := g.Add(f.env, []string{"personal"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Switch(f.env, g, "work"); err != nil {
		t.Fatal(err)
	}
	answerAgyUsage(t, f, nil)
	now := float64(f.clock.Unix())
	for _, n := range []int{1, 2} {
		cache := UsageCache{Windows: []Window{{Label: "5h", Pct: 10}}, FetchedAt: now}
		if err := store.WriteJSONAtomic(filepath.Join(mustSlot(t, g, f.env, n).Dir, "usage.json"), cache, 0o600, false); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want bool) {
		t.Helper()
		entries, _, err := Entries(f.env, g, true, false)
		if err != nil {
			t.Fatal(err)
		}
		if entries[0].SwitchToCheck {
			t.Fatalf("the account signed in to agy must not say switch: %+v", entries[0])
		}
		if entries[1].SwitchToCheck != want {
			t.Fatalf("switchToCheck = %v, want %v (age %v)", entries[1].SwitchToCheck, want, *entries[1].Usage.AgeSeconds)
		}
	}
	f.clock = f.clock.Add(29 * time.Minute)
	check(false)
	f.clock = f.clock.Add(2 * time.Minute)
	check(true)
}
