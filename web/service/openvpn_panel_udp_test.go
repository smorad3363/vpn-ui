package service

import (
	"strings"
	"testing"
)

func TestPanelOpenVPNUDPProfileIsolation(t *testing.T) {
	in := ovpnInboundFor(`{"tlsCryptEnable":false,"caCert":"` +
		strings.ReplaceAll(ovpnTestCA, "\n", `\n`) +
		`","udpEnable":true,"tcpEnable":true,"separatePorts":true,"tcpPort":443}`)
	in.Id = 0 // no private setting can be present for an unsaved inbound
	s := &OpenVpnService{}
	if s.PanelOpenVPNUDPEnabled(in) {
		t.Fatal("UDP must be opt-in, independent of legacy flags")
	}
	if _, err := s.GenerateClientConfig(in, "udp", "vpn.example"); err == nil {
		t.Fatal("legacy API must not serve UDP")
	}
	if _, err := s.GeneratePanelUDPClientConfig(in, "vpn.example", ""); err == nil {
		t.Fatal("browser download must not advertise a disabled UDP daemon")
	}
	tcp, err := s.GenerateClientConfig(in, "tcp", "vpn.example")
	if err != nil || !strings.Contains(tcp, "proto tcp\nremote vpn.example 443\n") {
		t.Fatalf("TCP profile contract failed: %v", err)
	}
	udp, err := s.renderClientConfig(in, "udp", "vpn.example", "", true)
	if err != nil || !strings.Contains(udp, "proto udp\nremote vpn.example 1195\n") || !strings.Contains(udp, "explicit-exit-notify 3\n") {
		t.Fatalf("UDP renderer did not use the correct transport and port: %v", err)
	}
	if err := normalizeOpenVPNTCP(in); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(in.Settings, `"udpEnable":false`) || !strings.Contains(in.Settings, `"tcpEnable":true`) {
		t.Fatal("existing public settings must continue to advertise TCP only")
	}
}
