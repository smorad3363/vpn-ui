package service

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"filippo.io/age"
	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/backend"
	"github.com/mhsanaei/3x-ui/v2/config"
	"github.com/mhsanaei/3x-ui/v2/corebundle"
	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/logger"
)

const recoveryFormat = 1
const recoveryPartSize = 45 << 20
const recoveryFileLimit = 20000
const recoveryRestoreLimit = 32 << 30
const recoveryManifestLimit = 16 << 20
const defaultRecoveryMinutes = 24 * 60
const defaultRecoveryLimitMiB = 4096

type RecoveryFile struct {
	Modified int64  `json:"modified,omitempty"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	Mode     uint32 `json:"mode"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

type RecoveryInbound struct {
	Id       int    `json:"id"`
	Protocol string `json:"protocol"`
	Listen   string `json:"listen"`
	Port     int    `json:"port"`
	Enabled  bool   `json:"enabled"`
}

type RecoveryManifest struct {
	ActiveCertificates map[string]string `json:"activeCertificates,omitempty"`
	Format             int               `json:"format"`
	Version            string            `json:"version"`
	OS                 string            `json:"os"`
	Arch               string            `json:"arch"`
	Created            time.Time         `json:"created"`
	Executable         string            `json:"executable"`
	Database           string            `json:"database"`
	Unit               string            `json:"unit"`
	Env                map[string]string `json:"environment"`
	Domains            []string          `json:"domains"`
	Inbounds           []RecoveryInbound `json:"inbounds"`
	Files              []RecoveryFile    `json:"files"`
}

type RecoveryPart struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Sent   bool   `json:"sent"`
}

type RecoveryStatus struct {
	LastEvent    int64                      `json:"lastEvent,omitempty"`
	DisplayName  string                     `json:"displayName,omitempty"`
	LogArchives  []string                   `json:"logArchives,omitempty"`
	Id           string                     `json:"id"`
	Created      time.Time                  `json:"created"`
	Delivered    time.Time                  `json:"delivered"`
	Recipient    string                     `json:"recipient"`
	SHA256       string                     `json:"sha256"`
	Size         int64                      `json:"size"`
	Parts        []RecoveryPart             `json:"parts"`
	ManifestSent bool                       `json:"manifestSent"`
	ChatId       int64                      `json:"chatId,omitempty"`
	ZIP          bool                       `json:"zip,omitempty"`
	Deliveries   map[int64]RecoveryDelivery `json:"deliveries,omitempty"`
}

type RecoveryDelivery struct {
	Individual bool      `json:"individual,omitempty"`
	PartsSent  int       `json:"partsSent"`
	Delivered  time.Time `json:"delivered"`
}

type RecoveryPreferences struct {
	BackupName *string `json:"backupName,omitempty" form:"backupName"`
	LogDays    int     `json:"logDays" form:"logDays"`
	Minutes    int     `json:"minutes" form:"minutes"`
	LimitMiB   int64   `json:"limitMiB" form:"limitMiB"`
}

var recoveryMu sync.Mutex

const zipRecoveryPreferencesKey = "telegramZIPBackupPreferences"

func RecoveryPath() string { return filepath.Join(config.GetDBFolderPath(), "recovery") }

func RecoverySettings() (RecoveryPreferences, error) {
	out := RecoveryPreferences{Minutes: defaultRecoveryMinutes, LimitMiB: defaultRecoveryLimitMiB}
	var settings SettingService
	stored, err := settings.getSetting(zipRecoveryPreferencesKey)
	if database.IsNotFound(err) {
		legacy, err := LegacyRecoverySettings()
		if err != nil {
			return out, err
		}
		return RecoveryPreferences{Minutes: legacy.Hours * 60, LimitMiB: legacy.LimitMiB}, nil
	}
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal([]byte(stored.Value), &out); err != nil {
		return out, err
	}
	return out, out.validate()
}

func (preferences RecoveryPreferences) validate() error {
	if preferences.LogDays < 0 || preferences.LogDays > 3650 {
		return errors.New("invalid log retention days")
	}
	if preferences.Minutes < 1 || preferences.Minutes > 7*24*60 ||
		preferences.LimitMiB < 256 || preferences.LimitMiB > 16384 {
		return errors.New("invalid backup interval or disk limit")
	}
	return nil
}

func SaveRecoverySettings(preferences RecoveryPreferences) error {
	if err := preferences.validate(); err != nil {
		return err
	}
	// Older backup settings clients omit the optional name; preserve it on save.
	if preferences.BackupName == nil {
		previous, err := RecoverySettings()
		if err != nil {
			return err
		}
		preferences.BackupName = previous.BackupName
	}
	if preferences.BackupName != nil {
		name := normalizeRecoveryBackupName(*preferences.BackupName)
		preferences.BackupName = nil
		if name != "" {
			preferences.BackupName = &name
		}
	}
	data, err := json.Marshal(preferences)
	if err != nil {
		return err
	}
	var settings SettingService
	return settings.setString(zipRecoveryPreferencesKey, string(data))
}

