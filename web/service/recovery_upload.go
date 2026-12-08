package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v2/config"
)

const RecoveryUploadLimit = recoveryRestoreLimit + 16<<20
const recoveryUploadUnit = "stargate-ui-restore-upload"

var recoveryUploadMu sync.Mutex

type RecoveryUploadStatus struct {
	State   string    `json:"state"`
	Message string    `json:"message,omitempty"`
	At      time.Time `json:"at"`
}

func recoveryUploadStatusPath() string { return filepath.Join(RecoveryPath(), "upload-result.json") }

func GetRecoveryUploadStatus() (out RecoveryUploadStatus) {
	if data, err := os.ReadFile(recoveryUploadStatusPath()); err == nil {
		_ = json.Unmarshal(data, &out)
	}
	return
}

func setRecoveryUploadStatus(state, message string) error {
	return writeRecoveryJSON(recoveryUploadStatusPath(), RecoveryUploadStatus{State: state, Message: message, At: time.Now().UTC()})
}

func stageRecoveryUpload(reader *multipart.Reader, dir string) (string, error) {
	var bundle string
	count := 0
	var total int64
	for {
		part, err := reader.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		name := part.FileName()
		if part.FormName() != "files" || name == "" || !filepath.IsLocal(name) || name != filepath.Base(name) ||
			strings.ContainsAny(name, "\\\r\n\x00") || len(name) > 255 || count >= 1025 {
			return "", errors.New("invalid backup upload file name or count")
		}
		count++
		switch {
		case strings.HasSuffix(name, ".zip"), strings.HasSuffix(name, ".parts.json"):
			if bundle != "" {
				return "", errors.New("select one ZIP or one parts manifest and its numbered files")
			}
			bundle = name
		case strings.Contains(name, ".zip."):
		default:
			return "", errors.New("select a backup ZIP or its numbered parts with the .parts.json file")
		}
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		remaining := RecoveryUploadLimit - total
		n, err := io.Copy(file, io.LimitReader(part, remaining+1))
		if err := errors.Join(err, file.Close()); err != nil {
			return "", err
		}
		if n > remaining || n == 0 {
			return "", errors.New("backup upload is empty or exceeds the size limit")
		}
		if err := part.Close(); err != nil {
			return "", err
		}
		total += n
	}
	if bundle == "" || (strings.HasSuffix(bundle, ".zip") && count != 1) {
		return "", errors.New("select one ZIP or the complete set of parts and the .parts.json file")
	}
	path := filepath.Join(dir, bundle)
	if strings.HasSuffix(bundle, ".parts.json") {
		info, err := os.Stat(path)
		if err != nil || info.Size() > 2<<20 {
			return "", errors.New("invalid backup parts manifest size")
		}
		data, err := os.ReadFile(path)
		var status RecoveryStatus
		if err != nil || json.Unmarshal(data, &status) != nil || !status.ZIP || len(status.Parts)+1 != count {
			return "", errors.New("select the matching ZIP parts and their manifest together")
		}
	}
	return path, nil
}

func QueueRecoveryUpload(reader *multipart.Reader) error {
	if !recoveryUploadMu.TryLock() {
		return errors.New("a backup upload is already in progress")
	}
	defer recoveryUploadMu.Unlock()
	for _, suffix := range []string{".service", ".timer"} {
		if exec.Command("systemctl", "is-active", "--quiet", recoveryUploadUnit+suffix).Run() == nil {
			return errors.New("a backup restore is already in progress")
		}
	}
	if err := os.MkdirAll(RecoveryPath(), 0700); err != nil {
		return err
	}
	dir, err := os.MkdirTemp(RecoveryPath(), "web-upload-")
	if err != nil {
		return err
	}
	queued := false
	defer func() {
		if !queued {
			_ = os.RemoveAll(dir)
		}
	}()
	bundle, err := stageRecoveryUpload(reader, dir)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := setRecoveryUploadStatus("queued", ""); err != nil {
		return err
	}
	args := []string{"--quiet", "--collect", "--on-active=4s", "--timer-property=AccuracySec=1s", "--unit=" + recoveryUploadUnit, "--working-directory=" + filepath.Dir(exe)}
	for _, key := range recoveryEnvironment {
		if value, ok := os.LookupEnv(key); ok {
			args = append(args, "--setenv="+key+"="+value)
		}
	}
	args = append(args, "--", exe, "recovery", "uploaded", bundle)
	if output, err := exec.Command("systemd-run", args...).CombinedOutput(); err != nil {
		message := fmt.Sprintf("could not schedule restore: %v: %s", err, strings.TrimSpace(string(output)))
		_ = setRecoveryUploadStatus("failed", message)
		return errors.New(message)
	}
	queued = true
	return nil
}

