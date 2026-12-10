//go:build unix

package ctl

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// Listen validates name, prepares <stateDir>/ctl/<name>.sock with strict
// permissions (dir 0700, socket 0600), rejects live duplicates, replaces stale
// sockets, and binds the Unix listener. Call Start to begin serving and Close
// to stop and unlink the socket.
func Listen(stateDir, name string, backend Backend) (*Server, error) {
	sockPath, err := SocketPath(stateDir, name)
	if err != nil {
		return nil, err
	}

	dir := SocketDir(stateDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create control directory %s: %w", dir, err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("chmod control directory %s: %w", dir, err)
	}

	if info, err := os.Lstat(sockPath); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("control path %s exists and is not a socket", sockPath)
		}
		// Probe to distinguish a live session from a stale socket left by a crash.
		conn, dialErr := net.DialTimeout("unix", sockPath, 500*time.Millisecond)
		if dialErr == nil {
			conn.Close()
			return nil, fmt.Errorf("%w: %q (%s)", ErrSocketInUse, name, sockPath)
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) && !errors.Is(dialErr, syscall.ENOENT) {
			return nil, fmt.Errorf("probe existing control socket %s: %w", sockPath, dialErr)
		}
		if err := os.Remove(sockPath); err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("remove stale control socket %s: %w", sockPath, err)
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("stat control socket %s: %w", sockPath, err)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		if errors.Is(err, syscall.EADDRINUSE) {
			return nil, fmt.Errorf("%w: %q (%s)", ErrSocketInUse, name, sockPath)
		}
		return nil, fmt.Errorf("listen on control socket %s: %w", sockPath, err)
	}
	if uln, ok := ln.(*net.UnixListener); ok {
		uln.SetUnlinkOnClose(true)
	}
	if err := os.Chmod(sockPath, 0o600); err != nil {
		ln.Close()
		return nil, fmt.Errorf("chmod control socket %s: %w", sockPath, err)
	}

	return &Server{
		path:    sockPath,
		backend: backend,
		ln:      ln,
	}, nil
}

// NewClient creates a Client that talks HTTP over the Unix domain socket at
// socketPath. Keep-alives are disabled so one-shot CLI calls and List probes
// never leak idle file descriptors or transport goroutines.
func NewClient(socketPath string) *Client {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
		ResponseHeaderTimeout: 30 * time.Second,
		DisableCompression:    true,
		DisableKeepAlives:     true,
	}
	return &Client{
		httpClient: &http.Client{Transport: transport},
	}
}

// List scans <stateDir>/ctl/*.sock, queries live instances, and returns their
// Status sorted by name. Unresponsive (stale) sockets are skipped.
func List(ctx context.Context, stateDir string) ([]Status, error) {
	dir := SocketDir(stateDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Status{}, nil
		}
		return nil, err
	}

	results := make([]Status, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".sock") {
			continue
		}
		sockPath := filepath.Join(dir, name)
		client := NewClient(sockPath)
		probeCtx, cancel := context.WithTimeout(ctx, time.Second)
		st, err := client.Status(probeCtx)
		cancel()
		if err != nil {
			continue
		}
		results = append(results, st)
	}

	sort.Slice(results, func(i, j int) bool {
		return results[i].Name < results[j].Name
	})
	return results, nil
}
