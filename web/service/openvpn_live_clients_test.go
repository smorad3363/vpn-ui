package service

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mhsanaei/3x-ui/v2/database"
	"github.com/mhsanaei/3x-ui/v2/database/model"
)

func TestOpenVpnClientAddDoesNotExpandAFormattedPool(t *testing.T) {
	inbounds := newInboundDB(t)
	in := seedTaggedInbound(t, model.OPENVPN, 2194, []map[string]any{})
	in.Settings = `{"clients":[],"ipRanges":["10.2.80.2-10.2.80.254"],"userLimit":1}`
	if err := database.GetDB().Save(in).Error; err != nil {
		t.Fatal(err)
	}
	for i, email := range []string{"first", "second"} {
		restart, err := inbounds.AddInboundClient(addClientPayload(t, in.Id,
			map[string]any{"email": email, "id": email, "password": "test-" + email, "enable": true}))
		if err != nil || restart {
			t.Fatalf("add %d: restart=%t, err=%v", i, restart, err)
		}
		grown, err := autoExpandVpnRanges("openvpn")
		if err != nil || len(grown) != 0 {
			t.Fatalf("JSON formatting expanded a /24 with free slots: grown=%v, err=%v", grown, err)
		}
	}
	// The same reconcile must still report a real capacity change by inbound ID.
	in.Settings = `{"clients":[{"slot":253}],"ipRanges":["10.2.80.2-10.2.80.254"],"userLimit":1}`
	if err := database.GetDB().Model(in).Update("settings", in.Settings).Error; err != nil {
		t.Fatal(err)
	}
	if grown, err := autoExpandVpnRanges("openvpn"); err != nil || !reflect.DeepEqual(grown, []int{in.Id}) {
		t.Fatalf("real pool growth: grown=%v, err=%v", grown, err)
	}
}

func TestOpenVpnLiveBlocksKeepExistingLeases(t *testing.T) {
	dir := t.TempDir()
	in := model.Inbound{Id: 80}
	settings := openvpnSettings{
		IpRanges: []string{"10.2.80.2-10.2.80.254"},
		Clients:  []openvpnClient{{ID: "existing", Email: "existing", Enable: true}},
	}
	var service OpenVpnService
	if err := service.writeClientBlocks(dir, &in, &settings, "tcp", false); err != nil {
		t.Fatal(err)
	}
	activeBlock := filepath.Join(dir, "blocks-tcp", "existing")
	oldFile, err := os.Stat(activeBlock)
	if err != nil {
		t.Fatal(err)
	}
	lease := filepath.Join(dir, "leases-tcp", "10.3.80.2")
	if err := os.WriteFile(lease, []byte("current-connection"), 0600); err != nil {
		t.Fatal(err)
	}
	settings.Clients = append(settings.Clients, openvpnClient{ID: "new", Email: "new", Enable: true})
	if err := service.writeClientBlocks(dir, &in, &settings, "tcp", true); err != nil {
		t.Fatal(err)
	}
	newFile, err := os.Stat(activeBlock)
	if err != nil || !os.SameFile(oldFile, newFile) {
		t.Fatalf("existing block was rewritten: %v", err)
	}
	if value, err := os.ReadFile(lease); err != nil || string(value) != "current-connection" {
		t.Fatalf("existing lease changed: %q, %v", value, err)
	}
	if value, err := os.ReadFile(filepath.Join(dir, "blocks-tcp", "new")); err != nil || string(value) != "255.255.255.0 10.3.80.3\n" {
		t.Fatalf("new address assignment: %q, %v", value, err)
	}
}
