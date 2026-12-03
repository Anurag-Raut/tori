package tui

import (
	"context"
	"io"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/Anurag-Raut/tori/internal/provider"
)

// signInPhase is what the in-TUI sign-in dialog waits for.
type signInPhase int

const (
	signInStarting   signInPhase = iota // the sign-in is starting
	signInNeedCode                      // agy: paste the code from the browser
	signInSubmitting                    // agy: the code was handed over
	signInBrowser                       // T3 Code: finish in the browser
)

// authSession is one Google sign-in flow running in the background while the
// TUI keeps the screen. Provider callbacks arrive on events.
type authSession struct {
	events chan tea.Msg
	codeCh chan string
	cancel context.CancelFunc
	done   []string // finished steps, e.g. "Antigravity (agy) saved"
	// cancelled is set by esc; later steps no longer open the dialog.
	cancelled bool
}

// Messages streamed from a running sign-in.
type (
	authStepMsg struct {
		s    *authSession
		step provider.AuthStep
	}
	authURLMsg struct {
		s      *authSession
		url    string
		opened bool
	}
	authStepDoneMsg struct {
		s      *authSession
		target provider.Target
	}
	authDoneMsg struct {
		s   *authSession
		msg actionDoneMsg
	}
)

// tuiAuthUI implements provider.AuthUI by sending messages to the TUI.
type tuiAuthUI struct{ s *authSession }

