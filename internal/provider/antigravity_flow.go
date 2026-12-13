package provider

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Anurag-Raut/tori/internal/store"
)

func (g *Antigravity) createSlot(env *Env, accts *[]store.Slot, meta store.Meta) (store.Slot, error) {
	n := maxSlotNumber(*accts) + 1
	slot := store.Slot{Number: n, Dir: store.SlotDir(env.Root, g.Key(), n), Meta: meta}
	if err := store.WriteJSONAtomic(filepath.Join(slot.Dir, "meta.json"), slot.Meta, 0o600, false); err != nil {
		return store.Slot{}, err
	}
	if err := store.WriteJSONAtomic(filepath.Join(slot.Dir, agyAccountFile), map[string]any{}, 0o600, false); err != nil {
		return store.Slot{}, err
	}
	*accts = append(*accts, slot)
	return slot, nil
}

func slotByNumber(accts []store.Slot, n int) *store.Slot {
	for i := range accts {
		if accts[i].Number == n {
			return &accts[i]
		}
	}
	return nil
}

// capture saves login l of target t into a slot. forced, when set, is the
// account the login must belong to. Without it the login's own account is used,
// and a new account is created when none matches.
func (g *Antigravity) capture(env *Env, accts *[]store.Slot, name string, forced *store.Slot, t Target, l liveLogin) (store.Slot, []string, error) {
	var notes []string
	if l.fp == "" {
		return store.Slot{}, nil, Failf("The %s login has no refresh token, so it can't be saved.", t.Short)
	}
	var slot *store.Slot
	if forced != nil {
		slot = slotByNumber(*accts, forced.Number)
	} else {
		slot = matchSlot(*accts, l)
	}
	// An old T3 Code login has no email inside; Tori doesn't ask Google.
	if l.email == "" && (slot == nil || slot.Meta.Email == "") {
		notes = append(notes, "Saved without an email.")
	}
	if slot != nil && forced != nil && slot.Meta.Email != "" && l.email != "" && !strings.EqualFold(slot.Meta.Email, l.email) {
		return store.Slot{}, nil, Failf("Google signed in as %s, not %s. Nothing was saved to slot %d. Run `tori g add` to save it as its own account.",
			l.email, slot.Meta.Email, slot.Number)
	}
	verb := "Updated"
	if slot == nil {
		created, err := g.createSlot(env, accts, store.Meta{Email: l.email, Alias: name, Added: env.now().Unix()})
		if err != nil {
			return store.Slot{}, nil, err
		}
		slot = slotByNumber(*accts, created.Number)
		verb = "Added"
	} else if name != "" {
		slot.Meta.Alias = name
	}
	if err := g.saveLogin(env, slot, t, l); err != nil {
		return store.Slot{}, nil, err
	}
	ClearUsageCooldown(slot.Dir)
	line := fmt.Sprintf("%s slot %d: %s (%s)", verb, slot.Number, g.Label(slot.Number, slot.Meta), t.Short)
	return *slot, append([]string{line}, notes...), nil
}

// resaveLive keeps the target's current login: it is saved into the account it
// belongs to, or reported as unsaved.
func (g *Antigravity) resaveLive(env *Env, accts *[]store.Slot, t Target) (liveLogin, bool) {
	l, ok := g.readLive(env, t)
	if !ok {
		return liveLogin{}, false
	}
	s := matchSlot(*accts, l)
	if s == nil || l.fp == "" {
		env.warn(fmt.Sprintf("The current %s login isn't saved; run `tori g add` first to keep it.", t.Short))
		return l, true
	}
	if saved, has, _ := g.savedLogin(env, *s, t); !has || !bytes.Equal(saved, l.raw) {
		if err := g.saveLogin(env, s, t, l); err != nil {
			env.warn(fmt.Sprintf("couldn't update the saved %s login (%v).", t.Short, err))
		}
	}
	return l, true
}

