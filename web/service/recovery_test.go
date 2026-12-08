package service

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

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
	ovpn := &OpenVpnService{}
	ca, caKey, serverCert, serverKey, tlsCrypt, err := ovpn.GenerateSelfSignedCA()
	if err != nil {
		t.Fatal(err)
	}
	inline := openvpnSettings{
		CaCert: ca, CaKey: caKey, ServerCert: serverCert, ServerKey: serverKey, TlsCrypt: tlsCrypt,
		Clients: []openvpnClient{{ID: "existing", Password: "sample", Email: "account", Enable: true}},
	}
	stored, err := json.Marshal(inline)
	if err != nil {
		t.Fatal(err)
	}
	inbound := &model.Inbound{Protocol: model.OPENVPN, Enable: true, Port: 1195, Settings: string(stored), StreamSettings: "{}", Tag: "openvpn-test"}
	if err := database.GetDB().Create(inbound).Error; err != nil {
		t.Fatal(err)
	}
	fileMode := true
	paths := openvpnSettings{
		TlsUseFile: &fileMode, CaCertFile: filepath.Join(tmp, "vpn-ca.pem"),
		ServerCertFile: filepath.Join(tmp, "vpn-server.pem"), ServerKeyFile: filepath.Join(tmp, "vpn-server.key"),
		TlsCryptFile: filepath.Join(tmp, "vpn-tls.key"),
	}
	certFiles := map[string]string{
		paths.CaCertFile: ca, paths.ServerCertFile: serverCert, paths.ServerKeyFile: serverKey,
		paths.TlsCryptFile: tlsCrypt,
	}
	for path, content := range certFiles {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fileSettings, err := json.Marshal(paths)
	if err != nil {
		t.Fatal(err)
	}
	fileInbound := &model.Inbound{Protocol: model.OPENVPN, Enable: true, Port: 1196, Settings: string(fileSettings), StreamSettings: "{}", Tag: "openvpn-files"}
	if err := database.GetDB().Create(fileInbound).Error; err != nil {
		t.Fatal(err)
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
	profile := filepath.Join(tmp, "cert", "profiles", "127-0-0-1")
	store, err := OpenSSLStore(profile)
	if err != nil {
		t.Fatal(err)
	}
	version, err := store.StageFromFiles("panel", cert, key)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Activate(version); err != nil {
		t.Fatal(err)
	}
	if err := inventory.add(store.ActiveCertPath(), store.ActiveCertPath(), true); err != nil {
		t.Fatal(err)
	}
	if err := inventory.addTree(profile); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := writeRecoveryZIP(&output, inventory); err != nil {
		t.Fatal(err)
	}
	backup := output.Bytes()
	if _, err := zip.NewReader(bytes.NewReader(backup), int64(len(backup))); err != nil {
		t.Fatalf("backup is not a standard ZIP: %v", err)
	}
	dest := t.TempDir()
	manifest, err := RestoreRecovery(bytes.NewReader(backup), nil, dest, true)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Version == "" || len(manifest.Files) != 7+len(certFiles) {
		t.Fatalf("wrong recovery inventory: %+v", manifest)
	}
	recovered := &SSLStore{root: filepath.Join(dest, profile)}
	if got, err := os.Readlink(filepath.Join(recovered.root, sslActiveLink)); err != nil || got != manifest.ActiveCertificates[filepath.Join(profile, sslActiveLink)] {
		t.Fatalf("active certificate link: %q, %v", got, err)
	}
	if err := recovered.Activate(recovered.ActiveVersion()); err != nil {
		t.Fatal(err)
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
	for path, expected := range certFiles {
		actual, err := os.ReadFile(filepath.Join(dest, path))
		if err != nil || string(actual) != expected {
			t.Fatalf("OpenVPN certificate or key file did not survive restore: %v", err)
		}
	}
	if err := database.ValidateSQLiteDB(filepath.Join(dest, originalDB)); err != nil {
		t.Fatal(err)
	}
	restored, err := sql.Open("sqlite3", filepath.Join(dest, originalDB)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	var settings string
	if err := restored.QueryRow("SELECT settings FROM inbounds WHERE id = ?", inbound.Id).Scan(&settings); err != nil {
		t.Fatal(err)
	}
	if settings != string(stored) {
		t.Fatal("OpenVPN identity or account credentials changed across ZIP restore")
	}
	restoredInbound := *inbound
	restoredInbound.Settings = settings
	for _, transport := range []string{"udp", "tcp"} {
		before, err := ovpn.GenerateClientConfig(inbound, transport, "vpn.example")
		if err != nil {
			t.Fatal(err)
		}
		after, err := ovpn.GenerateClientConfig(&restoredInbound, transport, "vpn.example")
		if err != nil || after != before {
			t.Fatalf("%s client profile changed after restore: %v", transport, err)
		}
	}
	if _, err := RestoreRecovery(bytes.NewReader(backup), nil, dest, true); err == nil {
		t.Fatal("restore overwrote an existing destination")
	}
	for _, corrupted := range [][]byte{backup[:len(backup)-10], append(bytes.Clone(backup), 0x01)} {
		if _, err := RestoreRecovery(bytes.NewReader(corrupted), nil, t.TempDir(), false); err == nil {
			t.Fatal("damaged archive passed verification")
		}
	}
	compact := inventory
	compact.manifest.Files = slices.Clone(inventory.manifest.Files)
	compact.manifest.Format = 2
	compact.manifest.Version = "older-panel-fixture"
	if err := compact.omitInstalledFiles(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"requests.jsonl", "stargate-ui.log", "requests.jsonl.history.sent.zip"} {
		path := filepath.Join(tmp, name)
		if err := os.WriteFile(path, []byte("existing history"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := compact.add(path, path, true); err != nil {
			t.Fatal(err)
		}
	}
	var portable bytes.Buffer
	if err := writeRecoveryZIP(&portable, compact); err != nil {
		t.Fatal(err)
	}
	lightRoot := t.TempDir()
	if _, err := RestoreRecovery(&portable, nil, lightRoot, true); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"requests.jsonl", "stargate-ui.log", "requests.jsonl.history.sent.zip"} {
		if b, err := os.ReadFile(filepath.Join(lightRoot, tmp, name)); err != nil || string(b) != "existing history" {
			t.Fatal(name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(lightRoot, exe)); !os.IsNotExist(err) {
		t.Fatal("portable archive installed a panel executable")
	}
	if _, err := os.Stat(filepath.Join(lightRoot, profile, sslActiveLink, sslKeyFileName)); err != nil {
		t.Fatal(err)
	}
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	var legacy bytes.Buffer
	if err := writeLegacyRecoveryBundle(&legacy, identity.Recipient(), inventory); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreRecovery(bytes.NewReader(legacy.Bytes()), identity, t.TempDir(), false); err != nil {
		t.Fatalf("older encrypted backup is no longer readable: %v", err)
	}
}

func TestRecoveryDeliveryRetriesOnlyUnsentParts(t *testing.T) {
	newAdminDB(t)
	t.Setenv("VPNUI_DB_FOLDER", t.TempDir())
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
	var archive bytes.Buffer
	if err := writeRecoveryZIP(&archive, inventory); err != nil {
		t.Fatal(err)
	}
	data := archive.Bytes()
	status := RecoveryStatus{Id: id, ZIP: true, Size: int64(len(data))}
	f, _ := recoveryBundleFile(status)
	if err := os.WriteFile(f, data, 0o600); err != nil {
		t.Fatal(err)
	}
	mid := len(data) / 2
	for i, part := range [][]byte{data[:mid], data[mid:]} {
		hash := sha256.Sum256(part)
		status.Parts = append(status.Parts, RecoveryPart{Name: status.partName(i), Size: int64(len(part)), SHA256: hex.EncodeToString(hash[:])})
	}
	var sent []string
	failSecond := func(doc recoveryNamedReader) error {
		if doc.Name() == status.Parts[1].Name {
			return errors.New("offline")
		}
		sent = append(sent, doc.Name())
		return nil
	}
	if err := deliverRecovery(&status, 1, failSecond); err == nil {
		t.Fatal("failed transfer reported success")
	}
	status, err = readRecoveryStatus(dir)
	if err != nil || len(sent) != 1 || status.Deliveries[1].PartsSent != 1 || !status.Deliveries[1].Delivered.IsZero() {
		t.Fatalf("partial progress not durable: %+v %v", status, err)
	}
	var otherChat []string
	if err := deliverRecovery(&status, 2, func(doc recoveryNamedReader) error {
		otherChat = append(otherChat, doc.Name())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(otherChat) != 3 || otherChat[0] != status.Parts[0].Name || status.Deliveries[1].PartsSent != 1 {
		t.Fatalf("recipient delivery progress was shared: %v", otherChat)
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
	if err := deliverRecovery(&status, 1, send); err != nil {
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
	if _, err := RestoreRecovery(input, nil, t.TempDir(), false); err != nil {
		t.Fatal(err)
	}
}

func TestRecoverySendsSmallArchiveAsZIP(t *testing.T) {
	newAdminDB(t)
	clearQueuedRecovery(t)
	t.Setenv("VPNUI_DB_FOLDER", t.TempDir())
	content := []byte("ZIP archive bytes")
	digest := sha256.Sum256(content)
	status := RecoveryStatus{
		Id: "recovery-single", ZIP: true, Size: int64(len(content)), Created: time.Now().UTC(),
		Parts: []RecoveryPart{{Size: int64(len(content)), SHA256: hex.EncodeToString(digest[:])}},
	}
	path, err := recoveryBundleFile(status)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeRecoveryStatus(filepath.Dir(path), status); err != nil {
		t.Fatal(err)
	}
	uploads := make(chan string, 3)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch filepath.Base(r.URL.Path) {
		case "getChat":
			var request struct {
				ID int64 `json:"chat_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			chatType := "private"
			if request.ID != 23 {
				chatType = "group"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"ok": true, "result": map[string]any{"id": request.ID, "type": chatType},
			})
		case "sendDocument":
			file, header, err := r.FormFile("document")
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer file.Close()
			data, err := io.ReadAll(file)
			if err != nil || !bytes.Equal(data, content) || r.FormValue("chat_id") != "23" {
				t.Errorf("unexpected Telegram upload: %v", err)
			}
			uploads <- header.Filename
			_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
		default:
			t.Errorf("unexpected Telegram method: %s", filepath.Base(r.URL.Path))
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	var settings SettingService
	for key, value := range map[string]string{
		"tgBotEnable": "true", "tgBotToken": "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ012345678",
		"tgBotChatId": "23, 24", "tgBotAPIServer": server.URL, "tgBotReport": "false",
	} {
		if err := settings.setString(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if err := SaveTelegramBackupSetup(TelegramBackupSetup{
		Enabled: true, Token: "123456:ABCDEFGHIJKLMNOPQRSTUVWXYZ012345678", ChatIDs: "23, 24", APIServer: server.URL,
	}); err != nil {
		t.Fatal(err)
	}
	runPortableRecovery(context.Background(), false)
	result, err := readRecoveryStatus(filepath.Dir(path))
	if err != nil || result.Deliveries[23].Delivered.IsZero() || !result.Deliveries[24].Delivered.IsZero() {
		t.Fatalf("unexpected delivery state: %+v %v", result.Deliveries, err)
	}
	if len(uploads) != 1 || <-uploads != status.Id+".zip" {
		t.Fatal("expected one complete ZIP in the private chat")
	}
	if recoveryDue([]RecoveryStatus{status}, 3, status.Created.Add(2*time.Minute)) ||
		!recoveryDue([]RecoveryStatus{status}, 3, status.Created.Add(3*time.Minute)) {
		t.Fatal("backup schedule ignored its minute interval")
	}
}

func TestSavingTelegramSettingsQueuesFirstBackup(t *testing.T) {
	newAdminDB(t)
	clearQueuedRecovery(t)
	var settings SettingService
	before, err := settings.GetAllSetting()
	if err != nil {
		t.Fatal(err)
	}
	before.TgBotEnable = true
	before.TgBotToken = "test-token"
	before.TgBotChatId = "42"
	if err := settings.UpdateAllSetting(before); err != nil {
		t.Fatal(err)
	}
	if recoveryCreate.Load() {
		t.Fatal("the legacy settings API affected the ZIP backup schedule")
	}
	setup := TelegramBackupSetup{Enabled: true, Token: "test-token", ChatIDs: "42"}
	if err := SaveTelegramBackupSetup(setup); err != nil {
		t.Fatal(err)
	}
	if !recoveryCreate.Swap(false) {
		t.Fatal("approving the saved bot token and chat ID did not queue the first backup")
	}
	if err := SaveTelegramBackupSetup(setup); err != nil {
		t.Fatal(err)
	}
	if recoveryCreate.Load() {
		t.Fatal("saving unchanged credentials queued a duplicate backup")
	}
	before.TgBotChatId = "777"
	before.TgBotToken = "delegated-token"
	before.TgBotAPIServer = "http://127.0.0.1:1234"
	if err := settings.UpdateAllSetting(before); err != nil {
		t.Fatal(err)
	}
	config, err := loadRecoveryTelegramConfig(database.GetDB())
	if err != nil || config.chatIDs != "777" || config.token != "delegated-token" || config.apiServer != "http://127.0.0.1:1234" {
		t.Fatalf("legacy Telegram settings were not saved: %v", err)
	}
	if _, authorized, err := TelegramBackupStatus(); err != nil || authorized {
		t.Fatalf("a legacy settings change approved a different backup destination: %v", err)
	}
	if err := SaveTelegramBackupSetup(setup); err == nil {
		t.Fatal("a stale approval overwrote the current settings")
	}
}

func clearQueuedRecovery(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		recoveryCreate.Store(false)
		select {
		case <-recoveryWake:
		default:
		}
	})
}

func TestRecoveryCustomBackupName(t *testing.T) {
	newAdminDB(t)
	for _, tc := range []struct{ input, want string }{
		{"", ""},
		{"   ", ""},
		{"Germany-1", "Germany-1"},
		{"  My Panel_2  ", "My-Panel_2"},
		{"../../", ""},
		{"پنل", ""},
		{"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
	} {
		if got := normalizeRecoveryBackupName(tc.input); got != tc.want {
			t.Errorf("normalizeRecoveryBackupName(%q) = %q; want %q", tc.input, got, tc.want)
		}
	}
	name := "Germany-1"
	prefs := RecoveryPreferences{BackupName: &name, Minutes: 60, LimitMiB: 512}
	if err := SaveRecoverySettings(prefs); err != nil {
		t.Fatal(err)
	}
	prefs.BackupName = nil // Existing clients do not send the new field.
	prefs.Minutes = 120
	if err := SaveRecoverySettings(prefs); err != nil {
		t.Fatal(err)
	}
	got, err := RecoverySettings()
	if err != nil || got.BackupName == nil || *got.BackupName != name || got.Minutes != 120 {
		t.Fatalf("name not preserved: %+v, %v", got, err)
	}
	empty := ""
	prefs.BackupName = &empty
	if err := SaveRecoverySettings(prefs); err != nil {
		t.Fatal(err)
	}
	got, err = RecoverySettings()
	if err != nil || got.BackupName != nil {
		t.Fatalf("default name not restored: %+v, %v", got, err)
	}
}