// normalizeRecoveryBackupName accepts a portable filename prefix only.
func normalizeRecoveryBackupName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '-'
	}, strings.TrimSpace(name))
	if len(name) > 40 {
		name = name[:40]
	}
	return strings.Trim(name, "-_")
}

func snapshotRecoveryDB(path string) error {
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		return errors.New("snapshot destination already exists")
	}
	if err := database.GetDB().Exec("VACUUM INTO ?", path).Error; err != nil {
		return fmt.Errorf("create consistent database snapshot: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	return database.ValidateSQLiteDB(path)
}

type recoveryInventory struct {
	manifest RecoveryManifest
	sources  map[string]string
}

func (inv *recoveryInventory) add(source, destination string, required bool) error {
	destination, err := filepath.Abs(destination)
	if err != nil {
		return err
	}
	if _, exists := inv.sources[destination]; exists {
		return nil
	}
	stat, err := os.Stat(source)
	if errors.Is(err, os.ErrNotExist) && !required {
		return nil
	}
	if err != nil {
		return fmt.Errorf("required file %q: %w", destination, err)
	}
	if !stat.Mode().IsRegular() {
		return fmt.Errorf("recovery requires a regular file: %q", destination)
	}
	if len(inv.manifest.Files) >= recoveryFileLimit {
		return errors.New("recovery file count exceeds limit")
	}
	inv.sources[destination] = source
	inv.manifest.Files = append(inv.manifest.Files, RecoveryFile{
		Name: fmt.Sprintf("files/%06d", len(inv.manifest.Files)+1),
		Path: destination, Size: stat.Size(), Mode: uint32(stat.Mode().Perm()),
	})
	return nil
}

// A managed store switches the active certificate and key together.
func validRecoveryCertLink(path, target string) bool {
	store := filepath.Dir(path)
	parent := filepath.Dir(store)
	managed := filepath.Base(store) == "managed" && filepath.Base(parent) == "cert"
	profile := filepath.Base(parent) == "profiles" && filepath.Base(filepath.Dir(parent)) == "cert"
	parts := strings.Split(target, "/")
	return (managed || profile) && filepath.Base(path) == sslActiveLink &&
		filepath.IsLocal(target) && filepath.Clean(target) == target &&
		len(parts) == 3 && parts[0] == sslVersionsDir
}

func (inv *recoveryInventory) addTree(root string) error {
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == "log" || entry.Name() == "logs" || entry.Name() == "recovery" || entry.Name() == "backups" {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			target, err := os.Stat(path)
			if err != nil {
				return err
			}
			if target.IsDir() {
				rel, err := os.Readlink(path)
				if err != nil {
					return err
				}
				if !validRecoveryCertLink(path, rel) {
					return fmt.Errorf("unsupported recovery directory link: %q", path)
				}
				version := filepath.Join(filepath.Dir(path), rel)
				resolved, err := filepath.EvalSymlinks(version)
				if err != nil || resolved != version {
					return fmt.Errorf("invalid certificate version: %q", version)
				}
				if inv.manifest.ActiveCertificates == nil {
					inv.manifest.ActiveCertificates = map[string]string{}
				}
				inv.manifest.ActiveCertificates[path] = rel
				for _, name := range []string{sslCertFileName, sslKeyFileName} {
					src := filepath.Join(version, name)
					if err := inv.add(src, src, true); err != nil {
						return err
					}
					alias := filepath.Join(path, name)
					if _, exists := inv.sources[alias]; exists {
						inv.sources[alias] = src
					}
				}
				return nil
			}
			if !target.Mode().IsRegular() {
				return fmt.Errorf("unsupported recovery directory link: %q", path)
			}
		} else if !entry.Type().IsRegular() {
			return nil
		}
		if strings.HasSuffix(path, ".log") || strings.HasSuffix(path, ".lock") {
			return nil
		}
		return inv.add(path, path, true)
	})
}

var recoveryPathKeys = map[string]bool{
	"certificatefile": true, "keyfile": true, "cacertfile": true, "servercertfile": true,
	"serverkeyfile": true, "tlscryptfile": true, "certfile": true,
	"webcertfile": true, "webkeyfile": true, "subcertfile": true, "subkeyfile": true,
	"privatekeypath": true, "certpath": true, "keypath": true, "fullchainpath": true,
}

