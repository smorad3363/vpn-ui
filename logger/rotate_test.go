package logger

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRotatingLogKeepsHistoryAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	writer := &rotatingLog{dir: dir, name: "test.log", budget: 32 << 10}
	if _, err := writer.Write([]byte("first startup\n")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	writer = &rotatingLog{dir: dir, name: "test.log", budget: 32 << 10}
	if _, err := writer.Write([]byte("second startup\n")); err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	data, err := os.ReadFile(filepath.Join(dir, "test.log"))
	if err != nil || !bytes.Equal(data, []byte("first startup\nsecond startup\n")) {
		t.Fatalf("reopened log lost history: %q %v", data, err)
	}
	// Incompressible fixture data exercises actual disk-budget enforcement.
	record := make([]byte, 3100)
	for i := 0; i < 80; i++ {
		for j := range record {
			record[j] = byte((j*j*i + j*71 + i*11) ^ (j >> 2))
		}
		if _, err := writer.Write(record); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var total int64
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			t.Fatal(err)
		}
		total += info.Size()
	}
	if len(entries) < 2 || total > writer.budget {
		t.Fatalf("rotation did not meet its budget: %d bytes in %d files", total, len(entries))
	}
}

func TestAPIAuditWindowSurvivesUploadAndSizePressure(t *testing.T) {
	configuredLogDays.Store(30)
	defer configuredLogDays.Store(0)
	l := &rotatingLog{dir: t.TempDir(), name: "requests.jsonl", budget: 1}
	for _, tc := range []struct {
		name string
		age  int
		keep bool
	}{{"old.sent", 31, false}, {"recent.sent", 29, true}, {"recent", 1, true}} {
		path := l.path() + "." + tc.name + ".zip"
		if err := os.WriteFile(path, []byte("archived"), 0600); err != nil {
			t.Fatal(err)
		}
		modified := time.Now().Add(-time.Duration(tc.age) * 24 * time.Hour)
		if err := os.Chtimes(path, modified, modified); err != nil {
			t.Fatal(err)
		}
		if err := l.prune(0); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); (err == nil) != tc.keep {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
}

func TestLogSnapshotKeepsActiveAndPreviouslyUploadedHistory(t *testing.T) {
	l := &rotatingLog{dir: t.TempDir(), name: "requests.jsonl", budget: 1}
	old := l.path() + ".old.sent.zip"
	for _, p := range []string{old, l.path()} {
		if err := os.WriteFile(p, []byte("original"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ago := time.Now().Add(-90 * 24 * time.Hour)
	os.Chtimes(old, ago, ago)
	if err := l.prune(0); err != nil {
		t.Fatal(err)
	}
	files, err := l.snapshotLogs(t.TempDir())
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	if err := os.WriteFile(l.path(), []byte("updated"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f.Source)
		if err != nil || string(b) != "original" {
			t.Fatal(f.Path, err)
		}
	}
}
