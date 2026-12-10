package ctl

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestValidateName(t *testing.T) {
	valid := []string{
		"prod",
		"testmud",
		"mud-1",
		"mud_2",
		"a.b",
		"A-Z_0.9",
		".hidden",
	}
	for _, name := range valid {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) unexpected error: %v", name, err)
		}
	}

	invalid := []string{
		"",
		".",
		"..",
		"a..b",
		"../prod",
		"foo/bar",
		`foo\bar`,
		"foo bar",
		"foo\tbar",
		"foo\nbar",
		"foo:bar",
		"foo\x00bar",
	}
	for _, name := range invalid {
		err := ValidateName(name)
		if err == nil {
			t.Errorf("ValidateName(%q) = nil, want error", name)
			continue
		}
		if !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("ValidateName(%q) error = %v, want ErrInvalidRequest", name, err)
		}
	}
}

func TestSocketPath(t *testing.T) {
	got, err := SocketPath("/tmp/rune-state", "prod")
	if err != nil {
		t.Fatalf("SocketPath: %v", err)
	}
	want := filepath.Join("/tmp/rune-state", "ctl", "prod.sock")
	if got != want {
		t.Errorf("SocketPath = %q, want %q", got, want)
	}

	if _, err := SocketPath("/tmp/rune-state", "../escape"); err == nil {
		t.Error("SocketPath accepted traversal name")
	}
}