func (inv *recoveryInventory) addReferences(item any, base string) error {
	switch value := item.(type) {
	case []any:
		for _, raw := range value {
			if err := inv.addReferences(raw, base); err != nil {
				return err
			}
		}
	case map[string]any:
		for key, raw := range value {
			if path, ok := raw.(string); ok && path != "" && recoveryPathKeys[strings.ToLower(key)] {
				path = strings.TrimSpace(path)
				if path == "" {
					continue
				}
				if !filepath.IsAbs(path) {
					path = filepath.Join(base, path)
				}
				if err := inv.add(path, path, true); err != nil {
					return err
				}
			} else if err := inv.addReferences(raw, base); err != nil {
				return err
			}
		}
	}
	return nil
}

func recoveryInventoryFromSnapshot(snap, executable, databasePath string, includeRuntime bool) (recoveryInventory, error) {
	inv := recoveryInventory{
		sources: map[string]string{},
		manifest: RecoveryManifest{
			Format: recoveryFormat, Version: config.GetVersion(), OS: runtime.GOOS, Arch: runtime.GOARCH,
			Created: time.Now().UTC(), Executable: executable, Database: databasePath, Env: map[string]string{},
		},
	}
	if err := inv.add(snap, databasePath, true); err != nil {
		return inv, err
	}
	inv.manifest.Files[0].Mode = 0o600
	if err := inv.add(executable, executable, true); err != nil {
		return inv, err
	}
	base := filepath.Dir(executable)
	uri := url.URL{Scheme: "file", Path: snap, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite3", uri.String())
	if err != nil {
		return inv, err
	}
	defer db.Close()
	rows, err := db.Query("SELECT id, protocol, listen, port, enable, settings, stream_settings FROM inbounds ORDER BY id")
	if err != nil {
		return inv, err
	}
	for rows.Next() {
		var inbound RecoveryInbound
		var settings, stream string
		if err := rows.Scan(&inbound.Id, &inbound.Protocol, &inbound.Listen, &inbound.Port, &inbound.Enabled, &settings, &stream); err != nil {
			rows.Close()
			return inv, err
		}
		inv.manifest.Inbounds = append(inv.manifest.Inbounds, inbound)
		for _, raw := range []string{settings, stream} {
			var refs any
			if raw != "" {
				if err := json.Unmarshal([]byte(raw), &refs); err != nil {
					rows.Close()
					return inv, fmt.Errorf("inbound %d has invalid JSON", inbound.Id)
				}
			}
			if err := inv.addReferences(refs, base); err != nil {
				rows.Close()
				return inv, err
			}
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return inv, err
	}
	rows, err = db.Query("SELECT key, value FROM settings")
	if err != nil {
		return inv, err
	}
	referenced := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			rows.Close()
			return inv, err
		}
		if (key == "webDomain" || key == "subDomain") && value != "" {
			inv.manifest.Domains = append(inv.manifest.Domains, value)
		}
		if key == "systemdServiceName" && value != "" {
			inv.manifest.Unit = value
		}
		if recoveryPathKeys[strings.ToLower(key)] && value != "" {
			referenced[key] = value
			if err := inv.addReferences(map[string]any{key: value}, base); err != nil {
				rows.Close()
				return inv, err
			}
		}
		if key == "xrayTemplateConfig" {
			var refs any
			if json.Unmarshal([]byte(value), &refs) == nil {
				if err := inv.addReferences(refs, base); err != nil {
					rows.Close()
					return inv, err
				}
			}
		}
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return inv, err
	}
	for _, pair := range [][2]string{{"webCertFile", "webKeyFile"}, {"subCertFile", "subKeyFile"}} {
		cert, key := referenced[pair[0]], referenced[pair[1]]
		if cert == "" && key == "" {
			continue
		}
		if cert == "" || key == "" {
			return inv, fmt.Errorf("incomplete TLS pair: %s", pair[0])
		}
		absolute := func(path string) string {
			if filepath.IsAbs(path) {
				return path
			}
			return filepath.Join(base, path)
		}
		if _, err := tls.LoadX509KeyPair(absolute(cert), absolute(key)); err != nil {
			return inv, fmt.Errorf("invalid TLS pair %s: %w", pair[0], err)
		}
	}
	domains, err := db.Query("SELECT DISTINCT host FROM sales_domains WHERE host <> ''")
	if err != nil {
		return inv, err
	}
	for domains.Next() {
		var domain string
		if err := domains.Scan(&domain); err != nil {
			domains.Close()
			return inv, err
		}
		inv.manifest.Domains = append(inv.manifest.Domains, domain)
	}
	if err := errors.Join(domains.Err(), domains.Close()); err != nil {
		return inv, err
	}
	slices.Sort(inv.manifest.Domains)
	inv.manifest.Domains = slices.Compact(inv.manifest.Domains)
	if !includeRuntime {
		return inv, nil
	}
	if inv.manifest.Unit == "" {
		inv.manifest.Unit = "stargate-ui"
	}
	for _, key := range recoveryEnvironment {
		if value := os.Getenv(key); value != "" {
			inv.manifest.Env[key] = value
		}
	}
	for _, root := range []string{filepath.Join(base, "cert"), config.GetBinFolderPath(),
		DefaultSSLStoreRoot(), SSLProfilesRoot(), sslLegacyAcmeHome(), "/etc/stargate-ui-ikev2",
		"/etc/stargate-ui-sstp", "/etc/stargate-ui-mtproto", "/etc/stargate-ui",
		"/usr/local/etc/stargate-ui"} {
		if !filepath.IsAbs(root) {
			root = filepath.Join(base, root)
		}
		if err := inv.addTree(root); err != nil {
			return inv, err
		}
	}
	if assets := os.Getenv("XRAY_LOCATION_ASSET"); assets != "" {
		paths, err := filepath.Glob(filepath.Join(assets, "*.dat"))
		if err != nil {
			return inv, err
		}
		for _, path := range paths {
			if err := inv.add(path, path, true); err != nil {
				return inv, err
			}
		}
	}
	unit := inv.manifest.Unit + ".service"
	if filepath.Base(unit) != unit || strings.ContainsAny(unit, "\r\n\t ") {
		return inv, errors.New("invalid systemd service name")
	}
	path := filepath.Join("/etc/systemd/system", unit)
	if err := inv.add(path, path, false); err != nil {
		return inv, err
	}
	return inv, inv.addTree(path + ".d")
}

