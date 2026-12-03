package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/Anurag-Raut/tori/internal/config"
	"github.com/Anurag-Raut/tori/internal/store"
)

// Custom targets are Antigravity logins in places Tori doesn't find on its
// own, such as an app that runs agy with its own --gemini-dir. The user adds
// them with `tori g target add`; they are kept in config.json. A login is read
// and written back byte for byte, like agy's and T3 Code's.

const (
	customTargetPrefix = "custom:"
	// agyDefaultAppDataDir is the folder agy keeps its data in, inside its
	// --gemini-dir (~/.gemini by default).
	agyDefaultAppDataDir = "antigravity-cli"
	agyTokenName         = "antigravity-oauth-token"
)

var (
	customNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)
	winVarRE     = regexp.MustCompile(`%([A-Za-z_][A-Za-z0-9_]*)%`)
)

// IsCustom reports whether the target is one the user added.
func (t Target) IsCustom() bool { return strings.HasPrefix(t.ID, customTargetPrefix) }

// CustomTargetID is the target ID of a custom target name.
func CustomTargetID(name string) string { return customTargetPrefix + name }

// expandPath expands a leading ~ and $VAR, ${VAR} or %VAR% references.
func expandPath(env *Env, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	p = os.Expand(p, env.getenv)
	if strings.Contains(p, "%") {
		p = winVarRE.ReplaceAllStringFunc(p, func(m string) string {
			if v := env.getenv(m[1 : len(m)-1]); v != "" {
				return v
			}
			return m
		})
	}
	p = expandHome(env, p)
	if p != "" && !filepath.IsAbs(p) {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
	}
	return filepath.Clean(p)
}

func splitKeyring(s string) (service, user string, ok bool) {
	service, user, ok = strings.Cut(strings.TrimSpace(s), "/")
	service, user = strings.TrimSpace(service), strings.TrimSpace(user)
	return service, user, ok && service != "" && user != ""
}

// customTokenPath is the login file of a file or dir target, else "".
func customTokenPath(env *Env, c config.CustomTarget) string {
	switch {
	case c.File != "":
		return expandPath(env, c.File)
	case c.Dir != "":
		app := strings.TrimSpace(c.AppDataDir)
		if app == "" {
			app = agyDefaultAppDataDir
		}
		return filepath.Join(expandPath(env, c.Dir), app, agyTokenName)
	}
	return ""
}

// CustomWhere describes where a custom target keeps its login.
func CustomWhere(env *Env, c config.CustomTarget) string {
	if c.Keyring != "" {
		return "keyring " + strings.TrimSpace(c.Keyring)
	}
	return customTokenPath(env, c)
}

func customLabel(c config.CustomTarget) string {
	if l := strings.TrimSpace(c.Label); l != "" {
		return l
	}
	return c.Name
}

func customTarget(env *Env, c config.CustomTarget) Target {
	name := customLabel(c)
	return Target{
		ID: CustomTargetID(c.Name), Label: name, Name: name, Short: name,
		Note: "(" + c.Name + ")", custom: c,
	}
}

// customTargets lists the targets the user added, in the order they were added.
func customTargets(env *Env) []Target {
	var out []Target
	for _, c := range config.CustomTargets(env.Root) {
		if customNameRE.MatchString(c.Name) {
			out = append(out, customTarget(env, c))
		}
	}
	return out
}

func (g *Antigravity) readCustomLive(env *Env, t Target) (liveLogin, bool) {
	c := t.custom
	if c.Keyring != "" {
		svc, user, ok := splitKeyring(c.Keyring)
		if !ok || env.Keyring == nil {
			return liveLogin{}, false
		}
		secret, err := env.Keyring.Get(svc, user)
		if err != nil || secret == "" {
			return liveLogin{}, false
		}
		return parseT3LoginAny([]byte(secret), "keyring")
	}
	p := customTokenPath(env, c)
	if p == "" {
		return liveLogin{}, false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return liveLogin{}, false
	}
	return parseT3LoginAny(raw, p)
}