// signInTarget runs Google's sign-in for step.Target and returns the new login.
func (g *Antigravity) signInTarget(env *Env, step AuthStep) (liveLogin, error) {
	t := step.Target
	if t.IsCustom() {
		raw, err := g.signInCustom(env, step)
		if err != nil {
			return liveLogin{}, err
		}
		l, ok := parseT3LoginAny(raw, "")
		if !ok {
			return liveLogin{}, Fail("Google finished, but agy saved a login Tori can't read.")
		}
		return l, nil
	}
	if t.IsT3() {
		raw, err := g.signInT3Fresh(env, step)
		if err != nil {
			return liveLogin{}, err
		}
		l, ok := parseT3LoginAny(raw, "")
		if !ok {
			return liveLogin{}, Fail("Google finished, but T3 Code's runtime saved a login Tori can't read.")
		}
		return l, nil
	}
	step.NeedsCode = true
	if err := g.signIn(env, step); err != nil {
		return liveLogin{}, err
	}
	l, ok := g.readAgyLive(env)
	if !ok {
		return liveLogin{}, Fail("Google finished, but Tori found no agy login to save.")
	}
	return l, nil
}

// stepName names a target in sign-in progress lines.
func stepName(t Target) string {
	if t.ID != TargetAgy {
		return t.Name
	}
	return agyStepName
}

// signInDone reports one finished sign-in when several are in a row.
func signInDone(env *Env, total int, t Target) {
	if total < 2 {
		return
	}
	if env.AuthUI != nil {
		env.AuthUI.StepDone(t)
		return
	}
	env.say("✓ %s saved", stepName(t))
}

func restartNote(t Target) string {
	if t.IsCustom() {
		return fmt.Sprintf("Restart the app that uses %s, or start a new chat.", t.Short)
	}
	if t.IsT3() {
		return "Restart T3 Code or start a new chat."
	}
	return "Restart agy and the Antigravity App."
}

func (g *Antigravity) warnIfRunning(env *Env, t Target) {
	if t.IsCustom() {
		if p := strings.TrimSpace(t.custom.Process); p != "" && env.programRunning("name:"+p) {
			env.warn(fmt.Sprintf("%s is running; restart it now so it doesn't keep using the old login.", p))
		}
		return
	}
	if t.IsT3() {
		if env.programRunning("t3") {
			env.warn("T3 Code is running; restart it now so it doesn't keep using the old login.")
		}
	} else if env.programRunning("antigravity-app") {
		env.warn("The Antigravity App is running; restart it now so it doesn't keep using the old login.")
	}
}

// Restore subscription mode only after the default agy login succeeds.
func restoreAgySubscription(env *Env, t Target, dir string) error {
	if t.ID != TargetAgy {
		return nil
	}
	mode, err := AgyBilling(env, "status")
	if err != nil {
		return fmt.Errorf("Google login selected but cannot verify agy billing: %w", err)
	}
	if mode != "api" {
		return nil
	}
	if err := env.SetAPIActive("antigravity", false); err != nil {
		return fmt.Errorf("Google login selected but cannot restore subscription: %w", err)
	}
	ClearUsageCooldown(dir)
	return nil
}

// Login signs in with Google and saves the login. A name saves the account
// under it, or selects a saved one.
func (g *Antigravity) Login(env *Env, name string) ([]string, error) {
	accts, err := g.Slots(env)
	if err != nil {
		return nil, err
	}
	var forced *store.Slot
	who := name
	if name != "" {
		found, err := g.find(name, accts)
		if err != nil {
			return nil, err
		}
		if found != nil {
			forced = found
			who = g.Label(found.Number, found.Meta)
		}
	}
	sel, err := g.selection(env)
	if err != nil {
		return nil, err
	}
	var out []string
	var done []string
	for i, t := range sel {
		prior, _ := g.resaveLive(env, &accts, t)
		l, err := g.signInTarget(env, AuthStep{Index: i + 1, Total: len(sel), Target: t, Account: who})
		if err == nil {
			var slot store.Slot
			var lines []string
			if slot, lines, err = g.capture(env, &accts, name, forced, t, l); err == nil {
				if t.ID != TargetAgy {
					err = g.writeLive(env, t, l.raw, prior)
				}
				if err == nil {
					if err := restoreAgySubscription(env, t, slot.Dir); err != nil {
						return out, err
					}
					forced = &slot
					out = append(out, lines...)
					out = append(out, restartNote(t))
					g.warnIfRunning(env, t)
					signInDone(env, len(sel), t)
					done = append(done, t.Short)
					continue
				}
			}
		}
		if len(done) > 0 {
			err = Failf("%s (still saved: %s)", err.Error(), strings.Join(done, ", "))
		}
		return out, err
	}
	return out, nil
}