type boundedRecoveryWriter struct {
	writer io.Writer
	left   int64
}

func (w *boundedRecoveryWriter) Write(data []byte) (int, error) {
	if int64(len(data)) > w.left {
		return 0, errors.New("recovery disk budget exceeded")
	}
	n, err := w.writer.Write(data)
	w.left -= int64(n)
	return n, err
}

func readRecoveryStatus(dir string) (RecoveryStatus, error) {
	var status RecoveryStatus
	read, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if err != nil {
		return status, err
	}
	err = json.Unmarshal(read, &status)
	return status, err
}

func writeRecoveryStatus(dir string, status RecoveryStatus) error {
	return writeRecoveryJSON(filepath.Join(dir, "status.json"), status)
}

func writeRecoveryJSON(path string, value any) error {
	dir := filepath.Dir(path)
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".status-")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if err := errors.Join(err, temp.Sync(), temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func RecoveryBundles() ([]RecoveryStatus, error) {
	dir := RecoveryPath()
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var bundles []RecoveryStatus
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), "recovery-") {
			continue
		}
		status, err := readRecoveryStatus(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, err
		}
		if status.Id != entry.Name() {
			return nil, errors.New("backup record does not match its directory")
		}
		bundles = append(bundles, status)
	}
	sort.Slice(bundles, func(i, j int) bool { return bundles[i].Created.After(bundles[j].Created) })
	return bundles, nil
}

func CreateRecoveryBundle(settings RecoveryPreferences) (RecoveryStatus, error) {
	return createRecoveryBundle(settings, nil)
}

