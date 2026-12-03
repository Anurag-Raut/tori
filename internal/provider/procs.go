package provider

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// programRunning reports whether T3 Code ("t3") or the Antigravity App
// ("antigravity-app") appears to be running. It is a best-effort hint that only
// drives a warning, and is a no-op on Windows.
func (e *Env) programRunning(program string) bool {
	if e.ProcessRunning != nil {
		return e.ProcessRunning(program)
	}
	return systemProgramRunning(program)
}

func matchProgram(comm, program string) bool {
	c := strings.ToLower(strings.TrimSpace(comm))
	if c == "" {
		return false
	}
	if name, ok := strings.CutPrefix(program, "name:"); ok {
		// A program the user named: match the process name, which Linux cuts
		// to 15 bytes, with or without .exe.
		n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".exe")
		base := strings.TrimSuffix(filepath.Base(c), ".exe")
		return n != "" && (base == n || len(base) == 15 && strings.HasPrefix(n, base))
	}
	switch program {
	case "t3":
		return strings.Contains(c, "t3 code") || strings.Contains(c, "t3code") || strings.Contains(c, "t3-code")
	case "antigravity-app":
		return c == "antigravity" || strings.HasSuffix(c, "/antigravity") || strings.HasSuffix(c, "/antigravity.app/contents/macos/antigravity")
	}
	return false
}

func systemProgramRunning(program string) bool {
	self := os.Getpid()
	switch runtime.GOOS {
	case "linux":
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return false
		}
		for _, ent := range entries {
			pid, err := strconv.Atoi(ent.Name())
			if err != nil || pid == self {
				continue
			}
			raw, err := os.ReadFile(filepath.Join("/proc", ent.Name(), "comm"))
			if err == nil && matchProgram(string(raw), program) {
				return true
			}
		}
	case "darwin":
		out, err := exec.Command("ps", "-axo", "comm=").Output()
		if err != nil {
			return false
		}
		for _, line := range strings.Split(string(out), "\n") {
			if matchProgram(line, program) {
				return true
			}
		}
	}
	return false
}
