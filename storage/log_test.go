package storage

import "testing"

func TestLogWriteFailureClosesLog(t *testing.T) {
	log := NewLog(t.TempDir())
	if _, err := log.Start("broken.log", true); err != nil {
		t.Fatal(err)
	}
	if err := log.file.Close(); err != nil {
		t.Fatal(err)
	}
	if written, err := log.WriteLine("first"); written || err == nil {
		t.Fatalf("write after file closed: written=%v err=%v", written, err)
	}
	if path, raw := log.Status(); path != "" || raw {
		t.Fatalf("log after failure: path=%q raw=%v", path, raw)
	}
	if written, err := log.WriteLine("second"); written || err != nil {
		t.Fatalf("write to inactive log: written=%v err=%v", written, err)
	}
}
