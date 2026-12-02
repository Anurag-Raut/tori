package tui

import (
	"github.com/atotto/clipboard"
	"github.com/muesli/termenv"
)

// copyToClipboard puts s on the system clipboard. When no clipboard tool is
// available (for example over SSH), it asks the terminal to copy it (OSC 52)
// and reports false, since that can't be confirmed. Tests replace it.
var copyToClipboard = func(s string) bool {
	if clipboard.WriteAll(s) == nil {
		return true
	}
	termenv.Copy(s)
	return false
}

// linkCopiedMsg reports whether the sign-in link reached the clipboard.
type linkCopiedMsg struct {
	url string
	ok  bool
}
