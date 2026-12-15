//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mmcdole/rune/ctl"
)

type cliTestBackend struct {
	mu       sync.Mutex
	status   ctl.Status
	buf      *ctl.OutputBuffer
	sent     []ctl.SendRequest
	readOnly bool
}

func newCLITestBackend(name string, readOnly bool) *cliTestBackend {
	return &cliTestBackend{
		status: ctl.Status{
			Name:      name,
			PID:       os.Getpid(),
			Connected: true,
			Address:   "tls://mud.example.com:4000",
			TLS:       true,
			ReadOnly:  readOnly,
		},
		buf:      ctl.NewOutputBuffer(100),
		readOnly: readOnly,
	}
}

func (b *cliTestBackend) Status(ctx context.Context) (ctl.Status, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.status
	st.Seq = b.buf.CurrentSeq()
	return st, nil
}

func (b *cliTestBackend) Send(ctx context.Context, req ctl.SendRequest) (ctl.SendResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.readOnly {
		return ctl.SendResponse{}, ctl.ErrReadOnly
	}
	b.sent = append(b.sent, req)
	for _, line := range req.Lines {
		b.buf.Append(ctl.KindSend, line, line, time.Now())
	}
	return ctl.SendResponse{Seq: b.buf.CurrentSeq()}, nil
}

func (b *cliTestBackend) Output(ctx context.Context, q ctl.OutputQuery) ([]ctl.Entry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Query(q), nil
}

func (b *cliTestBackend) Follow(ctx context.Context, q ctl.OutputQuery) ([]ctl.Entry, <-chan ctl.Entry, func(), error) {
	b.mu.Lock()
	backlog, id, ch := b.buf.Subscribe(q)
	b.mu.Unlock()
	return backlog, ch, func() {
		b.mu.Lock()
		b.buf.Unsubscribe(id)
		b.mu.Unlock()
	}, nil
}

func (b *cliTestBackend) appendLine(clean, raw string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Append(ctl.KindLine, clean, raw, time.Now())
}

func (b *cliTestBackend) drainSent() []ctl.SendRequest {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := append([]ctl.SendRequest(nil), b.sent...)
	b.sent = nil
	return out
}

func shortCLIStateDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "rcli-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func startTestCtlServer(t *testing.T, stateDir, name string, readOnly bool) (*cliTestBackend, *ctl.Server) {
	t.Helper()
	b := newCLITestBackend(name, readOnly)
	srv, err := ctl.Listen(stateDir, name, b)
	if err != nil {
		t.Fatalf("ctl.Listen(%q): %v", name, err)
	}
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
	})
	return b, srv
}

