//go:build unix

package ctl

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// NewClient creates a Client that talks HTTP over the Unix domain socket at
// socketPath.
func NewClient(socketPath string) *Client {
	dialer := &net.Dialer{Timeout: 2 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", socketPath)
		},
		ResponseHeaderTimeout: 5 * time.Second,
		DisableCompression:    true,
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
