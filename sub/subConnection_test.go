package sub

import (
	"net/url"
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

func TestL2TPTextFallbackAndPageLogin(t *testing.T) {
	newSubTestDB(t)
	client := subClient("label", "sub-test")
	client["id"] = "vpn-login"
	client["password"] = "a@b#c"
	seedSubInbound(t, model.L2TP, 1701, "L2TP", client)
	s := subSvc()
	links, _, _, err := s.GetSubs("sub-test", "vpn.example.com")
	if err != nil || len(links) != 1 {
		t.Fatalf("expected one display card, count=%d err=%v", len(links), err)
	}
	u, err := url.Parse(links[0])
	if err != nil || u.Scheme != "trojan" || u.Host != "vpn.example.com:1701" ||
		u.User.Username() != "a@b#c" || u.Fragment != "L2TP user=vpn-login pass=a@b#c" {
		t.Fatal("incorrect L2TP card or URL escaping")
	}
	page, err := s.loadSubscription("sub-test", "vpn.example.com", true)
	if err != nil || len(page.links) != 0 || len(page.connections) != 1 ||
		page.connections[0].Username != "vpn-login" {
		t.Fatal("expected only manual settings with the VPN login on the HTML page")
	}
}

func TestL2TPManualConnectionUsesAdvertisedEndpoint(t *testing.T) {
	s := subSvc()
	s.address = "subscription.example.com"
	inbound := &model.Inbound{
		Protocol: model.L2TP, Port: 1701, Listen: "0.0.0.0",
		Settings: `{"ipsecEnable":true,"externalProxy":[{"dest":""},{"dest":"vpn.example.com","port":21701}]}`,
	}
	conn, ok := s.manualConnection(inbound, model.Client{Email: "account", ID: "login", Password: "password"})
	if !ok || conn.Host != "vpn.example.com" || conn.Port != 21701 {
		t.Fatalf("unexpected advertised L2TP endpoint: %s:%d", conn.Host, conn.Port)
	}
	card, err := url.Parse(conn.l2tpCard())
	if err != nil || card.Host != "vpn.example.com:21701" {
		t.Fatal("L2TP card did not use configured endpoint")
	}
	inbound.Settings = `{"externalProxy":[{"dest":""}]}`
	conn, ok = s.manualConnection(inbound, model.Client{Email: "account"})
	if !ok || conn.Host != "subscription.example.com" || conn.Port != 1701 {
		t.Fatal("L2TP fallback endpoint changed")
	}
}
