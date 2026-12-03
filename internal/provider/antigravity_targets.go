package provider

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/Anurag-Raut/tori/internal/config"
)

// Target IDs. T3 Code instances are "t3:<instanceId>".
const (
	TargetAgy   = "agy"
	TargetT3All = "t3:*" // every T3 Code instance; only valid as a request
)

// Version is sent to the runtime in clientInfo. The CLI sets it.
var Version = "dev"

// Timeouts for the runtime's answers. Tests shorten them.
var (
	acpInitTimeout   = 90 * time.Second
	acpLogoutTimeout = 60 * time.Second
	acpAuthTimeout   = 5 * time.Minute
)

// NoTargetMsg names both ways to get an Antigravity target.
const NoTargetMsg = "No Antigravity found. Install agy (`tori g install`), or install and sign in to Antigravity in T3 Code's settings."

// Target is one place Antigravity signs in: the agy CLI (shared with the
// Antigravity App) or one T3 Code Antigravity instance.
type Target struct {
	ID    string
	Label string // full name, e.g. "Antigravity CLI & App (agy)"
	Name  string // name without the note
	Note  string // short hint shown next to the name
	Short string // name used in lists
	// Unavailable says why the target can't be picked (not installed). Empty
	// for targets that are ready.
	Unavailable string
	t3          t3Instance
	custom      config.CustomTarget
}

// IsT3 reports whether the target is a T3 Code instance.
func (t Target) IsT3() bool { return strings.HasPrefix(t.ID, t3TargetPrefix) }

func t3TargetID(id string) string { return t3TargetPrefix + id }

// Targets lists the places Tori can switch Antigravity now: agy when installed,
// each T3 Code instance whose Google runtime is installed, and the targets the
// user added with `tori g target add`.
func (g *Antigravity) Targets(env *Env) []Target {
	var out []Target
	if g.agyInstalled(env) {
		out = append(out, Target{
			ID: TargetAgy, Label: "Antigravity CLI & App (agy)", Name: "Antigravity CLI & App",
			Note: "(agy)", Short: "agy",
		})
	}
	var t3s []t3Instance
	for _, in := range t3Instances(env) {
		if _, err := t3ResolveRuntime(env, in); err == nil {
			t3s = append(t3s, in)
		}
	}
	for _, in := range t3s {
		name := "T3 Code"
		if len(t3s) > 1 {
			n := in.DisplayName
			if n == "" {
				n = in.ID
			}
			name = "T3 Code: " + n
		}
		out = append(out, Target{
			ID: t3TargetID(in.ID), Label: name, Name: name,
			Note: "restart or start a new chat after", Short: name, t3: in,
		})
	}
	return append(out, customTargets(env)...)
}

// AllTargets lists Targets plus a disabled entry for agy and for T3 Code when
// either is missing, so pickers can show what else Tori supports.
func (g *Antigravity) AllTargets(env *Env) []Target {
	ready := g.Targets(env)
	var out []Target
	if len(ready) == 0 || ready[0].ID != TargetAgy {
		out = append(out, Target{
			ID: TargetAgy, Label: "Antigravity CLI & App (agy)", Name: "Antigravity CLI & App",
			Note: "not installed", Short: "agy",
			Unavailable: "Not installed - run `tori g install` first.",
		})
	}
	out = append(out, ready...)
	if !slices.ContainsFunc(ready, Target.IsT3) {
		out = append(out, Target{
			ID: TargetT3All, Label: "T3 Code", Name: "T3 Code", Note: "not installed", Short: "T3 Code",
			Unavailable: "Not installed - enable Antigravity in T3 Code settings.",
		})
	}
	return out
}

// ValidAuthURL reports whether raw is Google's OAuth consent page, the only link
// Tori prints or opens for a sign-in.
func ValidAuthURL(raw string) (string, bool) { return validAuthURL(raw) }

