package cli

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime"
	"strings"

	"github.com/Anurag-Raut/tori/internal/config"
	"github.com/Anurag-Raut/tori/internal/provider"
)

// openURLCommand is a hidden subcommand. Google's runtime calls it through
// BROWSER, so Tori opens the sign-in link once and decides what is opened.
const openURLCommand = "__open-url"

// parseTargetFlags removes --agy, --t3, --t3=<instance> and --target <name>
// (repeatable, or comma-separated) and returns the target IDs they name.
// --target without a name is an error: it must not fall back to other targets.
func parseTargetFlags(args []string) (rest, ids []string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--target" || strings.HasPrefix(a, "--target="):
			value, joined := strings.CutPrefix(a, "--target=")
			if !joined {
				value = ""
				if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					i++
					value = args[i]
				}
			}
			named := targetIDs(value)
			if len(named) == 0 {
				return nil, nil, provider.Fail("--target needs a name (see `tori g target list`).")
			}
			ids = append(ids, named...)
		case a == "--agy":
			ids = append(ids, provider.TargetAgy)
		case a == "--t3":
			ids = append(ids, provider.TargetT3All)
		case strings.HasPrefix(a, "--t3="):
			if id := strings.TrimPrefix(a, "--t3="); id != "" {
				ids = append(ids, "t3:"+id)
			} else {
				ids = append(ids, provider.TargetT3All)
			}
		default:
			rest = append(rest, a)
		}
	}
	return rest, ids, nil
}

// targetIDs maps a --target value to target IDs: agy, t3 (every T3 Code
// instance), t3:<instance>, or the name of a target added with `tori g target add`.
func targetIDs(v string) []string {
	var ids []string
	for _, name := range strings.Split(v, ",") {
		name = strings.TrimSpace(name)
		switch {
		case name == "":
		case name == "agy":
			ids = append(ids, provider.TargetAgy)
		case name == "t3" || name == "t3:*":
			ids = append(ids, provider.TargetT3All)
		case strings.HasPrefix(name, "t3:") || strings.HasPrefix(name, "custom:"):
			ids = append(ids, name)
		default:
			ids = append(ids, provider.CustomTargetID(strings.ToLower(name)))
		}
	}
	return ids
}

// openerFor returns the system command that opens a link.
func openerFor(goos, url string) (string, []string) {
	switch goos {
	case "darwin":
		return "open", []string{url}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}
	}
	return "xdg-open", []string{url}
}

func cmdOpenURL(raw string, ioCfg IO) int {
	u, ok := provider.ValidAuthURL(raw)
	if !ok {
		fmt.Fprintln(ioCfg.Stderr, "tori: refusing to open a link that isn't Google's sign-in page.")
		return 1
	}
	name, args := openerFor(runtime.GOOS, u)
	if err := exec.Command(name, args...).Start(); err != nil {
		fmt.Fprintf(ioCfg.Stderr, "tori: couldn't open the browser (%v).\n", err)
		return 1
	}
	return 0
}

// offerInstall asks to install agy when no Antigravity target exists. Without a
// terminal it fails and names both ways to get one.
func offerInstall(env *provider.Env, p provider.TargetedProvider, rest []string, ioCfg IO) (*provider.Env, error) {
	if len(p.Targets(env)) > 0 || hasFlag(rest, "-h", "--help") {
		return env, nil
	}
	yes := hasFlag(rest, "-y", "--yes")
	if !yes && !ioCfg.IsTTY {
		return env, provider.Fail(provider.NoTargetMsg)
	}
	fmt.Fprintf(ioCfg.Stdout, "No Antigravity found. Tori can install agy (CLI & App) with Google's installer:\n  %s\n", p.InstallCommand(env))
	fmt.Fprintln(ioCfg.Stdout, "T3 Code: enable Antigravity in its settings instead. Tori never installs T3 Code.")
	ok, err := confirm("Install agy now? [y/N] ", yes, ioCfg)
	if err != nil {
		return env, err
	}
	if !ok {
		return env, provider.Fail(provider.NoTargetMsg)
	}
	out, err := p.Install(env)
	if err != nil {
		return env, err
	}
	for _, line := range out {
		fmt.Fprintln(ioCfg.Stdout, line)
	}
	return env, nil
}

// customTargeter is the provider side of `tori g target`.
type customTargeter interface {
	AddCustomTarget(env *provider.Env, c config.CustomTarget) ([]string, error)
	RemoveCustomTarget(env *provider.Env, name string) ([]string, error)
	TargetInfos(env *provider.Env) []provider.TargetInfo
	DetectTargets(env *provider.Env) []provider.DetectedTarget
}