// Add saves the login that is live on each target.
func (g *Antigravity) Add(env *Env, args []string) ([]string, error) {
	name := ""
	if len(args) > 0 {
		name = args[0]
	}
	if strings.HasPrefix(name, "-") {
		return nil, Failf("unknown option '%s'; account names can't start with '-'", name)
	}
	sel, err := g.addTargets(env)
	if err != nil {
		return nil, err
	}
	accts, err := g.Slots(env)
	if err != nil {
		return nil, err
	}
	var out []string
	var errLines []string
	saved := 0
	firstSlot := 0
	for _, t := range sel {
		l, ok := g.readLive(env, t)
		if !ok {
			out = append(out, fmt.Sprintf("%s: nothing signed in, skipped.", t.Short))
			continue
		}
		// Only apply a CLI alias to one account when multiple targets hold different accounts.
		aliasForThis := name
		if firstSlot != 0 && aliasForThis != "" {
			if m := matchSlot(accts, l); m == nil || m.Number != firstSlot {
				aliasForThis = ""
			}
		}
		slot, lines, err := g.capture(env, &accts, aliasForThis, nil, t, l)
		if err != nil {
			line := fmt.Sprintf("%s: %s", t.Short, err.Error())
			out = append(out, line)
			errLines = append(errLines, line)
			continue
		}
		if firstSlot == 0 {
			firstSlot = slot.Number
		}
		saved++
		out = append(out, lines...)
	}
	if saved == 0 {
		if len(errLines) > 0 {
			return nil, Fail(strings.Join(errLines, "\n"))
		}
		msg := "no Antigravity login to save. Sign in first (`tori g login <name>`), then run `tori g add`."
		if len(out) > 0 {
			msg += "\n" + strings.Join(out, "\n")
		}
		return nil, Fail(msg)
	}
	return out, nil
}

// Logout signs out of the chosen targets. Signing out can cancel the login at
// Google, so a saved copy may stop working.
func (g *Antigravity) Logout(env *Env) ([]string, error) {
	sel, err := g.selection(env)
	if err != nil {
		return nil, err
	}
	env.warn("Signing out may cancel this login at Google, so its saved copy may stop working.")
	var done []Target
	for _, t := range sel {
		if t.IsCustom() {
			if err := g.signOutCustom(env, t); err != nil {
				return nil, err
			}
		} else if t.IsT3() {
			if err := g.signOutT3(env, t); err != nil {
				return nil, err
			}
		} else {
			env.say("Opening agy to sign out. If you're still signed in, type /logout.")
			env.say("Type /exit to come back.\n")
			if err := g.run(env, "-i", "/logout"); err != nil {
				return nil, Failf("agy exited with an error (%v).", err)
			}
		}
		done = append(done, t)
	}
	names := make([]string, len(done))
	for i, d := range done {
		names[i] = d.Short
	}
	return []string{"Signed out of " + strings.Join(names, ", ") + "."}, nil
}

