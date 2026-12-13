package session

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// GMCP handler routing and window-size NAWS reporting are covered end-to-end
// by scenarios. These tests pin Session's handshake and batch-order contract.

// TestGMCPEnabledTriggersHandshake verifies the enabled notification
// reaches Lua and the Core.Hello handshake goes back out through the
// network layer.
func TestGMCPEnabledTriggersHandshake(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true

	if err := s.engine.DoString("subscribe", `rune.gmcp.subscribe("Char")`); err != nil {
		t.Fatal(err)
	}

	serverNegotiatesGMCP(s)

	sent := net.drainGMCPSent()
	if len(sent) != 2 {
		t.Fatalf("expected Core.Hello + Core.Supports.Set, got %v", sent)
	}
	if sent[0].Package != "Core.Hello" || !strings.Contains(sent[0].Data, `"client":"Rune"`) {
		t.Errorf("Core.Hello = %+v", sent[0])
	}
	if sent[1].Package != "Core.Supports.Set" || sent[1].Data != `["Char 1"]` {
		t.Errorf("Core.Supports.Set = %+v", sent[1])
	}

	if err := s.engine.DoString("check", `assert(rune.gmcp.is_enabled())`); err != nil {
		t.Error(err)
	}
}

func TestGMCPBatchEffectsStayInWireOrderAcrossLuaCallbacks(t *testing.T) {
	s, net, _ := newTestSession(t)
	net.connected = true
	if err := s.engine.DoString("ordered GMCP callbacks", `
		rune.gmcp.subscribe("Char")
		rune.gmcp.on("Char.Vitals", function()
			rune.gmcp.send("Core.Ping", { sequence = 1 })
		end)
	`); err != nil {
		t.Fatal(err)
	}

	doGMCP := []byte{bIAC, bDO, optGMCP}
	dontGMCP := []byte{bIAC, bDONT, optGMCP}
	wire := append([]byte{bIAC, bWILL, optGMCP, bIAC, bSB, optGMCP}, []byte(`Char.Vitals {"hp":10}`)...)
	wire = append(wire, bIAC, bSE, bIAC, bWONT, optGMCP)
	serverWire(s, wire)

	if s.protocol.GMCPActive() {
		t.Fatal("GMCP remained active after trailing WONT")
	}
	frames := net.drainFrames()
	if len(frames) != 5 {
		t.Fatalf("frames = %d, want DO, Hello, Supports, handler send, DONT: % x", len(frames), frames)
	}
	if !bytes.Equal(frames[0], doGMCP) || !bytes.Equal(frames[4], dontGMCP) {
		t.Fatalf("negotiation frames out of order: % x", frames)
	}
	gmcp := net.drainGMCPSent()
	if len(gmcp) != 3 || gmcp[0].Package != "Core.Hello" || gmcp[1].Package != "Core.Supports.Set" || gmcp[2].Package != "Core.Ping" {
		t.Fatalf("GMCP callback sends out of order: %+v", gmcp)
	}
}

// TestGMCPStateSurvivesReloadMidConnection verifies that connection-scoped
// protocol state remains authoritative while /reload replaces the Lua VM.
func TestGMCPStateSurvivesReloadMidConnection(t *testing.T) {
	dir := t.TempDir()
	writeInit := func(body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "init.lua"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeInit(`rune.gmcp.subscribe("Char")`)
	s, net, uiMock := bootTestSession(t, Config{ConfigDir: dir})
	uiMock.drainPrinted()

	// Server negotiates GMCP on the live connection.
	net.connected = true
	serverNegotiatesGMCP(s)

	sent := net.drainGMCPSent()
	if len(sent) < 2 || sent[0].Package != "Core.Hello" {
		t.Fatalf("handshake must send Core.Hello then supports, got %v", sent)
	}
	if last := sent[len(sent)-1]; last.Package != "Core.Supports.Set" || last.Data != `["Char 1"]` {
		t.Fatalf("initial supports = %v", sent)
	}

	// User edits init.lua (adds a package) and reloads mid-connection.
	writeInit(strings.Join([]string{
		`rune.gmcp.subscribe("Char")`,
		`rune.gmcp.subscribe("Room")`,
		`rune.echo("RELOAD-GMCP-UP=" .. tostring(rune.gmcp.is_enabled()))`,
	}, "\n"))
	reloadNow(s)

	// is_enabled() must stay truthful in the reloaded VM.
	if printed := uiMock.drainPrinted(); !contains(printed, "RELOAD-GMCP-UP=true") {
		t.Errorf("is_enabled() false after reload on a GMCP-active connection; printed: %v", printed)
	}

	// The subscription change must reach the server immediately - and
	// Core.Hello must NOT be re-sent (once per connection, per spec).
	sent = net.drainGMCPSent()
	var lastSupports string
	for _, msg := range sent {
		if msg.Package == "Core.Hello" {
			t.Errorf("Core.Hello re-sent on reload: %v", sent)
		}
		if msg.Package == "Core.Supports.Set" {
			lastSupports = msg.Data
		}
	}
	if lastSupports != `["Char 1","Room 1"]` {
		t.Errorf("subscription change did not reach the server after reload; last supports = %q, sends = %v",
			lastSupports, sent)
	}
}
