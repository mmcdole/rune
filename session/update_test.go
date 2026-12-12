package session

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mmcdole/rune/text"
)

func bootSessionWithUpdate(t *testing.T, cfg Config, policy updatePolicy) (*Session, *mockUI) {
	t.Helper()
	net := newMockNetwork()
	uiMock := newMockUI()
	s := New(net, uiMock, cfg)
	s.update = policy
	t.Cleanup(func() {
		s.cancelBackgroundWork()
		s.backgroundWork.Wait()
		s.engine.Close()
		s.timer.Stop()
		s.log.Stop()
	})
	if err := s.startup(); err != nil {
		t.Fatalf("startup: %v", err)
	}
	return s, uiMock
}

func joinedPrinted(uiMock *mockUI) string {
	return text.StripANSI(strings.Join(uiMock.drainPrinted(), "\n"))
}

func TestUpdateCheckCachesAsynchronouslyAndNotifiesNextStartup(t *testing.T) {
	t.Setenv(noUpdateCheckEnv, "")
	configDir, stateDir := t.TempDir(), t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	// Block the fake fetcher to prove startup never waits on the network call.
	fetchStarted := make(chan struct{})
	releaseFetch := make(chan struct{})
	var fetches atomic.Int32

	s1, ui1 := bootSessionWithUpdate(t, Config{ConfigDir: configDir, StateDir: stateDir}, updatePolicy{
		currentVersion: "0.14.0",
		now:            func() time.Time { return now },
		fetchRelease: func(ctx context.Context) (githubRelease, error) {
			fetches.Add(1)
			close(fetchStarted)
			select {
			case <-releaseFetch:
				return githubRelease{TagName: "v0.15.0"}, nil
			case <-ctx.Done():
				return githubRelease{}, ctx.Err()
			}
		},
	})

	// Startup already returned while fetch is still blocked; no notice on cold launch.
	if out := joinedPrinted(ui1); strings.Contains(out, "[Update]") {
		t.Errorf("unexpected update notice on cold launch:\n%s", out)
	}
	<-fetchStarted
	close(releaseFetch)
	s1.backgroundWork.Wait()

	if got := fetches.Load(); got != 1 {
		t.Fatalf("fetches after launch 1 = %d, want 1", got)
	}
	cachePath := filepath.Join(stateDir, updateCacheFilename)
	cache, ok := readUpdateCache(cachePath)
	if !ok || cache.Latest != "0.15.0" {
		t.Fatalf("cached release = (%+v, %v), want latest 0.15.0", cache, ok)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(cachePath)
		if err != nil {
			t.Fatal(err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("cache file mode = %o, want 600", mode)
		}
	}

	// Launch 2 within TTL: shows notice immediately from cache, does not fetch again.
	s2, ui2 := bootSessionWithUpdate(t, Config{ConfigDir: configDir, StateDir: stateDir}, updatePolicy{
		currentVersion: "0.14.0",
		now:            func() time.Time { return now.Add(time.Hour) },
		fetchRelease: func(ctx context.Context) (githubRelease, error) {
			fetches.Add(1)
			return githubRelease{TagName: "v0.16.0"}, nil
		},
	})
	s2.backgroundWork.Wait()

	out := joinedPrinted(ui2)
	for _, want := range []string{
		"[Update] Rune 0.14.0 -> 0.15.0 is available",
		updateReleasesURL,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("startup output missing %q:\n%s", want, out)
		}
	}
	if got := fetches.Load(); got != 1 {
		t.Errorf("warm cache within TTL must not re-fetch (fetches = %d)", got)
	}

	// /reload must not repeat the notice or check.
	reloadNow(s2)
	s2.backgroundWork.Wait()
	if out := joinedPrinted(ui2); strings.Contains(out, "[Update]") {
		t.Errorf("/reload repeated update notice:\n%s", out)
	}
	if got := fetches.Load(); got != 1 {
		t.Errorf("/reload triggered update fetch (fetches = %d)", got)
	}

	// Launch 3 past TTL: prints cached notice and refreshes in the background.
	s3, ui3 := bootSessionWithUpdate(t, Config{ConfigDir: configDir, StateDir: stateDir}, updatePolicy{
		currentVersion: "0.14.0",
		now:            func() time.Time { return now.Add(updateCheckTTL + time.Minute) },
		fetchRelease: func(ctx context.Context) (githubRelease, error) {
			fetches.Add(1)
			return githubRelease{TagName: "v0.16.0"}, nil
		},
	})
	s3.backgroundWork.Wait()
	if out := joinedPrinted(ui3); !strings.Contains(out, "0.15.0") {
		t.Errorf("expected cached notice before refresh:\n%s", out)
	}
	if got := fetches.Load(); got != 2 {
		t.Errorf("expired cache should refresh (fetches = %d, want 2)", got)
	}
	if cache, ok := readUpdateCache(cachePath); !ok || cache.Latest != "0.16.0" {
		t.Errorf("refreshed cache = (%+v, %v), want 0.16.0", cache, ok)
	}
}

