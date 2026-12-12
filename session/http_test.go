package session

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHTTPRoundTrip(t *testing.T) {
	s, _, _ := newTestSession(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("X-Token") != "abc" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		w.Write([]byte("pong:" + string(body)))
	}))
	defer srv.Close()

	err := s.engine.DoString("test", `
		rune.http.post("`+srv.URL+`", "ping", {
			headers = { ["X-Token"] = "abc" },
		}, function(resp, err)
			rune.session.set("status", tostring(resp and resp.status))
			rune.session.set("body", tostring(resp and resp.body))
			rune.session.set("err", tostring(err))
		end)
	`)
	if err != nil {
		t.Fatal(err)
	}

	awaitInternalEvent(t, s)

	assertSessionLua(t, s.engine, `
		local status, body, err = rune.session.get("status"), rune.session.get("body"), rune.session.get("err")
		assert(status == "200", "status = " .. tostring(status))
		assert(body == "pong:ping", "body = " .. tostring(body))
		assert(err == "nil", "err = " .. tostring(err))
	`)
}

func TestHTTPWithoutCallbackSkipsDelivery(t *testing.T) {
	s, _, _ := newTestSession(t)
	received := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		received <- string(body)
		_, _ = w.Write([]byte("unused"))
	}))
	defer srv.Close()

	assertSessionLua(t, s.engine, `
		rune.http.post("`+srv.URL+`", "ping")
		rune.http.get("unsupported://example/")
	`)
	s.backgroundWork.Wait()
	select {
	case body := <-received:
		if body != "ping" {
			t.Fatalf("request body = %q", body)
		}
	default:
		t.Fatal("POST did not reach the server")
	}
	select {
	case event := <-s.internalEvents:
		t.Fatalf("unexpected completion without a callback: %T", event)
	default:
	}
}

func TestHTTPRequestFailureReachesCallback(t *testing.T) {
	s, _, _ := newTestSession(t)

	err := s.engine.DoString("test", `
		rune.http.get("ftp://example.com/", function(resp, err)
			rune.session.set("err", tostring(err))
		end)
	`)
	if err != nil {
		t.Fatal(err)
	}

	awaitInternalEvent(t, s)

	assertSessionLua(t, s.engine, `
		local err = rune.session.get("err")
		assert(err ~= nil and err ~= "nil" and err ~= "", "expected an error message, got " .. tostring(err))
	`)
}

func TestHTTPStatusCodesAreNotErrors(t *testing.T) {
	s, _, _ := newTestSession(t)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()

	err := s.engine.DoString("test", `
		rune.http.get("`+srv.URL+`", function(resp, err)
			rune.session.set("status", tostring(resp and resp.status))
			rune.session.set("err", tostring(err))
		end)
	`)
	if err != nil {
		t.Fatal(err)
	}

	awaitInternalEvent(t, s)

	assertSessionLua(t, s.engine, `
		local status, err = rune.session.get("status"), rune.session.get("err")
		assert(status == "404", "status = " .. tostring(status) .. ", want 404 (non-2xx is a response, not an error)")
		assert(err == "nil", "err = " .. tostring(err))
	`)
}

func TestHTTPResultFromBeforeReloadCannotClaimNewCallback(t *testing.T) {
	s, _, _ := newTestSession(t)
	// The old VM's request fails fast; its result arrives after /reload.
	if err := s.engine.DoString("old request", `
		rune.http.get("http://127.0.0.1:1/", function() end)
	`); err != nil {
		t.Fatal(err)
	}
	reloadNow(s)

	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_, _ = w.Write([]byte("new response"))
	}))
	defer srv.Close()

	if err := s.engine.DoString("new request", `
		rune.http.get("`+srv.URL+`", function(resp, err)
			rune.session.set("http_result", resp and resp.body or err)
		end)
	`); err != nil {
		t.Fatal(err)
	}
	<-started

	// Callback ids never repeat across /reload, so the old VM's late result
	// matches nothing in the new VM.
	awaitInternalEvent(t, s)
	assertSessionLua(t, s.engine, `
		local result = rune.session.get("http_result")
		assert(result == nil, "result from before reload invoked the new callback: " .. tostring(result))
	`)

	close(release)
	awaitInternalEvent(t, s)
	assertSessionLua(t, s.engine, `
		local result = rune.session.get("http_result")
		assert(result == "new response", "current HTTP result = " .. tostring(result))
	`)
}
