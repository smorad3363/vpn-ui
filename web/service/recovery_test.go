package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"filippo.io/age"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestPortableRecoveryRoundTripAndTamper(t *testing.T) {
	newAdminDB(t)
	tmp := t.TempDir()
	cert, key, err := GeneratePanelSelfSignedCert(tmp, "192.0.2.3")
	if err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{"webCertFile": cert, "webKeyFile": key} {
		if err := database.GetDB().Create(&model.Setting{Key: name, Value: path}).Error; err != nil {
			t.Fatal(err)
		}
	}
	originalDB := filepath.Join(tmp, "origin.db")
	snapshot := filepath.Join(tmp, "snapshot.db")
	if err := snapshotRecoveryDB(snapshot); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(tmp, "panel")
	if err := os.WriteFile(exe, []byte("fixture executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	inventory, err := recoveryInventoryFromSnapshot(snapshot, exe, originalDB, false)
	if err != nil {
		t.Fatal(err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := writeRecoveryBundle(&output, identity.Recipient(), inventory); err != nil {
		t.Fatal(err)
	}
	backup := output.Bytes()
	dest := t.TempDir()
	manifest, err := RestoreRecovery(bytes.NewReader(backup), identity, dest, true)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version == "" || len(manifest.Files) != 4 {
		t.Fatalf("wrong recovery inventory: %+v", manifest)
	}
	for _, path := range []string{cert, key} {
		original, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		copied, err := os.ReadFile(filepath.Join(dest, path))
		if err != nil || !bytes.Equal(copied, original) {
			t.Fatalf("original TLS identity changed: %v", err)
		}
	}
	if err := database.ValidateSQLiteDB(filepath.Join(dest, originalDB)); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreRecovery(bytes.NewReader(backup), identity, dest, true); err == nil {
		t.Fatal("restore overwrote an existing destination")
	}
	for _, corrupted := range [][]byte{backup[:len(backup)-10], append(bytes.Clone(backup), 0x01)} {
		if _, err := RestoreRecovery(bytes.NewReader(corrupted), identity, t.TempDir(), false); err == nil {
			t.Fatal("damaged archive passed verification")
		}
	}
	wrong, _ := age.GenerateX25519Identity()
	if _, err := RestoreRecovery(bytes.NewReader(backup), wrong, t.TempDir(), false); err == nil {
		t.Fatal("unexpected recipient read a recovery bundle")
	}
}

func TestRecoveryDeliveryRetriesOnlyUnsentParts(t *testing.T) {
	newAdminDB(t)
	t.Setenv("VPNUI_DB_FOLDER", t.TempDir())
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(t.TempDir(), "panel")
	if err := os.WriteFile(exe, []byte("fixture executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Use a small fixture bundle here. Large data streaming is tested at the
	// component boundary by composing two verified parts.
	root := RecoveryPath()
	id := "recovery-fixture"
	dir := filepath.Join(root, id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	snap := filepath.Join(dir, "snapshot.db")
	if err := snapshotRecoveryDB(snap); err != nil {
		t.Fatal(err)
	}
	inventory, err := recoveryInventoryFromSnapshot(snap, exe, filepath.Join(dir, "db.sqlite"), false)
	if err != nil {
		t.Fatal(err)
	}
	var encrypted bytes.Buffer
	if err := writeRecoveryBundle(&encrypted, identity.Recipient(), inventory); err != nil {
		t.Fatal(err)
	}
	data := encrypted.Bytes()
	f, _ := recoveryBundleFile(id)
	if err := os.WriteFile(f, data, 0o600); err != nil {
		t.Fatal(err)
	}
	mid := len(data) / 2
	status := RecoveryStatus{Id: id}
	for i, part := range [][]byte{data[:mid], data[mid:]} {
		hash := sha256.Sum256(part)
		name := id + []string{".part-0001", ".part-0002"}[i]
		status.Parts = append(status.Parts, RecoveryPart{Name: name, Size: int64(len(part)), SHA256: hex.EncodeToString(hash[:])})
	}
	var sent []string
	failSecond := func(doc recoveryNamedReader) error {
		if doc.Name() == status.Parts[1].Name {
			return errors.New("offline")
		}
		sent = append(sent, doc.Name())
		return nil
	}
	if err := deliverRecovery(status, 1, failSecond); err == nil {
		t.Fatal("failed transfer reported success")
	}
	status, err = readRecoveryStatus(dir)
	if err != nil || len(sent) != 1 || !status.Parts[0].Sent || status.Parts[1].Sent {
		t.Fatalf("partial progress not durable: %+v %v", status, err)
	}
	download := t.TempDir()
	send := func(doc recoveryNamedReader) error {
		sent = append(sent, doc.Name())
		data, err := io.ReadAll(doc)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(download, doc.Name()), data, 0o600)
	}
	if err := os.WriteFile(filepath.Join(download, status.Parts[0].Name), data[:mid], 0o600); err != nil {
		t.Fatal(err)
	}
	if err := deliverRecovery(status, 1, send); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 3 || sent[1] != status.Parts[1].Name {
		t.Fatalf("unexpected send order: %v", sent)
	}
	input, err := OpenRecoveryInput(filepath.Join(download, id+".parts.json"))
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if _, err := RestoreRecovery(input, identity, t.TempDir(), false); err != nil {
		t.Fatal(err)
	}
}