func TestUpdateCheckSkipsWhenCurrentNewerOrDev(t *testing.T) {
	t.Setenv(noUpdateCheckEnv, "")
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		name      string
		running   string
		wantFetch bool
	}{
		{"current", "0.15.0", false},
		{"newer", "0.16.0", false},
		{"dev", "0.1.0-dev", false},
		{"prerelease", "0.15.0-beta.1", false},
		{"unparseable", "custom-build", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := t.TempDir()
			if err := writeUpdateCache(filepath.Join(stateDir, updateCacheFilename), updateCache{
				CheckedAt: now,
				Latest:    "0.15.0",
			}); err != nil {
				t.Fatal(err)
			}
			var fetches atomic.Int32
			s, uiMock := bootSessionWithUpdate(t, Config{ConfigDir: t.TempDir(), StateDir: stateDir}, updatePolicy{
				currentVersion: tc.running,
				now:            func() time.Time { return now.Add(time.Hour) },
				fetchRelease: func(ctx context.Context) (githubRelease, error) {
					fetches.Add(1)
					return githubRelease{TagName: "v0.99.0"}, nil
				},
			})
			s.backgroundWork.Wait()
			if out := joinedPrinted(uiMock); strings.Contains(out, "[Update]") {
				t.Errorf("unexpected update notice for %s:\n%s", tc.running, out)
			}
			if got := fetches.Load() > 0; got != tc.wantFetch {
				t.Errorf("fetched = %v, want %v", got, tc.wantFetch)
			}
		})
	}
}

func TestUpdateCheckIgnoresDraftPrereleaseAndErrors(t *testing.T) {
	t.Setenv(noUpdateCheckEnv, "")
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	cases := []struct {
		name string
		rel  githubRelease
		err  error
	}{
		{"draft", githubRelease{TagName: "v0.15.0", Draft: true}, nil},
		{"prerelease", githubRelease{TagName: "v0.15.0", Prerelease: true}, nil},
		{"beta-tag", githubRelease{TagName: "v0.15.0-beta.1"}, nil},
		{"bad-tag", githubRelease{TagName: "not-semver"}, nil},
		{"network-error", githubRelease{}, errors.New("offline")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := t.TempDir()
			s, uiMock := bootSessionWithUpdate(t, Config{ConfigDir: t.TempDir(), StateDir: stateDir}, updatePolicy{
				currentVersion: "0.14.0",
				now:            func() time.Time { return now },
				fetchRelease: func(ctx context.Context) (githubRelease, error) {
					return tc.rel, tc.err
				},
			})
			s.backgroundWork.Wait()

			if out := joinedPrinted(uiMock); strings.Contains(out, "[Update]") || strings.Contains(out, "[Error]") {
				t.Errorf("failed/ignored check must be silent:\n%s", out)
			}
			if _, ok := readUpdateCache(filepath.Join(stateDir, updateCacheFilename)); ok {
				t.Errorf("cache should not be written for %s", tc.name)
			}
		})
	}
}