const targetUsage = `usage: tori g target <command>

  list [--json]                    every target and where its login lives
  add <name> <location> [options]  add a target, or change the one with that name
  remove <name>                    forget a target (its login file is left alone)
  detect [--json]                  find running agy processes with their own data folder

Locations (pick one):
  --file <path>                    a login file in agy's format
  --dir <folder>                   an agy data folder (agy's --gemini-dir);
                                   the login is <folder>/antigravity-cli/antigravity-oauth-token
  --keyring <service>/<user>       an OS keyring entry
Options:
  --app-data-dir <name>            with --dir: the app folder (default antigravity-cli;
                                   apps that run "agy acp --app-data-dir X" use X)
  --label <text>                   name shown in lists and the picker
  --bin <path>                     agy to sign in with (default: the agy Tori finds)
  --process <name>                 warn when this program is running after a switch
Paths may use ~ and $VAR (%VAR% on Windows).

Pick targets for login, switch and logout with --target <name> (repeat, or a,b).
e.g. tori g target add paseo-ssh --file ~/.gemini/antigravity-cli/antigravity-oauth-token
     tori g target add work-box --dir ~/work/.gemini --app-data-dir antigravity-acp
     tori g switch work --target agy,paseo-ssh`

func cmdTarget(env *provider.Env, p provider.Provider, args []string, ioCfg IO) error {
	ct, ok := p.(customTargeter)
	if !ok {
		return provider.Failf("tori %s has no targets", p.Short())
	}
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	print := func(lines []string) {
		for _, l := range lines {
			fmt.Fprintln(ioCfg.Stdout, l)
		}
	}
	switch sub {
	case "help", "-h", "--help":
		fmt.Fprintln(ioCfg.Stdout, targetUsage)
		return nil
	case "list", "ls":
		infos := ct.TargetInfos(env)
		if hasFlag(args, "--json") {
			if infos == nil {
				infos = []provider.TargetInfo{}
			}
			enc := json.NewEncoder(ioCfg.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(infos)
		}
		if len(infos) == 0 {
			fmt.Fprintln(ioCfg.Stdout, provider.NoTargetMsg)
			fmt.Fprintln(ioCfg.Stdout, "Add your own with `tori g target add` (see `tori g target help`).")
			return nil
		}
		for _, t := range infos {
			name := strings.TrimPrefix(t.ID, "custom:")
			line := fmt.Sprintf("%-22s %-8s %s", name, t.Kind, t.Where)
			if t.Live != "" {
				line += "  [live: " + t.Live + "]"
			}
			fmt.Fprintln(ioCfg.Stdout, line)
		}
		return nil
	case "add":
		c, err := parseCustomTarget(args)
		if err != nil {
			return err
		}
		out, err := ct.AddCustomTarget(env, c)
		if err != nil {
			return err
		}
		print(out)
		return nil
	case "remove", "rm":
		if len(args) != 1 {
			return provider.Fail("usage: tori g target remove <name>")
		}
		out, err := ct.RemoveCustomTarget(env, args[0])
		if err != nil {
			return err
		}
		print(out)
		return nil
	case "detect":
		found := ct.DetectTargets(env)
		if hasFlag(args, "--json") {
			if found == nil {
				found = []provider.DetectedTarget{}
			}
			enc := json.NewEncoder(ioCfg.Stdout)
			enc.SetIndent("", "  ")
			return enc.Encode(found)
		}
		if len(found) == 0 {
			fmt.Fprintln(ioCfg.Stdout, "No running agy uses its own data folder. Start the app, then try again (Linux and macOS).")
			return nil
		}
		for _, d := range found {
			if d.Known != "" {
				fmt.Fprintf(ioCfg.Stdout, "%s (%s): already a target (%s)\n", d.Dir, d.Program, d.Known)
				continue
			}
			cmd := "tori g target add <name> --dir " + shellQuote(d.Dir)
			if d.AppDataDir != "" {
				cmd += " --app-data-dir " + shellQuote(d.AppDataDir)
			}
			fmt.Fprintf(ioCfg.Stdout, "%s (%s)\n  %s\n", d.Dir, d.Program, cmd)
		}
		return nil
	}
	return provider.Failf("unknown target command '%s'\n%s", sub, targetUsage)
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t'\"$`\\;&|<>()*?[]#~") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

// parseCustomTarget reads `tori g target add` arguments.
func parseCustomTarget(args []string) (config.CustomTarget, error) {
	var c config.CustomTarget
	fields := map[string]*string{
		"--file": &c.File, "--dir": &c.Dir, "--keyring": &c.Keyring, "--app-data-dir": &c.AppDataDir,
		"--label": &c.Label, "--bin": &c.Bin, "--process": &c.Process,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		key, val, hasVal := strings.Cut(a, "=")
		if dst, ok := fields[key]; ok {
			if !hasVal {
				if i+1 >= len(args) {
					return c, provider.Failf("%s needs a value", key)
				}
				i++
				val = args[i]
			}
			*dst = val
			continue
		}
		if strings.HasPrefix(a, "-") {
			return c, provider.Failf("unknown option '%s' (see `tori g target help`)", a)
		}
		if c.Name != "" {
			return c, provider.Failf("unexpected '%s'; the target already has a name (%s)", a, c.Name)
		}
		c.Name = a
	}
	if c.Name == "" {
		return c, provider.Fail("usage: tori g target add <name> --file <path> | --dir <folder> | --keyring <service>/<user>")
	}
	return c, nil
}
