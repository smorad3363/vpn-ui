package service

import (
	"strings"
	"testing"
)

func TestOpenVpnClientAuth(t *testing.T) {
	settings := &openvpnSettings{Clients: []openvpnClient{
		{Email: "alice", ID: "login-a", Password: "pw$&a"},
		{Email: "bob", ID: "login-b", Password: "pw-b"},
	}}
	for _, tc := range []struct{ email, want string }{
		{"", "auth-user-pass\n"},
		{"ALICE", "<auth-user-pass>\nlogin-a\npw$&a\n</auth-user-pass>\n"},
		{"bob", "<auth-user-pass>\nlogin-b\npw-b\n</auth-user-pass>\n"},
	} {
		got, err := openvpnClientAuth(settings, tc.email)
		if err != nil || got != tc.want {
			t.Fatalf("unexpected authentication block for %q: %v", tc.email, err)
		}
	}
	if got, err := openvpnClientAuth(settings, "unknown"); err == nil || got != "" {
		t.Fatal("unknown membership must not receive credentials")
	}
	for _, bad := range []string{"", "bad\nline", "bad\rline", "bad\x00line", "</auth-user-pass>", " leading", "trailing "} {
		settings.Clients[0].Password = bad
		if got, err := openvpnClientAuth(settings, "alice"); err == nil || got != "" {
			t.Fatal("unsafe credentials must not be embedded")
		}
	}
	settings.Clients[0].Password = "safe"
	settings.Clients = append(settings.Clients, openvpnClient{Email: "ALICE", ID: "other", Password: "other"})
	if got, err := openvpnClientAuth(settings, "alice"); err == nil || got != "" {
		t.Fatal("ambiguous membership must not receive credentials")
	}
}

func TestOpenVpnPersonalProfile(t *testing.T) {
	in := ovpnInboundFor(`{"tlsCryptEnable":false,"caCert":"` +
		strings.ReplaceAll(ovpnTestCA, "\n", `\n`) +
		`","clients":[{"email":"alice","id":"login-a","password":"pw-a"},{"email":"bob","id":"login-b","password":"pw-b"}]}`)
	s := &OpenVpnService{}
	generic, err := s.GenerateClientConfig(in, "tcp", "vpn.example")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ email, user, pass string }{
		{"alice", "login-a", "pw-a"}, {"bob", "login-b", "pw-b"},
	} {
		got, err := s.GenerateClientConfigForAccount(in, "tcp", "vpn.example", tc.email)
		if err != nil {
			t.Fatal(err)
		}
		want := strings.Replace(generic, "auth-user-pass\n", "<auth-user-pass>\n"+tc.user+"\n"+tc.pass+"\n</auth-user-pass>\n", 1)
		if got != want {
			t.Fatal("personal profile must differ from generic only in its credentials")
		}
	}
}