func TestUpdateCheckOptOutViaConfigAndEnv(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	t.Run("lua config", func(t *testing.T) {
		t.Setenv(noUpdateCheckEnv, "")
		configDir, stateDir := t.TempDir(), t.TempDir()
		if err := os.WriteFile(filepath.Join(configDir, "init.lua"),
			[]byte(`rune.config.set("check_for_updates", false)`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := writeUpdateCache(filepath.Join(stateDir, updateCacheFilename), updateCache{
			CheckedAt: now.Add(-48 * time.Hour),
			Latest:    "0.15.0",
		}); err != nil {
			t.Fatal(err)
		}
		var fetches atomic.Int32
		s, uiMock := bootSessionWithUpdate(t, Config{ConfigDir: configDir, StateDir: stateDir}, updatePolicy{
			currentVersion: "0.14.0",
			now:            func() time.Time { return now },
			fetchRelease: func(ctx context.Context) (githubRelease, error) {
				fetches.Add(1)
				return githubRelease{TagName: "v0.16.0"}, nil
			},
		})
		s.backgroundWork.Wait()
		if out := joinedPrinted(uiMock); strings.Contains(out, "[Update]") {
			t.Errorf("opted-out config printed update notice:\n%s", out)
		}
		if fetches.Load() != 0 {
			t.Errorf("opted-out config still fetched")
		}
	})

	t.Run("env var", func(t *testing.T) {
		t.Setenv(noUpdateCheckEnv, "1")
		stateDir := t.TempDir()
		if err := writeUpdateCache(filepath.Join(stateDir, updateCacheFilename), updateCache{
			CheckedAt: now.Add(-48 * time.Hour),
			Latest:    "0.15.0",
		}); err != nil {
			t.Fatal(err)
		}
		var fetches atomic.Int32
		s, uiMock := bootSessionWithUpdate(t, Config{ConfigDir: t.TempDir(), StateDir: stateDir}, updatePolicy{
			currentVersion: "0.14.0",
			now:            func() time.Time { return now },
			fetchRelease: func(ctx context.Context) (githubRelease, error) {
				fetches.Add(1)
				return githubRelease{TagName: "v0.16.0"}, nil
			},
		})
		s.backgroundWork.Wait()
		if out := joinedPrinted(uiMock); strings.Contains(out, "[Update]") {
			t.Errorf("RUNE_NO_UPDATE_CHECK=1 printed update notice:\n%s", out)
		}
		if fetches.Load() != 0 {
			t.Errorf("RUNE_NO_UPDATE_CHECK=1 still fetched")
		}
	})
}

func TestUpdateAvailableHookCanBeDisabledOrReplaced(t *testing.T) {
	t.Setenv(noUpdateCheckEnv, "")
	configDir, stateDir := t.TempDir(), t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)

	if err := writeUpdateCache(filepath.Join(stateDir, updateCacheFilename), updateCache{
		CheckedAt: now,
		Latest:    "0.15.0",
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(configDir, "init.lua"), []byte(`
		rune.hooks.on("update_available", function(info)
			rune.echo("CUSTOM:" .. info.current .. "->" .. info.latest)
		end, { name = "notice-update-available" })
	`), 0o644); err != nil {
		t.Fatal(err)
	}

	s, uiMock := bootSessionWithUpdate(t, Config{ConfigDir: configDir, StateDir: stateDir}, updatePolicy{
		currentVersion: "0.14.0",
		now:            func() time.Time { return now.Add(time.Minute) },
	})
	s.backgroundWork.Wait()

	out := joinedPrinted(uiMock)
	if !strings.Contains(out, "CUSTOM:0.14.0->0.15.0") {
		t.Errorf("custom notice-update-available did not run:\n%s", out)
	}
	if strings.Contains(out, "[Update]") {
		t.Errorf("default notice should have been replaced:\n%s", out)
	}
}

func TestFetchLatestGitHubRelease(t *testing.T) {
	t.Run("valid response", func(t *testing.T) {
		var gotUA, gotAccept string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotUA = r.Header.Get("User-Agent")
			gotAccept = r.Header.Get("Accept")
			_, _ = w.Write([]byte(`{"tag_name":"v0.15.0","draft":false,"prerelease":false}`))
		}))
		defer srv.Close()

		rel, err := fetchLatestGitHubRelease(context.Background(), srv.URL, "Rune/0.14.0")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if rel.TagName != "v0.15.0" || rel.Draft || rel.Prerelease {
			t.Errorf("rel = %+v", rel)
		}
		if gotUA != "Rune/0.14.0" || gotAccept != "application/vnd.github+json" {
			t.Errorf("headers UA=%q Accept=%q", gotUA, gotAccept)
		}
	})

	t.Run("rate limited or server error", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		}))
		defer srv.Close()

		if _, err := fetchLatestGitHubRelease(context.Background(), srv.URL, "Rune/0.14.0"); err == nil {
			t.Fatal("expected error for HTTP 403")
		}
	})

	t.Run("invalid JSON", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{not json`))
		}))
		defer srv.Close()

		if _, err := fetchLatestGitHubRelease(context.Background(), srv.URL, "Rune/0.14.0"); err == nil {
			t.Fatal("expected error for invalid JSON")
		}
	})

	t.Run("oversized body rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(strings.Repeat("a", updateMaxBodyBytes+10)))
		}))
		defer srv.Close()

		if _, err := fetchLatestGitHubRelease(context.Background(), srv.URL, "Rune/0.14.0"); err == nil {
			t.Fatal("expected error for oversized response")
		}
	})
}
