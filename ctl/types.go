// Package ctl implements Rune's local IPC control protocol: HTTP+JSON over a
// Unix domain socket, a bounded output ring buffer with non-blocking subscriber
// fan-out, and the client used by `rune ctl`.
package ctl

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// Output kinds. Only partial is transient.
const (
	KindPartial = "partial"
	KindLine    = "line"
	KindPrompt  = "prompt"
	KindSend    = "send"
	KindLocal   = "local"
)

// Buffer and query defaults.
const (
	DefaultBufferCapacity   = 5000
	DefaultSubscriberBuffer = 256
	DefaultTailLimit        = 50
)

// Sentinel errors mapped between Session, the HTTP server, and the client.
var (
	ErrReadOnly       = errors.New("control socket is read-only")
	ErrNotConnected   = errors.New("not connected")
	ErrInvalidRequest = errors.New("invalid request")
	ErrSocketInUse    = errors.New("control socket is already in use")
	ErrUnsupported    = errors.New("control socket is only supported on Unix systems")
	ErrSessionClosed  = errors.New("session closed")
	ErrSlowConsumer   = errors.New("output stream fell behind and missed entries")
)

// Status is returned by GET /status.
type Status struct {
	Name      string `json:"name"`
	PID       int    `json:"pid"`
	Connected bool   `json:"connected"`
	Address   string `json:"address"`
	TLS       bool   `json:"tls"`
	ReadOnly  bool   `json:"readonly"`
	Seq       uint64 `json:"seq"`
}

// SendRequest is the JSON body for POST /send.
type SendRequest struct {
	Lines []string `json:"lines"`
	Raw   bool     `json:"raw"`
}

// SendResponse is returned by POST /send.
type SendResponse struct {
	Seq uint64 `json:"seq"`
}

// Entry is a transcript row or a replacement for the unfinished server line.
// Only transcript rows have a sequence number. An empty partial clears the line.
type Entry struct {
	Seq  uint64    `json:"seq,omitempty"`
	TS   time.Time `json:"ts"`
	Kind string    `json:"kind"`
	Text string    `json:"text"`
	Raw  string    `json:"raw"`
}

// OutputQuery describes a GET /output snapshot or follow query.
type OutputQuery struct {
	// Last limits the number of buffered entries returned (most recent N).
	// Only applied when HasLast is true; Last == 0 with HasLast == true
	// replays no buffered entries.
	Last    int
	HasLast bool
	// Since filters buffered entries to those with Seq > Since. HasSince
	// distinguishes an explicit since=0 (return all retained entries) from
	// an omitted since parameter (fall back to DefaultTailLimit).
	Since    uint64
	HasSince bool
}

// ErrorResponse is the JSON error payload returned by the control HTTP server.
type ErrorResponse struct {
	Error string `json:"error"`
}

// APIError represents an HTTP error returned by a control socket server.
type APIError struct {
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("HTTP %d", e.StatusCode)
}

// ValidateName checks that a control socket name is a safe filename segment:
// non-empty, matching [A-Za-z0-9._-]+, not ".", and not containing "..".
func ValidateName(name string) error {
	if name == "" {
		return fmt.Errorf("%w: control name must not be empty", ErrInvalidRequest)
	}
	if name == "." || strings.Contains(name, "..") {
		return fmt.Errorf("%w: invalid control name %q", ErrInvalidRequest, name)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-'
		if !ok {
			return fmt.Errorf("%w: invalid control name %q (allowed: A-Z, a-z, 0-9, ., _, -)", ErrInvalidRequest, name)
		}
	}
	return nil
}

// SocketDir returns the control socket directory under stateDir.
func SocketDir(stateDir string) string {
	return filepath.Join(stateDir, "ctl")
}

// SocketPath validates name and returns the full path to its control socket.
func SocketPath(stateDir, name string) (string, error) {
	if err := ValidateName(name); err != nil {
		return "", err
	}
	return filepath.Join(SocketDir(stateDir), name+".sock"), nil
}
