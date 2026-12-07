package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mmcdole/rune/version"
)

const (
	updateReleasesAPIURL = "https://api.github.com/repos/mmcdole/rune/releases/latest"
	updateReleasesURL    = "https://github.com/mmcdole/rune/releases/latest"
	updateCheckTTL       = 24 * time.Hour
	updateCheckTimeout   = 5 * time.Second
	updateMaxBodyBytes   = 64 << 10
	updateCacheFilename  = "version.json"
	noUpdateCheckEnv     = "RUNE_NO_UPDATE_CHECK"
)

type updateCache struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest,omitempty"`
}

type githubRelease struct {
	TagName    string `json:"tag_name"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

// updatePolicy lets tests inject a fake release source, clock, and running
// version without mutating globals or contacting GitHub. Zero values use the
// production defaults.
type updatePolicy struct {
	currentVersion string
	now            func() time.Time
	fetchRelease   func(ctx context.Context) (githubRelease, error)
}

func updateCheckDisabledByEnv() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv(noUpdateCheckEnv)))
	return v != "" && v != "0" && v != "false"
}

// checkUpdatesAtStartup reads the cached latest release synchronously and,
// when a newer stable release is cached, emits update_available right in the
// startup block (before any CLI /connect). If the cache is missing or older
// than updateCheckTTL, it refreshes the cache asynchronously in the background
// for the next launch without delaying startup.
//
// Runs once per Session process (not on /reload).
func (s *Session) checkUpdatesAtStartup() {
	if s.updateCheckRan {
		return
	}
	s.updateCheckRan = true

	if updateCheckDisabledByEnv() || !s.engine.CheckForUpdates() {
		return
	}
	curStr := s.update.currentVersion
	if curStr == "" {
		curStr = version.Number
	}
	cur, ok := version.ParseStable(curStr)
	if !ok {
		return
	}
	if s.config.StateDir == "" {
		return
	}

	nowFn := s.update.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()

	cachePath := filepath.Join(s.config.StateDir, updateCacheFilename)
	cache, hasCache := readUpdateCache(cachePath)
	if hasCache && version.IsNewer(cache.Latest, cur.String()) {
		s.engine.NotifyUpdateAvailable(cur.String(), cache.Latest, updateReleasesURL)
	}

	if hasCache && !now.Before(cache.CheckedAt) && now.Sub(cache.CheckedAt) < updateCheckTTL {
		return
	}

	fetch := s.update.fetchRelease
	if fetch == nil {
		userAgent := version.Name + "/" + cur.String()
		fetch = func(ctx context.Context) (githubRelease, error) {
			return fetchLatestGitHubRelease(ctx, updateReleasesAPIURL, userAgent)
		}
	}

	backgroundCtx := s.backgroundCtx
	s.backgroundWork.Go(func() {
		rel, err := fetch(backgroundCtx)
		if err != nil || rel.Draft || rel.Prerelease {
			return
		}
		latest, ok := version.ParseStable(rel.TagName)
		if !ok {
			return
		}
		_ = writeUpdateCache(cachePath, updateCache{
			CheckedAt: nowFn().UTC(),
			Latest:    latest.String(),
		})
	})
}

func fetchLatestGitHubRelease(ctx context.Context, endpoint, userAgent string) (githubRelease, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return githubRelease{}, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}

	client := &http.Client{Timeout: updateCheckTimeout}
	resp, err := client.Do(req)
	if err != nil {
		return githubRelease{}, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return githubRelease{}, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, updateMaxBodyBytes+1))
	if err != nil {
		return githubRelease{}, err
	}
	if len(data) > updateMaxBodyBytes {
		return githubRelease{}, errors.New("release response exceeds size limit")
	}

	var rel githubRelease
	if err := json.Unmarshal(data, &rel); err != nil {
		return githubRelease{}, err
	}
	return rel, nil
}

func readUpdateCache(path string) (updateCache, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return updateCache{}, false
	}
	var c updateCache
	if err := json.Unmarshal(data, &c); err != nil || c.CheckedAt.IsZero() {
		return updateCache{}, false
	}
	return c, true
}

func writeUpdateCache(path string, c updateCache) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "version-*.json.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
