package service

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

// The panel-only toggle lives in the existing settings table, not in the inbound
// JSON consumed by sales bots. Missing or unreadable state is always disabled.
func panelOpenVPNUDPKey(id int) string {
	return fmt.Sprintf("panelOpenVPNUDP:%d", id)
}

func panelOpenVPNUDPEnabled(id int) bool {
	if id <= 0 || database.GetDB() == nil {
		return false
	}
	var row model.Setting
	return database.GetDB().Where("key = ?", panelOpenVPNUDPKey(id)).First(&row).Error == nil && row.Value == "true"
}

func (s *OpenVpnService) PanelOpenVPNUDPEnabled(inbound *model.Inbound) bool {
	return inbound != nil && inbound.Protocol == model.OPENVPN && panelOpenVPNUDPEnabled(inbound.Id)
}

// This renderer is reachable only from the browser-session route, not the
// existing API or subscription download paths. UDP is never advertised to bots.
func (s *OpenVpnService) GeneratePanelUDPClientConfig(inbound *model.Inbound, host, email string) (string, error) {
	if !s.PanelOpenVPNUDPEnabled(inbound) || !inbound.Enable {
		return "", fmt.Errorf("Panel UDP is disabled; enable it from the inbound download menu first")
	}
	return s.renderClientConfig(inbound, "udp", host, email, true)
}

var panelOpenVPNUDPMu sync.Mutex

// SetPanelOpenVPNUDP changes only the UDP daemon. The running TCP instance
// and its leases are not restarted or rewritten by this toggle.
func (s *OpenVpnService) SetPanelOpenVPNUDP(inbound *model.Inbound, enable bool) error {
	panelOpenVPNUDPMu.Lock()
	defer panelOpenVPNUDPMu.Unlock()
	if inbound == nil || inbound.Protocol != model.OPENVPN || inbound.Id <= 0 {
		return fmt.Errorf("OpenVPN inbound not found")
	}
	if enable && !inbound.Enable {
		return fmt.Errorf("Enable the inbound before enabling panel UDP")
	}
	previous := panelOpenVPNUDPEnabled(inbound.Id)
	if previous == enable {
		return nil
	}
	name := ovpnProcName(inbound.Id, "udp")
	dir := s.configDir(inbound.Id)
	state := &SettingService{}
	cleanup := func() {
		_ = procMgr.Stop(name)
		_ = os.RemoveAll(filepath.Join(dir, "blocks-udp"))
		_ = os.RemoveAll(filepath.Join(dir, "leases-udp"))
		_ = os.Remove(fmt.Sprintf("/var/run/openvpn/status-%d-udp.log", inbound.Id))
		_ = os.Remove(fmt.Sprintf("/var/run/openvpn/mgmt-%d-udp.sock", inbound.Id))
	}
	if !enable {
		if err := state.setBool(panelOpenVPNUDPKey(inbound.Id), false); err != nil {
			return err
		}
		cleanup()
		return s.SetupRouting()
	}
	if inbound.Port < 1 || inbound.Port > 65535 {
		return fmt.Errorf("Invalid UDP port")
	}
	// The bundled OpenVPN server binds the wildcard address. Check the real
	// socket family as well as other configured inbounds before making it live.
	probe := *inbound
	probe.Listen = ""
	claims := []portClaim{{port: inbound.Port, network: "udp", label: "Panel UDP"}}
	if err := s.inboundService.checkPortsAgainstInbounds(&probe, claims, inbound.Id); err != nil {
		return err
	}
	if used, _ := portInUse("udp", "", inbound.Port); used {
		return fmt.Errorf("UDP port %d is already in use", inbound.Port)
	}
	settings, err := s.parseSettings(inbound)
	if err != nil {
		return err
	}
	if err := s.writeCertFiles(inbound); err != nil {
		return err
	}
	cleanup()
	confPath := filepath.Join(dir, "server-udp.conf")
	conf := applyCoreConfigOverride("openvpn", inbound.Id, "server-udp.conf",
		s.buildServerConfig(inbound, settings, "udp", inbound.Port, s.binaryPath()))
	if err := s.writeFile(confPath, conf); err != nil {
		return err
	}
	if err := s.writeClientConfigDir(inbound, settings, "udp", false); err != nil {
		return err
	}
	if err := state.setBool(panelOpenVPNUDPKey(inbound.Id), true); err != nil {
		cleanup()
		return err
	}
	rollback := func(err error) error {
		cleanup()
		if e := state.setBool(panelOpenVPNUDPKey(inbound.Id), false); e != nil {
			return fmt.Errorf("%v; could not restore disabled UDP state: %w", err, e)
		}
		_ = s.SetupRouting()
		return err
	}
	if err := s.SetupRouting(); err != nil {
		return rollback(err)
	}
	if err := procMgr.Start(name, s.ovpnBinaryPath(), []string{"--suppress-timestamps", "--config", confPath}, nil, dir); err != nil {
		return rollback(err)
	}
	// Wait for the management listener rather than claiming success when exec
	// merely spawned a process that may still reject its configuration.
	socket := fmt.Sprintf("/var/run/openvpn/mgmt-%d-udp.sock", inbound.Id)
	for i := 0; i < 30; i++ {
		conn, err := net.DialTimeout("unix", socket, 100*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			if procMgr.IsRunning(name) {
				return nil
			}
		}
		time.Sleep(100*time.Millisecond)
	}
	return rollback(fmt.Errorf("UDP OpenVPN daemon did not become ready; inspect core logs"))
}