// RunRecoveryUpload executes separately from the service that it restores.
func RunRecoveryUpload(path string) error {
	root := filepath.Clean(RecoveryPath())
	dir := filepath.Dir(path)
	if os.Geteuid() != 0 || filepath.Dir(dir) != root || !strings.HasPrefix(filepath.Base(dir), "web-upload-") || filepath.Clean(path) != path {
		return errors.New("invalid uploaded restore location")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return errors.New("uploaded restore folder is unavailable")
	}
	defer os.RemoveAll(dir)
	_ = setRecoveryUploadStatus("restoring", "")
	err = func() error {
		input, err := OpenRecoveryInput(path)
		if err != nil {
			return err
		}
		defer input.Close()
		_, err = restoreRecovery(input, nil, "/", true, true, checkUploadedRecovery)
		return err
	}()
	if err != nil {
		return errors.Join(err, setRecoveryUploadStatus("failed", err.Error()))
	}
	return setRecoveryUploadStatus("restored", "")
}

// Browser restores use the current installation paths. The CLI remains
// available for older encrypted files and backups with custom host paths.
func checkUploadedRecovery(manifest RecoveryManifest) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if manifest.Format != 2 || manifest.Executable != exe || manifest.Database != filepath.Clean(config.GetDBPath()) {
		return errors.New("select a portable ZIP for this installation path")
	}
	for key, value := range manifest.Env {
		if value != "" && key != "VPNUI_DB_FOLDER" && value != os.Getenv(key) {
			return fmt.Errorf("backup uses a different %s setting; restore it using the host CLI", key)
		}
	}
	dirs := []string{
		filepath.Dir(exe), filepath.Clean(config.GetLogFolder()), "/etc/stargate-ui",
		"/etc/stargate-ui-ikev2", "/etc/stargate-ui-sstp", "/etc/stargate-ui-mtproto",
		"/usr/local/etc/stargate-ui", "/etc/letsencrypt", "/root/.acme.sh",
	}
	allowed := func(path string) bool {
		if path == RecoveryPath() || strings.HasPrefix(path, RecoveryPath()+"/") {
			return false
		}
		for _, dir := range dirs {
			if strings.HasPrefix(path, dir+"/") {
				return true
			}
		}
		if dir := strings.TrimPrefix(path, "/etc/openvpn/server-"); dir != path {
			inbound, _, hasFile := strings.Cut(dir, "/")
			return hasFile && inbound != "" && strings.Trim(inbound, "0123456789") == ""
		}
		return false
	}
	unit := filepath.Join("/etc/systemd/system", manifest.Unit+".service")
	for _, f := range manifest.Files {
		if f.Path == unit || strings.HasPrefix(f.Path, unit+".d/") {
			continue // the installed restore discards these files
		}
		if !allowed(f.Path) {
			return fmt.Errorf("backup contains a custom host path; use the host CLI: %s", f.Path)
		}
	}
	for path := range manifest.ActiveCertificates {
		if !allowed(path) {
			return fmt.Errorf("backup contains a custom certificate path; use the host CLI: %s", path)
		}
	}
	return nil
}
