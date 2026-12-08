package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/google/uuid"
	"github.com/mhsanaei/3x-ui/v2/config"
)

// Preserve pre-existing files on their own filesystems until the restored service starts.
type installedRecovery struct {
	dest            *os.Root
	unit            string
	suffix          string
	saved           []string
	active, success bool
	lock            *os.File
}

func (t *installedRecovery) stop() error { return exec.Command("systemctl", "stop", t.unit).Run() }
func (t *installedRecovery) finish() {
	defer t.lock.Close()
	for i := len(t.saved) - 1; i >= 0; i-- {
		p := t.saved[i]
		var err error
		if t.success {
			err = t.dest.Remove(p + t.suffix)
		} else {
			err = t.dest.Rename(p+t.suffix, p)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "Recovery rollback file:", p+t.suffix, err)
		}
	}
	if !t.success && t.active {
		if err := exec.Command("systemctl", "start", t.unit).Run(); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
}

func (t *installedRecovery) save(path string) error {
	local, err := recoveryDestination(path)
	if err != nil {
		return err
	}
	st, err := t.dest.Lstat(local)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() && st.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("restore path is not a file: %s", path)
	}
	if err = t.dest.Rename(local, local+t.suffix); err != nil {
		return err
	}
	t.saved = append(t.saved, local)
	return nil
}

func prepareInstalledRecovery(m *RecoveryManifest, dest *os.Root) (*installedRecovery, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if exe != m.Executable || filepath.Clean(config.GetDBPath()) != m.Database {
		return nil, errors.New("backup and installed panel must use the same installation and database paths")
	}
	name := m.Unit
	if name == "" || strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.") != "" || strings.HasPrefix(name, "-") {
		return nil, errors.New("invalid restored service name")
	}
	for _, in := range m.Inbounds {
		switch in.Protocol {
		case "vmess", "vless", "tunnel", "dokodemo-door", "http", "trojan", "shadowsocks", "mixed", "socks", "wireguard", "l2tp", "pptp", "openvpn", "openconnect", "sstp", "ikev2", "wg-c", "awg", "gre", "mtproto", "ssh", "anytls", "tuic", "naive", "hysteria", "hysteria2":
		default:
			return nil, fmt.Errorf("installed panel does not recognize protocol %q", in.Protocol)
		}
	}
	unit := name + ".service"
	result, err := exec.Command("systemctl", "show", unit, "-p", "ExecStart", "--value").Output()
	if err != nil || !strings.Contains(string(result), "path="+exe+" ") {
		return nil, errors.New("installed systemd service does not match the archived panel")
	}
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(exe), ".restore.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		return nil, err
	}
	t := &installedRecovery{dest: dest, unit: unit, suffix: ".before-restore-" + uuid.NewString(), lock: lock}
	t.active = exec.Command("systemctl", "is-active", "--quiet", unit).Run() == nil
	if err = t.stop(); err != nil {
		lock.Close()
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			t.finish()
		}
	}()
	files := m.Files[:0]
	unitPath := filepath.Join("/etc/systemd/system", unit)
	for _, f := range m.Files {
		if f.Path == exe || f.Path == unitPath || strings.HasPrefix(f.Path, unitPath+".d/") {
			continue
		}
		if _, alias := m.ActiveCertificates[filepath.Dir(f.Path)]; alias {
			continue
		}
		files = append(files, f)
	}
	m.Files = files
	for _, p := range []string{m.Database + "-wal", m.Database + "-shm", unitPath + ".d/92-recovered-paths.conf"} {
		if err = t.save(p); err != nil {
			return nil, err
		}
	}
	for path := range m.ActiveCertificates {
		if err = t.save(path); err != nil {
			return nil, err
		}
	}
	for _, f := range m.Files {
		owned := false
		for _, dir := range []string{filepath.Dir(exe), config.GetLogFolder(), "/etc/stargate-ui", "/etc/stargate-ui-ikev2", "/etc/stargate-ui-sstp", "/etc/stargate-ui-mtproto", "/usr/local/etc/stargate-ui"} {
			if strings.HasPrefix(f.Path, filepath.Clean(dir)+"/") {
				owned = true
				break
			}
		}
		if !owned {
			if st, err := os.Lstat(f.Path); err == nil {
				if !st.Mode().IsRegular() {
					return nil, fmt.Errorf("existing external file needs manual review: %s", f.Path)
				}
				existing, err := os.Open(f.Path)
				if err != nil {
					return nil, err
				}
				h := sha256.New()
				_, err = io.Copy(h, existing)
				existing.Close()
				if err != nil || hex.EncodeToString(h.Sum(nil)) != f.SHA256 {
					return nil, fmt.Errorf("existing external file differs: %s", f.Path)
				}
				continue
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
		}
		if err = t.save(f.Path); err != nil {
			return nil, err
		}
	}
	m.Files = slices.DeleteFunc(m.Files, func(f RecoveryFile) bool { _, err := os.Lstat(f.Path); return err == nil })
	ok = true
	return t, nil
}