func (u tuiAuthUI) Step(step provider.AuthStep) { u.s.events <- authStepMsg{s: u.s, step: step} }
func (u tuiAuthUI) OpenURL(url string, opened bool) {
	u.s.events <- authURLMsg{s: u.s, url: url, opened: opened}
}
func (u tuiAuthUI) StepDone(t provider.Target) { u.s.events <- authStepDoneMsg{s: u.s, target: t} }
func (u tuiAuthUI) ReadCode(ctx context.Context) (string, error) {
	select {
	case c := <-u.s.codeCh:
		return c, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// waitAuthEvent delivers the session's next message.
func waitAuthEvent(s *authSession) tea.Cmd {
	return func() tea.Msg { return <-s.events }
}

// startAuthFlow runs a provider action that may need Google sign-in, with its
// prompts shown in the TUI's own dialog. A switch that only swaps saved logins
// never opens the dialog.
func (m Model) startAuthFlow(p provider.Provider, success string, run func(env *provider.Env) error) (Model, tea.Cmd) {
	if m.auth != nil {
		return m, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &authSession{events: make(chan tea.Msg, 16), codeCh: make(chan string, 1), cancel: cancel}
	env := *m.env
	env.Ctx = ctx
	env.AuthUI = tuiAuthUI{s: s}
	env.Stdin = nil
	env.Stdout = io.Discard
	env.Stderr = io.Discard
	m.auth = s
	start := func() tea.Msg {
		go func() {
			err := run(&env)
			cancel()
			msg := actionDoneMsg{ok: true, text: success, refresh: true, selectKey: p.Key()}
			if err != nil {
				msg.ok = false
				msg.text = err.Error()
			}
			if env.Now != nil {
				msg.now = env.Now()
			}
			s.events <- authDoneMsg{s: s, msg: msg}
		}()
		return nil
	}
	return m, tea.Batch(start, waitAuthEvent(s))
}

// handleAuthMsg applies a message from the running sign-in.
func (m Model) handleAuthMsg(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case authStepMsg:
		if msg.s != m.auth || msg.s.cancelled {
			return m, waitAuthEvent(msg.s)
		}
		m.dlg.close()
		m.dlg.kind = dialogSignIn
		m.dlg.authStep = msg.step
		m.dlg.signInPhase = signInStarting
		m.codeInput.Reset()
		m.codeInput.Blur()
		return m, tea.Batch(waitAuthEvent(msg.s), m.spinnerTick())

	case authURLMsg:
		if msg.s != m.auth || m.dlg.kind != dialogSignIn {
			return m, waitAuthEvent(msg.s)
		}
		m.dlg.authURL = msg.url
		m.dlg.authOpened = msg.opened
		m.dlg.showAuthURL = !msg.opened
		m.dlg.linkNote = ""
		// Old T3 Code runtimes finish in the browser; agy and T3 Code's agy CLI
		// runtime need the code pasted back.
		if m.dlg.authStep.Target.IsT3() && !m.dlg.authStep.NeedsCode {
			m.dlg.signInPhase = signInBrowser
			return m, waitAuthEvent(msg.s)
		}
		m.dlg.signInPhase = signInNeedCode
		m.dlg.needCode = false
		m.codeInput.Reset()
		return m, tea.Batch(waitAuthEvent(msg.s), m.codeInput.Focus())

	case linkCopiedMsg:
		if m.dlg.kind != dialogSignIn || m.dlg.authURL != msg.url {
			return m, nil
		}
		if msg.ok {
			m.dlg.linkNote = "Link copied."
		} else {
			// The terminal may have copied it; show it to be sure.
			m.dlg.linkNote = "Couldn't confirm the copy; the link is below."
			m.dlg.showAuthURL = true
		}
		return m, nil

	case authStepDoneMsg:
		msg.s.done = append(msg.s.done, stepName(msg.target)+" saved")
		return m, waitAuthEvent(msg.s)

	case authDoneMsg:
		if msg.s == m.auth {
			m.auth = nil
			if m.dlg.kind == dialogSignIn {
				m.dlg.close()
			}
			m.codeInput.Blur()
		}
		return m.Update(msg.msg)
	}
	return m, nil
}

// stepName names a target in sign-in progress.
func stepName(t provider.Target) string {
	if t.ID != provider.TargetAgy {
		return t.Name
	}
	return "Antigravity (agy)"
}

// spinnerTick restarts the spinner when it is animated.
func (m Model) spinnerTick() tea.Cmd {
	if m.glyphs.noAnim {
		return nil
	}
	return m.spinner.Tick
}

// signInSpinning reports whether the sign-in dialog shows a spinner.
func (m Model) signInSpinning() bool {
	return m.dlg.kind == dialogSignIn && m.dlg.signInPhase != signInNeedCode
}

// cancelAuth stops the running sign-in, if any. Its done message clears it.
func (m Model) cancelAuth() {
	if m.auth != nil {
		m.auth.cancelled = true
		m.auth.cancel()
	}
}

func (m Model) openAuthURLCmd() tea.Cmd {
	u, open := m.dlg.authURL, m.env.OpenBrowser
	if u == "" || open == nil {
		return nil
	}
	return func() tea.Msg {
		_ = open(u)
		return nil
	}
}

// copyAuthURLCmd copies the sign-in link to the clipboard.
func (m Model) copyAuthURLCmd() tea.Cmd {
	u := m.dlg.authURL
	if u == "" {
		return nil
	}
	return func() tea.Msg { return linkCopiedMsg{url: u, ok: copyToClipboard(u)} }
}

// handleSignInKey handles keys in the sign-in dialog. Only esc cancels.
func (m Model) handleSignInKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyEsc {
		m.cancelAuth()
		m.codeInput.Blur()
		m.dlg.close()
		return m, nil
	}
	switch m.dlg.signInPhase {
	case signInNeedCode:
		switch msg.Type {
		case tea.KeyCtrlO:
			return m, m.openAuthURLCmd()
		case tea.KeyCtrlL:
			return m, m.copyAuthURLCmd()
		case tea.KeyEnter:
			code := strings.TrimSpace(m.codeInput.Value())
			if code == "" {
				m.dlg.needCode = true
				return m, nil
			}
			if m.auth != nil {
				select {
				case m.auth.codeCh <- code:
				default:
				}
			}
			m.codeInput.Blur()
			m.dlg.needCode = false
			m.dlg.signInPhase = signInSubmitting
			return m, m.spinnerTick()
		}
		var cmd tea.Cmd
		m.codeInput, cmd = m.codeInput.Update(msg)
		if strings.TrimSpace(m.codeInput.Value()) != "" {
			m.dlg.needCode = false
		}
		return m, cmd
	case signInBrowser:
		switch msg.String() {
		case "o":
			return m, m.openAuthURLCmd()
		case "l":
			return m, m.copyAuthURLCmd()
		}
	}
	return m, nil
}