// Activate makes the slot's saved login live on each chosen target. A target
// with no saved login for this account signs in with Google once and saves it.
func (g *Antigravity) Activate(env *Env, slot store.Slot, accts []store.Slot, _ *int) ([]string, error) {
	accts = slices.Clone(accts)
	sel, err := g.selection(env)
	if err != nil {
		return nil, err
	}
	who := g.Label(slot.Number, slot.Meta)
	// Count the targets that will need Google, so steps read "1/2" only when
	// two sign-ins really happen.
	total := 0
	for _, t := range sel {
		if l, ok := g.readLive(env, t); ok {
			if m := matchSlot(accts, l); m != nil && m.Number == slot.Number {
				continue
			}
		}
		if _, has, _ := g.savedLoginFor(env, slot, t); !has {
			total++
		}
	}
	var out []string
	step := 0
	for _, t := range sel {
		prior, hasLive := g.resaveLive(env, &accts, t)
		cur := slotByNumber(accts, slot.Number)
		if cur == nil {
			return out, Failf("slot %d is gone.", slot.Number)
		}
		if hasLive {
			if m := matchSlot(accts, prior); m != nil && m.Number == slot.Number {
				if err := restoreAgySubscription(env, t, cur.Dir); err != nil {
					return out, err
				}
				out = append(out, fmt.Sprintf("%s already uses this login.", t.Short))
				if t.ID == TargetAgy {
					out = append(out, restartNote(t))
					g.warnIfRunning(env, t)
				}
				continue
			}
		}
		saved, has, err := g.savedLoginFor(env, *cur, t)
		if err != nil {
			return out, err
		}
		if has {
			if err := g.writeLive(env, t, saved, prior); err != nil {
				return out, err
			}
		} else {
			if t.IsT3() {
				if _, old, _ := g.savedLogin(env, *cur, t); old {
					env.say("T3 Code now uses a new Antigravity runtime; sign in to %s once more.", who)
				}
			}
			step++
			l, err := g.signInTarget(env, AuthStep{Index: step, Total: max(total, step), Target: t, Account: who})
			if err != nil {
				return out, err
			}
			_, lines, err := g.capture(env, &accts, "", cur, t, l)
			if err != nil {
				return out, err
			}
			if len(lines) > 1 {
				out = append(out, lines[1:]...)
			}
			if t.ID != TargetAgy {
				if err := g.writeLive(env, t, l.raw, prior); err != nil {
					return out, err
				}
			}
			signInDone(env, max(total, step), t)
		}
		if err := restoreAgySubscription(env, t, cur.Dir); err != nil {
			return out, err
		}
		ClearUsageCooldown(cur.Dir)
		out = append(out, restartNote(t))
		g.warnIfRunning(env, t)
	}
	return out, nil
}

// ClearLive is unsupported: sign out with `tori g logout`.
func (g *Antigravity) ClearLive(*Env) (func() error, error) {
	return nil, Fail("sign out with `tori g logout`")
}

func (g *Antigravity) Status(env *Env) (StatusInfo, error) {
	if !g.Installed(env) {
		msg := "Nothing to sign in to. Run `tori g install` for agy, or sign in to Antigravity in T3 Code."
		if g.t3Pending(env) {
			msg += " Install Antigravity in T3 Code's settings first."
		}
		return StatusInfo{Message: msg}, nil
	}
	accts, err := g.Slots(env)
	if err != nil {
		return StatusInfo{}, err
	}
	cur := g.Current(env, accts)
	if cur == nil {
		if mode, _ := AgyBilling(env, "status"); mode == "api" {
			return StatusInfo{Message: "agy uses the Gemini API key."}, nil
		}
		return StatusInfo{Message: "No saved account is live. Run `tori g add` to save the login that is signed in."}, nil
	}
	var label string
	var where []string
	for _, s := range accts {
		if s.Number == *cur {
			label = g.Label(s.Number, s.Meta)
			where = g.SignedInTargets(env, s)
		}
	}
	msg := fmt.Sprintf("Current: slot %d (%s)", *cur, label)
	if len(where) > 0 {
		msg += ", live on " + strings.Join(where, ", ")
	}
	return StatusInfo{LoggedIn: true, DisplayName: label, ManagedSlot: cur, Message: msg}, nil
}
