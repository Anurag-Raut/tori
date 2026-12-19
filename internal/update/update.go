// Package update tells users when a newer Tori release exists.
//
// It asks the npm registry for the latest version (falling back to GitHub
// releases), at most once per 24 hours, and caches the answer on disk. It never
// sends anything except a generic User-Agent.
package update

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Anurag-Raut/tori/internal/store"
)

const (
	// Interval is the minimum time between network checks.
	Interval = 24 * time.Hour
	// Timeout bounds the whole network check.
	Timeout = 2 * time.Second

	DefaultNPMURL    = "https://registry.npmjs.org/tori-switch/latest"
	DefaultGitHubURL = "https://api.github.com/repos/Anurag-Raut/tori/releases/latest"

	InstallNPM      = "npm install -g tori-switch@latest"
	InstallScript   = "curl -fsSL https://raw.githubusercontent.com/Anurag-Raut/tori/main/install.sh | sh"
	ReleasesURL     = "https://github.com/Anurag-Raut/tori/releases/latest"
	cacheFileName   = "update-check.json"
	maxResponseSize = 1 << 20
)

var semverRe = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)

// Cache is the on-disk record of the last check.
type Cache struct {
	CheckedAt time.Time `json:"checkedAt"`
	Latest    string    `json:"latest"`
}

// Checker performs and caches update checks. Zero URL/Client/Now fields use defaults.
type Checker struct {
	Version   string // running version
	Root      string // Tori data dir (TORI_HOME or ~/.tori)
	NPMURL    string
	GitHubURL string
	Client    *http.Client
	Now       func() time.Time

	done chan struct{}
}

func (c *Checker) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Checker) cachePath() string { return filepath.Join(c.Root, cacheFileName) }

// ParseSemver parses strict MAJOR.MINOR.PATCH (optional leading v). Pre-release
// and git-describe suffixes are rejected.
func ParseSemver(s string) ([3]int, bool) {
	m := semverRe.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return [3]int{}, false
	}
	var v [3]int
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// Newer reports whether latest is a valid semver strictly greater than current.
func Newer(latest, current string) bool {
	l, ok := ParseSemver(latest)
	if !ok {
		return false
	}
	c, ok := ParseSemver(current)
	if !ok {
		return false
	}
	for i := range l {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

// Eligible reports whether the running version is a clean release version.
func Eligible(version string) bool {
	_, ok := ParseSemver(version)
	return ok
}

// Silenced reports whether the environment disables the check.
func Silenced(getenv func(string) string) bool {
	return getenv("CI") != "" || getenv("TORI_NO_UPDATE_CHECK") == "1"
}

// Cached returns the cached latest version and whether the cache is still fresh.
func (c *Checker) Cached() (latest string, fresh bool) {
	var cache Cache
	if !store.ReadJSON(c.cachePath(), &cache) {
		return "", false
	}
	age := c.now().Sub(cache.CheckedAt)
	return cache.Latest, age >= 0 && age < Interval
}

// Notice returns the one-line message from the cached value, or "" if none applies.
func (c *Checker) Notice(goos, exe string) string {
	if !Eligible(c.Version) {
		return ""
	}
	latest, _ := c.Cached()
	if !Newer(latest, c.Version) {
		return ""
	}
	return Message(latest, c.Version, InstallCommand(goos, exe))
}

// StartRefresh refreshes the cache in the background when it is stale.
// Call Wait to give it a short grace period before exiting.
func (c *Checker) StartRefresh() {
	if !Eligible(c.Version) {
		return
	}
	if _, fresh := c.Cached(); fresh {
		return
	}
	c.done = make(chan struct{})
	go func() {
		defer close(c.done)
		_, _ = c.Refresh(context.Background())
	}()
}

// Wait blocks until a started refresh finishes or d elapses.
func (c *Checker) Wait(d time.Duration) {
	if c.done == nil {
		return
	}
	select {
	case <-c.done:
	case <-time.After(d):
	}
}

// Refresh queries npm, then GitHub, and records the outcome in the cache.
// A failed check still records the attempt time (keeping the previous value)
// so an offline machine is not retried on every command.
func (c *Checker) Refresh(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()

	npm := orDefault(c.NPMURL, DefaultNPMURL)
	gh := orDefault(c.GitHubURL, DefaultGitHubURL)

	latest, err := c.fetch(ctx, npm, "version")
	if err != nil {
		latest, err = c.fetch(ctx, gh, "tag_name")
	}

	var prev Cache
	store.ReadJSON(c.cachePath(), &prev)
	next := Cache{CheckedAt: c.now(), Latest: prev.Latest}
	if err == nil {
		next.Latest = latest
	}
	if mkErr := os.MkdirAll(c.Root, 0o700); mkErr == nil {
		_ = store.WriteJSONAtomic(c.cachePath(), next, 0o600, false)
	}
	return latest, err
}

func orDefault(s, d string) string {
	if s != "" {
		return s
	}
	return d
}

func (c *Checker) fetch(ctx context.Context, url, field string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "tori/"+c.Version)
	client := c.Client
	if client == nil {
		client = &http.Client{}
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("update check: %s returned %d", url, resp.StatusCode)
	}
	var raw map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseSize)).Decode(&raw); err != nil {
		return "", err
	}
	s, _ := raw[field].(string)
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	if _, ok := ParseSemver(s); !ok {
		return "", fmt.Errorf("update check: invalid version %q", s)
	}
	return s, nil
}

// InstallCommand returns the update instruction for the way Tori was installed.
func InstallCommand(goos, exe string) string {
	if InsideNodeModules(exe) {
		return InstallNPM
	}
	if goos == "windows" {
		return ReleasesURL
	}
	return InstallScript
}

// UpdateCommand returns the program and arguments that install the latest
// release. ok is false when Tori cannot update itself (Windows without npm).
func UpdateCommand(goos, exe string) (name string, args []string, ok bool) {
	if InsideNodeModules(exe) {
		parts := strings.Fields(InstallNPM)
		return parts[0], parts[1:], true
	}
	if goos == "windows" {
		return "", nil, false
	}
	return "sh", []string{"-c", InstallScript}, true
}

// InsideNodeModules reports whether path has a node_modules directory component.
func InsideNodeModules(path string) bool {
	p := strings.ReplaceAll(path, `\`, "/")
	for _, seg := range strings.Split(p, "/") {
		if seg == "node_modules" {
			return true
		}
	}
	return false
}

// ExecutablePath returns the symlink-resolved path of the running binary.
func ExecutablePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		return r
	}
	return exe
}

// Message formats the one-line notice.
func Message(latest, current, command string) string {
	return fmt.Sprintf("Tori %s is available (you have %s). Update: %s", latest, current, command)
}