func createRecoveryBundle(settings RecoveryPreferences, recipient *age.X25519Recipient) (RecoveryStatus, error) {
	if !recoveryMu.TryLock() {
		return RecoveryStatus{}, errors.New("recovery work is already running")
	}
	defer recoveryMu.Unlock()
	dir := RecoveryPath()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return RecoveryStatus{}, err
	}
	existing, err := RecoveryBundles()
	if err != nil {
		return RecoveryStatus{}, err
	}
	budget := settings.LimitMiB << 20
	for _, bundle := range existing {
		budget -= bundle.Size
	}
	source, err := os.Stat(config.GetDBPath())
	if err != nil {
		return RecoveryStatus{}, err
	}
	// A disconnected bot cannot indefinitely block new local snapshots.
	// Keep the newest healthy copy until its replacement has been sealed.
	needed := 2 * source.Size()
	if len(existing) != 0 {
		needed += existing[0].Size
	}
	for i := len(existing) - 1; i > 0 && (i > 2 || budget <= needed); i-- {
		bundle := existing[i]
		if bundle.Delivered.IsZero() {
			continue
		}
		path, err := recoveryBundleFile(bundle)
		if err != nil {
			return RecoveryStatus{}, err
		}
		if err := os.RemoveAll(filepath.Dir(path)); err != nil {
			return RecoveryStatus{}, err
		}
		budget += bundle.Size
		if bundle.ZIP && bundle.Delivered.IsZero() {
			_ = SetOperationalAlert("backup/retention", 3, "An older queued backup expired while retaining the latest local copy")
		}
	}
	if source.Size() >= budget/2 {
		return RecoveryStatus{}, errors.New("insufficient recovery disk budget for a consistent database snapshot")
	}
	staging, err := os.MkdirTemp(dir, ".building-")
	if err != nil {
		return RecoveryStatus{}, err
	}
	defer os.RemoveAll(staging)
	snap := filepath.Join(staging, "snapshot.db")
	if err := snapshotRecoveryDB(snap); err != nil {
		return RecoveryStatus{}, err
	}
	executable, err := os.Executable()
	if err != nil {
		return RecoveryStatus{}, err
	}
	dbPath, err := filepath.Abs(config.GetDBPath())
	if err != nil {
		return RecoveryStatus{}, err
	}
	inv, err := recoveryInventoryFromSnapshot(snap, executable, dbPath, true)
	if err != nil {
		return RecoveryStatus{}, err
	}
	id := "recovery-" + time.Now().UTC().Format("20060102T150405Z") + "-" + uuid.NewString()[:8]
	status := RecoveryStatus{Id: id, Created: inv.manifest.Created, ZIP: recipient == nil}
	if recipient == nil {
		inv.manifest.Format = 2
		logs, err := os.MkdirTemp(dir, ".log-snapshot-")
		if err != nil {
			return status, err
		}
		defer os.RemoveAll(logs)
		snapshots, err := logger.SnapshotRecoveryLogs(logs)
		if err != nil {
			return status, err
		}
		for _, item := range snapshots {
			if err := inv.add(item.Source, item.Path, true); err != nil {
				return status, err
			}
			inv.manifest.Files[len(inv.manifest.Files)-1].Modified = item.Modified.UnixNano()
			if strings.HasSuffix(item.Path, ".zip") && !strings.HasSuffix(item.Path, ".sent.zip") {
				status.LogArchives = append(status.LogArchives, item.Path)
			}
		}
		conn, err := sql.Open("sqlite3", snap+"?mode=ro")
		if err != nil {
			return status, err
		}
		err = conn.QueryRow("SELECT COALESCE(MAX(id),0) FROM panel_events").Scan(&status.LastEvent)
		if err = errors.Join(err, conn.Close()); err != nil {
			return status, err
		}
		if err := inv.omitInstalledFiles(); err != nil {
			return status, err
		}
		host, _ := os.Hostname()
		host = strings.Map(func(r rune) rune {
			if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
				return r
			}
			return '-'
		}, host)
		if len(host) > 40 {
			host = host[:40]
		}
		if settings.BackupName != nil {
			if name := normalizeRecoveryBackupName(*settings.BackupName); name != "" {
				host = name
			}
		}
		status.DisplayName = host + "_" + status.Created.In(time.FixedZone("Tehran", 12600)).Format("20060102-150405") + "_" + id[len(id)-8:]
	}
	if recipient != nil {
		status.Recipient = recipient.String()
	}
	budget -= inv.manifest.Files[0].Size
	if budget <= 0 {
		return status, errors.New("insufficient recovery disk budget")
	}
	file, err := os.OpenFile(filepath.Join(staging, status.archiveName()), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
	if err != nil {
		return status, err
	}
	defer file.Close()
	digest := sha256.New()
	bounded := &boundedRecoveryWriter{writer: io.MultiWriter(file, digest), left: budget}
	if recipient == nil {
		err = writeRecoveryZIP(bounded, inv)
	} else {
		err = writeLegacyRecoveryBundle(bounded, recipient, inv)
	}
	if err != nil {
		return status, err
	}
	status.Size = budget - bounded.left
	status.SHA256 = hex.EncodeToString(digest.Sum(nil))
	for pos := int64(0); pos < status.Size; pos += recoveryPartSize {
		size := min(recoveryPartSize, status.Size-pos)
		if len(status.Parts) >= 1024 {
			return status, errors.New("recovery exceeds the maximum part count")
		}
		partHash := sha256.New()
		if _, err := io.Copy(partHash, io.NewSectionReader(file, pos, size)); err != nil {
			return status, err
		}
		status.Parts = append(status.Parts, RecoveryPart{
			Name: status.partName(len(status.Parts)),
			Size: size, SHA256: hex.EncodeToString(partHash.Sum(nil)),
		})
	}
	if err := file.Sync(); err != nil {
		return status, err
	}
	if err := writeRecoveryStatus(staging, status); err != nil {
		return status, err
	}
	if err := os.Remove(snap); err != nil {
		return status, err
	}
	if err := os.Rename(staging, filepath.Join(dir, id)); err != nil {
		return status, err
	}
	return status, nil
}

