package service

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mhsanaei/3x-ui/v2/config"
	"github.com/mhsanaei/3x-ui/v2/database"
)

var recoveryEnvironment = []string{
	"VPNUI_DB_FOLDER", "VPNUI_BIN_FOLDER", "VPNUI_LOG_FOLDER",
	"VPNUI_TRUSTED_PROXIES", "VPNUI_LOG_LIMIT_MB", "XRAY_LOCATION_ASSET",
}

// StartRestoredHost runs the existing host provisioner for the active protocol
// set. It is called only on an explicit request to start on the destination.
func StartRestoredHost(manifest RecoveryManifest) error {
	if os.Geteuid() != 0 {
		return errors.New("starting a restored host requires root")
	}
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemd is required to start the restored host")
	}
	name := strings.TrimSpace(manifest.Unit)
	allowedName := strings.Trim(name, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_.")
	if name == "" || name == "." || name == ".." || allowedName != "" {
		return errors.New("invalid restored service name")
	}
	if filepath.Base(manifest.Database) != filepath.Base(config.GetDBPath()) {
		return errors.New("unexpected restored database name")
	}
	env, err := restoredServiceEnv(manifest)
	if err != nil {
		return err
	}
	for key, value := range env {
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}
	if err := os.Chdir(filepath.Dir(manifest.Executable)); err != nil {
		return err
	}
	if err := database.InitDB(manifest.Database); err != nil {
		return err
	}
	var selected []string
	for _, inbound := range manifest.Inbounds {
		if core := protocolCoreName(inbound.Protocol); inbound.Enabled && core != "" {
			selected = append(selected, core)
		}
	}
	if selected = orderedCoreNames(selected); len(selected) != 0 {
		cores := &CoreService{}
		for _, step := range cores.Provision(selected) {
			if !step.OK {
				return fmt.Errorf("host preparation failed at %s: %s", step.Name, step.Msg)
			}
		}
	}
	unit := name + ".service"
	path := filepath.Join("/etc/systemd/system", unit)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		data := fmt.Sprintf("[Unit]\nDescription=Restored network management service\nAfter=network-online.target\nWants=network-online.target\n\n[Service]\nUser=root\nWorkingDirectory=%q\nExecStart=%q\nRestart=on-failure\nRestartSec=5\nLimitNOFILE=1048576\n\n[Install]\nWantedBy=multi-user.target\n",
			filepath.Dir(manifest.Executable), manifest.Executable)
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	dropin := path + ".d"
	if err := os.MkdirAll(dropin, 0o755); err != nil {
		return err
	}
	var environment strings.Builder
	environment.WriteString("[Service]\n")
	for _, key := range recoveryEnvironment {
		if value, ok := env[key]; ok {
			fmt.Fprintf(&environment, "Environment=%q\n", key+"="+strings.ReplaceAll(value, "%", "%%"))
		}
	}
	if err := os.WriteFile(filepath.Join(dropin, "92-recovered-paths.conf"), []byte(environment.String()), 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", "--now", unit}, {"is-active", "--quiet", unit}} {
		cmd := exec.Command("systemctl", args...)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("systemctl %s: %w", args[0], err)
		}
	}
	return nil
}

func restoredServiceEnv(manifest RecoveryManifest) (map[string]string, error) {
	env := map[string]string{"VPNUI_DB_FOLDER": filepath.Dir(manifest.Database)}
	for _, key := range recoveryEnvironment {
		value := manifest.Env[key]
		if value == "" || key == "VPNUI_DB_FOLDER" {
			continue
		}
		if strings.ContainsAny(value, "\r\n\x00") {
			return nil, errors.New("invalid restored service environment")
		}
		env[key] = value
	}
	// The recovery command can be run from a separate binary. Use the restored
	// install's directory for both provisioning and future service starts.
	bin := env["VPNUI_BIN_FOLDER"]
	if bin == "" {
		bin = "bin"
	}
	if !filepath.IsAbs(bin) {
		bin = filepath.Join(filepath.Dir(manifest.Executable), bin)
	}
	env["VPNUI_BIN_FOLDER"] = bin
	return env, nil
}