func TestCtlListAndStatus(t *testing.T) {
	stateDir := shortCLIStateDir(t)

	// Empty list (text & JSON).
	var out, errBuf bytes.Buffer
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "list"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("empty list code = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "No active control sockets.") {
		t.Errorf("empty list output = %q", out.String())
	}

	out.Reset()
	if code := runCtlContext(context.Background(), []string{"ls", "--state-dir", stateDir, "--json"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("empty ls --json code = %d, stderr = %s", code, errBuf.String())
	}
	if strings.TrimSpace(out.String()) != "[]" {
		t.Errorf("empty ls --json = %q, want []", out.String())
	}

	// Start two servers and list them.
	startTestCtlServer(t, stateDir, "prod", false)
	startTestCtlServer(t, stateDir, "testmud", true)

	out.Reset()
	errBuf.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "list"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("list code = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "NAME") || !strings.Contains(out.String(), "prod") || !strings.Contains(out.String(), "testmud") {
		t.Errorf("list table missing expected rows:\n%s", out.String())
	}

	// JSON list
	out.Reset()
	if code := runCtlContext(context.Background(), []string{"list", "--state-dir", stateDir, "--json"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("list --json code = %d, stderr = %s", code, errBuf.String())
	}
	var listed []ctl.Status
	if err := json.Unmarshal(out.Bytes(), &listed); err != nil {
		t.Fatalf("decode list json: %v (%q)", err, out.String())
	}
	if len(listed) != 2 || listed[0].Name != "prod" || listed[1].Name != "testmud" {
		t.Fatalf("listed = %+v", listed)
	}

	// status requires -s <name> (never auto-picks).
	out.Reset()
	errBuf.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "status"}, strings.NewReader(""), &out, &errBuf); code != 2 {
		t.Fatalf("status without -s code = %d, want 2", code)
	}
	if !strings.Contains(errBuf.String(), "-s <name> is required") {
		t.Errorf("status without -s stderr = %q", errBuf.String())
	}

	// status with -s prod (text and JSON).
	out.Reset()
	errBuf.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "status"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("status code = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "name:") || !strings.Contains(out.String(), "tls://mud.example.com:4000") {
		t.Errorf("status output:\n%s", out.String())
	}

	out.Reset()
	if code := runCtlContext(context.Background(), []string{"status", "--state-dir", stateDir, "-s", "prod", "--json"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("status --json code = %d, stderr = %s", code, errBuf.String())
	}
	var st ctl.Status
	if err := json.Unmarshal(out.Bytes(), &st); err != nil {
		t.Fatalf("decode status json: %v", err)
	}
	if st.Name != "prod" || !st.TLS {
		t.Errorf("status json = %+v", st)
	}
}

func TestCtlSendInterruptWhileReadingStdin(t *testing.T) {
	if os.Getenv("RUNE_TEST_CTL_STDIN") == "1" {
		stdin := io.TeeReader(os.Stdin, os.Stdout)
		os.Exit(runCtl([]string{"-s", "prod", "send", "-"}, stdin, io.Discard, os.Stderr))
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestCtlSendInterruptWhileReadingStdin$")
	cmd.Env = append(os.Environ(), "RUNE_TEST_CTL_STDIN=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Wait for the child to read a line and leave stdin open.
	if _, err := io.WriteString(stdin, "look\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(stdout, make([]byte, len("look\n"))); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); cmd.ProcessState.Sys().(syscall.WaitStatus).Signal() != syscall.SIGINT {
		t.Fatalf("expected SIGINT before EOF, got %v", err)
	}
}

func TestCtlSendPositionalStdinAndFlags(t *testing.T) {
	stateDir := shortCLIStateDir(t)
	backend, _ := startTestCtlServer(t, stateDir, "prod", false)

	// Missing -s -> exit 2.
	var out, errBuf bytes.Buffer
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "send", "look"}, strings.NewReader(""), &out, &errBuf); code != 2 {
		t.Fatalf("send without -s code = %d, want 2", code)
	}

	// Positional send prints seq.
	out.Reset()
	errBuf.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "send", "look"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("send look code = %d, stderr = %s", code, errBuf.String())
	}
	if strings.TrimSpace(out.String()) != "1" {
		t.Errorf("send look stdout = %q, want 1", out.String())
	}
	sent := backend.drainSent()
	if len(sent) != 1 || sent[0].Raw || len(sent[0].Lines) != 1 || sent[0].Lines[0] != "look" {
		t.Fatalf("sent = %+v", sent)
	}

	// Stdin multi-line send with --raw --json (no positional arg).
	out.Reset()
	errBuf.Reset()
	stdin := strings.NewReader("line one\r\nline two\n")
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "send", "--raw", "--json"}, stdin, &out, &errBuf); code != 0 {
		t.Fatalf("send stdin code = %d, stderr = %s", code, errBuf.String())
	}
	var resp ctl.SendResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("decode send json: %v", err)
	}
	if resp.Seq != 3 {
		t.Errorf("send stdin seq = %d, want 3", resp.Seq)
	}
	sent = backend.drainSent()
	if len(sent) != 1 || !sent[0].Raw || len(sent[0].Lines) != 2 || sent[0].Lines[0] != "line one" || sent[0].Lines[1] != "line two" {
		t.Fatalf("stdin sent = %+v", sent)
	}

	// Stdin with explicit "-".
	out.Reset()
	errBuf.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "send", "-"}, strings.NewReader("from dash\n"), &out, &errBuf); code != 0 {
		t.Fatalf("send - code = %d, stderr = %s", code, errBuf.String())
	}
	sent = backend.drainSent()
	if len(sent) != 1 || len(sent[0].Lines) != 1 || sent[0].Lines[0] != "from dash" {
		t.Fatalf("dash sent = %+v", sent)
	}

	// Positional arg with CR/LF and trailing newline normalizes cleanly.
	out.Reset()
	errBuf.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "send", "first\r\nsecond\r\n"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("send multiline arg code = %d, stderr = %s", code, errBuf.String())
	}
	sent = backend.drainSent()
	if len(sent) != 1 || len(sent[0].Lines) != 2 || sent[0].Lines[0] != "first" || sent[0].Lines[1] != "second" {
		t.Fatalf("normalized positional arg sent = %+v, want [first second]", sent)
	}

	// Empty stdin returns error exit 1.
	out.Reset()
	errBuf.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "send"}, strings.NewReader(""), &out, &errBuf); code != 1 {
		t.Fatalf("empty stdin send code = %d, want 1", code)
	}
}

func TestCtlTailPartialOnlyInJSON(t *testing.T) {
	stateDir := shortCLIStateDir(t)
	backend, _ := startTestCtlServer(t, stateDir, "prod", false)
	backend.mu.Lock()
	backend.buf.Append(ctl.KindPartial, "Name: ", "Name: ", time.Now())
	backend.mu.Unlock()
	args := []string{"--state-dir", stateDir, "-s", "prod", "tail", "-n", "0"}
	var out, stderr bytes.Buffer
	if code := runCtlContext(context.Background(), args, strings.NewReader(""), &out, &stderr); code != 0 || out.Len() != 0 {
		t.Fatalf("plain tail: code %d, output %q, stderr %q", code, out.String(), stderr.String())
	}
	if code := runCtlContext(context.Background(), append(args, "--json"), strings.NewReader(""), &out, &stderr); code != 0 {
		t.Fatal(stderr.String())
	}
	var entry map[string]any
	if err := json.Unmarshal(out.Bytes(), &entry); err != nil || entry["kind"] != "partial" || entry["text"] != "Name: " {
		t.Fatalf("JSON tail: %q (%v)", out.String(), err)
	}
	if _, ok := entry["seq"]; ok {
		t.Fatalf("partial has seq: %v", entry)
	}
}

