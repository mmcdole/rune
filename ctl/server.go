package ctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const maxSendBodyBytes = 1 << 20 // 1 MiB

// Backend handles control socket operations against a Session (or a test double).
type Backend interface {
	Status(ctx context.Context) (Status, error)
	Send(ctx context.Context, req SendRequest) (SendResponse, error)
	Output(ctx context.Context, q OutputQuery) ([]Entry, error)
	Follow(ctx context.Context, q OutputQuery) (backlog []Entry, stream <-chan Entry, unsub func(), err error)
}

// Server serves the control HTTP+JSON API over a Unix domain socket.
type Server struct {
	path     string
	name     string
	readOnly bool
	backend  Backend
	ln       net.Listener

	mu        sync.Mutex
	httpSrv   *http.Server
	started   bool
	closed    bool
	serveDone chan struct{}
}

// Path returns the filesystem path of the bound control socket.
func (s *Server) Path() string { return s.path }

// Name returns the validated control socket name.
func (s *Server) Name() string { return s.name }

// Start begins serving HTTP requests in a background goroutine using ctx as
// the BaseContext for all incoming requests.
func (s *Server) Start(ctx context.Context) {
	s.mu.Lock()
	if s.closed || s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	done := make(chan struct{})
	s.serveDone = done
	httpSrv := &http.Server{
		Handler:           NewHandler(s.backend, s.readOnly),
		ReadHeaderTimeout: 5 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}
	s.httpSrv = httpSrv
	s.mu.Unlock()

	go func() {
		defer close(done)
		_ = httpSrv.Serve(s.ln)
	}()
}

// Close stops the HTTP server, closes the Unix listener (unlinking the socket),
// and waits for the serving goroutine to exit. It is safe to call multiple times.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	httpSrv := s.httpSrv
	started := s.started
	done := s.serveDone
	ln := s.ln
	s.mu.Unlock()

	var err error
	if httpSrv != nil {
		err = httpSrv.Close()
	} else if ln != nil {
		err = ln.Close()
	}
	if started {
		<-done
	}
	return err
}

// NewHandler builds the HTTP handler for the control API.
func NewHandler(backend Backend, readOnly bool) http.Handler {
	mux := http.NewServeMux()
	h := &handler{backend: backend, readOnly: readOnly}
	mux.HandleFunc("/status", h.handleStatus)
	mux.HandleFunc("/send", h.handleSend)
	mux.HandleFunc("/output", h.handleOutput)
	return mux
}

type handler struct {
	backend  Backend
	readOnly bool
}

func (h *handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	st, err := h.backend.Status(r.Context())
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (h *handler) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if h.readOnly {
		writeError(w, http.StatusForbidden, ErrReadOnly.Error())
		return
	}

	var req SendRequest
	dec := json.NewDecoder(io.LimitReader(r.Body, maxSendBodyBytes))
	if err := dec.Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON body: %v", err))
		return
	}
	// Reject trailing non-whitespace tokens after the JSON object.
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid JSON body: unexpected trailing data")
		return
	}
	if len(req.Lines) == 0 {
		writeError(w, http.StatusBadRequest, "lines must not be empty")
		return
	}
	for _, line := range req.Lines {
		if strings.ContainsAny(line, "\r\n") {
			writeError(w, http.StatusBadRequest, "lines must not contain CR or LF")
			return
		}
	}

	resp, err := h.backend.Send(r.Context(), req)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *handler) handleOutput(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	q, follow, err := parseOutputQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	if !follow {
		entries, err := h.backend.Output(r.Context(), q)
		if err != nil {
			writeBackendError(w, err)
			return
		}
		if entries == nil {
			entries = []Entry{}
		}
		writeJSON(w, http.StatusOK, entries)
		return
	}

	backlog, stream, unsub, err := h.backend.Follow(r.Context(), q)
	if err != nil {
		writeBackendError(w, err)
		return
	}
	if unsub != nil {
		defer unsub()
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	flusher, canFlush := w.(http.Flusher)
	if canFlush {
		flusher.Flush()
	}

	enc := json.NewEncoder(w)
	for _, entry := range backlog {
		if err := enc.Encode(entry); err != nil {
			return
		}
	}
	if len(backlog) > 0 && canFlush {
		flusher.Flush()
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case entry, ok := <-stream:
			if !ok {
				return
			}
			if err := enc.Encode(entry); err != nil {
				return
			}
			if canFlush {
				flusher.Flush()
			}
		}
	}
}

func parseOutputQuery(r *http.Request) (OutputQuery, bool, error) {
	values := r.URL.Query()
	var q OutputQuery

	follow := false
	if v := values.Get("follow"); v != "" {
		switch v {
		case "1", "true":
			follow = true
		case "0", "false":
			follow = false
		default:
			return q, false, fmt.Errorf("invalid follow parameter %q (use 0 or 1)", v)
		}
	}

	sinceStr := values.Get("since")
	if sinceStr != "" {
		since, err := strconv.ParseUint(sinceStr, 10, 64)
		if err != nil {
			return q, false, fmt.Errorf("invalid since parameter %q", sinceStr)
		}
		q.Since = since
	}

	lastStr := values.Get("last")
	if lastStr != "" {
		n, err := strconv.Atoi(lastStr)
		if err != nil || n < 0 {
			return q, false, fmt.Errorf("invalid last parameter %q", lastStr)
		}
		q.Last = n
		q.HasLast = true
	} else if sinceStr == "" {
		q.Last = DefaultTailLimit
		q.HasLast = true
	}

	return q, follow, nil
}

func writeBackendError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrReadOnly):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotConnected):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrSessionClosed):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		// Client went away or timed out.
		return
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, ErrorResponse{Error: msg})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
