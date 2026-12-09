package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestL2tpClientAddKeepsDaemonConfigAndExistingAddress(t *testing.T) {
	for _, tc := range []struct {
		name, lastIP string
		expands      bool
	}{
		{"existing capacity", "10.0.5.254", false},
		{"new subnet", "10.0.5.2", true},
		{"legacy implicit pool", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inbounds := newInboundDB(t)
			var l2tp L2tpService
			var radius RadiusService
			inbound := seedTaggedInbound(t, model.L2TP, 1701, []map[string]any{})
			prefix := "10.0.5."
			inbound.Settings = fmt.Sprintf(`{"clients":[],"ipRanges":["10.0.5.2-%s"],"localIp":"10.0.5.1","userLimit":1}`, tc.lastIP)
			if tc.lastIP == "" {
				prefix = fmt.Sprintf("10.0.%d.", inbound.Id)
				inbound.Settings = `{"clients":[]}`
			}
			if err := database.GetDB().Save(inbound).Error; err != nil {
				t.Fatal(err)
			}
			readInbound := func() *model.Inbound {
				t.Helper()
				fresh, err := inbounds.GetInbound(inbound.Id)
				if err != nil {
					t.Fatal(err)
				}
				return fresh
			}
			daemonConfig := l2tp.buildXl2tpdConfig([]*model.Inbound{inbound})
			if !strings.Contains(daemonConfig, "assign ip = no\n") || strings.Contains(daemonConfig, "ip range = ") {
				t.Fatalf("xl2tpd must delegate peer addressing to RADIUS:\n%s", daemonConfig)
			}

			add := func(username string, expectGrowth bool) {
				t.Helper()
				account := map[string]any{"email": username, "id": username, "password": "test-" + username, "enable": true}
				prior := readInbound()
				restart, err := inbounds.AddInboundClient(addClientPayload(t, inbound.Id, account))
				if err != nil || restart {
					t.Fatalf("add: restart=%t, err=%v", restart, err)
				}
				expanded, err := autoExpandVpnRanges("l2tp")
				if err != nil || (len(expanded) != 0) != expectGrowth {
					t.Fatalf("expand: expanded=%v, expected=%t, err=%v", expanded, expectGrowth, err)
				}
				saved := readInbound()
				if !l2tp.CanApplyInboundClientChanges(prior, saved) {
					t.Fatal("account creation or append-only pool growth must be live")
				}
				if got := l2tp.buildXl2tpdConfig([]*model.Inbound{saved}); got != daemonConfig {
					t.Fatalf("L2TP daemon config changed on account creation:\n%s", got)
				}
				if password, err := radius.lookupClient("l2tp", 0, username); err != nil || password != account["password"] {
					t.Fatalf("fresh credentials missing from RADIUS: %v", err)
				}
			}

			add("first-account", false)
			before, rejected := radius.getClientIP("l2tp", 0, "first-account", "client-a", 1)
			if rejected || before == nil || before.String() != prefix+"2" {
				t.Fatalf("initial address = %v, rejected=%t", before, rejected)
			}
			add("new-account", tc.expands)
			after, denied := radius.getClientIP("l2tp", 0, "first-account", "client-a", 1)
			next, nextDenied := radius.getClientIP("l2tp", 0, "new-account", "client-b", 2)
			if denied || !before.Equal(after) || nextDenied || next == nil || before.Equal(next) {
				t.Fatalf("old=%v, old after=%v, new=%v", before, after, next)
			}
			firstSubnet := strings.HasPrefix(next.String(), prefix)
			if firstSubnet == tc.expands {
				t.Fatalf("new address %s does not match pool growth %t", next, tc.expands)
			}
		})
	}
}