func TestCtlTailSnapshotANSIJSONAndFollowEPIPE(t *testing.T) {
	stateDir := shortCLIStateDir(t)
	backend, _ := startTestCtlServer(t, stateDir, "prod", false)
	backend.appendLine("Line 1", "\x1b[31mLine 1\x1b[0m")
	backend.appendLine("Line 2", "\x1b[32mLine 2\x1b[0m")
	backend.appendLine("Line 3", "\x1b[33mLine 3\x1b[0m")

	// Missing -s -> exit 2.
	var out, errBuf bytes.Buffer
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "tail"}, strings.NewReader(""), &out, &errBuf); code != 2 {
		t.Fatalf("tail without -s code = %d, want 2", code)
	}

	// Plain stripped output with -n 2.
	out.Reset()
	errBuf.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "tail", "-n", "2"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("tail -n 2 code = %d, stderr = %s", code, errBuf.String())
	}
	if got := out.String(); got != "Line 2\nLine 3\n" {
		t.Errorf("tail -n 2 = %q, want %q", got, "Line 2\nLine 3\n")
	}

	// --ansi preserves raw escape sequences.
	out.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "tail", "--since", "2", "--ansi"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("tail --ansi code = %d, stderr = %s", code, errBuf.String())
	}
	if got := out.String(); got != "\x1b[33mLine 3\x1b[0m\n" {
		t.Errorf("tail --ansi = %q", got)
	}

	// --json emits NDJSON.
	out.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "tail", "--since", "1", "--json"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("tail --json code = %d, stderr = %s", code, errBuf.String())
	}
	jsonLines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(jsonLines) != 2 {
		t.Fatalf("tail --json lines = %d (%q), want 2", len(jsonLines), out.String())
	}
	var e ctl.Entry
	if err := json.Unmarshal([]byte(jsonLines[0]), &e); err != nil || e.Seq != 2 || e.Text != "Line 2" {
		t.Errorf("first NDJSON entry = (%+v, %v)", e, err)
	}

	// tail --since 0 returns all retained entries even when > DefaultTailLimit (50).
	for i := 4; i <= 60; i++ {
		backend.appendLine("Line", "Line")
	}
	out.Reset()
	errBuf.Reset()
	if code := runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "tail", "--since", "0"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("tail --since 0 code = %d, stderr = %s", code, errBuf.String())
	}
	allLines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(allLines) != 60 {
		t.Fatalf("tail --since 0 returned %d lines, want 60", len(allLines))
	}

	// EPIPE on stdout during follow exits cleanly with code 0 and empty stderr.
	epipeOut := &epipeAfterNWriter{limit: 1}
	errBuf.Reset()
	done := make(chan int, 1)
	go func() {
		done <- runCtlContext(context.Background(), []string{"--state-dir", stateDir, "-s", "prod", "tail", "-f", "--since", "1"}, strings.NewReader(""), epipeOut, &errBuf)
	}()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("tail -f on EPIPE code = %d, stderr = %q, want 0", code, errBuf.String())
		}
		if errBuf.Len() != 0 {
			t.Errorf("tail -f on EPIPE wrote to stderr: %q", errBuf.String())
		}
		if epipeOut.writes != 1 {
			t.Errorf("expected 1 successful write before EPIPE, got %d", epipeOut.writes)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("tail -f did not exit promptly after EPIPE")
	}
}

func TestCtlHelpAndEnvStateDir(t *testing.T) {
	stateDir := shortCLIStateDir(t)
	t.Setenv("RUNE_STATE_DIR", stateDir)
	startTestCtlServer(t, stateDir, "envtest", false)

	var out, errBuf bytes.Buffer
	if code := runCtlContext(context.Background(), []string{"--help"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("ctl --help code = %d", code)
	}
	if !strings.Contains(out.String(), "rune ctl") {
		t.Errorf("ctl --help output = %q", out.String())
	}

	out.Reset()
	if code := runCtlContext(context.Background(), []string{"list", "--json"}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("list via RUNE_STATE_DIR code = %d, stderr = %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), `"envtest"`) {
		t.Errorf("list via RUNE_STATE_DIR = %q, want envtest", out.String())
	}
}

type epipeAfterNWriter struct {
	limit  int
	writes int
}

func (w *epipeAfterNWriter) Write(p []byte) (int, error) {
	if w.writes >= w.limit {
		return 0, syscall.EPIPE
	}
	w.writes++
	return len(p), nil
}