// t3Pending reports whether T3 Code has Antigravity set up but no runtime yet.
func (g *Antigravity) t3Pending(env *Env) bool {
	for _, in := range t3Instances(env) {
		if _, err := t3ResolveRuntime(env, in); err != nil {
			return true
		}
	}
	return false
}

// Remembered returns the target IDs to pre-check: the last choice that is still
// available, else every available target.
func (g *Antigravity) Remembered(env *Env) []string {
	avail := g.Targets(env)
	var out []string
	for _, id := range config.AntigravityTargets(env.Root) {
		if slices.ContainsFunc(avail, func(t Target) bool { return t.ID == id }) {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		for _, t := range avail {
			out = append(out, t.ID)
		}
	}
	return out
}

// selection resolves the targets to switch or sign in to: env.Targets, else the
// remembered choice, else everything installed. A request is remembered.
func (g *Antigravity) selection(env *Env) ([]Target, error) {
	return g.resolveTargets(env, true, true)
}

// addTargets resolves the targets for `tori g add`: explicit env.Targets if set
// (without changing the remembered switch choice), else every available target.
func (g *Antigravity) addTargets(env *Env) ([]Target, error) {
	return g.resolveTargets(env, false, false)
}

func (g *Antigravity) resolveTargets(env *Env, useRemembered, remember bool) ([]Target, error) {
	avail := g.Targets(env)
	if len(avail) == 0 {
		return nil, Fail(NoTargetMsg)
	}
	if len(env.Targets) == 0 {
		if !useRemembered {
			return avail, nil
		}
		var out []Target
		ids := g.Remembered(env)
		for _, t := range avail {
			if slices.Contains(ids, t.ID) {
				out = append(out, t)
			}
		}
		return out, nil
	}
	var out []Target
	add := func(t Target) {
		if !slices.ContainsFunc(out, func(o Target) bool { return o.ID == t.ID }) {
			out = append(out, t)
		}
	}
	for _, id := range env.Targets {
		switch {
		case id == TargetT3All:
			found := false
			for _, t := range avail {
				if t.IsT3() {
					add(t)
					found = true
				}
			}
			if !found {
				return nil, Fail("T3 Code isn't ready for Antigravity. Install Antigravity in T3 Code's settings first.")
			}
		default:
			i := slices.IndexFunc(avail, func(t Target) bool { return t.ID == id })
			if i < 0 {
				if id == TargetAgy {
					return nil, Fail("agy isn't installed. Run `tori g install` first.")
				}
				if strings.HasPrefix(id, customTargetPrefix) {
					return nil, Failf("no target named '%s'. See `tori g target list`, or add it with `tori g target add`.", strings.TrimPrefix(id, customTargetPrefix))
				}
				return nil, Failf("no T3 Code Antigravity instance '%s'. Install Antigravity in T3 Code's settings first.", strings.TrimPrefix(id, t3TargetPrefix))
			}
			add(avail[i])
		}
	}
	// Keep the order of Targets: agy, T3 Code, then the user's targets.
	order := func(t Target) int { return slices.IndexFunc(avail, func(a Target) bool { return a.ID == t.ID }) }
	slices.SortStableFunc(out, func(a, b Target) int { return order(a) - order(b) })
	if remember {
		ids := make([]string, len(out))
		for i, t := range out {
			ids[i] = t.ID
		}
		if err := config.SetAntigravityTargets(env.Root, ids); err != nil {
			env.warn("couldn't remember the chosen targets: " + err.Error())
		}
	}
	return out, nil
}

func (e *Env) context() context.Context {
	if e.Ctx != nil {
		return e.Ctx
	}
	return context.Background()
}

func (e *Env) executable() (string, error) {
	if e.Executable != nil {
		return e.Executable()
	}
	return os.Executable()
}

func (e *Env) procEnviron() []string {
	if e.ProcEnviron != nil {
		return e.ProcEnviron()
	}
	return os.Environ()
}

// acpHandshake starts the runtime and runs initialize.
func (g *Antigravity) startT3(env *Env, ctx context.Context, in t3Instance, profile string) (*acpClient, bool, string, error) {
	rt, err := t3ResolveRuntime(env, in)
	if err != nil {
		return nil, false, "", Fail(err.Error())
	}
	acp, tmp, err := t3PrepareProfileAt(profile)
	if err != nil {
		return nil, false, "", Failf("can't prepare T3 Code's profile folder (%v).", err)
	}
	exe, err := env.executable()
	if err != nil {
		return nil, false, "", Failf("can't find Tori's own path (%v).", err)
	}
	cmd := exec.Command(rt.Path, rt.launchArgs(profile)...)
	cmd.Dir = profile
	cmd.Env = t3SpawnEnv(env, env.procEnviron(), rt, profile, tmp, t3BrowserCommand(exe, env.GOOS == "windows"))
	_ = acp
	var onURL func(string)
	switch {
	case env.AuthUI != nil:
		onURL = func(u string) { env.AuthUI.OpenURL(u, true) }
	case env.Stdout != nil:
		onURL = func(u string) {
			env.say("If the browser didn't open, open this link:\n%s\n", u)
		}
	}
	c, err := startACP(cmd, onURL)
	if err != nil {
		return nil, false, "", Failf("couldn't start T3 Code's Antigravity runtime (%v).", err)
	}
	params := map[string]any{
		"protocolVersion":    1,
		"clientCapabilities": map[string]any{"fs": map[string]any{"readTextFile": false, "writeTextFile": false}, "terminal": false},
		"clientInfo":         map[string]any{"name": "tori", "version": Version},
	}
	raw, err := c.call(ctx, "initialize", params, acpInitTimeout)
	if err != nil {
		c.stop()
		return nil, false, "", g.acpFail(err, "start T3 Code's Antigravity runtime")
	}
	var info struct {
		AuthMethods []struct {
			ID string `json:"id"`
		} `json:"authMethods"`
		AgentCapabilities struct {
			Auth struct {
				Logout json.RawMessage `json:"logout"`
			} `json:"auth"`
		} `json:"agentCapabilities"`
	}
	_ = json.Unmarshal(raw, &info)
	oauth := false
	for _, m := range info.AuthMethods {
		if m.ID == t3AuthOAuth {
			oauth = true
		}
	}
	if !oauth {
		c.stop()
		return nil, false, "", Fail("T3 Code's Antigravity runtime doesn't offer Google sign-in.")
	}
	hasLogout := len(info.AgentCapabilities.Auth.Logout) > 0 && string(info.AgentCapabilities.Auth.Logout) != "null" && string(info.AgentCapabilities.Auth.Logout) != "false"
	return c, hasLogout, profile, nil
}

func (g *Antigravity) acpFail(err error, doing string) error {
	switch {
	case errors.Is(err, errACPCancelled):
		return Fail("Sign-in cancelled.")
	case errors.Is(err, errACPTimeout):
		return Failf("couldn't %s: no answer in time.", doing)
	case errors.Is(err, errACPExited):
		return Failf("couldn't %s: the runtime stopped.", doing)
	}
	return Failf("couldn't %s (%v).", doing, err)
}

// signInT3Fresh runs Google's sign-in in T3 Code's runtime, inside a fresh
// temporary profile, and returns the login the runtime wrote there. T3 Code's
// real profile is not touched and no logout is called; the caller writes the
// login into the real profile. The temporary profile is deleted afterwards.
func (g *Antigravity) signInT3Fresh(env *Env, step AuthStep) ([]byte, error) {
	ctx, stopSig := signal.NotifyContext(env.context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSig()
	t := step.Target
	rt, rerr := t3ResolveRuntime(env, t.t3)
	if rerr != nil {
		return nil, Fail(rerr.Error())
	}
	cli := rt.CLI
	if !cli {
		if env.AuthUI != nil {
			env.AuthUI.Step(step)
		} else {
			env.say("%s", stepTitle(step, t.Name))
			env.say("Waiting for browser sign-in... (Ctrl+C to cancel)")
		}
	}
	parent := filepath.Join(env.Root, "tmp")
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return nil, Failf("can't make a temporary folder (%v).", err)
	}
	tmp, err := os.MkdirTemp(parent, "t3-")
	if err != nil {
		return nil, Failf("can't make a temporary folder (%v).", err)
	}
	defer os.RemoveAll(tmp)
	_ = os.Chmod(tmp, 0o700)
	if cli {
		if err := g.t3CLILogin(env, ctx, rt, tmp, step); err != nil {
			return nil, err
		}
	} else {
		c, _, _, err := g.startT3(env, ctx, t.t3, tmp)
		if err != nil {
			return nil, err
		}
		defer c.stop()
		if _, err := c.call(ctx, "authenticate", map[string]any{"methodId": t3AuthOAuth}, acpAuthTimeout); err != nil {
			return nil, g.acpFail(err, "finish Google sign-in in T3 Code")
		}
	}
	raw, err := os.ReadFile(t3TokenFile(tmp, cli))
	if err != nil {
		return nil, Fail("Google finished, but T3 Code's runtime saved no login.")
	}
	return raw, nil
}

// t3CLILogin runs the agy CLI runtime's own `--login` in the temporary profile
// tmp. DISPLAY and WAYLAND_DISPLAY are dropped so the CLI prints the link and
// reads the code instead of opening a browser itself; SSH_CONNECTION (from
// t3SpawnEnv) keeps the login in a file in tmp instead of the OS keyring.
func (g *Antigravity) t3CLILogin(env *Env, ctx context.Context, rt *t3Runtime, tmp string, step AuthStep) error {
	if env.RunCommand == nil {
		return Fail("can't run external commands here")
	}
	acp, acpTmp, err := t3PrepareProfileAt(tmp)
	if err != nil {
		return Failf("can't prepare T3 Code's profile folder (%v).", err)
	}
	_ = acp
	exe, err := env.executable()
	if err != nil {
		return Failf("can't find Tori's own path (%v).", err)
	}
	cmd := exec.CommandContext(ctx, rt.Path, append(rt.launchArgs(tmp), "--login")...)
	cmd.Dir = tmp
	full := t3SpawnEnv(env, env.procEnviron(), rt, tmp, acpTmp, t3BrowserCommand(exe, env.GOOS == "windows"))
	cmd.Env = make([]string, 0, len(full))
	for _, kv := range full {
		k, _, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, "DISPLAY") || strings.EqualFold(k, "WAYLAND_DISPLAY") {
			continue
		}
		cmd.Env = append(cmd.Env, kv)
	}
	step.NeedsCode = true
	return g.codeLogin(env, ctx, cmd, step, step.Target.Name)
}

// signOutT3 signs T3 Code's instance out through its own runtime.
func (g *Antigravity) signOutT3(env *Env, t Target) error {
	ctx, stopSig := signal.NotifyContext(env.context(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stopSig()
	env.say("Signing %s out of Google. This can take up to 30 seconds.", t.Name)
	c, hasLogout, _, err := g.startT3(env, ctx, t.t3, t3ProfileDir(env, t.t3.ID))
	if err != nil {
		return err
	}
	defer c.stop()
	if !hasLogout {
		return Failf("%s's runtime can't sign out. Sign out in T3 Code's settings.", t.Name)
	}
	if _, err := c.call(ctx, "logout", map[string]any{}, acpLogoutTimeout); err != nil {
		var rpc *acpError
		if errors.As(err, &rpc) {
			return Failf("%s couldn't sign out (%v).", t.Name, rpc)
		}
		return g.acpFail(err, "sign out of T3 Code")
	}
	return nil
}
