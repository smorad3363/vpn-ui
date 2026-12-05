package logger

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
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