func recoveryDestination(path string) (string, error) {
	if !filepath.IsAbs(path) || path != filepath.Clean(path) || strings.ContainsAny(path, "\n\r\x00") || path == "/" {
		return "", errors.New("invalid recovery destination")
	}
	local := strings.TrimPrefix(path, "/")
	if !filepath.IsLocal(local) || strings.HasPrefix(local, "proc/") || strings.HasPrefix(local, "sys/") || strings.HasPrefix(local, "dev/") {
		return "", errors.New("unsafe recovery destination")
	}
	return local, nil
}

func readEncryptedRecoveryBundle(input io.Reader, identity age.Identity, staging string) (RecoveryManifest, error) {
	var manifest RecoveryManifest
	if identity == nil {
		return manifest, errors.New("a private key is required to restore an older encrypted backup")
	}
	decrypted, err := age.Decrypt(input, identity)
	if err != nil {
		return manifest, err
	}
	compressed, err := gzip.NewReader(decrypted)
	if err != nil {
		return manifest, err
	}
	defer compressed.Close()
	tr := tar.NewReader(compressed)
	extracted := map[string]RecoveryFile{}
	left := int64(recoveryRestoreLimit)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return manifest, err
		}
		if header.Typeflag != tar.TypeReg || header.Size < 0 || header.Size > left || manifest.Format != 0 {
			return manifest, errors.New("invalid recovery archive entry")
		}
		left -= header.Size
		if header.Name == "manifest.json" {
			if header.Size > recoveryManifestLimit {
				return manifest, errors.New("invalid recovery manifest size")
			}
			data, err := io.ReadAll(tr)
			if err != nil {
				return manifest, err
			}
			if err := json.Unmarshal(data, &manifest); err != nil {
				return manifest, err
			}
			continue
		}
		if len(extracted) == recoveryFileLimit || header.Name != "files/"+fmt.Sprintf("%06d", len(extracted)+1) {
			return manifest, errors.New("invalid recovery entry order")
		}
		entry, err := extractRecoveryFile(staging, header.Name, tr)
		if err != nil {
			return manifest, err
		}
		extracted[header.Name] = entry
	}
	// Drain through the final AEAD chunk and the gzip checksum.
	if size, err := io.Copy(io.Discard, io.LimitReader(compressed, 1)); err != nil || size != 0 {
		return manifest, errors.New("unexpected trailing data in recovery archive")
	}
	if size, err := io.Copy(io.Discard, io.LimitReader(decrypted, 1)); err != nil || size != 0 {
		return manifest, errors.New("unexpected trailing data in recovery bundle")
	}
	return manifest, validateRecoveryInventory(manifest, extracted, staging)
}

func extractRecoveryFile(staging, name string, input io.Reader) (RecoveryFile, error) {
	target := filepath.Join(staging, filepath.Base(name))
	file, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return RecoveryFile{}, err
	}
	digest := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, digest), input)
	return RecoveryFile{Size: n, SHA256: hex.EncodeToString(digest.Sum(nil))}, errors.Join(err, file.Close())
}

func validateRecoveryInventory(manifest RecoveryManifest, extracted map[string]RecoveryFile, staging string) error {
	if (manifest.Format != recoveryFormat && manifest.Format != 2) || manifest.Arch != runtime.GOARCH || manifest.OS != runtime.GOOS ||
		manifest.Version == "" || len(manifest.Files) != len(extracted) || manifest.Database == manifest.Executable {
		return errors.New("incompatible recovery manifest")
	}
	seen := map[string]string{}
	dbFound, exeFound := false, false
	for _, file := range manifest.Files {
		actual, present := extracted[file.Name]
		if !present || seen[file.Path] != "" || file.Size != actual.Size || file.SHA256 != actual.SHA256 || file.Mode > 0o777 {
			return errors.New("invalid file checksum, mode or path in recovery manifest")
		}
		if _, err := recoveryDestination(file.Path); err != nil {
			return err
		}
		delete(extracted, file.Name)
		seen[file.Path] = file.SHA256
		if file.Path == manifest.Database {
			dbFound = true
			if err := database.ValidateSQLiteDB(filepath.Join(staging, filepath.Base(file.Name))); err != nil {
				return err
			}
		}
		if file.Path == manifest.Executable && file.Mode&0o100 != 0 {
			exeFound = true
		}
	}
	for path, target := range manifest.ActiveCertificates {
		if _, err := recoveryDestination(path); err != nil || !validRecoveryCertLink(path, target) || seen[path] != "" {
			return errors.New("invalid active certificate link")
		}
		version := filepath.Join(filepath.Dir(path), target)
		for _, name := range []string{sslCertFileName, sslKeyFileName} {
			if seen[filepath.Join(version, name)] == "" {
				return errors.New("missing active certificate files")
			}
		}
		for _, name := range []string{sslCertFileName, sslKeyFileName} {
			if hash := seen[filepath.Join(path, name)]; hash != "" && hash != seen[filepath.Join(version, name)] {
				return errors.New("active certificate changed during backup")
			}
		}
	}
	if !dbFound || (manifest.Format == 1 && !exeFound) || (manifest.Format == 2 && seen[manifest.Executable] != "") {
		return errors.New("recovery bundle lacks the original executable or database")
	}
	return nil
}

