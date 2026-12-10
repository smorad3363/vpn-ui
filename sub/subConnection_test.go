package sub

import (
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestSubscriptionLinksUseInboundProtocols(t *testing.T) {
	s := subSvc()
	s.address = "vpn.example.com"
	const settings = `{"clients":[{"email":"client","id":"login","password":"password","secret":"0123456789abcdef0123456789abcdef"}]}`
	for _, protocol := range []model.Protocol{
		model.L2TP, model.PPTP, model.IKEV2, model.OPENCONNECT, model.SSTP, model.OPENVPN, model.GRE,
	} {
		inbound := &model.Inbound{Protocol: protocol, Port: 52171, Settings: settings}
		if got := s.getLink(inbound, "client"); got != "" {
			t.Errorf("%s emitted a share link: %q", protocol, got)
		}
	}

	mtproto := mtprotoInbound(52172, `"modeClassic":true,"modeSecure":true,"modeTls":true,`,
		`{"email":"client","secret":"0123456789abcdef0123456789abcdef"}`)
	links := strings.Split(s.getLink(mtproto, "client"), "\n")
	if len(links) != 3 {
		t.Fatalf("want three MTProto links, got %q", links)
	}
	for _, link := range links {
		if !strings.HasPrefix(link, "tg://proxy?server=vpn.example.com&port=52172&secret=") {
			t.Errorf("unexpected MTProto link: %q", link)
		}
	}

	ssh := &model.Inbound{Protocol: model.SSH, Port: 52173, Settings: settings}
	if link := s.getLink(ssh, "client"); !strings.HasPrefix(link, "ssh://") || strings.Contains(link, "\n") {
		t.Errorf("want one SSH link, got %q", link)
	}

	trojan := &model.Inbound{Protocol: model.Trojan, Port: 52174,
		Settings: settings, StreamSettings: `{"network":"tcp","security":"tls"}`}
	if link := s.getLink(trojan, "client"); !strings.HasPrefix(link, "trojan://password@vpn.example.com:52174?") {
		t.Errorf("genuine Trojan link missing: %q", link)
	}
}

func TestManualConnectionPSKUsesActiveAuthMode(t *testing.T) {
	s := subSvc()
	s.address = "vpn.example.com"
	tests := []struct {
		protocol model.Protocol
		settings string
		name     string
		psk      string
	}{
		{model.L2TP, `{"ipsecEnable":true,"ipsecPsk":"l2tp-key"}`, "L2TP/IPsec", "l2tp-key"},
		{model.L2TP, `{"ipsecEnable":false,"ipsecPsk":"stale"}`, "L2TP", ""},
		{model.IKEV2, `{"authMode":"psk","psk":"ike-key"}`, "IKEv2", "ike-key"},
		{model.IKEV2, `{"authMode":"eap-mschapv2","psk":"stale"}`, "IKEv2", ""},
	}
	for _, tc := range tests {
		inbound := &model.Inbound{Protocol: tc.protocol, Port: 52175, Listen: "::", Settings: tc.settings}
		want := manualConnection{Protocol: tc.name, Host: "vpn.example.com", Port: 52175,
			Username: "client", Password: "vpn pass", PSK: tc.psk}
		got, ok := s.manualConnection(inbound, model.Client{Email: "client", Password: "vpn pass"})
		if !ok || got != want {
			t.Errorf("%s with %s: got %+v (%t), want %+v", tc.protocol, tc.settings, got, ok, want)
		}
	}
}
