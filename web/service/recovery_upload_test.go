package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"testing"
)

func TestStageRecoveryUpload(t *testing.T) {
	status := RecoveryStatus{Id: "recovery-test", DisplayName: "panel-backup", ZIP: true}
	parts := []string{"first half", "second half"}
	for i, data := range parts {
		status.Parts = append(status.Parts, RecoveryPart{
			Name: status.partName(i), Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(data))),
		})
	}
	manifest, err := json.Marshal(status)
	if err != nil {
		t.Fatal(err)
	}
	type file struct{ name, data string }
	files := []file{{"panel-backup.parts.json", string(manifest)}, {status.Parts[1].Name, parts[1]}, {status.Parts[0].Name, parts[0]}}
	for _, tc := range []struct {
		name      string
		files     []file
		want      string
		stageFail bool
		openFail  bool
	}{
		{"single ZIP", []file{{"backup.zip", "single"}}, "single", false, false},
		{"parts selected out of order", files, parts[0] + parts[1], false, false},
		{"missing part", files[:2], "", true, false},
		{"damaged part", []file{files[0], files[1], {files[2].name, "tampered"}}, "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			for _, item := range tc.files {
				part, err := writer.CreateFormFile("files", item.name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(part, item.data); err != nil {
					t.Fatal(err)
				}
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			path, err := stageRecoveryUpload(multipart.NewReader(&body, writer.Boundary()), dir)
			if tc.stageFail {
				if err == nil {
					t.Fatal("incomplete upload accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if stat, err := os.Stat(path); err != nil || stat.Mode().Perm() != 0600 || filepath.Dir(path) != dir {
				t.Fatalf("unexpected staged archive info: %v, %v", stat, err)
			}
			input, err := OpenRecoveryInput(path)
			if tc.openFail {
				if err == nil {
					input.Close()
					t.Fatal("damaged part accepted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer input.Close()
			data, err := io.ReadAll(input)
			if err != nil || string(data) != tc.want {
				t.Fatalf("unexpected bundle: %q, %v", data, err)
			}
		})
	}
}