// OpenRecoveryInput accepts either the whole bundle or its numbered parts. An
// per-file checksums verify order, completeness and integrity.
func OpenRecoveryInput(path string) (io.ReadCloser, error) {
	if !strings.HasSuffix(path, ".parts.json") {
		return os.Open(path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var status RecoveryStatus
	if len(data) > 2<<20 || json.Unmarshal(data, &status) != nil || len(status.Parts) == 0 || len(status.Parts) > 1024 {
		return nil, errors.New("invalid recovery parts manifest")
	}
	var files []*os.File
	readers := make([]io.Reader, 0, len(status.Parts))
	success := false
	defer func() {
		if !success {
			for _, file := range files {
				file.Close()
			}
		}
	}()
	for i, part := range status.Parts {
		if part.Name != status.partName(i) || filepath.Base(part.Name) != part.Name ||
			part.Size <= 0 || part.Size > recoveryPartSize {
			return nil, errors.New("invalid recovery part name or size")
		}
		f, err := os.Open(filepath.Join(filepath.Dir(path), part.Name))
		if err != nil {
			return nil, err
		}
		files = append(files, f)
		digest := sha256.New()
		n, err := io.Copy(digest, io.LimitReader(f, recoveryPartSize+1))
		if err != nil || n != part.Size || hex.EncodeToString(digest.Sum(nil)) != part.SHA256 {
			return nil, fmt.Errorf("recovery part %d is incomplete or damaged", i+1)
		}
		readers = append(readers, io.NewSectionReader(f, 0, n))
	}
	success = true
	return &recoveryInput{Reader: io.MultiReader(readers...), files: files}, nil
}

type recoveryInput struct {
	io.Reader
	files []*os.File
}

func (r *recoveryInput) Close() error {
	var err error
	for _, file := range r.files {
		err = errors.Join(err, file.Close())
	}
	return err
}

func RestoreRecovery(input io.Reader, identity age.Identity, root string, apply bool) (RecoveryManifest, error) {
	return restoreRecovery(input, identity, root, apply, false, nil)
}

// RestoreInstalledRecovery verifies the archive before stopping the installed service.
func RestoreInstalledRecovery(input io.Reader, identity age.Identity) (RecoveryManifest, error) {
	return restoreRecovery(input, identity, "/", true, true, nil)
}

func restoreRecovery(input io.Reader, identity age.Identity, root string, apply, replace bool, check func(RecoveryManifest) error) (RecoveryManifest, error) {
	staging, err := os.MkdirTemp("", "recovery-verify-")
	if err != nil {
		return RecoveryManifest{}, err
	}
	defer os.RemoveAll(staging)
	reader := bufio.NewReader(input)
	signature, err := reader.Peek(4)
	if err != nil {
		return RecoveryManifest{}, err
	}
	read := readRecoveryZIP
	if string(signature) != "PK\x03\x04" {
		read = func(input io.Reader, staging string) (RecoveryManifest, error) {
			return readEncryptedRecoveryBundle(input, identity, staging)
		}
	}
	manifest, err := read(reader, staging)
	if err != nil || !apply {
		return manifest, err
	}
	if check != nil {
		if err := check(manifest); err != nil {
			return manifest, err
		}
	}
	dest, err := os.OpenRoot(root)
	if err != nil {
		return manifest, err
	}
	defer dest.Close()
	var txn *installedRecovery
	if replace {
		txn, err = prepareInstalledRecovery(&manifest, dest)
		if err != nil {
			return manifest, err
		}
		defer txn.finish()
	}
	for _, file := range manifest.Files {
		local, _ := recoveryDestination(file.Path)
		if replace {
			continue
		}
		if _, err := dest.Lstat(local); !errors.Is(err, os.ErrNotExist) {
			return manifest, fmt.Errorf("restore destination already exists or is inaccessible: %s", file.Path)
		}
	}
	var installed []string
	committed := false
	defer func() {
		if !committed {
			for _, path := range installed {
				_ = dest.Remove(path)
			}
		}
	}()
	for _, file := range manifest.Files {
		if _, alias := manifest.ActiveCertificates[filepath.Dir(file.Path)]; alias && (filepath.Base(file.Path) == sslCertFileName || filepath.Base(file.Path) == sslKeyFileName) {
			continue
		}
		local, _ := recoveryDestination(file.Path)
		if err := dest.MkdirAll(filepath.Dir(local), 0o700); err != nil {
			return manifest, err
		}
		src, err := os.Open(filepath.Join(staging, filepath.Base(file.Name)))
		if err != nil {
			return manifest, err
		}
		out, err := dest.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, os.FileMode(file.Mode))
		if err != nil {
			src.Close()
			return manifest, err
		}
		installed = append(installed, local)
		_, err = io.Copy(out, src)
		err = errors.Join(err, src.Close(), out.Chmod(os.FileMode(file.Mode)), out.Sync(), out.Close())
		if err != nil {
			return manifest, err
		}
		if file.Modified > 0 {
			stamp := time.Unix(0, file.Modified)
			if err := dest.Chtimes(local, stamp, stamp); err != nil {
				return manifest, err
			}
		}
	}
	for path, target := range manifest.ActiveCertificates {
		local, _ := recoveryDestination(path)
		if err := dest.Symlink(target, local); err != nil {
			return manifest, err
		}
		installed = append(installed, local)
	}
	if replace {
		if err := StartRestoredHost(manifest); err != nil {
			if stopErr := txn.stop(); stopErr != nil {
				return manifest, errors.Join(err, stopErr)
			}
			for _, p := range []string{manifest.Database + "-wal", manifest.Database + "-shm"} {
				_ = os.Remove(p)
			}
			return manifest, err
		}
		txn.success = true
	}
	committed = true
	return manifest, nil
}

func RecoveryIdentity(path string) (age.Identity, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "AGE-SECRET-KEY-") {
			return age.ParseX25519Identity(strings.TrimSpace(line))
		}
	}
	return nil, errors.New("invalid recovery private key file")
}

