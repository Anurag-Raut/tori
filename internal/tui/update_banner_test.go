package tui

import (
	"strings"
	"testing"
)

func TestUpdateBannerUsesSpacerLine(t *testing.T) {
	withASCIIProfile(t)
	m := buildFixtureModel(t, 100, 18)
	base := strings.Split(m.View(), "\n")
	m.env.UpdateNotice = "Tori 0.5.0 is available (you have 0.4.0). Update: npm install -g tori-switch@latest"
	with := strings.Split(m.View(), "\n")
	if len(with) != len(base) {
		t.Fatalf("banner changed line count: %d -> %d", len(base), len(with))
	}
	if !strings.Contains(with[1], "Tori 0.5.0 is available") {
		t.Errorf("banner missing on line 2: %q", with[1])
	}
	if strings.TrimSpace(base[1]) != "" {
		t.Errorf("spacer line should be blank without notice: %q", base[1])
	}
}