func (g *Antigravity) writeCustomLive(env *Env, t Target, raw []byte) error {
	c := t.custom
	if c.Keyring != "" {
		svc, user, ok := splitKeyring(c.Keyring)
		if !ok {
			return Failf("%s: the keyring entry must look like service/user.", t.Short)
		}
		if env.Keyring == nil {
			return Failf("%s: the system keyring isn't available.", t.Short)
		}
		if err := env.Keyring.Set(svc, user, string(raw)); err != nil {
			return Failf("couldn't write %s's login to the system keyring (%v).", t.Short, err)
		}
		return nil
	}
	p := customTokenPath(env, c)
	if p == "" {
		return Failf("%s has no login location.", t.Short)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return Failf("can't make %s's folder (%v).", t.Short, err)
	}
	return store.WriteBytesAtomic(p, raw, 0o600, false)
}

// customBinary is the agy that signs in to a custom target.
func (g *Antigravity) customBinary(env *Env, c config.CustomTarget) (string, error) {
	if b := strings.TrimSpace(c.Bin); b != "" {
		if !strings.ContainsAny(b, `/\`) && !strings.HasPrefix(b, "~") {
			if env.LookPath != nil {
				if p, err := env.LookPath(b); err == nil {
					return p, nil
				}
			}
			return "", Failf("can't find '%s' to sign in to %s. Fix it with `tori g target add %s ... --bin <path>`.", b, customLabel(c), c.Name)
		}
		p := expandPath(env, b)
		if !fileExists(p) {
			return "", Failf("%s doesn't exist, so Tori can't sign in to %s.", p, customLabel(c))
		}
		return p, nil
	}
	if p, ok := g.binary(env); ok {
		return p, nil
	}
	return "", Failf("signing in to %s needs agy. Run `tori g install`, or add the target again with --bin <path>.", customLabel(c))
}

// signInCustom signs in with Google through agy in a temporary data folder and
// returns the new login. The target itself is written by the caller.
func (g *Antigravity) signInCustom(env *Env, step AuthStep) ([]byte, error) {
	ctx, stopSig := signal.NotifyContext(env.context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSig()
	bin, err := g.customBinary(env, step.Target.custom)
	if err != nil {
		return nil, err
	}
	parent := filepath.Join(env.Root, "tmp")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, Failf("can't make a temporary folder (%v).", err)
	}
	tmp, err := os.MkdirTemp(parent, "custom-")
	if err != nil {
		return nil, Failf("can't make a temporary folder (%v).", err)
	}
	defer os.RemoveAll(tmp)
	_ = os.Chmod(tmp, 0o700)
	rt := &t3Runtime{Path: bin, CLI: true}
	if err := g.t3CLILogin(env, ctx, rt, tmp, step); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(t3TokenFile(tmp, true))
	if err != nil {
		return nil, Fail("Google finished, but agy saved no login.")
	}
	return raw, nil
}

// signOutCustom removes a custom target's login on this computer. Google isn't
// contacted, so saved copies keep working.
func (g *Antigravity) signOutCustom(env *Env, t Target) error {
	c := t.custom
	if c.Keyring != "" {
		svc, user, ok := splitKeyring(c.Keyring)
		if !ok || env.Keyring == nil {
			return Failf("%s: the system keyring isn't available.", t.Short)
		}
		if err := env.Keyring.Delete(svc, user); err != nil {
			if _, gerr := env.Keyring.Get(svc, user); gerr == nil {
				return Failf("couldn't remove %s's login (%v).", t.Short, err)
			}
		}
		return nil
	}
	p := customTokenPath(env, c)
	if p == "" {
		return nil
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return Failf("couldn't remove %s's login (%v).", t.Short, err)
	}
	return nil
}

func customLoginFile(t Target) string {
	sum := sha256.Sum256([]byte(strings.TrimPrefix(t.ID, customTargetPrefix)))
	return "custom-" + hex.EncodeToString(sum[:])[:16]
}

// targetPath is the login file a built-in target uses now, for overlap checks.
func (g *Antigravity) builtinLocations(env *Env) map[string]string {
	out := map[string]string{}
	if p := g.agyCLIFile(env); p != "" {
		out[filepath.Clean(p)] = "agy"
	}
	for _, in := range t3Instances(env) {
		if profile := t3ProfileDir(env, in.ID); profile != "" {
			out[filepath.Clean(t3TokenFile(profile, true))] = "T3 Code (" + in.ID + ")"
		}
	}
	return out
}

// AddCustomTarget saves a new custom target, or replaces the one with the same
// name. It returns notes for the user.
func (g *Antigravity) AddCustomTarget(env *Env, c config.CustomTarget) ([]string, error) {
	c.Name = strings.ToLower(strings.TrimSpace(c.Name))
	if strings.HasPrefix(c.Name, customTargetPrefix) {
		c.Name = strings.TrimPrefix(c.Name, customTargetPrefix)
	}
	if !customNameRE.MatchString(c.Name) {
		return nil, Fail("target names use a-z, 0-9, '.', '_' and '-' (up to 40), and start with a letter or digit.")
	}
	if c.Name == "agy" || c.Name == "t3" || c.Name == "all" {
		return nil, Failf("'%s' is a built-in target name; pick another.", c.Name)
	}
	kinds := 0
	for _, v := range []string{c.File, c.Dir, c.Keyring} {
		if strings.TrimSpace(v) != "" {
			kinds++
		}
	}
	if kinds != 1 {
		return nil, Fail("give exactly one of --file <path>, --dir <folder> or --keyring <service>/<user>.")
	}
	if c.AppDataDir != "" && c.Dir == "" {
		return nil, Fail("--app-data-dir only goes with --dir.")
	}
	if c.AppDataDir != "" && (strings.ContainsAny(c.AppDataDir, `/\`) || c.AppDataDir == "." || c.AppDataDir == "..") {
		return nil, Fail("--app-data-dir is a folder name, not a path.")
	}
	if c.Keyring != "" {
		if _, _, ok := splitKeyring(c.Keyring); !ok {
			return nil, Fail("--keyring takes service/user, e.g. gemini/antigravity.")
		}
		if svc, user, _ := splitKeyring(c.Keyring); svc == agyKeyringService && user == agyKeyringUser {
			return nil, Fail("that keyring entry is agy's; the agy target already switches it.")
		}
	}
	var notes []string
	if p := customTokenPath(env, c); p != "" {
		if owner, ok := g.builtinLocations(env)[p]; ok {
			if l, live := g.readAgyLive(env); owner == "agy" && (!live || l.where == "keyring") {
				notes = append(notes, "Note: this is agy's login file over SSH or without a keyring; agy's own target switches the keyring login.")
			} else {
				notes = append(notes, fmt.Sprintf("Note: %s also uses %s; switching either one changes both.", owner, p))
			}
		}
	}
	if c.Bin != "" {
		if _, err := g.customBinary(env, c); err != nil {
			notes = append(notes, "Warning: "+err.Error())
		}
	}
	list := config.CustomTargets(env.Root)
	verb := "Added"
	if i := slices.IndexFunc(list, func(o config.CustomTarget) bool { return o.Name == c.Name }); i >= 0 {
		list[i] = c
		verb = "Updated"
	} else {
		for _, o := range list {
			if CustomWhere(env, o) == CustomWhere(env, c) {
				return nil, Failf("target '%s' already uses %s.", o.Name, CustomWhere(env, c))
			}
		}
		list = append(list, c)
	}
	if err := config.SetCustomTargets(env.Root, list); err != nil {
		return nil, err
	}
	out := []string{fmt.Sprintf("%s target %s: %s", verb, c.Name, CustomWhere(env, c))}
	if verb == "Updated" {
		out = append(out, "Logins saved for it are kept.")
	}
	return append(out, notes...), nil
}

// RemoveCustomTarget forgets a custom target. Its login file and the logins
// Tori saved for it are left alone.
func (g *Antigravity) RemoveCustomTarget(env *Env, name string) ([]string, error) {
	name = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(name)), customTargetPrefix)
	list := config.CustomTargets(env.Root)
	i := slices.IndexFunc(list, func(o config.CustomTarget) bool { return o.Name == name })
	if i < 0 {
		return nil, Failf("no target named '%s' (see `tori g target list`).", name)
	}
	list = slices.Delete(list, i, i+1)
	if err := config.SetCustomTargets(env.Root, list); err != nil {
		return nil, err
	}
	remembered := config.AntigravityTargets(env.Root)
	if j := slices.Index(remembered, CustomTargetID(name)); j >= 0 {
		_ = config.SetAntigravityTargets(env.Root, slices.Delete(remembered, j, j+1))
	}
	return []string{fmt.Sprintf("Removed target %s. Its login file and saved logins were left alone.", name)}, nil
}

// TargetInfo describes one target for `tori g target list`.
type TargetInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"` // agy, t3 or custom
	Where  string `json:"where,omitempty"`
	Live   string `json:"live,omitempty"` // the saved account live there
	Custom bool   `json:"custom"`
}

// TargetInfos lists every available target and where its login lives.
func (g *Antigravity) TargetInfos(env *Env) []TargetInfo {
	accts, _ := g.Slots(env)
	live := g.liveSlots(env, accts)
	var out []TargetInfo
	for _, t := range g.Targets(env) {
		info := TargetInfo{ID: t.ID, Name: t.Name}
		switch {
		case t.IsCustom():
			info.Kind, info.Custom, info.Where = "custom", true, CustomWhere(env, t.custom)
		case t.IsT3():
			info.Kind, info.Where = "t3", t3TokenPath(env, t)
		default:
			info.Kind = "agy"
			if l, ok := g.readAgyLive(env); ok {
				info.Where = l.where
			} else {
				info.Where = "keyring " + agyKeyringService + "/" + agyKeyringUser
			}
		}
		if n, ok := live[t.ID]; ok {
			for _, s := range accts {
				if s.Number == n {
					info.Live = fmt.Sprintf("%d: %s", n, g.Label(n, s.Meta))
				}
			}
		}
		out = append(out, info)
	}
	return out
}

// DetectedTarget is an agy data folder in use by a running program.
type DetectedTarget struct {
	Dir        string `json:"dir"`
	AppDataDir string `json:"appDataDir,omitempty"`
	Program    string `json:"program"`
	Known      string `json:"known,omitempty"` // the target that already covers it
}

// processArgs lists the command lines of running processes. Tests replace it.
var processArgs = systemProcessArgs

func systemProcessArgs() [][]string {
	var out [][]string
	switch runtime.GOOS {
	case "linux":
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return nil
		}
		for _, ent := range entries {
			if _, err := strconv.Atoi(ent.Name()); err != nil {
				continue
			}
			raw, err := os.ReadFile(filepath.Join("/proc", ent.Name(), "cmdline"))
			if err != nil || len(raw) == 0 {
				continue
			}
			out = append(out, strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00"))
		}
	case "darwin":
		raw, err := exec.CommandContext(context.Background(), "ps", "-axww", "-o", "args=").Output()
		if err != nil {
			return nil
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if f := strings.Fields(line); len(f) > 0 {
				out = append(out, f)
			}
		}
	}
	return out
}

func flagValue(args []string, name string) string {
	for i, a := range args {
		if a == name && i+1 < len(args) {
			return args[i+1]
		}
		if v, ok := strings.CutPrefix(a, name+"="); ok {
			return v
		}
	}
	return ""
}

// DetectTargets finds running agy processes started with their own
// --gemini-dir, so they can be added as targets. Linux and macOS only.
func (g *Antigravity) DetectTargets(env *Env) []DetectedTarget {
	known := g.builtinLocations(env)
	for _, t := range customTargets(env) {
		if p := customTokenPath(env, t.custom); p != "" {
			known[p] = t.custom.Name
		}
	}
	var out []DetectedTarget
	seen := map[string]bool{}
	for _, args := range processArgs() {
		if len(args) == 0 || !slices.Contains(args, "acp") && !slices.Contains(args, "--login") {
			continue
		}
		dir := flagValue(args, "--gemini-dir")
		if dir == "" {
			continue
		}
		app := flagValue(args, "--app-data-dir")
		d := DetectedTarget{Dir: expandPath(env, dir), Program: filepath.Base(args[0])}
		if app != "" && app != agyDefaultAppDataDir {
			d.AppDataDir = app
		}
		appDir := app
		if appDir == "" {
			appDir = agyDefaultAppDataDir
		}
		tok := filepath.Join(d.Dir, appDir, agyTokenName)
		if seen[tok] {
			continue
		}
		seen[tok] = true
		d.Known = known[tok]
		out = append(out, d)
	}
	return out
}