func (s RecoveryStatus) archiveName() string {
	if s.ZIP {
		return s.Id + ".zip"
	}
	return s.Id + ".age"
}

func (s RecoveryStatus) partName(index int) string {
	if s.DisplayName != "" {
		return fmt.Sprintf("%03d_%s.zip.%03d", index+1, s.DisplayName, index+1)
	}
	name := s.Id
	if s.ZIP {
		name = s.archiveName()
	}
	return fmt.Sprintf("%s.part-%04d", name, index+1)
}

func recoveryDirectory(id string) (string, error) {
	if !strings.HasPrefix(id, "recovery-") || filepath.Base(id) != id {
		return "", errors.New("invalid recovery id")
	}
	return filepath.Join(RecoveryPath(), id), nil
}

func recoveryBundleFile(status RecoveryStatus) (string, error) {
	dir, err := recoveryDirectory(status.Id)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, status.archiveName()), nil
}

func RecoveryDownload(id string) (string, error) {
	dir, err := recoveryDirectory(id)
	if err != nil {
		return "", err
	}
	status, err := readRecoveryStatus(dir)
	if err != nil || status.Id != id {
		return "", errors.New("backup archive was not found")
	}
	return recoveryBundleFile(status)
}

func RecoveryGenerateKeys() (public, private string, err error) {
	identity, err := age.GenerateX25519Identity()
	if err != nil {
		return "", "", err
	}
	return identity.Recipient().String(), identity.String(), nil
}

// Keep custom binaries, data sets and protocol state. Only omit installable originals.
func (inv *recoveryInventory) omitInstalledFiles() error {
	bin := config.GetBinFolderPath()
	if !filepath.IsAbs(bin) {
		bin = filepath.Join(filepath.Dir(inv.manifest.Executable), bin)
	}
	kept := inv.manifest.Files[:0]
	for _, f := range inv.manifest.Files {
		if f.Path == inv.manifest.Executable {
			continue
		}
		if filepath.Dir(f.Path) == bin {
			name := filepath.Base(f.Path)
			orig, err := backend.RecoveryAsset(name)
			if err != nil {
				orig, err = corebundle.RecoveryAsset(name)
			}
			if err == nil {
				h := sha256.New()
				n, err := io.Copy(h, orig)
				orig.Close()
				if err != nil {
					return err
				}
				if n == f.Size {
					local, err := os.Open(inv.sources[f.Path])
					if err != nil {
						return err
					}
					other := sha256.New()
					_, err = io.Copy(other, local)
					local.Close()
					if err != nil {
						return err
					}
					if string(h.Sum(nil)) == string(other.Sum(nil)) {
						continue
					}
				}
			}
		}
		f.Name = fmt.Sprintf("files/%06d", len(kept)+1)
		kept = append(kept, f)
	}
	inv.manifest.Files = kept
	return nil
}
