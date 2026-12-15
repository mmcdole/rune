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

// The response is already streaming when a subscriber falls behind.
const outputErrorTrailer = "Rune-Output-Error"

// Backend handles control socket operations against a Session (or a test double).
type Backend interface {
	Status(ctx context.Context) (Status, error)
	Send(ctx context.Context, req SendRequest) (SendResponse, error)
	Output(ctx context.Context, q OutputQuery) ([]Entry, error)
	Follow(ctx context.Context, q OutputQuery) (backlog []Entry, stream <-chan Entry, unsub func(), err error)
}

// Server serves the control HTTP+JSON API over a Unix domain socket.
type Server struct {
	path    string
	backend Backend
	ln      net.Listener

	mu        sync.Mutex
	httpSrv   *http.Server
	started   bool
	closed    bool
	serveDone chan struct{}
}

// Start begins serving HTTP requests in a background goroutine. Request
// contexts are decoupled from the session's background context so commands that
// trigger shutdown (such as /quit) can finish writing their HTTP reply cleanly.
func (s *Server) Start() {
	s.mu.Lock()
	if s.closed || s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	done := make(chan struct{})
	s.serveDone = done
	httpSrv := &http.Server{
		Handler:           newHandler(s.backend),
		ReadHeaderTimeout: 5 * time.Second,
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
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		err = httpSrv.Shutdown(shutdownCtx)
		cancel()
		if err != nil {
			_ = httpSrv.Close()
		}
	} else if ln != nil {
		err = ln.Close()
	}
	if started {
		<-done
	}
	return err
}

func newHandler(backend Backend) http.Handler {
	mux := http.NewServeMux()
	h := &handler{backend: backend}
	mux.HandleFunc("/status", h.handleStatus)
	mux.HandleFunc("/send", h.handleSend)
	mux.HandleFunc("/output", h.handleOutput)
	return mux
}

type handler struct {
	backend Backend
}

func (h *handler) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	st, err := h.backend.Status(r.Context())
	if err != nil {
		writeBackendError(w, r, err)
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

	r.Body = http.MaxBytesReader(w, r.Body, maxSendBodyBytes)

	var req SendRequest
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&req); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
		writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid JSON body: %v", err))
		return
	}
	// Reject trailing non-whitespace tokens after the JSON object.
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return
		}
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
		writeBackendError(w, r, err)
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
			writeBackendError(w, r, err)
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
		writeBackendError(w, r, err)
		return
	}
	if unsub != nil {
		defer unsub()
	}

	w.Header().Set("Trailer", outputErrorTrailer)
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
			if entry.Kind == kindOverflow {
				w.Header().Set(outputErrorTrailer, kindOverflow)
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
		q.HasSince = true
	}

	lastStr := values.Get("last")
	if lastStr != "" {
		n, err := strconv.Atoi(lastStr)
		if err != nil || n < 0 {
			return q, false, fmt.Errorf("invalid last parameter %q", lastStr)
		}
		q.Last = n
		q.HasLast = true
	} else if !q.HasSince {
		q.Last = DefaultTailLimit
		q.HasLast = true
	}

	return q, follow, nil
}

func writeBackendError(w http.ResponseWriter, r *http.Request, err error) {
	// Only suppress writing a response when the HTTP client itself went away.
	if r.Context().Err() != nil {
		return
	}
	switch {
	case errors.Is(err, ErrReadOnly):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, ErrInvalidRequest):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, ErrNotConnected):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, ErrSessionClosed):
		writeError(w, http.StatusServiceUnavailable, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		writeError(w, http.StatusGatewayTimeout, err.Error())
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
