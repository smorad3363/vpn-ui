package service

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureInboundDaemonPreservesInstalledRuntime(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("VPNUI_BIN_FOLDER", tmp)
	t.Setenv("PATH", tmp)
	path := filepath.Join(tmp, "openvpn")
	if err := os.WriteFile(path, []byte("existing"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := ensureInboundDaemon("openvpn"); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "existing" {
		t.Fatal("replaced existing runtime")
	}
	if err := ensureInboundDaemon("nonexistent-test-daemon"); err == nil {
		t.Fatal("missing executable was reported ready")
	}
}

func TestRestoredServiceBinPath(t *testing.T) {
	manifest := RecoveryManifest{Executable: "/opt/panel/panel", Database: "/srv/data/stargate-ui.db"}
	for _, test := range []struct{ source, want string }{
		{"", "/opt/panel/bin"},
		{"runtime/bin", "/opt/panel/runtime/bin"},
		{"/srv/data/bin", "/srv/data/bin"},
	} {
		manifest.Env = map[string]string{"VPNUI_BIN_FOLDER": test.source}
		env, err := restoredServiceEnv(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if env["VPNUI_BIN_FOLDER"] != test.want || env["VPNUI_DB_FOLDER"] != "/srv/data" {
			t.Fatalf("restored service has wrong paths: %v", env)
		}
	}
}
